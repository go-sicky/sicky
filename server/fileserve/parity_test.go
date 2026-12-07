package fileserve_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/uptrace/bunrouter"

	fiberpkg "github.com/go-sicky/sicky/server/fiber"
	httppkg "github.com/go-sicky/sicky/server/http"

	"github.com/go-sicky/sicky/server/fileserve"
)

type response struct {
	status  int
	headers http.Header
	body    string
}

func httpResponse(t *testing.T, router *bunrouter.Router, method, target string, headers map[string]string) response {
	t.Helper()

	req := httptest.NewRequest(method, target, http.NoBody)
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	return response{status: rec.Code, headers: rec.Header(), body: rec.Body.String()}
}

func fiberResponse(t *testing.T, app *fiber.App, method, target string, headers map[string]string) response {
	t.Helper()

	req := httptest.NewRequest(method, target, http.NoBody)
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}

	defer func() {
		_ = resp.Body.Close()
	}()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	return response{status: resp.StatusCode, headers: resp.Header, body: string(data)}
}

// TestStaticParity drives the same requests through both HTTP stacks and
// compares the status and the headers that must not diverge.
func TestStaticParity(t *testing.T) {
	root := t.TempDir()

	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, "docs")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>docs</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := &fileserve.StaticConfig{
		Prefix:       "/assets",
		Dir:          root,
		Browse:       true,
		CacheControl: "public, max-age=60",
	}

	httpHandler, err := httppkg.NewStatic(cfg)
	if err != nil {
		t.Fatalf("http static: %v", err)
	}

	defer func() {
		_ = httpHandler.Close()
	}()

	router := bunrouter.New()
	httpHandler.Register(router)

	fiberHandler, err := fiberpkg.NewStatic(cfg)
	if err != nil {
		t.Fatalf("fiber static: %v", err)
	}

	defer func() {
		_ = fiberHandler.Close()
	}()

	app := fiber.New()
	fiberHandler.Register(app)

	// Build the ETag from one stack and reuse it for the other.
	first := httpResponse(t, router, http.MethodGet, "/assets/a.txt", nil)
	tag := first.headers.Get("ETag")

	tests := []struct {
		name    string
		method  string
		target  string
		headers map[string]string
	}{
		{"file", http.MethodGet, "/assets/a.txt", nil},
		{"head", http.MethodHead, "/assets/a.txt", nil},
		{"conditional", http.MethodGet, "/assets/a.txt", map[string]string{"If-None-Match": tag}},
		{"range", http.MethodGet, "/assets/a.txt", map[string]string{"Range": "bytes=1-3"}},
		{"missing", http.MethodGet, "/assets/missing.txt", nil},
		{"dotfile", http.MethodGet, "/assets/.env", nil},
		{"traversal", http.MethodGet, "/assets/../.env", nil},
		{"redirect", http.MethodGet, "/assets/docs", nil},
		{"index", http.MethodGet, "/assets/docs/", nil},
		{"browse", http.MethodGet, "/assets/", nil},
		{"method", http.MethodPost, "/assets/a.txt", nil},
	}

	compare := []string{
		"ETag",
		"Cache-Control",
		"X-Content-Type-Options",
		"Content-Type",
		"Accept-Ranges",
	}

	for _, tc := range tests {
		gotHTTP := httpResponse(t, router, tc.method, tc.target, tc.headers)
		gotFiber := fiberResponse(t, app, tc.method, tc.target, tc.headers)

		if gotHTTP.status != gotFiber.status {
			t.Errorf("%s: status http=%d fiber=%d", tc.name, gotHTTP.status, gotFiber.status)
		}

		// A 405 never reaches the static handler on bunrouter (the router's
		// own method-not-allowed handler answers) and a redirect body is
		// stack-native; the status is the contract there. fasthttp also
		// normalizes a dot segment before routing, so a traversal-shaped
		// path reaches the app 404 instead of the mount: both answer 404
		// and neither can select a file.
		if tc.name == "method" || tc.name == "traversal" {
			continue
		}

		for _, key := range compare {
			if tc.name == "redirect" && key == "Content-Type" {
				continue
			}

			if gotHTTP.headers.Get(key) != gotFiber.headers.Get(key) {
				t.Errorf(
					"%s: header %s http=%q fiber=%q",
					tc.name, key, gotHTTP.headers.Get(key), gotFiber.headers.Get(key),
				)
			}
		}
	}

	// SPA is a separate mount because it needs the root prefix.
	spaCfg := &fileserve.StaticConfig{Prefix: "/", Dir: root, SPA: true}

	httpSPA, err := httppkg.NewStatic(spaCfg)
	if err != nil {
		t.Fatalf("http spa: %v", err)
	}

	defer func() {
		_ = httpSPA.Close()
	}()

	spaRouter := bunrouter.New()
	httpSPA.Register(spaRouter)

	fiberSPA, err := fiberpkg.NewStatic(spaCfg)
	if err != nil {
		t.Fatalf("fiber spa: %v", err)
	}

	defer func() {
		_ = fiberSPA.Close()
	}()

	spaApp := fiber.New()
	fiberSPA.Register(spaApp)

	// index.html is required for the fallback.
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("app"), 0o600); err != nil {
		t.Fatal(err)
	}

	// A directory without an index must reach the SPA fallback on both
	// stacks, not a stack-specific 404.
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o750); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		target  string
		headers map[string]string
	}{
		{"spa", "/dashboard", map[string]string{"Accept": "text/html"}},
		{"spa-dir", "/empty/", map[string]string{"Accept": "text/html"}},
		{"spa-json", "/dashboard", map[string]string{"Accept": "application/json"}},
		{"spa-asset", "/app.js", map[string]string{"Accept": "text/html"}},
	} {
		gotHTTP := httpResponse(t, spaRouter, http.MethodGet, tc.target, tc.headers)
		gotFiber := fiberResponse(t, spaApp, http.MethodGet, tc.target, tc.headers)

		if gotHTTP.status != gotFiber.status {
			t.Errorf("%s: status http=%d fiber=%d", tc.name, gotHTTP.status, gotFiber.status)
		}

		if gotHTTP.body != gotFiber.body {
			t.Errorf("%s: body http=%q fiber=%q", tc.name, gotHTTP.body, gotFiber.body)
		}
	}
}

