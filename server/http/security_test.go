package http

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uptrace/bunrouter"

	"github.com/go-sicky/sicky/server"
)

func TestSecurityHeadersMiddleware(t *testing.T) {
	router := bunrouter.New(
		bunrouter.Use(NewSecurityHeadersMiddleware(&server.SecurityHeadersConfig{
			HSTSMaxAge:            3600,
			HSTSIncludeSubDomains: true,
			FrameOptions:          "DENY",
			ContentSecurityPolicy: "default-src 'self'",
			ReferrerPolicy:        "no-referrer",
			PermissionsPolicy:     "camera=()",
		})),
	)
	router.GET("/", func(w http.ResponseWriter, _ bunrouter.Request) error {
		_, _ = w.Write([]byte("ok"))

		return nil
	})

	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.TLS = &tls.ConnectionState{}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	for key, want := range map[string]string{
		"X-Content-Type-Options":    "nosniff",
		"X-Frame-Options":           "DENY",
		"Content-Security-Policy":   "default-src 'self'",
		"Referrer-Policy":           "no-referrer",
		"Permissions-Policy":        "camera=()",
		"Strict-Transport-Security": "max-age=3600; includeSubDomains",
	} {
		if got := rec.Header().Get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestSecurityHeadersHSTSGatedOnTLS(t *testing.T) {
	router := bunrouter.New(
		bunrouter.Use(NewSecurityHeadersMiddleware((&server.SecurityHeadersConfig{}).Ensure())),
	)
	router.GET("/", func(w http.ResponseWriter, _ bunrouter.Request) error {
		return nil
	})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", http.NoBody))

	if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("HSTS on plaintext = %q, want empty", got)
	}
}

func TestSecurityHeadersNilIsPassThrough(t *testing.T) {
	router := bunrouter.New(bunrouter.Use(NewSecurityHeadersMiddleware(nil)))
	router.GET("/", func(w http.ResponseWriter, _ bunrouter.Request) error {
		return nil
	})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", http.NoBody))

	if got := rec.Header().Get("X-Frame-Options"); got != "" {
		t.Fatalf("disabled middleware set X-Frame-Options = %q", got)
	}
}
