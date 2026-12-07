package resilience

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/uptrace/bunrouter"

	"github.com/go-sicky/sicky/metrics"
)

// errUpstream stands in for any handler failure the adapters must not inspect.
var errUpstream = errors.New("upstream failed")

// callHTTP drives one bunrouter middleware chain directly. Going through the
// middleware value (instead of a full router) keeps the attempt counts and the
// returned error observable.
func callHTTP(t *testing.T, mw bunrouter.MiddlewareFunc, req *http.Request, hdl bunrouter.HandlerFunc) (status int, body string, err error) {
	t.Helper()

	rec := httptest.NewRecorder()
	err = mw(hdl)(rec, bunrouter.NewRequest(req))

	return rec.Code, rec.Body.String(), err
}

// okHandler answers 204 so the caller can tell "reached the handler" from "was
// rejected before it".
func okHandler(w http.ResponseWriter, _ bunrouter.Request) error {
	w.WriteHeader(http.StatusNoContent)

	return nil
}

func TestHTTPLimit(t *testing.T) {
	code, _, err := callHTTP(t, HTTPLimit(NewLimiter(1000, 10)),
		httptest.NewRequest(http.MethodGet, "/x", http.NoBody), okHandler)
	if err != nil {
		t.Fatalf("allowed request: %v", err)
	}

	if code != http.StatusNoContent {
		t.Fatalf("allowed request status = %d, want %d", code, http.StatusNoContent)
	}

	called := false
	code, body, err := callHTTP(t, HTTPLimit(NewLimiter(0, 0)),
		httptest.NewRequest(http.MethodGet, "/x", http.NoBody),
		func(http.ResponseWriter, bunrouter.Request) error {
			called = true

			return nil
		})
	if err != nil {
		t.Fatalf("rejection must write its own response, got error %v", err)
	}

	if called {
		t.Fatal("rejected request must not reach the handler")
	}

	if code != http.StatusTooManyRequests {
		t.Fatalf("rejected status = %d, want %d", code, http.StatusTooManyRequests)
	}

	if body != bodyTooManyRequests {
		t.Fatalf("rejected body = %q, want %q", body, bodyTooManyRequests)
	}
}

func TestHTTPBreakerRecordsFailureAndRejects(t *testing.T) {
	b := NewBreaker(1, time.Minute)
	failing := func(http.ResponseWriter, bunrouter.Request) error { return errUpstream }

	_, _, err := callHTTP(t, HTTPBreaker(b), httptest.NewRequest(http.MethodGet, "/x", http.NoBody), failing)
	if !errors.Is(err, errUpstream) {
		t.Fatalf("handler error = %v, want %v", err, errUpstream)
	}

	if got := b.State(); got != BreakerOpen {
		t.Fatalf("state after one failure = %v, want open (threshold 1)", got)
	}

	called := false
	code, body, err := callHTTP(t, HTTPBreaker(b), httptest.NewRequest(http.MethodGet, "/x", http.NoBody),
		func(http.ResponseWriter, bunrouter.Request) error {
			called = true

			return nil
		})
	if err != nil {
		t.Fatalf("open-breaker rejection must write its own response, got %v", err)
	}

	if called {
		t.Fatal("open breaker must not reach the handler")
	}

	if code != http.StatusServiceUnavailable {
		t.Fatalf("open-breaker status = %d, want %d", code, http.StatusServiceUnavailable)
	}

	if body != bodyServiceUnavailable {
		t.Fatalf("open-breaker body = %q, want %q", body, bodyServiceUnavailable)
	}
}

func TestHTTPBreakerRecordsSuccess(t *testing.T) {
	// threshold 2: a failure on both sides of one success reopens it only if
	// the success did not reset the count.
	b := NewBreaker(2, time.Minute)
	failing := func(http.ResponseWriter, bunrouter.Request) error { return errUpstream }

	callHTTP(t, HTTPBreaker(b), httptest.NewRequest(http.MethodGet, "/x", http.NoBody), failing)
	callHTTP(t, HTTPBreaker(b), httptest.NewRequest(http.MethodGet, "/x", http.NoBody), okHandler)
	callHTTP(t, HTTPBreaker(b), httptest.NewRequest(http.MethodGet, "/x", http.NoBody), failing)

	if got := b.State(); got != BreakerClosed {
		t.Fatalf("state = %v, want closed (Success must reset the failure count)", got)
	}
}

