package http

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uptrace/bunrouter"

	"github.com/go-sicky/sicky/server"
)

type useHandler struct{}

func (useHandler) Name() string { return "use" }
func (useHandler) Type() string { return "http" }
func (useHandler) Register(router *bunrouter.Router) {
	router.GET("/use", func(w http.ResponseWriter, _ bunrouter.Request) error {
		_, _ = w.Write([]byte("ok"))

		return nil
	})
}

func TestUseRebuildsRouter(t *testing.T) {
	srv, err := NewWithError(nil, &Config{Address: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("NewWithError: %v", err)
	}

	srv.Handle(useHandler{})

	called := false
	err = srv.Use(func(next bunrouter.HandlerFunc) bunrouter.HandlerFunc {
		return func(w http.ResponseWriter, req bunrouter.Request) error {
			called = true
			w.Header().Set("X-Use", "1")

			return next(w, req)
		}
	})
	if err != nil {
		t.Fatalf("Use: %v", err)
	}

	rec := httptest.NewRecorder()
	srv.router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/use", http.NoBody))

	if !called {
		t.Fatal("middleware was not called")
	}

	if rec.Header().Get("X-Use") != "1" || rec.Body.String() != "ok" {
		t.Fatalf("response = %q, header = %q", rec.Body.String(), rec.Header().Get("X-Use"))
	}
}

func TestUseAfterStartRejected(t *testing.T) {
	srv, err := NewWithError(nil, &Config{Address: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("NewWithError: %v", err)
	}

	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	defer func() { _ = srv.Stop() }()

	err = srv.Use(func(next bunrouter.HandlerFunc) bunrouter.HandlerFunc { return next })
	if !errors.Is(err, server.ErrServerRunning) {
		t.Fatalf("Use after Start = %v, want ErrServerRunning", err)
	}
}
