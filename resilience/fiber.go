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
 * @file fiber.go
 * @package resilience
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package resilience

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/go-sicky/sicky/metrics"
)

// fiberRetryReplay marks a request that is already being replayed. Fiber keeps
// a handler cursor per request and offers no way to rewind it to this
// middleware, so a replay goes through RestartRouting, which re-enters the
// chain from the first matching route; without the marker the restarted copy
// of FiberRetry would restart itself.
const fiberRetryReplay = "resilience.fiber.retry.replay"

// FiberLimit rejects requests with 429 when l has no token left. A nil limiter
// allows everything.
//
// Mount it with srv.Use before srv.Handle: Fiber matches routes in
// registration order, so a middleware mounted after the route is unreachable.
func FiberLimit(l *Limiter) fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		if !l.Allow() {
			metrics.ObserveResilience(primitiveLimit, resultReject, time.Since(start))

			return fiber.NewError(fiber.StatusTooManyRequests, msgTooManyRequests)
		}

		metrics.ObserveResilience(primitiveLimit, resultAllow, time.Since(start))

		return c.Next()
	}
}

// FiberBreaker rejects requests with 503 while b is open, and feeds the outcome
// of every allowed request back to it. A nil breaker allows everything.
func FiberBreaker(b *Breaker) fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		if !b.Allow() {
			metrics.ObserveResilience(primitiveBreaker, resultReject, time.Since(start))

			return fiber.NewError(fiber.StatusServiceUnavailable, msgServiceUnavailable)
		}

		callStart := time.Now()
		// A panicking handler never reaches the bookkeeping below, so the
		// breaker would stay closed under a repeatedly crashing endpoint.
		defer recoverAsFailure(callStart, b.Failure)

		if err := c.Next(); err != nil {
			b.Failure()
			metrics.ObserveResilience(primitiveBreaker, resultFailure, time.Since(callStart))

			return err
		}

		b.Success()
		metrics.ObserveResilience(primitiveBreaker, resultSuccess, time.Since(callStart))

		return nil
	}
}

// FiberBulkhead rejects requests with 503 when b has no free slot, and holds
// the slot for the lifetime of the handler. A nil bulkhead never rejects.
func FiberBulkhead(b *Bulkhead) fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		if err := b.Acquire(c.Context()); err != nil {
			metrics.ObserveResilience(primitiveBulkhead, resultReject, time.Since(start))

			return fiber.NewError(fiber.StatusServiceUnavailable, msgServiceUnavailable)
		}

		defer b.Release()

		metrics.ObserveResilience(primitiveBulkhead, resultAllow, time.Since(start))

		return c.Next()
	}
}

// FiberRetry replays the matched route when a handler fails with a retryable
// error, using p's attempt count, backoff and jitter. The final error is
// returned unchanged.
//
// Only GET and HEAD are replayed: a request body is a one-shot reader, so a
// POST/PUT/PATCH body cannot be rewound and a replay would send an empty body
// the second time. Retrying is therefore restricted to operations whose
// idempotency the HTTP method already states.
//
// Fiber cannot rewind its per-request handler cursor, so a replay restarts the
// matched route chain. Everything matched before FiberRetry - the built-in
// access log, tracing and RED metrics included - therefore runs once per
// attempt, which is why the retry counter is the honest way to see the extra
// dispatches. A handler must fail before it writes: the response is buffered
// per request, and a replayed body would be appended to the first one.
func FiberRetry(p RetryPolicy) fiber.Handler {
	return func(c fiber.Ctx) error {
		if replay, _ := c.Locals(fiberRetryReplay).(bool); replay {
			return c.Next()
		}

		if c.Method() != fiber.MethodGet && c.Method() != fiber.MethodHead {
			return c.Next()
		}

		attempt := 0
		start := time.Now()
		err := Do(c.Context(), p, func(context.Context) error {
			attempt++
			if attempt == 1 {
				return c.Next()
			}

			// c.Next returns nothing useful once the cursor has reached the
			// end of the request, so a replay restarts the route chain. The
			// marker makes the restarted copy of this middleware continue
			// instead of restarting again.
			c.Locals(fiberRetryReplay, true)
			attemptStart := time.Now()
			callErr := c.RestartRouting()
			metrics.ObserveResilience(primitiveRetry, resultRetry, time.Since(attemptStart))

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

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
