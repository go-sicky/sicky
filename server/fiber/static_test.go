package fiber

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"github.com/go-sicky/sicky/server"
	"github.com/go-sicky/sicky/server/fileserve"
)

func newStaticApp(t *testing.T, cfg *fileserve.StaticConfig) (*fiber.App, *StaticHandler) {
	t.Helper()

	handler, err := NewStatic(cfg)
	if err != nil {
		t.Fatalf("new static: %v", err)
	}

	app := fiber.New()
	handler.Register(app)

	t.Cleanup(func() {
		_ = handler.Close()
	})

	return app, handler
}

type staticResponse struct {
	status int
	header http.Header
	body   string
}

func doRequest(t *testing.T, app *fiber.App, method, target string, headers map[string]string) staticResponse {
	t.Helper()

	req := httptest.NewRequest(method, target, http.NoBody)
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("request %s %s: %v", method, target, err)
	}

	defer func() {
		_ = resp.Body.Close()
	}()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	return staticResponse{status: resp.StatusCode, header: resp.Header, body: string(data)}
}

func TestFiberStaticFileSemantics(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	app, _ := newStaticApp(t, &fileserve.StaticConfig{
		Prefix:       "/assets",
		Dir:          root,
		CacheControl: "public, max-age=60",
	})

	resp := doRequest(t, app, http.MethodGet, "/assets/a.txt", nil)
	if resp.status != http.StatusOK || resp.body != "hello" {
		t.Fatalf("status = %d", resp.status)
	}

	if resp.header.Get("ETag") == "" || resp.header.Get("Last-Modified") == "" {
		t.Fatalf("missing validators: %v", resp.header)
	}

	if got := resp.header.Get("Cache-Control"); got != "public, max-age=60" {
		t.Fatalf("cache-control = %q", got)
	}

	if got := resp.header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
	}

	tag := resp.header.Get("ETag")

	resp = doRequest(t, app, http.MethodGet, "/assets/a.txt", map[string]string{"If-None-Match": tag})
	if resp.status != http.StatusNotModified {
		t.Fatalf("conditional status = %d", resp.status)
	}

	resp = doRequest(t, app, http.MethodHead, "/assets/a.txt", nil)
	if resp.status != http.StatusOK || resp.body != "" {
		t.Fatalf("HEAD = %d", resp.status)
	}

	resp = doRequest(t, app, http.MethodGet, "/assets/a.txt", map[string]string{"Range": "bytes=1-3"})
	if resp.status != http.StatusPartialContent || resp.body != "ell" {
		t.Fatalf("range = %d", resp.status)
	}

	resp = doRequest(t, app, http.MethodGet, "/assets/missing.txt", nil)
	if resp.status != http.StatusNotFound {
		t.Fatalf("missing status = %d", resp.status)
	}

	resp = doRequest(t, app, http.MethodPost, "/assets/a.txt", nil)
	if resp.status != http.StatusMethodNotAllowed {
		t.Fatalf("method status = %d", resp.status)
	}
}

// TestFiberStaticConditionalPrecedence pins the If-None-Match /
// If-Modified-Since rules http.ServeContent implements, now that the fiber
// stack evaluates them itself instead of delegating to fiber's static
// middleware.
func TestFiberStaticConditionalPrecedence(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	app, _ := newStaticApp(t, &fileserve.StaticConfig{
		Prefix:       "/assets",
		Dir:          root,
		CacheControl: "public, max-age=60",
	})

	first := doRequest(t, app, http.MethodGet, "/assets/a.txt", nil)
	if first.status != http.StatusOK {
		t.Fatalf("status = %d", first.status)
	}

	modified := first.header.Get("Last-Modified")
	if modified == "" {
		t.Fatal("missing Last-Modified")
	}

	resp := doRequest(t, app, http.MethodGet, "/assets/a.txt", map[string]string{
		"If-Modified-Since": modified,
	})
	if resp.status != http.StatusNotModified {
		t.Fatalf("if-modified-since status = %d", resp.status)
	}

	if resp.header.Get("ETag") == "" || resp.header.Get("Cache-Control") == "" {
		t.Fatalf("304 dropped validators: %v", resp.header)
	}

	// A present If-None-Match overrides If-Modified-Since even when it does
	// not match, exactly as http.ServeContent does.
	resp = doRequest(t, app, http.MethodGet, "/assets/a.txt", map[string]string{
		"If-None-Match":     `W/"stale"`,
		"If-Modified-Since": modified,
	})
	if resp.status != http.StatusOK {
		t.Fatalf("non-matching if-none-match status = %d", resp.status)
	}
}

