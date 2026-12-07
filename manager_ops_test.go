package sicky

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sicky/sicky/openapi"
)

func TestManagerHealthCacheConfig(t *testing.T) {
	if got := (&ManagerConfig{HealthCacheTTL: -1}).Ensure().HealthCacheTTL; got != 0 {
		t.Fatalf("negative health cache TTL = %d, want 0", got)
	}
}

func TestHealthCacheTTL(t *testing.T) {
	var calls atomic.Int32
	RegisterHealthChecker("cache-test", func(context.Context) error {
		calls.Add(1)

		return nil
	})
	defer UnregisterHealthChecker("cache-test")

	m := NewManager(&ManagerConfig{HealthCacheTTL: 1}, "app", "v1")

	m.collectComponentHealth(context.Background())
	m.collectComponentHealth(context.Background())

	if got := calls.Load(); got != 1 {
		t.Fatalf("checker calls = %d, want 1 with cache enabled", got)
	}

	fresh := NewManager(&ManagerConfig{HealthCacheTTL: 0}, "app", "v1")
	calls.Store(0)

	fresh.collectComponentHealth(context.Background())
	fresh.collectComponentHealth(context.Background())

	if got := calls.Load(); got != 2 {
		t.Fatalf("checker calls = %d, want 2 with cache disabled", got)
	}
}

func TestHealthCacheExpires(t *testing.T) {
	var calls atomic.Int32
	RegisterHealthChecker("cache-expiry-test", func(context.Context) error {
		calls.Add(1)

		return nil
	})
	defer UnregisterHealthChecker("cache-expiry-test")

	m := NewManager(&ManagerConfig{HealthCacheTTL: 1}, "app", "v1")

	m.collectComponentHealth(context.Background())
	time.Sleep(1100 * time.Millisecond)
	m.collectComponentHealth(context.Background())

	if got := calls.Load(); got != 2 {
		t.Fatalf("checker calls = %d, want 2 after cache expiry", got)
	}
}

func TestRegisterInfraProbe(t *testing.T) {
	RegisterInfraProbe("custom-probe", func(context.Context) error { return nil })
	defer UnregisterInfraProbe("custom-probe")

	m := NewManager(&ManagerConfig{HealthCacheTTL: 0}, "app", "v1")
	components := m.collectComponentHealth(context.Background())

	for _, component := range components {
		if component.Name == "custom-probe" {
			return
		}
	}

	t.Fatal("custom infra probe missing from /health components")
}

func TestOpenAPIEndpoint(t *testing.T) {
	openapi.Reset()
	t.Cleanup(openapi.Reset)

	if err := openapi.Register(openapi.Operation{
		Method:      "GET",
		Path:        "/widgets",
		Summary:     "List widgets",
		OperationID: "listWidgets",
		Responses: map[string]openapi.Response{
			"200": {Description: "ok"},
		},
	}); err != nil {
		t.Fatalf("register operation: %v", err)
	}

	m := NewManager(&ManagerConfig{
		Address:       "127.0.0.1:0",
		EnableOpenAPI: true,
	}, "app", "v1")

	if err := m.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	defer func() {
		if err := m.Stop(); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	}()

	req := httptest.NewRequest(http.MethodGet, "/openapi.json", http.NoBody)
	rec := httptest.NewRecorder()
	m.Server().Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("openapi status = %d, want 200", rec.Code)
	}

	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode document: %v", err)
	}

	if doc["openapi"] != "3.1.0" {
		t.Fatalf("openapi version = %v, want 3.1.0", doc["openapi"])
	}
}

func TestOpenAPIDisabledByDefault(t *testing.T) {
	openapi.Reset()
	t.Cleanup(openapi.Reset)

	m := NewManager(&ManagerConfig{Address: "127.0.0.1:0"}, "app", "v1")

	if err := m.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	defer func() {
		if err := m.Stop(); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	}()

	req := httptest.NewRequest(http.MethodGet, "/openapi.json", http.NoBody)
	rec := httptest.NewRecorder()
	m.Server().Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("openapi status = %d with the endpoint disabled, want 404", rec.Code)
	}
}

func TestPprofIsGuarded(t *testing.T) {
	m := NewManager(&ManagerConfig{
		Address:        "127.0.0.1:0",
		EnablePprof:    true,
		AuthToken:      "secret",
		ProtectMetrics: true,
	}, "app", "v1")

	if err := m.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	defer func() {
		if err := m.Stop(); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	}()

	handler := m.Server().Handler

	req := httptest.NewRequest(http.MethodGet, "/debug/pprof/", http.NoBody)
	req.RemoteAddr = "8.8.8.8:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("external pprof without token = %d, want 401", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/debug/pprof/", http.NoBody)
	req.RemoteAddr = "8.8.8.8:1234"
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("external pprof with token = %d, want 200", rec.Code)
	}
}

func TestPprofPathConflictRejected(t *testing.T) {
	m := NewManager(&ManagerConfig{
		Address:     "127.0.0.1:0",
		EnablePprof: true,
		MetricsPath: "/debug/pprof",
	}, "app", "v1")

	if err := m.Start(); err == nil {
		_ = m.Stop()
		t.Fatal("Start accepted a path that conflicts with pprof")
	}
}
