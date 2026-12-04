package http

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

	"github.com/uptrace/bunrouter"

	"github.com/go-sicky/sicky/server"
	"github.com/go-sicky/sicky/server/fileserve"
)

func newStaticRouter(t *testing.T, cfg *fileserve.StaticConfig) (*bunrouter.Router, *StaticHandler) {
	t.Helper()

	handler, err := NewStatic(cfg)
	if err != nil {
		t.Fatalf("new static: %v", err)
	}

	router := bunrouter.New()
	handler.Register(router)

	t.Cleanup(func() {
		_ = handler.Close()
	})

	return router, handler
}

func serve(t *testing.T, router *bunrouter.Router, method, target string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, target, http.NoBody)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	return rec
}

func TestStaticFileSemantics(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	router, _ := newStaticRouter(t, &fileserve.StaticConfig{
		Prefix:       "/assets",
		Dir:          root,
		CacheControl: "public, max-age=60",
	})

	resp := serve(t, router, http.MethodGet, "/assets/a.txt")
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d", resp.Code)
	}

	if resp.Body.String() != "hello" {
		t.Fatalf("body = %q", resp.Body.String())
	}

	if resp.Header().Get("ETag") == "" || resp.Header().Get("Last-Modified") == "" {
		t.Fatalf("missing validators: %v", resp.Header())
	}

	if got := resp.Header().Get("Cache-Control"); got != "public, max-age=60" {
		t.Fatalf("cache-control = %q", got)
	}

	if got := resp.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
	}

	etag := resp.Header().Get("ETag")

	// Conditional request.
	req := httptest.NewRequest(http.MethodGet, "/assets/a.txt", http.NoBody)
	req.Header.Set("If-None-Match", etag)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotModified {
		t.Fatalf("conditional status = %d", rec.Code)
	}

	// HEAD carries the headers but no body.
	head := serve(t, router, http.MethodHead, "/assets/a.txt")
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Fatalf("HEAD = %d body %d", head.Code, head.Body.Len())
	}

	// Range.
	req = httptest.NewRequest(http.MethodGet, "/assets/a.txt", http.NoBody)
	req.Header.Set("Range", "bytes=1-3")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d", rec.Code)
	}

	if rec.Body.String() != "ell" {
		t.Fatalf("range body = %q", rec.Body.String())
	}

	// Missing file.
	if resp := serve(t, router, http.MethodGet, "/assets/missing.txt"); resp.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d", resp.Code)
	}

	// Wrong method.
	if resp := serve(t, router, http.MethodPost, "/assets/a.txt"); resp.Code != http.StatusMethodNotAllowed {
		t.Fatalf("method status = %d", resp.Code)
	}
}

func TestStaticByteRangeDisabled(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	disabled := false
	router, _ := newStaticRouter(t, &fileserve.StaticConfig{Prefix: "/assets", Dir: root, ByteRange: &disabled})

	req := httptest.NewRequest(http.MethodGet, "/assets/a.txt", http.NoBody)
	req.Header.Set("Range", "bytes=1-3")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || rec.Body.String() != "hello" {
		t.Fatalf("status = %d body = %q", rec.Code, rec.Body.String())
	}

	if got := rec.Header().Get("Accept-Ranges"); got != "" {
		t.Fatalf("Accept-Ranges must be absent when byte_range is false, got %q", got)
	}
}

func TestStaticDirectoryAndIndex(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "docs")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>docs</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}

	router, _ := newStaticRouter(t, &fileserve.StaticConfig{Prefix: "/assets", Dir: root})

	// Redirect without the trailing slash.
	resp := serve(t, router, http.MethodGet, "/assets/docs")
	if resp.Code != http.StatusMovedPermanently {
		t.Fatalf("redirect status = %d", resp.Code)
	}

	if got := resp.Header().Get("Location"); got != "/assets/docs/" {
		t.Fatalf("location = %q", got)
	}

	// Index file with the trailing slash.
	resp = serve(t, router, http.MethodGet, "/assets/docs/")
	if resp.Code != http.StatusOK || resp.Body.String() != "<h1>docs</h1>" {
		t.Fatalf("index = %d %q", resp.Code, resp.Body.String())
	}

	// No index and browse off.
	if err := os.Remove(filepath.Join(dir, "index.html")); err != nil {
		t.Fatal(err)
	}

	if resp := serve(t, router, http.MethodGet, "/assets/docs/"); resp.Code != http.StatusNotFound {
		t.Fatalf("no-index status = %d", resp.Code)
	}
}

func TestStaticBrowse(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(root, ".hidden"), []byte("h"), 0o600); err != nil {
		t.Fatal(err)
	}

	router, _ := newStaticRouter(t, &fileserve.StaticConfig{Prefix: "/assets", Dir: root, Browse: true})

	resp := serve(t, router, http.MethodGet, "/assets/")
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d", resp.Code)
	}

	body := resp.Body.String()
	if !strings.Contains(body, "a.txt") {
		t.Fatalf("listing missing a.txt: %q", body)
	}

	if strings.Contains(body, ".hidden") {
		t.Fatalf("listing leaked a dotfile: %q", body)
	}
}

