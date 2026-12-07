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
 * @file grpc.go
 * @package resilience
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package resilience

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/go-sicky/sicky/metrics"
)

// UnaryLimit rejects an RPC with ResourceExhausted when l has no token left.
// A nil limiter allows everything.
func UnaryLimit(l *Limiter) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		if !l.Allow() {
			metrics.ObserveResilience(primitiveLimit, resultReject, time.Since(start))

			return nil, status.Error(codes.ResourceExhausted, msgTooManyRequests)
		}

		metrics.ObserveResilience(primitiveLimit, resultAllow, time.Since(start))

		return handler(ctx, req)
	}
}

// UnaryBreaker rejects an RPC with Unavailable while b is open, and feeds the
// outcome of every allowed RPC back to it. A nil breaker allows everything.
func UnaryBreaker(b *Breaker) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		if !b.Allow() {
			metrics.ObserveResilience(primitiveBreaker, resultReject, time.Since(start))

			return nil, status.Error(codes.Unavailable, msgServiceUnavailable)
		}

		callStart := time.Now()
		// A panicking handler never reaches the bookkeeping below, and the
		// recovery interceptor sits outside this chain, so the breaker would
		// stay closed under a repeatedly crashing method.
		defer recoverAsFailure(callStart, b.Failure)

		resp, err := handler(ctx, req)
		if err != nil {
			b.Failure()
			metrics.ObserveResilience(primitiveBreaker, resultFailure, time.Since(callStart))

			return nil, err
		}

		b.Success()
		metrics.ObserveResilience(primitiveBreaker, resultSuccess, time.Since(callStart))

		return resp, nil
	}
}

// UnaryBulkhead rejects an RPC with ResourceExhausted when b has no free slot,
// and holds the slot until the handler returns. Acquire waits for a slot until
// the RPC's context ends, so a saturated bulkhead turns client deadlines into
// ResourceExhausted instead of queueing forever. A nil bulkhead never rejects.
func UnaryBulkhead(b *Bulkhead) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		if err := b.Acquire(ctx); err != nil {
			metrics.ObserveResilience(primitiveBulkhead, resultReject, time.Since(start))

			return nil, status.Error(codes.ResourceExhausted, msgTooManyRequests)
		}

		defer b.Release()

		metrics.ObserveResilience(primitiveBulkhead, resultAllow, time.Since(start))

		return handler(ctx, req)
	}
}

// UnaryRetry replays the handler when it fails with a retryable error, using
// p's attempt count, backoff and jitter. The final error is returned unchanged,
// and a response produced by a failed attempt is never returned.
//
// gRPC method names do not state idempotency, so the policy is the only gate:
// point Retryable at an error classification that excludes non-idempotent
// failures. A replay re-runs the handler only; the connection, metadata and
// stream state are untouched.
func UnaryRetry(p RetryPolicy) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		var (
			resp    any
			attempt int
		)

		start := time.Now()
		err := Do(ctx, p, func(callCtx context.Context) error {
			attempt++
			attemptStart := time.Now()
			callResp, callErr := handler(callCtx, req)
			if callErr == nil {
				// Only a successful attempt's response is kept: an error may
				// carry a partial value the caller must not receive.
				resp = callResp
			}

			// attempt > 1 means this call was a replay, so the retry counter
			// stays "number of extra attempts", not "number of failed
			// attempts".
			if attempt > 1 {
				metrics.ObserveResilience(primitiveRetry, resultRetry, time.Since(attemptStart))
			}

			return callErr
		})
		if err != nil {
			metrics.ObserveResilience(primitiveRetry, resultFailure, time.Since(start))

			return nil, err
		}

		metrics.ObserveResilience(primitiveRetry, resultSuccess, time.Since(start))

		return resp, nil
	}
}

// StreamLimit rejects a stream with ResourceExhausted when l has no token left.
// A nil limiter allows everything.
func StreamLimit(l *Limiter) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		start := time.Now()
		if !l.Allow() {
			metrics.ObserveResilience(primitiveLimit, resultReject, time.Since(start))

			return status.Error(codes.ResourceExhausted, msgTooManyRequests)
		}

		metrics.ObserveResilience(primitiveLimit, resultAllow, time.Since(start))

		return handler(srv, stream)
	}
}

// StreamBreaker rejects a stream with Unavailable while b is open, and counts
// the whole stream as one outcome. A nil breaker allows everything.
func StreamBreaker(b *Breaker) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		start := time.Now()
		if !b.Allow() {
			metrics.ObserveResilience(primitiveBreaker, resultReject, time.Since(start))

			return status.Error(codes.Unavailable, msgServiceUnavailable)
		}

		callStart := time.Now()
		// A panic inside the stream never reaches the bookkeeping below.
		defer recoverAsFailure(callStart, b.Failure)

		if err := handler(srv, stream); err != nil {
			b.Failure()
			metrics.ObserveResilience(primitiveBreaker, resultFailure, time.Since(callStart))

			return err
		}

		b.Success()
		metrics.ObserveResilience(primitiveBreaker, resultSuccess, time.Since(callStart))

		return nil
	}
}

// StreamBulkhead rejects a stream with ResourceExhausted when b has no free
// slot, and holds the slot until the stream ends. A nil bulkhead never rejects.
func StreamBulkhead(b *Bulkhead) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		start := time.Now()
		if err := b.Acquire(stream.Context()); err != nil {
			metrics.ObserveResilience(primitiveBulkhead, resultReject, time.Since(start))

			return status.Error(codes.ResourceExhausted, msgTooManyRequests)
		}

		defer b.Release()

		metrics.ObserveResilience(primitiveBulkhead, resultAllow, time.Since(start))

		return handler(srv, stream)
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
