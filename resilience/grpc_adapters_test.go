package resilience

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// testServerStream is the minimal grpc.ServerStream surface the stream
// interceptors touch: the stream context.
type testServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

// Context returns the stream context.
func (s *testServerStream) Context() context.Context {
	return s.ctx
}

// okUnary answers a fixed payload so a caller can tell the handler ran.
func okUnary(context.Context, any) (any, error) {
	return "ok", nil
}

// okStream answers nil so a caller can tell the handler ran.
func okStream(any, grpc.ServerStream) error {
	return nil
}

func unaryInfo() *grpc.UnaryServerInfo {
	return &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}
}

func streamInfo() *grpc.StreamServerInfo {
	return &grpc.StreamServerInfo{FullMethod: "/test.Service/Stream", IsServerStream: true}
}

func TestUnaryLimit(t *testing.T) {
	resp, err := UnaryLimit(NewLimiter(1000, 10))(context.Background(), nil, unaryInfo(), okUnary)
	if err != nil || resp != "ok" {
		t.Fatalf("allowed RPC = (%v, %v), want (ok, nil)", resp, err)
	}

	_, err = UnaryLimit(NewLimiter(0, 0))(context.Background(), nil, unaryInfo(), okUnary)
	if got := status.Code(err); got != codes.ResourceExhausted {
		t.Fatalf("rejected code = %v, want %v", got, codes.ResourceExhausted)
	}
}

func TestUnaryBreakerRecordsFailureAndRejects(t *testing.T) {
	b := NewBreaker(1, time.Minute)
	failing := func(context.Context, any) (any, error) { return nil, errUpstream }

	_, err := UnaryBreaker(b)(context.Background(), nil, unaryInfo(), failing)
	if !errors.Is(err, errUpstream) {
		t.Fatalf("handler error = %v, want %v", err, errUpstream)
	}

	if got := b.State(); got != BreakerOpen {
		t.Fatalf("state after one failure = %v, want open (threshold 1)", got)
	}

	called := false
	_, err = UnaryBreaker(b)(context.Background(), nil, unaryInfo(),
		func(context.Context, any) (any, error) {
			called = true

			return "ok", nil
		})
	if got := status.Code(err); got != codes.Unavailable {
		t.Fatalf("open-breaker code = %v, want %v", got, codes.Unavailable)
	}

	if called {
		t.Fatal("open breaker must not reach the handler")
	}
}

func TestUnaryBulkhead(t *testing.T) {
	b := NewBulkhead(1)

	resp, err := UnaryBulkhead(b)(context.Background(), nil, unaryInfo(), okUnary)
	if err != nil || resp != "ok" {
		t.Fatalf("free-slot RPC = (%v, %v), want (ok, nil)", resp, err)
	}

	if err := b.Acquire(context.Background()); err != nil {
		t.Fatalf("occupy the only slot: %v", err)
	}

	defer b.Release()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = UnaryBulkhead(b)(ctx, nil, unaryInfo(), okUnary)
	if got := status.Code(err); got != codes.ResourceExhausted {
		t.Fatalf("full-bulkhead code = %v, want %v", got, codes.ResourceExhausted)
	}
}

func TestUnaryRetryCount(t *testing.T) {
	attempts := 0

	_, err := UnaryRetry(RetryPolicy{MaxAttempts: 3, BaseDelay: time.Millisecond})(
		context.Background(), nil, unaryInfo(),
		func(context.Context, any) (any, error) {
			attempts++

			return nil, errUpstream
		})
	if !errors.Is(err, errUpstream) {
		t.Fatalf("final error = %v, want the handler's error unchanged", err)
	}

	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
}

func TestStreamLimit(t *testing.T) {
	stream := &testServerStream{ctx: context.Background()}

	if err := StreamLimit(NewLimiter(1000, 10))(nil, stream, streamInfo(), okStream); err != nil {
		t.Fatalf("allowed stream: %v", err)
	}

	err := StreamLimit(NewLimiter(0, 0))(nil, stream, streamInfo(), okStream)
	if got := status.Code(err); got != codes.ResourceExhausted {
		t.Fatalf("rejected code = %v, want %v", got, codes.ResourceExhausted)
	}
}

func TestStreamBreaker(t *testing.T) {
	b := NewBreaker(1, time.Minute)
	stream := &testServerStream{ctx: context.Background()}
	failing := func(any, grpc.ServerStream) error { return errUpstream }

	if err := StreamBreaker(b)(nil, stream, streamInfo(), failing); !errors.Is(err, errUpstream) {
		t.Fatalf("handler error = %v, want %v", err, errUpstream)
	}

	if got := b.State(); got != BreakerOpen {
		t.Fatalf("state after one failure = %v, want open (threshold 1)", got)
	}

	called := false
	err := StreamBreaker(b)(nil, stream, streamInfo(), func(any, grpc.ServerStream) error {
		called = true

		return nil
	})
	if got := status.Code(err); got != codes.Unavailable {
		t.Fatalf("open-breaker code = %v, want %v", got, codes.Unavailable)
	}

	if called {
		t.Fatal("open breaker must not reach the handler")
	}
}

func TestStreamBulkhead(t *testing.T) {
	b := NewBulkhead(1)
	stream := &testServerStream{ctx: context.Background()}

	if err := StreamBulkhead(b)(nil, stream, streamInfo(), okStream); err != nil {
		t.Fatalf("free-slot stream: %v", err)
	}

	if err := b.Acquire(context.Background()); err != nil {
		t.Fatalf("occupy the only slot: %v", err)
	}

	defer b.Release()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	canceled := &testServerStream{ctx: ctx}
	err := StreamBulkhead(b)(nil, canceled, streamInfo(), okStream)
	if got := status.Code(err); got != codes.ResourceExhausted {
		t.Fatalf("full-bulkhead code = %v, want %v", got, codes.ResourceExhausted)
	}
}
