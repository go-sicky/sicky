/*
 * The MIT License (MIT)
 *
 * Copyright (c) 2024 HereweTech Co.LTD
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of
 * this software and associated documentation files (the "Software"), to deal in
 * the Software without restriction, including without limitation the rights to
 * use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of
 * the Software, and to permit persons to whom the Software is furnished to do so,
 * subject to the following conditions:
 *
 * The above copyright notice and this permission notice shall be included in all
 * copies or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS
 * FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR
 * COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER
 * IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN
 * CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
 */

/**
 * @file http.go
 * @package resilience
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package resilience

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/uptrace/bunrouter"

	"github.com/go-sicky/sicky/metrics"
)

// Metric label values shared by every adapter in this package. They are a
// closed set: ObserveResilience's cardinality is bounded by them, so a route,
// method, method name or error text must never be passed as one.
const (
	primitiveLimit    = "limit"
	primitiveBreaker  = "breaker"
	primitiveBulkhead = "bulkhead"
	primitiveRetry    = "retry"

	resultAllow   = "allow"
	resultReject  = "reject"
	resultSuccess = "success"
	resultFailure = "failure"
	resultRetry   = "retry"
)

// Client-facing rejection text. It is constant on purpose: the adapter never
// echoes an internal error, and goconst keeps the three adapters on one
// spelling.
const (
	msgTooManyRequests    = "too many requests"
	msgServiceUnavailable = "service unavailable"
)

// Pre-encoded rejection bodies. Handing them to Write is cheaper than
// encoding a map per rejected request.
const (
	bodyTooManyRequests    = `{"error":"` + msgTooManyRequests + `"}`
	bodyServiceUnavailable = `{"error":"` + msgServiceUnavailable + `"}`
)

// HTTPLimit rejects requests with 429 when l has no token left. A nil limiter
// allows everything.
func HTTPLimit(l *Limiter) bunrouter.MiddlewareFunc {
	return func(next bunrouter.HandlerFunc) bunrouter.HandlerFunc {
		return func(w http.ResponseWriter, r bunrouter.Request) error {
			start := time.Now()
			if !l.Allow() {
				metrics.ObserveResilience(primitiveLimit, resultReject, time.Since(start))
				writeRejection(w, http.StatusTooManyRequests, bodyTooManyRequests)

				return nil
			}

			metrics.ObserveResilience(primitiveLimit, resultAllow, time.Since(start))

			return next(w, r)
		}
	}
}

// HTTPBreaker rejects requests with 503 while b is open, and feeds the outcome
// of every allowed request back to it. A nil breaker allows everything.
func HTTPBreaker(b *Breaker) bunrouter.MiddlewareFunc {
	return func(next bunrouter.HandlerFunc) bunrouter.HandlerFunc {
		return func(w http.ResponseWriter, r bunrouter.Request) error {
			start := time.Now()
			if !b.Allow() {
				metrics.ObserveResilience(primitiveBreaker, resultReject, time.Since(start))
				writeRejection(w, http.StatusServiceUnavailable, bodyServiceUnavailable)

				return nil
			}

			callStart := time.Now()
			// A panicking handler never reaches the bookkeeping below, so the
			// breaker would stay closed under a repeatedly crashing endpoint.
			defer recoverAsFailure(callStart, b.Failure)

			err := next(w, r)
			if err != nil {
				b.Failure()
				metrics.ObserveResilience(primitiveBreaker, resultFailure, time.Since(callStart))

				return err
			}

			b.Success()
			metrics.ObserveResilience(primitiveBreaker, resultSuccess, time.Since(callStart))

			return nil
		}
	}
}

// HTTPBulkhead rejects requests with 503 when b has no free slot, and holds the
// slot for the lifetime of the handler. A nil bulkhead never rejects.
func HTTPBulkhead(b *Bulkhead) bunrouter.MiddlewareFunc {
	return func(next bunrouter.HandlerFunc) bunrouter.HandlerFunc {
		return func(w http.ResponseWriter, r bunrouter.Request) error {
			start := time.Now()
			if err := b.Acquire(r.Context()); err != nil {
				metrics.ObserveResilience(primitiveBulkhead, resultReject, time.Since(start))
				writeRejection(w, http.StatusServiceUnavailable, bodyServiceUnavailable)

				return nil
			}

			defer b.Release()

			metrics.ObserveResilience(primitiveBulkhead, resultAllow, time.Since(start))

			return next(w, r)
		}
	}
}

// HTTPRetry replays the inner chain when a handler fails with a retryable
// error, using p's attempt count, backoff and jitter. The final error is
// returned unchanged.
//
// Only GET and HEAD are replayed: the request body is a one-shot reader, so a
// POST/PUT/PATCH body cannot be rewound and a replay would send an empty body
// the second time. Retrying is therefore restricted to operations whose
// idempotency the HTTP method already states.
//
// An attempt that starts the response is never replayed: net/http cannot
// un-write a status line or a body, so a replay would append a second response
// to the first. That is also why server/http's built-in error middleware -
// which renders a failed handler into a 4xx/5xx response below this
// middleware - leaves nothing to retry: mount HTTPRetry around the handler
// itself, inside that responder, to replay a failing business call.
func HTTPRetry(p RetryPolicy) bunrouter.MiddlewareFunc {
	return func(next bunrouter.HandlerFunc) bunrouter.HandlerFunc {
		return func(w http.ResponseWriter, r bunrouter.Request) error {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				return next(w, r)
			}

			rw := &retryWriter{ResponseWriter: w}
			policy := p
			retryable := p.Retryable
			// Decided after each attempt, when rw knows whether that attempt
			// wrote anything.
			policy.Retryable = func(err error) bool {
				if rw.wrote {
					return false
				}

				return retryable == nil || retryable(err)
			}

			attempt := 0
			start := time.Now()
			err := Do(r.Context(), policy, func(context.Context) error {
				attempt++
				attemptStart := time.Now()
				callErr := next(rw, r)

				// attempt > 1 means this call was a replay, so the retry
				// counter stays "number of extra attempts", not "number of
				// failed attempts".
				if attempt > 1 {
					metrics.ObserveResilience(primitiveRetry, resultRetry, time.Since(attemptStart))
				}

				return callErr
			})
			if err != nil {
				metrics.ObserveResilience(primitiveRetry, resultFailure, time.Since(start))

				return err
			}

			metrics.ObserveResilience(primitiveRetry, resultSuccess, time.Since(start))

			return nil
		}
	}
}

// recoverAsFailure records a breaker failure for a panicking guarded call and
// re-raises the panic for the server's recovery layer, which keeps the
// panic-observability and stack logging it already owns.
func recoverAsFailure(start time.Time, failure func()) {
	if rec := recover(); rec != nil {
		failure()
		metrics.ObserveResilience(primitiveBreaker, resultFailure, time.Since(start))
		panic(rec)
	}
}

// writeRejection answers a rejected request. The handler is not called, so
// there is no error to return: the error responder below would only try to
// write over a response that is already complete.
func writeRejection(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// retryWriter records whether anything reached the response. A response that
// has started cannot be replayed, so HTTPRetry stops as soon as it sees a
// write.
//
// The optional interfaces net/http handlers assert are forwarded to the
// wrapped writer, and Unwrap keeps http.ResponseController working, so
// mounting retry does not turn a streaming or protocol-upgrade handler into a
// broken one.
type retryWriter struct {
	http.ResponseWriter
	wrote bool
}

// WriteHeader is part of the public API.
func (w *retryWriter) WriteHeader(code int) {
	w.wrote = true
	w.ResponseWriter.WriteHeader(code)
}

// Write is part of the public API.
func (w *retryWriter) Write(b []byte) (int, error) {
	w.wrote = true

	return w.ResponseWriter.Write(b)
}

// Unwrap exposes the wrapped writer to http.ResponseController.
func (w *retryWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// Flush is part of the public API.
func (w *retryWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack is part of the public API.
func (w *retryWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := w.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}

	return nil, nil, fmt.Errorf("resilience: hijack unsupported by wrapped ResponseWriter %T", w.ResponseWriter)
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
