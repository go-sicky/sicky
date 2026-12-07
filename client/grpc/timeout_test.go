package grpc

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc"
)

func TestConfigDefaultsDialTimeout(t *testing.T) {
	c := (&Config{}).Ensure()

	if c.DialTimeout != DefaultDialTimeout {
		t.Fatalf("DialTimeout = %v, want %v", c.DialTimeout, DefaultDialTimeout)
	}

	if c.CallTimeout != 0 {
		t.Fatalf("CallTimeout = %v, want 0 (no default unary deadline)", c.CallTimeout)
	}
}

func TestClientTimeoutInterceptorAddsDeadline(t *testing.T) {
	iv := NewClientTimeoutInterceptor(20 * time.Millisecond)

	err := iv(context.Background(), "/svc/Method", nil, nil, nil,
		func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("the default call timeout must add a deadline")
			}

			return nil
		},
	)
	if err != nil {
		t.Fatalf("interceptor: %v", err)
	}
}

func TestClientTimeoutInterceptorKeepsCallerDeadline(t *testing.T) {
	iv := NewClientTimeoutInterceptor(time.Hour)

	callerDeadline := time.Now().Add(50 * time.Millisecond)
	ctx, cancel := context.WithDeadline(context.Background(), callerDeadline)
	defer cancel()

	err := iv(ctx, "/svc/Method", nil, nil, nil,
		func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
			got, ok := ctx.Deadline()
			if !ok {
				t.Fatal("caller deadline disappeared")
			}

			if !got.Equal(callerDeadline) {
				t.Fatalf("deadline = %v, want the caller's %v", got, callerDeadline)
			}

			return nil
		},
	)
	if err != nil {
		t.Fatalf("interceptor: %v", err)
	}
}

func TestClientTimeoutInterceptorZeroIsPassthrough(t *testing.T) {
	iv := NewClientTimeoutInterceptor(0)

	err := iv(context.Background(), "/svc/Method", nil, nil, nil,
		func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
			if _, ok := ctx.Deadline(); ok {
				t.Fatal("zero must not add a deadline")
			}

			return nil
		},
	)
	if err != nil {
		t.Fatalf("interceptor: %v", err)
	}
}

func TestClientTimeoutInterceptorPropagatesError(t *testing.T) {
	want := errors.New("boom")
	iv := NewClientTimeoutInterceptor(time.Second)

	err := iv(context.Background(), "/svc/Method", nil, nil, nil,
		func(_ context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
			return want
		},
	)
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}
