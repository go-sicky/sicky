package fiber

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	sickyopenapi "github.com/go-sicky/sicky/openapi"
)

type openAPIWidget struct {
	Name string `json:"name"`
}

func newOpenAPITestApp(t *testing.T, reg *sickyopenapi.Registry) *fiber.App {
	t.Helper()

	app := fiber.New()
	app.Use(NewOpenAPIValidator(reg))

	echo := func(c fiber.Ctx) error {
		return c.Send(c.Body())
	}

	app.Post("/widgets", echo)
	app.Post("/public", echo)

	return app
}

func doOpenAPIRequest(t *testing.T, app *fiber.App, path, body string) *http.Response {
	t.Helper()

	resp, err := app.Test(httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}

	return resp
}

func TestOpenAPIValidatorValidBody(t *testing.T) {
	reg := sickyopenapi.NewRegistry()
	if err := reg.Add(sickyopenapi.Operation{
		Method:      http.MethodPost,
		Path:        "/widgets",
		RequestType: openAPIWidget{},
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	app := newOpenAPITestApp(t, reg)

	body := `{"name":"gadget","extra":true}`
	resp := doOpenAPIRequest(t, app, "/widgets", body)
	defer func() { _ = resp.Body.Close() }()

	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %q", resp.StatusCode, payload)
	}

	if string(payload) != body {
		t.Fatalf("handler body = %q, want %q", payload, body)
	}
}

func TestOpenAPIValidatorMissingRequiredField(t *testing.T) {
	reg := sickyopenapi.NewRegistry()
	if err := reg.Add(sickyopenapi.Operation{
		Method:      http.MethodPost,
		Path:        "/widgets",
		RequestType: openAPIWidget{},
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	app := newOpenAPITestApp(t, reg)

	resp := doOpenAPIRequest(t, app, "/widgets", `{"count":1}`)
	defer func() { _ = resp.Body.Close() }()

	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}

	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}

	if got := strings.TrimSpace(string(payload)); got != `{"error":"invalid request body"}` {
		t.Fatalf("body = %q", got)
	}
}

func TestOpenAPIValidatorUnregisteredRoutePassesThrough(t *testing.T) {
	reg := sickyopenapi.NewRegistry()
	app := newOpenAPITestApp(t, reg)

	resp := doOpenAPIRequest(t, app, "/public", `not json`)
	defer func() { _ = resp.Body.Close() }()

	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	if resp.StatusCode != http.StatusOK || string(payload) != "not json" {
		t.Fatalf("passthrough = %d %q", resp.StatusCode, payload)
	}
}

func TestOpenAPIValidatorNilRegistryPassesThrough(t *testing.T) {
	app := newOpenAPITestApp(t, nil)

	resp := doOpenAPIRequest(t, app, "/widgets", `not json`)
	defer func() { _ = resp.Body.Close() }()

	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	if resp.StatusCode != http.StatusOK || string(payload) != "not json" {
		t.Fatalf("nil registry = %d %q", resp.StatusCode, payload)
	}
}