// TestUploadParity checks that both handlers store the same file and
// return the same client-visible shape.
func TestUploadParity(t *testing.T) {
	httpDir := t.TempDir()
	fiberDir := t.TempDir()

	cfg := func(dir string) *fileserve.UploadConfig {
		return &fileserve.UploadConfig{
			Prefix:              "/upload",
			Dir:                 dir,
			MaxTotalBytes:       1024,
			MaxFileBytes:        1024,
			AllowedExtensions:   []string{".txt"},
			AllowedMIMEPrefixes: []string{"text/"},
		}
	}

	httpHandler, err := httppkg.NewUpload(cfg(httpDir), 0)
	if err != nil {
		t.Fatalf("http upload: %v", err)
	}

	defer func() {
		_ = httpHandler.Close()
	}()

	router := bunrouter.New()
	httpHandler.Register(router)

	fiberHandler, err := fiberpkg.NewUpload(cfg(fiberDir), 0)
	if err != nil {
		t.Fatalf("fiber upload: %v", err)
	}

	defer func() {
		_ = fiberHandler.Close()
	}()

	app := fiber.New()
	fiberHandler.Register(app)

	body, contentType := multipartBody(t, "file", "hello.txt", "hello")

	httpReq := httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", contentType)
	httpRec := httptest.NewRecorder()
	router.ServeHTTP(httpRec, httpReq)

	fiberReq := httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader(body))
	fiberReq.Header.Set("Content-Type", contentType)
	fiberResp, err := app.Test(fiberReq, fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("fiber upload: %v", err)
	}

	defer func() {
		_ = fiberResp.Body.Close()
	}()

	if httpRec.Code != fiberResp.StatusCode {
		t.Fatalf("status http=%d fiber=%d", httpRec.Code, fiberResp.StatusCode)
	}

	fiberData, err := io.ReadAll(fiberResp.Body)
	if err != nil {
		t.Fatalf("read fiber body: %v", err)
	}

	httpFile := decodeUpload(t, httpRec.Body.Bytes())
	fiberFile := decodeUpload(t, fiberData)

	if httpFile.Name != fiberFile.Name || httpFile.Size != fiberFile.Size || httpFile.MIME != fiberFile.MIME {
		t.Fatalf("file http=%+v fiber=%+v", httpFile, fiberFile)
	}

	if _, err := os.Stat(filepath.Join(httpDir, filepath.FromSlash(httpFile.Path))); err != nil {
		t.Fatalf("http stored file: %v", err)
	}

	if _, err := os.Stat(filepath.Join(fiberDir, filepath.FromSlash(fiberFile.Path))); err != nil {
		t.Fatalf("fiber stored file: %v", err)
	}
}

