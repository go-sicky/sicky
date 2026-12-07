package http

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uptrace/bunrouter"

	sickyopenapi "github.com/go-sicky/sicky/openapi"
)

type openAPIWidget struct {
	Name string `json:"name"`
}

func newOpenAPITestRouter(t *testing.T, reg *sickyopenapi.Registry) *bunrouter.Router {
	t.Helper()

	router := bunrouter.New()
	group := router.Use(NewOpenAPIValidator(reg))

	group.POST("/widgets", func(w http.ResponseWriter, req bunrouter.Request) error {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return err
		}

		_, _ = w.Write(body)

		return nil
	})

	group.POST("/public", func(w http.ResponseWriter, req bunrouter.Request) error {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return err
		}

		_, _ = w.Write(body)

		return nil
	})

	return router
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

	router := newOpenAPITestRouter(t, reg)

	body := `{"name":"gadget","extra":true}`
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/widgets", strings.NewReader(body)))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rec.Code, rec.Body.String())
	}

	// The handler must still see the exact bytes the validator read.
	if rec.Body.String() != body {
		t.Fatalf("handler body = %q, want %q", rec.Body.String(), body)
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

	router := newOpenAPITestRouter(t, reg)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/widgets", strings.NewReader(`{"count":1}`)))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}

	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}

	if got := rec.Body.String(); got != `{"error":"invalid request body"}` {
		t.Fatalf("body = %q", got)
	}

	if strings.Contains(rec.Body.String(), "name") {
		t.Fatalf("validation detail leaked to client: %q", rec.Body.String())
	}
}

func TestOpenAPIValidatorUnregisteredRoutePassesThrough(t *testing.T) {
	reg := sickyopenapi.NewRegistry()
	router := newOpenAPITestRouter(t, reg)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/public", strings.NewReader(`not json`)))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	if got := rec.Body.String(); got != "not json" {
		t.Fatalf("body = %q, want passthrough", got)
	}
}

func TestOpenAPIValidatorNilRegistryPassesThrough(t *testing.T) {
	router := newOpenAPITestRouter(t, nil)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/widgets", strings.NewReader(`not json`)))

	if rec.Code != http.StatusOK || rec.Body.String() != "not json" {
		t.Fatalf("nil registry = %d %q", rec.Code, rec.Body.String())
	}
}
