package resilience

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestLimiter(t *testing.T) {
	l := NewLimiter(1000, 1)

	if !l.Allow() {
		t.Fatal("first token must be available")
	}

	if l.Allow() {
		t.Fatal("second token must be denied until refill")
	}

	time.Sleep(5 * time.Millisecond)

	if !l.Allow() {
		t.Fatal("token must refill")
	}
}

func TestBreaker(t *testing.T) {
	b := NewBreaker(2, 50*time.Millisecond)

	if !b.Allow() {
		t.Fatal("closed breaker must allow")
	}

	b.Failure()
	b.Failure()

	if b.State() != BreakerOpen {
		t.Fatalf("state = %v, want open", b.State())
	}

	if b.Allow() {
		t.Fatal("open breaker must reject before cooldown")
	}

	time.Sleep(60 * time.Millisecond)

	if !b.Allow() {
		t.Fatal("open breaker must allow a half-open probe after cooldown")
	}

	b.Failure()

	if b.State() != BreakerOpen {
		t.Fatalf("failed probe state = %v, want open", b.State())
	}

	time.Sleep(60 * time.Millisecond)

	if !b.Allow() {
		t.Fatal("second half-open probe must be allowed")
	}

	b.Success()

	if b.State() != BreakerClosed {
		t.Fatalf("successful probe state = %v, want closed", b.State())
	}
}

func TestRetryStopsOnSuccess(t *testing.T) {
	var attempts atomic.Int32

	err := Do(context.Background(), RetryPolicy{MaxAttempts: 3}, func(context.Context) error {
		if attempts.Add(1) < 3 {
			return errors.New("temporary")
		}

		return nil
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	if got := attempts.Load(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
}

func TestRetryHonoursRetryable(t *testing.T) {
	want := errors.New("permanent")
	var attempts atomic.Int32

	err := Do(context.Background(), RetryPolicy{
		MaxAttempts: 3,
		Retryable:   func(error) bool { return false },
	}, func(context.Context) error {
		attempts.Add(1)

		return want
	})
	if !errors.Is(err, want) {
		t.Fatalf("Do = %v, want %v", err, want)
	}

	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1", got)
	}
}

func TestRetryHonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := Do(ctx, RetryPolicy{MaxAttempts: 3}, func(context.Context) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("Do = %v, want context.Canceled", err)
	}
}

func TestBulkhead(t *testing.T) {
	b := NewBulkhead(1)

	if err := b.Acquire(context.Background()); err != nil {
		t.Fatalf("first Acquire: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	if err := b.Acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second Acquire = %v, want deadline", err)
	}

	b.Release()

	if err := b.Acquire(context.Background()); err != nil {
		t.Fatalf("Acquire after Release: %v", err)
	}
}