// TestUntrustedStaticHeaders pins the upload-serve policy on both stacks:
// HTML/SVG are downloads, while a raster image may still render inline.
func TestUntrustedStaticHeaders(t *testing.T) {
	root := t.TempDir()

	for name, content := range map[string]string{
		"page.html": "<script>alert(1)</script>",
		"icon.svg":  `<svg xmlns="http://www.w3.org/2000/svg"></svg>`,
		"photo.png": "not-a-real-png",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cfg := &fileserve.StaticConfig{
		Prefix:    "/uploads",
		Dir:       root,
		Untrusted: true,
	}

	httpHandler, err := httppkg.NewStatic(cfg)
	if err != nil {
		t.Fatalf("http static: %v", err)
	}

	defer func() {
		_ = httpHandler.Close()
	}()

	router := bunrouter.New()
	httpHandler.Register(router)

	fiberHandler, err := fiberpkg.NewStatic(cfg)
	if err != nil {
		t.Fatalf("fiber static: %v", err)
	}

	defer func() {
		_ = fiberHandler.Close()
	}()

	app := fiber.New()
	fiberHandler.Register(app)

	for _, name := range []string{"page.html", "icon.svg"} {
		gotHTTP := httpResponse(t, router, http.MethodGet, "/uploads/"+name, nil)
		gotFiber := fiberResponse(t, app, http.MethodGet, "/uploads/"+name, nil)

		for stack, got := range map[string]response{"http": gotHTTP, "fiber": gotFiber} {
			if got.headers.Get("Content-Disposition") != "attachment" {
				t.Errorf("%s: %s Content-Disposition = %q, want attachment", stack, name, got.headers.Get("Content-Disposition"))
			}

			if got.headers.Get("Content-Security-Policy") != "sandbox" {
				t.Errorf("%s: %s CSP = %q, want sandbox", stack, name, got.headers.Get("Content-Security-Policy"))
			}
		}
	}

	gotHTTP := httpResponse(t, router, http.MethodGet, "/uploads/photo.png", nil)
	gotFiber := fiberResponse(t, app, http.MethodGet, "/uploads/photo.png", nil)

	for stack, got := range map[string]response{"http": gotHTTP, "fiber": gotFiber} {
		if got.headers.Get("Content-Disposition") != "" {
			t.Errorf("%s: raster image must stay inline, got %q", stack, got.headers.Get("Content-Disposition"))
		}
	}
}

func decodeUpload(t *testing.T, data []byte) fileserve.File {
	t.Helper()

	var env struct {
		Data fileserve.UploadResult `json:"data"`
	}

	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if len(env.Data.Files) != 1 {
		t.Fatalf("files = %d", len(env.Data.Files))
	}

	return env.Data.Files[0]
}

func multipartBody(t *testing.T, field, name, content string) (body []byte, contentType string) {
	t.Helper()

	var buf bytes.Buffer

	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile(field, name)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := io.WriteString(part, content); err != nil {
		t.Fatal(err)
	}

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes(), writer.FormDataContentType()
}