func TestStaticHiddenAndTraversal(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	router, _ := newStaticRouter(t, &fileserve.StaticConfig{Prefix: "/assets", Dir: root})

	if resp := serve(t, router, http.MethodGet, "/assets/.env"); resp.Code != http.StatusNotFound {
		t.Fatalf("dotfile status = %d", resp.Code)
	}

	// httptest.NewRequest keeps the path as written; a real client would
	// clean it, but the handler must reject it either way.
	if resp := serve(t, router, http.MethodGet, "/assets/../.env"); resp.Code != http.StatusNotFound {
		t.Fatalf("traversal status = %d", resp.Code)
	}
}

func TestStaticSPAFallback(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("app"), 0o600); err != nil {
		t.Fatal(err)
	}

	router, _ := newStaticRouter(t, &fileserve.StaticConfig{Prefix: "/", Dir: root, SPA: true})

	req := httptest.NewRequest(http.MethodGet, "/dashboard", http.NoBody)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || rec.Body.String() != "app" {
		t.Fatalf("spa = %d %q", rec.Code, rec.Body.String())
	}

	// A missing asset must stay a 404.
	if resp := serve(t, router, http.MethodGet, "/app.js"); resp.Code != http.StatusNotFound {
		t.Fatalf("asset status = %d", resp.Code)
	}

	// A JSON client gets the real 404.
	req = httptest.NewRequest(http.MethodGet, "/dashboard", http.NoBody)
	req.Header.Set("Accept", "application/json")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("json status = %d", rec.Code)
	}
}

// TestStaticDoesNotShadowAPIRoute guards the bunrouter specificity
// property the design relies on: a root mount registered before the API
// route must not swallow it.
func TestStaticDoesNotShadowAPIRoute(t *testing.T) {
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

	router := bunrouter.New()
	handler.Register(router)
	router.GET("/api/ping", func(w http.ResponseWriter, _ bunrouter.Request) error {
		_, _ = w.Write([]byte("pong"))

		return nil
	})

	resp := serve(t, router, http.MethodGet, "/api/ping")
	if resp.Code != http.StatusOK || resp.Body.String() != "pong" {
		t.Fatalf("api = %d %q", resp.Code, resp.Body.String())
	}
}

func TestHTTPServerConfigStaticAndUpload(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	uploadDir := filepath.Join(t.TempDir(), "uploads")

	srv := New(
		&server.Options{Name: "http-static-test"},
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

	base := "http://" + srv.Addr().String()

	resp, err := http.Get(base + "/assets/a.txt")
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK || string(body) != "hello" {
		t.Fatalf("static = %d %q", resp.StatusCode, body)
	}

	// Stop/Start must keep serving without a duplicate registration panic.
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

func TestHTTPServerBadStaticConfigFailsStart(t *testing.T) {
	srv := New(
		&server.Options{Name: "http-static-bad"},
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

	if srv.Running() {
		t.Fatal("server must not be running after a failed Start")
	}
}

func TestUploadHandler(t *testing.T) {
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

	router := bunrouter.New()
	handler.Register(router)

	body, contentType := multipartBody(t, "file", "hello.txt", "hello")

	req := httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body.String())
	}

	var env struct {
		Data fileserve.UploadResult `json:"data"`
	}

	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if len(env.Data.Files) != 1 || env.Data.Files[0].Name != "hello.txt" {
		t.Fatalf("result = %+v", env.Data)
	}

	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(env.Data.Files[0].Path))); err != nil {
		t.Fatalf("stored file: %v", err)
	}

	// Wrong type.
	body, contentType = multipartBody(t, "file", "evil.exe", "x")

	req = httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("type status = %d", rec.Code)
	}

	// Missing field.
	body, contentType = multipartBody(t, "other", "hello.txt", "x")

	req = httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("field status = %d", rec.Code)
	}

	// Not multipart at all.
	req = httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader("plain"))
	req.Header.Set("Content-Type", "text/plain")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-multipart status = %d", rec.Code)
	}

	// Oversized file.
	body, contentType = multipartBody(t, "file", "big.txt", strings.Repeat("x", 2048))

	req = httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("size status = %d", rec.Code)
	}
}

func TestUploadRollsBackEarlierFiles(t *testing.T) {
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

	router := bunrouter.New()
	handler.Register(router)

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
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d", rec.Code)
	}

	if count := countStoredFiles(t, dir); count != 0 {
		t.Fatalf("stored files after a rejected request = %d", count)
	}
}

func countStoredFiles(t *testing.T, dir string) int {
	t.Helper()

	count := 0

	err := filepath.WalkDir(dir, func(_ string, entry os.DirEntry, err error) error {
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

	return count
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
