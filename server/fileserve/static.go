/*
 * The MIT License (MIT)
 *
 * Copyright (c) 2024 HereweTech Co.LTD
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of
 * this software and associated documentation files (the "Software"), to deal in
 * the Software without restriction, including without limitation the rights to
 * use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of
 * the Software, and to permit persons to whom the Software is furnished to do so,
 * subject to the following conditions:
 *
 * The above copyright notice and this permission notice shall be included in all
 * copies or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS
 * FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR
 * COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER
 * IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN
 * CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
 */

/**
 * @file static.go
 * @package fileserve
 * @author Dr.NP <np@herewe.tech>
 * @since 12/04/2026
 */

package fileserve

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// StaticConfig describes one read-only mount. Dir and FS are mutually
// exclusive: Dir is the configuration path, FS is the Go API escape hatch
// for embed.FS or a caller-supplied filesystem.
type StaticConfig struct {
	Prefix         string   `json:"prefix"          mapstructure:"prefix"          yaml:"prefix"`
	Dir            string   `json:"dir"             mapstructure:"dir"             yaml:"dir"`
	Index          []string `json:"index"           mapstructure:"index"           yaml:"index"`
	Browse         bool     `json:"browse"          mapstructure:"browse"          yaml:"browse"`
	SPA            bool     `json:"spa"             mapstructure:"spa"             yaml:"spa"`
	Dotfiles       bool     `json:"dotfiles"        mapstructure:"dotfiles"        yaml:"dotfiles"`
	FollowSymlinks bool     `json:"follow_symlinks" mapstructure:"follow_symlinks" yaml:"follow_symlinks"`
	CacheControl   string   `json:"cache_control"   mapstructure:"cache_control"   yaml:"cache_control"`
	// ByteRange is a pointer so an omitted key keeps range requests on
	// while an explicit false can turn them off.
	ByteRange *bool `json:"byte_range" mapstructure:"byte_range" yaml:"byte_range"`
	// Untrusted marks a mount whose files were uploaded by clients. It
	// adds CSP sandbox and forces all but known raster images to
	// Content-Disposition: attachment, so an uploaded HTML/SVG document
	// cannot execute on the application's origin.
	Untrusted bool `json:"-" mapstructure:"-" yaml:"-"`
	// FS is Go-only and has no configuration form.
	FS fs.FS `json:"-" mapstructure:"-" yaml:"-"`
}

// InlineSafe reports whether a filename is a raster image safe to render
// inline from an untrusted mount. Everything else is a download.
func InlineSafe(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".bmp", ".ico":
		return true
	default:
		return false
	}
}

// Ensure fills defaults and normalizes the prefix. It is nil-safe.
func (c *StaticConfig) Ensure() *StaticConfig {
	if c == nil {
		c = &StaticConfig{}
	}

	if p, err := normalizePrefix(c.Prefix); err == nil {
		c.Prefix = p
	}

	if len(c.Index) == 0 {
		c.Index = []string{DefaultIndex}
	}

	for i, name := range c.Index {
		c.Index[i] = strings.TrimSpace(name)
	}

	if c.CacheControl == "" {
		c.CacheControl = DefaultCacheControl
	}

	if c.ByteRange == nil {
		enabled := true
		c.ByteRange = &enabled
	}

	return c
}

// Validate reports a configuration that cannot be served safely.
func (c *StaticConfig) Validate() error {
	if _, err := normalizePrefix(c.Prefix); err != nil {
		return fmt.Errorf("%w: prefix %q", err, c.Prefix)
	}

	switch {
	case c.FS != nil && c.Dir != "":
		return fmt.Errorf("%w: dir and fs are mutually exclusive", ErrConfigInvalid)
	case c.FS == nil && c.Dir == "":
		return fmt.Errorf("%w: dir is required", ErrConfigInvalid)
	}

	if c.Dir != "" {
		info, err := os.Stat(c.Dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%w: %s", ErrDirMissing, c.Dir)
			}

			return fmt.Errorf("%w: %s: %w", ErrConfigInvalid, c.Dir, err)
		}

		if !info.IsDir() {
			return fmt.Errorf("%w: %s", ErrDirNotDirectory, c.Dir)
		}
	}

	for _, name := range c.Index {
		if name == "" || name == "." || name == ".." ||
			strings.ContainsAny(name, "/\\") || hasControl(name) {
			return fmt.Errorf("%w: invalid index %q", ErrConfigInvalid, name)
		}
	}

	if c.SPA && len(c.Index) == 0 {
		return fmt.Errorf("%w: spa requires an index file", ErrConfigInvalid)
	}

	if len(c.CacheControl) > 256 || hasControl(c.CacheControl) {
		return fmt.Errorf("%w: invalid cache_control", ErrConfigInvalid)
	}

	return nil
}

