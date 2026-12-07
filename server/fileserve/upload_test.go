package fileserve

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newTestUploader(t *testing.T, cfg *UploadConfig) *Uploader {
	t.Helper()

	if cfg.Prefix == "" {
		cfg.Prefix = "/upload"
	}

	uploader, err := NewUploader(cfg, 0)
	if err != nil {
		t.Fatalf("uploader: %v", err)
	}

	t.Cleanup(func() {
		_ = uploader.Close()
	})

	return uploader
}

func TestUploadConfigEnsureFromBodyLimit(t *testing.T) {
	cfg := (&UploadConfig{Prefix: "/upload", Dir: t.TempDir()}).Ensure(4 << 20)

	if cfg.MaxTotalBytes != 4<<20 {
		t.Fatalf("max_total_bytes = %d, want body_limit", cfg.MaxTotalBytes)
	}

	if cfg.MaxFileBytes != 4<<20 {
		t.Fatalf("max_file_bytes = %d, want min(default, total)", cfg.MaxFileBytes)
	}

	if cfg.Field != DefaultField || cfg.MaxFiles != DefaultMaxFiles {
		t.Fatalf("field/max_files = %q/%d", cfg.Field, cfg.MaxFiles)
	}

	if cfg.DateLayout == nil || *cfg.DateLayout != DefaultDateLayout {
		t.Fatalf("date_layout = %v", cfg.DateLayout)
	}
}

func TestUploadConfigRejectsLimitAboveBody(t *testing.T) {
	cfg := (&UploadConfig{
		Prefix:        "/upload",
		Dir:           t.TempDir(),
		MaxTotalBytes: 8 << 20,
	}).Ensure(4 << 20)

	if err := cfg.Validate(4 << 20); !errors.Is(err, ErrUploadExceedsBodyLimit) {
		t.Fatalf("expected ErrUploadExceedsBodyLimit, got %v", err)
	}
}

func TestUploadConfigRejectsPublicServeWithoutAllowList(t *testing.T) {
	cfg := (&UploadConfig{
		Prefix:      "/upload",
		Dir:         t.TempDir(),
		ServePrefix: "/uploads",
	}).Ensure(0)

	if err := cfg.Validate(0); !errors.Is(err, ErrUploadUnsafeServe) {
		t.Fatalf("expected ErrUploadUnsafeServe, got %v", err)
	}

	cfg.AllowUnsafeServe = true
	if err := cfg.Validate(0); err != nil {
		t.Fatalf("allow_unsafe_serve must opt out: %v", err)
	}
}

func TestInlineSafe(t *testing.T) {
	for _, name := range []string{"a.png", "a.JPG", "a.jpeg", "a.gif", "a.webp", "a.avif", "a.bmp", "a.ico"} {
		if !InlineSafe(name) {
			t.Errorf("%q must be inline-safe", name)
		}
	}

	for _, name := range []string{"a.html", "a.svg", "a.xml", "a.js", "a.pdf", "a"} {
		if InlineSafe(name) {
			t.Errorf("%q must not be inline-safe", name)
		}
	}
}

func TestUploadConfigRejectsBadLayout(t *testing.T) {
	layout := "../escape"

	cfg := (&UploadConfig{
		Prefix:     "/upload",
		Dir:        t.TempDir(),
		DateLayout: &layout,
	}).Ensure(0)

	if err := cfg.Validate(0); err == nil {
		t.Fatal("expected date_layout validation error")
	}
}

func TestUploaderSave(t *testing.T) {
	dir := t.TempDir()
	uploader := newTestUploader(t, &UploadConfig{
		Dir:               dir,
		AllowedExtensions: []string{".txt"},
		AllowedMIMEPrefixes: []string{
			"text/",
		},
	})

	file, err := uploader.Save(context.Background(), "hello.txt", "text/plain", strings.NewReader("hello"), 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}

	if file.Size != 5 {
		t.Fatalf("size = %d", file.Size)
	}

	if !strings.HasSuffix(file.Path, ".txt") {
		t.Fatalf("path = %q", file.Path)
	}

	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(file.Path)))
	if err != nil {
		t.Fatalf("stored file: %v", err)
	}

	if string(data) != "hello" {
		t.Fatalf("stored content = %q", data)
	}

	if file.URL != "" {
		t.Fatalf("url = %q without serve_prefix", file.URL)
	}

	if countFiles(t, dir) != 1 {
		t.Fatal("expected exactly one stored file, no temporary leftovers")
	}
}

func TestUploaderServeURL(t *testing.T) {
	dir := t.TempDir()
	uploader := newTestUploader(t, &UploadConfig{
		Dir:              dir,
		ServePrefix:      "/uploads",
		AllowUnsafeServe: true,
	})

	file, err := uploader.Save(context.Background(), "a.bin", "", strings.NewReader("x"), 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}

	if !strings.HasPrefix(file.URL, "/uploads/") {
		t.Fatalf("url = %q", file.URL)
	}
}

func TestUploaderTooLargeLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	uploader := newTestUploader(t, &UploadConfig{Dir: dir})

	_, err := uploader.Save(context.Background(), "big.bin", "", strings.NewReader("0123456789"), 4)
	if !errors.Is(err, ErrUploadTooLarge) {
		t.Fatalf("expected ErrUploadTooLarge, got %v", err)
	}

	if countFiles(t, dir) != 0 {
		t.Fatal("a rejected upload must not leave a file or a temporary file")
	}
}

func TestUploaderTypeRejected(t *testing.T) {
	dir := t.TempDir()
	uploader := newTestUploader(t, &UploadConfig{
		Dir:               dir,
		AllowedExtensions: []string{".txt"},
	})

	if _, err := uploader.Save(context.Background(), "evil.exe", "", strings.NewReader("x"), 0); !errors.Is(err, ErrUploadTypeRejected) {
		t.Fatalf("extension: expected ErrUploadTypeRejected, got %v", err)
	}

	uploader = newTestUploader(t, &UploadConfig{
		Dir:                 dir,
		AllowedMIMEPrefixes: []string{"text/"},
	})

	// A .txt name does not make PNG bytes text; the sniffed type wins.
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	if _, err := uploader.Save(context.Background(), "fake.txt", "text/plain", strings.NewReader(string(png)), 0); !errors.Is(err, ErrUploadTypeRejected) {
		t.Fatalf("mime: expected ErrUploadTypeRejected, got %v", err)
	}

	if countFiles(t, dir) != 0 {
		t.Fatal("rejected files must not be stored")
	}
}

func TestUploaderClientNameCannotEscape(t *testing.T) {
	dir := t.TempDir()
	uploader := newTestUploader(t, &UploadConfig{Dir: dir})

	file, err := uploader.Save(context.Background(), "../../evil.txt", "text/plain", strings.NewReader("x"), 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}

	if strings.Contains(file.Path, "..") {
		t.Fatalf("path = %q", file.Path)
	}

	if file.Name != "evil.txt" {
		t.Fatalf("name = %q", file.Name)
	}

	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(file.Path))); err != nil {
		t.Fatalf("stored file: %v", err)
	}
}

func TestUploaderDateLayout(t *testing.T) {
	dir := t.TempDir()
	layout := ""
	uploader := newTestUploader(t, &UploadConfig{Dir: dir, DateLayout: &layout})

	flat, err := uploader.Save(context.Background(), "a.txt", "text/plain", strings.NewReader("x"), 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}

	if strings.Contains(flat.Path, "/") {
		t.Fatalf("flat path = %q", flat.Path)
	}

	sharded := newTestUploader(t, &UploadConfig{Dir: dir})

	file, err := sharded.Save(context.Background(), "b.txt", "text/plain", strings.NewReader("x"), 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}

	if strings.Count(file.Path, "/") < 2 {
		t.Fatalf("sharded path = %q", file.Path)
	}
}

func TestUploaderConcurrentNamesAreUnique(t *testing.T) {
	dir := t.TempDir()
	uploader := newTestUploader(t, &UploadConfig{Dir: dir})

	const n = 16

	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		paths = make(map[string]struct{}, n)
	)

	for range n {
		wg.Go(func() {
			file, err := uploader.Save(context.Background(), "a.txt", "text/plain", strings.NewReader("x"), 0)
			if err != nil {
				t.Errorf("save: %v", err)

				return
			}

			mu.Lock()
			paths[file.Path] = struct{}{}
			mu.Unlock()
		})
	}

	wg.Wait()

	if len(paths) != n {
		t.Fatalf("unique paths = %d, want %d", len(paths), n)
	}
}

func TestValidateMounts(t *testing.T) {
	dir := t.TempDir()

	static := (&StaticConfig{Prefix: "/assets", Dir: dir}).Ensure()

	if err := ValidateMounts([]*StaticConfig{static}, nil, 0); err != nil {
		t.Fatalf("valid: %v", err)
	}

	duplicate := []*StaticConfig{static, (&StaticConfig{Prefix: "/assets", Dir: dir}).Ensure()}
	if err := ValidateMounts(duplicate, nil, 0); err == nil {
		t.Fatal("duplicate static prefix must fail")
	}

	upload := (&UploadConfig{Prefix: "/assets", Dir: dir}).Ensure(0)
	if err := ValidateMounts([]*StaticConfig{static}, upload, 0); err == nil {
		t.Fatal("upload prefix colliding with a static mount must fail")
	}

	upload = (&UploadConfig{Prefix: "/upload", Dir: dir, ServePrefix: "/assets", AllowUnsafeServe: true}).Ensure(0)
	if err := ValidateMounts([]*StaticConfig{static}, upload, 0); err == nil {
		t.Fatal("serve_prefix colliding with a static mount must fail")
	}
}

func countFiles(t *testing.T, dir string) int {
	t.Helper()

	count := 0

	err := filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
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