func TestHTTPBulkhead(t *testing.T) {
	b := NewBulkhead(1)

	code, _, err := callHTTP(t, HTTPBulkhead(b), httptest.NewRequest(http.MethodGet, "/x", http.NoBody), okHandler)
	if err != nil || code != http.StatusNoContent {
		t.Fatalf("free-slot request: status = %d, err = %v", code, err)
	}

	if got := b.Len(); got != 0 {
		t.Fatalf("held slots after a completed request = %d, want 0", got)
	}

	if err := b.Acquire(context.Background()); err != nil {
		t.Fatalf("occupy the only slot: %v", err)
	}

	defer b.Release()

	// A live request context would queue on the full bulkhead; cancel it so
	// Acquire returns the way a timed-out client does.
	req := httptest.NewRequest(http.MethodGet, "/x", http.NoBody)
	ctx, cancel := context.WithCancel(req.Context())
	cancel()

	code, body, err := callHTTP(t, HTTPBulkhead(b), req.WithContext(ctx), okHandler)
	if err != nil {
		t.Fatalf("bulkhead rejection must write its own response, got %v", err)
	}

	if code != http.StatusServiceUnavailable {
		t.Fatalf("full-bulkhead status = %d, want %d", code, http.StatusServiceUnavailable)
	}

	if body != bodyServiceUnavailable {
		t.Fatalf("full-bulkhead body = %q, want %q", body, bodyServiceUnavailable)
	}
}

func TestHTTPRetryReplaysGet(t *testing.T) {
	attempts := 0
	policy := RetryPolicy{MaxAttempts: 3, BaseDelay: time.Millisecond}

	_, _, err := callHTTP(t, HTTPRetry(policy), httptest.NewRequest(http.MethodGet, "/x", http.NoBody),
		func(http.ResponseWriter, bunrouter.Request) error {
			attempts++

			return errUpstream
		})
	if !errors.Is(err, errUpstream) {
		t.Fatalf("final error = %v, want the handler's error unchanged", err)
	}

	if attempts != 3 {
		t.Fatalf("GET attempts = %d, want 3", attempts)
	}
}

func TestHTTPRetrySkipsNonIdempotentMethods(t *testing.T) {
	attempts := 0

	_, _, err := callHTTP(t, HTTPRetry(RetryPolicy{MaxAttempts: 3, BaseDelay: time.Millisecond}),
		httptest.NewRequest(http.MethodPost, "/x", http.NoBody),
		func(http.ResponseWriter, bunrouter.Request) error {
			attempts++

			return errUpstream
		})
	if !errors.Is(err, errUpstream) {
		t.Fatalf("final error = %v, want the handler's error unchanged", err)
	}

	if attempts != 1 {
		t.Fatalf("POST attempts = %d, want 1 (body is not replayable)", attempts)
	}
}

func TestHTTPRetryStopsAfterResponseStarted(t *testing.T) {
	attempts := 0

	_, _, err := callHTTP(t, HTTPRetry(RetryPolicy{MaxAttempts: 3, BaseDelay: time.Millisecond}),
		httptest.NewRequest(http.MethodGet, "/x", http.NoBody),
		func(w http.ResponseWriter, _ bunrouter.Request) error {
			attempts++
			w.WriteHeader(http.StatusInternalServerError)

			return errUpstream
		})
	if !errors.Is(err, errUpstream) {
		t.Fatalf("final error = %v, want the handler's error unchanged", err)
	}

	if attempts != 1 {
		t.Fatalf("attempts after a started response = %d, want 1", attempts)
	}
}

func TestHTTPNilPrimitivesAllow(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", http.NoBody)

	for name, mw := range map[string]bunrouter.MiddlewareFunc{
		"limit":    HTTPLimit(nil),
		"breaker":  HTTPBreaker(nil),
		"bulkhead": HTTPBulkhead(nil),
	} {
		code, _, err := callHTTP(t, mw, req, okHandler)
		if err != nil || code != http.StatusNoContent {
			t.Fatalf("nil %s: status = %d, err = %v", name, code, err)
		}
	}
}

// TestHTTPLimitCounterDelta pins the metric contract the adapters rely on: one
// rejection is exactly one (primitive=limit, result=reject) decision.
func TestHTTPLimitCounterDelta(t *testing.T) {
	before := testutil.ToFloat64(metrics.ResilienceDecisionsTotal.WithLabelValues(primitiveLimit, resultReject))

	callHTTP(t, HTTPLimit(NewLimiter(0, 0)), httptest.NewRequest(http.MethodGet, "/x", http.NoBody), okHandler)

	after := testutil.ToFloat64(metrics.ResilienceDecisionsTotal.WithLabelValues(primitiveLimit, resultReject))
	if after != before+1 {
		t.Fatalf("limit/reject counter = %v, want %v", after, before+1)
	}
}