// Mount is an opened static root. Exactly one of root and fsys is set:
// a local directory uses os.Root (symbolic links may not escape it) and a
// caller-supplied fs.FS is used as-is.
type Mount struct {
	cfg  *StaticConfig
	root *os.Root
	fsys fs.FS
	dir  string
}

// NewMount validates cfg and opens its root.
func NewMount(cfg *StaticConfig) (*Mount, error) {
	cfg = cfg.Ensure()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	m := &Mount{cfg: cfg}
	if cfg.FS != nil {
		m.fsys = cfg.FS

		return m, nil
	}

	abs, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrConfigInvalid, cfg.Dir, err)
	}

	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrConfigInvalid, cfg.Dir, err)
	}

	m.dir = abs
	m.root = root
	m.fsys = root.FS()

	return m, nil
}

// Close releases the directory handle. Callers normally keep a mount for
// the life of the process: the router and the fiber app are reused across
// server restarts, so closing on Stop would leave the routes serving a
// closed root. It exists for tests and for callers that own the mount.
func (m *Mount) Close() error {
	if m == nil || m.root == nil {
		return nil
	}

	return m.root.Close()
}

// Config returns the normalized configuration.
func (m *Mount) Config() *StaticConfig {
	return m.cfg
}

// Prefix returns the mount prefix.
func (m *Mount) Prefix() string {
	return m.cfg.Prefix
}

// Dir returns the absolute directory, or an empty string for an fs.FS
// mount.
func (m *Mount) Dir() string {
	return m.dir
}

// FS returns the filesystem the mount serves.
func (m *Mount) FS() fs.FS {
	return m.fsys
}

// Resolve turns a request path into a slash-separated path relative to the
// mount root ("." for the root itself).
//
// The path is taken as already decoded (net/http and fasthttp both expose
// the decoded form). Traversal segments are rejected rather than cleaned
// away, so "/a/../b" is an error even though cleaning it would be safe:
// silently accepting a traversal-shaped path hides a broken client or
// proxy. The returned path is slash-separated regardless of the host OS.
func (m *Mount) Resolve(urlPath string) (string, error) {
	if !strings.HasPrefix(urlPath, "/") {
		return "", ErrUnsafePath
	}

	prefix := m.cfg.Prefix
	if prefix != "/" && urlPath != prefix && !strings.HasPrefix(urlPath, prefix+"/") {
		return "", ErrNotMounted
	}

	rel := strings.TrimPrefix(urlPath, prefix)
	if rel == "" {
		return ".", nil
	}

	// A double slash is either a malformed client or an attempt to make a
	// path look relative on a platform that treats it specially.
	if strings.Contains(rel, "//") {
		return "", ErrUnsafePath
	}

	if strings.ContainsAny(rel, "\\") || hasControl(rel) {
		return "", ErrUnsafePath
	}

	if slices.Contains(strings.Split(strings.TrimPrefix(rel, "/"), "/"), "..") {
		return "", ErrUnsafePath
	}

	clean := path.Clean("/" + strings.TrimPrefix(rel, "/"))
	if clean == "/" {
		return ".", nil
	}

	clean = clean[1:]
	if !m.cfg.Dotfiles {
		for seg := range strings.SplitSeq(clean, "/") {
			if strings.HasPrefix(seg, ".") {
				return "", ErrHiddenPath
			}
		}
	}

	return clean, nil
}

// Stat stats a resolved path.
func (m *Mount) Stat(rel string) (fs.FileInfo, error) {
	return fs.Stat(m.fsys, rel)
}

// Open opens a resolved path.
func (m *Mount) Open(rel string) (fs.File, error) {
	return m.fsys.Open(rel)
}

// ReadDir reads a resolved directory.
func (m *Mount) ReadDir(rel string) ([]fs.DirEntry, error) {
	return fs.ReadDir(m.fsys, rel)
}

// IsSymlink reports whether rel names a symbolic link. Only the final
// component is inspected: os.Root already prevents an intermediate link
// from escaping the root, and a generic fs.FS has no link concept.
func (m *Mount) IsSymlink(rel string) bool {
	if m.root == nil || m.cfg.FollowSymlinks || rel == "." {
		return false
	}

	info, err := m.root.Lstat(filepath.FromSlash(rel))
	if err != nil {
		return false
	}

	return info.Mode()&os.ModeSymlink != 0
}

// SPAIndex reads the configured index used as the SPA fallback.
func (m *Mount) SPAIndex() (data []byte, name string, err error) {
	if len(m.cfg.Index) == 0 {
		return nil, "", ErrConfigInvalid
	}

	name = m.cfg.Index[0]

	data, err = fs.ReadFile(m.fsys, name)
	if err != nil {
		return nil, name, err
	}

	return data, name, nil
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
