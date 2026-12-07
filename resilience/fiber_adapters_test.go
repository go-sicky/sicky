package resilience

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// testApp mounts mw in front of one route, the way server/fiber requires: Use
// runs before Handle because Fiber matches routes in registration order.
func testApp(method, path string, mw, hdl fiber.Handler) *fiber.App {
	app := fiber.New()
	app.Use(mw)
	app.Add([]string{method}, path, hdl)

	return app
}

// fiberStatus runs one request through app and returns the response status.
func fiberStatus(t *testing.T, app *fiber.App, req *http.Request) int {
	t.Helper()

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}

	defer func() {
		_ = resp.Body.Close()
	}()

	return resp.StatusCode
}

func TestFiberLimit(t *testing.T) {
	app := testApp(http.MethodGet, "/x", FiberLimit(NewLimiter(0, 0)),
		func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusNoContent) })

	if got := fiberStatus(t, app, httptest.NewRequest(http.MethodGet, "/x", http.NoBody)); got != fiber.StatusTooManyRequests {
		t.Fatalf("rejected status = %d, want %d", got, fiber.StatusTooManyRequests)
	}

	allowed := testApp(http.MethodGet, "/x", FiberLimit(NewLimiter(1000, 10)),
		func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusNoContent) })

	if got := fiberStatus(t, allowed, httptest.NewRequest(http.MethodGet, "/x", http.NoBody)); got != fiber.StatusNoContent {
		t.Fatalf("allowed status = %d, want %d", got, fiber.StatusNoContent)
	}
}

func TestFiberBreakerRecordsFailureAndRejects(t *testing.T) {
	b := NewBreaker(1, time.Minute)
	called := false
	app := testApp(http.MethodGet, "/x", FiberBreaker(b), func(fiber.Ctx) error {
		called = true

		return errUpstream
	})

	if got := fiberStatus(t, app, httptest.NewRequest(http.MethodGet, "/x", http.NoBody)); got != fiber.StatusInternalServerError {
		t.Fatalf("failing request status = %d, want %d", got, fiber.StatusInternalServerError)
	}

	if got := b.State(); got != BreakerOpen {
		t.Fatalf("state after one failure = %v, want open (threshold 1)", got)
	}

	called = false

	if got := fiberStatus(t, app, httptest.NewRequest(http.MethodGet, "/x", http.NoBody)); got != fiber.StatusServiceUnavailable {
		t.Fatalf("open-breaker status = %d, want %d", got, fiber.StatusServiceUnavailable)
	}

	if called {
		t.Fatal("open breaker must not reach the handler")
	}
}

func TestFiberBulkhead(t *testing.T) {
	b := NewBulkhead(1)

	app := testApp(http.MethodGet, "/x", FiberBulkhead(b),
		func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusNoContent) })

	if got := fiberStatus(t, app, httptest.NewRequest(http.MethodGet, "/x", http.NoBody)); got != fiber.StatusNoContent {
		t.Fatalf("free-slot status = %d, want %d", got, fiber.StatusNoContent)
	}

	if err := b.Acquire(context.Background()); err != nil {
		t.Fatalf("occupy the only slot: %v", err)
	}

	defer b.Release()

	// A canceled request context makes Acquire return instead of queueing on
	// the full bulkhead.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	full := fiber.New()
	full.Use(func(c fiber.Ctx) error {
		c.SetContext(ctx)

		return c.Next()
	})
	full.Use(FiberBulkhead(b))
	full.Get("/x", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusNoContent) })

	if got := fiberStatus(t, full, httptest.NewRequest(http.MethodGet, "/x", http.NoBody)); got != fiber.StatusServiceUnavailable {
		t.Fatalf("full-bulkhead status = %d, want %d", got, fiber.StatusServiceUnavailable)
	}
}

func TestFiberRetryReplaysGet(t *testing.T) {
	attempts := 0
	app := testApp(http.MethodGet, "/x",
		FiberRetry(RetryPolicy{MaxAttempts: 3, BaseDelay: time.Millisecond}),
		func(fiber.Ctx) error {
			attempts++

			return errUpstream
		})

	if got := fiberStatus(t, app, httptest.NewRequest(http.MethodGet, "/x", http.NoBody)); got != fiber.StatusInternalServerError {
		t.Fatalf("final status = %d, want %d", got, fiber.StatusInternalServerError)
	}

	if attempts != 3 {
		t.Fatalf("GET attempts = %d, want 3", attempts)
	}
}

func TestFiberRetrySkipsNonIdempotentMethods(t *testing.T) {
	attempts := 0
	app := testApp(http.MethodPost, "/x",
		FiberRetry(RetryPolicy{MaxAttempts: 3, BaseDelay: time.Millisecond}),
		func(fiber.Ctx) error {
			attempts++

			return errUpstream
		})

	fiberStatus(t, app, httptest.NewRequest(http.MethodPost, "/x", http.NoBody))

	if attempts != 1 {
		t.Fatalf("POST attempts = %d, want 1 (body is not replayable)", attempts)
	}
}
