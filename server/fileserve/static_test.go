package fileserve

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizePrefix(t *testing.T) {
	tests := []struct {
		in    string
		want  string
		valid bool
	}{
		{"/assets", "/assets", true},
		{"/assets/", "/assets", true},
		{"/", "/", true},
		{"/a/b", "/a/b", true},
		{"", "", false},
		{"assets", "", false},
		{"/assets//x", "", false},
		{"/a/../b", "", false},
		{"/a/./b", "", false},
		{"/a?b", "", false},
		{"/a#b", "", false},
		{"/a*b", "", false},
		{"/a:b", "", false},
		{`/a\b`, "", false},
		{"/a\x00b", "", false},
	}

	for _, tc := range tests {
		got, err := normalizePrefix(tc.in)
		if tc.valid {
			if err != nil {
				t.Errorf("normalizePrefix(%q) error: %v", tc.in, err)

				continue
			}

			if got != tc.want {
				t.Errorf("normalizePrefix(%q) = %q, want %q", tc.in, got, tc.want)
			}

			continue
		}

		if err == nil {
			t.Errorf("normalizePrefix(%q) = %q, want error", tc.in, got)
		}
	}
}

func TestStaticConfigEnsureDefaults(t *testing.T) {
	cfg := (&StaticConfig{Prefix: "/assets/", Dir: "."}).Ensure()

	if cfg.Prefix != "/assets" {
		t.Fatalf("prefix = %q", cfg.Prefix)
	}

	if len(cfg.Index) != 1 || cfg.Index[0] != DefaultIndex {
		t.Fatalf("index = %v", cfg.Index)
	}

	if cfg.CacheControl != DefaultCacheControl {
		t.Fatalf("cache_control = %q", cfg.CacheControl)
	}

	if cfg.ByteRange == nil || !*cfg.ByteRange {
		t.Fatal("byte_range must default to true")
	}
}

func TestStaticConfigValidate(t *testing.T) {
	dir := t.TempDir()

	valid := (&StaticConfig{Prefix: "/assets", Dir: dir}).Ensure()

	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config: %v", err)
	}

	cases := []*StaticConfig{
		{Prefix: "assets", Dir: dir},
		{Prefix: "/assets"},
		{Prefix: "/assets", Dir: dir, FS: os.DirFS(dir)},
		{Prefix: "/assets", Dir: filepath.Join(dir, "missing")},
		{Prefix: "/assets", Dir: dir, Index: []string{"../index.html"}},
		{Prefix: "/assets", Dir: dir, CacheControl: "no-cache\r\nX-Evil: 1"},
	}

	for i, cfg := range cases {
		cfg.Ensure()
		if err := cfg.Validate(); err == nil {
			t.Errorf("case %d: expected validation error", i)
		}
	}
}

func TestMountResolve(t *testing.T) {
	root := t.TempDir()

	mount, err := NewMount(&StaticConfig{Prefix: "/assets", Dir: root})
	if err != nil {
		t.Fatalf("mount: %v", err)
	}

	defer func() {
		_ = mount.Close()
	}()

	tests := []struct {
		path string
		want string
		err  error
	}{
		{"/assets", ".", nil},
		{"/assets/", ".", nil},
		{"/assets/a.txt", "a.txt", nil},
		{"/assets/dir/a.txt", "dir/a.txt", nil},
		{"/assets/./a.txt", "a.txt", nil},
		{"/assets/a/../b.txt", "", ErrUnsafePath},
		{"/assets//a.txt", "", ErrUnsafePath},
		{`/assets/a\b.txt`, "", ErrUnsafePath},
		{"/assets/a\x00b", "", ErrUnsafePath},
		{"/assets/.env", "", ErrHiddenPath},
		{"/assets/.well-known/x", "", ErrHiddenPath},
		{"assets/a.txt", "", ErrUnsafePath},
		{"/assetsx/a", "", ErrNotMounted},
		{"/other/a", "", ErrNotMounted},
	}

	for _, tc := range tests {
		got, err := mount.Resolve(tc.path)

		if tc.err != nil {
			if !errors.Is(err, tc.err) {
				t.Errorf("Resolve(%q) error = %v, want %v", tc.path, err, tc.err)
			}

			continue
		}

		if err != nil {
			t.Errorf("Resolve(%q) error: %v", tc.path, err)

			continue
		}

		if got != tc.want {
			t.Errorf("Resolve(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestMountResolveRoot(t *testing.T) {
	mount, err := NewMount(&StaticConfig{Prefix: "/", Dir: t.TempDir(), Dotfiles: true})
	if err != nil {
		t.Fatalf("mount: %v", err)
	}

	defer func() {
		_ = mount.Close()
	}()

	for _, tc := range []struct{ path, want string }{
		{"/", "."},
		{"/index.html", "index.html"},
		{"/.well-known/acme-challenge/token", ".well-known/acme-challenge/token"},
	} {
		got, err := mount.Resolve(tc.path)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", tc.path, err)
		}

		if got != tc.want {
			t.Fatalf("Resolve(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestMountSymlinkPolicy(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	inside := filepath.Join(root, "inside.txt")
	if err := os.WriteFile(inside, []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}

	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Base(inside), filepath.Join(root, "link-inside.txt")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	if err := os.Symlink(secret, filepath.Join(root, "link-outside.txt")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	mount, err := NewMount(&StaticConfig{Prefix: "/", Dir: root})
	if err != nil {
		t.Fatalf("mount: %v", err)
	}

	defer func() {
		_ = mount.Close()
	}()

	if !mount.IsSymlink("link-inside.txt") {
		t.Fatal("final-component symlink must be detected")
	}

	// os.Root must refuse to follow a link that leaves the root.
	if _, err := mount.Stat("link-outside.txt"); err == nil {
		t.Fatal("out-of-root symlink must not be stat-able")
	}

	following, err := NewMount(&StaticConfig{Prefix: "/", Dir: root, FollowSymlinks: true})
	if err != nil {
		t.Fatalf("mount: %v", err)
	}

	defer func() {
		_ = following.Close()
	}()

	if following.IsSymlink("link-inside.txt") {
		t.Fatal("follow_symlinks must report the link as allowed")
	}

	if _, err := following.Stat("link-inside.txt"); err != nil {
		t.Fatalf("in-root symlink: %v", err)
	}
}