// TestFiberStaticRangeNotSatisfiable pins that an error answer keeps the
// cache policy set before the file server runs. fasthttp deliberately drops
// the entity validators on an error response, so ETag is not asserted here.
func TestFiberStaticRangeNotSatisfiable(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	app, _ := newStaticApp(t, &fileserve.StaticConfig{
		Prefix:       "/assets",
		Dir:          root,
		CacheControl: "public, max-age=60",
	})

	resp := doRequest(t, app, http.MethodGet, "/assets/a.txt", map[string]string{
		"Range": "bytes=99-100",
	})
	if resp.status != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("status = %d", resp.status)
	}

	if got := resp.header.Get("Cache-Control"); got != "public, max-age=60" {
		t.Fatalf("416 cache-control = %q", got)
	}
}

func TestFiberStaticByteRangeDisabled(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	disabled := false
	app, _ := newStaticApp(t, &fileserve.StaticConfig{Prefix: "/assets", Dir: root, ByteRange: &disabled})

	resp := doRequest(t, app, http.MethodGet, "/assets/a.txt", map[string]string{"Range": "bytes=1-3"})
	if resp.status != http.StatusOK || resp.body != "hello" {
		t.Fatalf("range disabled = %d", resp.status)
	}
}

func TestFiberStaticDirectoryAndIndex(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "docs")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>docs</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}

	app, _ := newStaticApp(t, &fileserve.StaticConfig{Prefix: "/assets", Dir: root})

	resp := doRequest(t, app, http.MethodGet, "/assets/docs", nil)
	if resp.status != http.StatusMovedPermanently {
		t.Fatalf("redirect status = %d", resp.status)
	}

	if got := resp.header.Get("Location"); got != "/assets/docs/" {
		t.Fatalf("location = %q", got)
	}

	resp = doRequest(t, app, http.MethodGet, "/assets/docs/", nil)
	if resp.status != http.StatusOK || resp.body != "<h1>docs</h1>" {
		t.Fatalf("index = %d", resp.status)
	}

	if err := os.Remove(filepath.Join(dir, "index.html")); err != nil {
		t.Fatal(err)
	}

	resp = doRequest(t, app, http.MethodGet, "/assets/docs/", nil)
	if resp.status != http.StatusNotFound {
		t.Fatalf("no-index status = %d", resp.status)
	}
}

func TestFiberStaticBrowse(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(root, ".hidden"), []byte("h"), 0o600); err != nil {
		t.Fatal(err)
	}

	app, _ := newStaticApp(t, &fileserve.StaticConfig{Prefix: "/assets", Dir: root, Browse: true})

	resp := doRequest(t, app, http.MethodGet, "/assets/", nil)
	body := resp.body

	if resp.status != http.StatusOK {
		t.Fatalf("status = %d", resp.status)
	}

	if !strings.Contains(body, "a.txt") {
		t.Fatalf("listing missing a.txt: %q", body)
	}

	if strings.Contains(body, ".hidden") {
		t.Fatalf("listing leaked a dotfile: %q", body)
	}
}

func TestFiberStaticHiddenAndTraversal(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	app, _ := newStaticApp(t, &fileserve.StaticConfig{Prefix: "/assets", Dir: root})

	resp := doRequest(t, app, http.MethodGet, "/assets/.env", nil)
	if resp.status != http.StatusNotFound {
		t.Fatalf("dotfile status = %d", resp.status)
	}

	resp = doRequest(t, app, http.MethodGet, "/assets/../.env", nil)
	if resp.status != http.StatusNotFound {
		t.Fatalf("traversal status = %d", resp.status)
	}
}

func TestFiberStaticSPAFallback(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("app"), 0o600); err != nil {
		t.Fatal(err)
	}

	app, _ := newStaticApp(t, &fileserve.StaticConfig{Prefix: "/", Dir: root, SPA: true})

	resp := doRequest(t, app, http.MethodGet, "/dashboard", map[string]string{"Accept": "text/html"})
	if resp.status != http.StatusOK || resp.body != "app" {
		t.Fatalf("spa = %d", resp.status)
	}

	resp = doRequest(t, app, http.MethodGet, "/app.js", nil)
	if resp.status != http.StatusNotFound {
		t.Fatalf("asset status = %d", resp.status)
	}

	resp = doRequest(t, app, http.MethodGet, "/dashboard", map[string]string{"Accept": "application/json"})
	if resp.status != http.StatusNotFound {
		t.Fatalf("json status = %d", resp.status)
	}
}

// TestFiberStaticDoesNotShadowAPIRoute pins the registration-order rule: a
// root static mount registered after the API route must leave it alone.
func TestFiberStaticDoesNotShadowAPIRoute(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("app"), 0o600); err != nil {
		t.Fatal(err)
	}

	handler, err := NewStatic(&fileserve.StaticConfig{Prefix: "/", Dir: root, SPA: true})
	if err != nil {
		t.Fatalf("new static: %v", err)
	}

	defer func() {
		_ = handler.Close()
	}()

	app := fiber.New()
	app.Get("/api/ping", func(c fiber.Ctx) error {
		return c.SendString("pong")
	})
	handler.Register(app)

	resp := doRequest(t, app, http.MethodGet, "/api/ping", nil)
	if resp.status != http.StatusOK || resp.body != "pong" {
		t.Fatalf("api = %d", resp.status)
	}
}

