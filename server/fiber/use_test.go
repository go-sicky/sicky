package fiber

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"

	"github.com/go-sicky/sicky/server"
)

type useHandler struct{}

func (useHandler) Name() string { return "use" }
func (useHandler) Type() string { return "fiber" }
func (useHandler) Register(app *fiber.App) {
	app.Get("/use", func(c fiber.Ctx) error {
		return c.SendString("ok")
	})
}

func TestUseBeforeStart(t *testing.T) {
	srv, err := NewWithError(nil, &Config{Address: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("NewWithError: %v", err)
	}

	called := false
	if err := srv.Use(func(c fiber.Ctx) error {
		called = true
		c.Set("X-Use", "1")

		return c.Next()
	}); err != nil {
		t.Fatalf("Use: %v", err)
	}

	srv.Handle(useHandler{})

	resp, err := srv.App().Test(httptest.NewRequest(http.MethodGet, "/use", http.NoBody), fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("request: %v", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if !called {
		t.Fatal("middleware was not called")
	}

	if resp.Header.Get("X-Use") != "1" {
		t.Fatalf("X-Use = %q", resp.Header.Get("X-Use"))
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

	err = srv.Use(func(c fiber.Ctx) error { return c.Next() })
	if !errors.Is(err, server.ErrServerRunning) {
		t.Fatalf("Use after Start = %v, want ErrServerRunning", err)
	}
}