func TestFiberServerConfigStaticAndUpload(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	uploadDir := filepath.Join(t.TempDir(), "uploads")

	srv := New(
		&server.Options{Name: "fiber-static-test"},
		&Config{
			Network: "tcp",
			Address: "127.0.0.1:0",
			Static: []*fileserve.StaticConfig{
				{Prefix: "/assets", Dir: root},
			},
			Upload: &fileserve.UploadConfig{
				Prefix:              "/upload",
				Dir:                 uploadDir,
				MaxTotalBytes:       1024,
				MaxFileBytes:        1024,
				AllowedExtensions:   []string{".txt"},
				AllowedMIMEPrefixes: []string{"text/"},
			},
		},
	)

	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	defer func() {
		_ = srv.Stop()
	}()

	resp, err := http.Get("http://" + srv.Addr().String() + "/assets/a.txt")
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("static = %d", resp.StatusCode)
	}

	_ = resp.Body.Close()

	if err := srv.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}

	if err := srv.Start(); err != nil {
		t.Fatalf("restart: %v", err)
	}

	resp, err = http.Get("http://" + srv.Addr().String() + "/assets/a.txt")
	if err != nil {
		t.Fatalf("get after restart: %v", err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("static after restart = %d", resp.StatusCode)
	}
}

func TestFiberServerBadStaticConfigFailsStart(t *testing.T) {
	srv := New(
		&server.Options{Name: "fiber-static-bad"},
		&Config{
			Network: "tcp",
			Address: "127.0.0.1:0",
			Static: []*fileserve.StaticConfig{
				{Prefix: "/assets", Dir: filepath.Join(t.TempDir(), "missing")},
			},
		},
	)

	if err := srv.Start(); err == nil {
		_ = srv.Stop()
		t.Fatal("missing static directory must fail Start")
	}
}

func TestFiberUploadHandler(t *testing.T) {
	dir := t.TempDir()

	handler, err := NewUpload(&fileserve.UploadConfig{
		Prefix:              "/upload",
		Dir:                 dir,
		MaxTotalBytes:       1024,
		MaxFileBytes:        1024,
		AllowedExtensions:   []string{".txt"},
		AllowedMIMEPrefixes: []string{"text/"},
	}, 0)
	if err != nil {
		t.Fatalf("new upload: %v", err)
	}

	defer func() {
		_ = handler.Close()
	}()

	app := fiber.New()
	handler.Register(app)

	body, contentType := fiberMultipartBody(t, "file", "hello.txt", "hello")

	req := httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)

	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload status = %d", resp.StatusCode)
	}

	var env struct {
		Data fileserve.UploadResult `json:"data"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("decode: %v", err)
	}

	_ = resp.Body.Close()

	if len(env.Data.Files) != 1 {
		t.Fatalf("result = %+v", env.Data)
	}

	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(env.Data.Files[0].Path))); err != nil {
		t.Fatalf("stored file: %v", err)
	}

	// Wrong type.
	body, contentType = fiberMultipartBody(t, "file", "evil.exe", "x")
	req = httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)

	resp, err = app.Test(req, fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("type status = %d", resp.StatusCode)
	}

	// Not multipart at all.
	req = httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader("plain"))
	req.Header.Set("Content-Type", "text/plain")

	resp, err = app.Test(req, fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-multipart status = %d", resp.StatusCode)
	}

	// Oversized file.
	body, contentType = fiberMultipartBody(t, "file", "big.txt", strings.Repeat("x", 2048))
	req = httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)

	resp, err = app.Test(req, fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("size status = %d", resp.StatusCode)
	}
}

func TestFiberUploadRollsBackEarlierFiles(t *testing.T) {
	dir := t.TempDir()

	handler, err := NewUpload(&fileserve.UploadConfig{
		Prefix:            "/upload",
		Dir:               dir,
		MaxFiles:          2,
		MaxTotalBytes:     1024,
		MaxFileBytes:      1024,
		AllowedExtensions: []string{".txt"},
	}, 0)
	if err != nil {
		t.Fatalf("new upload: %v", err)
	}

	defer func() {
		_ = handler.Close()
	}()

	app := fiber.New()
	handler.Register(app)

	var buf bytes.Buffer

	writer := multipart.NewWriter(&buf)
	for _, name := range []string{"a.txt", "b.exe"} {
		part, err := writer.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := io.WriteString(part, "x"); err != nil {
			t.Fatal(err)
		}
	}

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader(buf.Bytes()))
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5000})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	count := 0

	err = filepath.WalkDir(dir, func(_ string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if !entry.IsDir() {
			count++
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}

	if count != 0 {
		t.Fatalf("stored files after a rejected request = %d", count)
	}
}

func fiberMultipartBody(t *testing.T, field, name, content string) (body []byte, contentType string) {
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
