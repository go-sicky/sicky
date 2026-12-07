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
 * @file upload.go
 * @package fileserve
 * @author Dr.NP <np@herewe.tech>
 * @since 12/04/2026
 */

package fileserve

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// UploadConfig describes the built-in multipart upload endpoint.
type UploadConfig struct {
	Prefix              string   `json:"prefix"                mapstructure:"prefix"                yaml:"prefix"`
	Dir                 string   `json:"dir"                   mapstructure:"dir"                   yaml:"dir"`
	Field               string   `json:"field"                 mapstructure:"field"                 yaml:"field"`
	MaxFiles            int      `json:"max_files"             mapstructure:"max_files"             yaml:"max_files"`
	MaxFileBytes        int64    `json:"max_file_bytes"        mapstructure:"max_file_bytes"        yaml:"max_file_bytes"`
	MaxTotalBytes       int64    `json:"max_total_bytes"       mapstructure:"max_total_bytes"       yaml:"max_total_bytes"`
	AllowedExtensions   []string `json:"allowed_extensions"    mapstructure:"allowed_extensions"    yaml:"allowed_extensions"`
	AllowedMIMEPrefixes []string `json:"allowed_mime_prefixes" mapstructure:"allowed_mime_prefixes" yaml:"allowed_mime_prefixes"`
	// DateLayout shards uploads below the root. Nil selects the default;
	// an explicit empty string keeps every file in the root.
	DateLayout *string `json:"date_layout" mapstructure:"date_layout" yaml:"date_layout"`
	// CreateDir is a pointer so an omitted key creates the directory
	// while an explicit false fails fast instead.
	CreateDir         *bool  `json:"create_dir"          mapstructure:"create_dir"          yaml:"create_dir"`
	ServePrefix       string `json:"serve_prefix"        mapstructure:"serve_prefix"        yaml:"serve_prefix"`
	ServeCacheControl string `json:"serve_cache_control" mapstructure:"serve_cache_control" yaml:"serve_cache_control"`
	// AllowUnsafeServe opts out of the requirement that a public
	// serve_prefix declares an extension or MIME allow list. It exists for
	// a deliberate "upload anything, serve it publicly" deployment; the
	// default fails Start instead of silently exposing HTML/SVG uploads.
	AllowUnsafeServe bool `json:"allow_unsafe_serve" mapstructure:"allow_unsafe_serve" yaml:"allow_unsafe_serve"`
}

// File is one stored upload.
type File struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	MIME string `json:"mime"`
	Path string `json:"path"`
	URL  string `json:"url,omitempty"`
}

// UploadResult is the response payload of a successful upload.
type UploadResult struct {
	Files []File `json:"files"`
}

// ErrUploadExceedsBodyLimit reports an upload cap larger than the server
// body limit. The request would be cut off by the global middleware before
// the upload handler ever saw it, so the configuration must agree.
var ErrUploadExceedsBodyLimit = errors.New("fileserve: upload limit exceeds body_limit")

// ErrUploadUnsafeServe reports a public serve_prefix without any type
// restriction. An empty allow list accepts HTML and SVG, which a browser
// executes on the application's origin when served through serve_prefix.
var ErrUploadUnsafeServe = errors.New("fileserve: serve_prefix requires an extension or MIME allow list (or allow_unsafe_serve)")

// Ensure fills defaults and normalizes the prefix, limits and lists. The
// body limit is the effective global request cap; zero means the caller has
// no server and only the package defaults apply.
func (c *UploadConfig) Ensure(bodyLimit int) *UploadConfig {
	if c == nil {
		c = &UploadConfig{}
	}

	if p, err := normalizePrefix(c.Prefix); err == nil {
		c.Prefix = p
	}

	if c.ServePrefix != "" {
		if p, err := normalizePrefix(c.ServePrefix); err == nil {
			c.ServePrefix = p
		}
	}

	if c.Field == "" {
		c.Field = DefaultField
	}

	if c.MaxFiles <= 0 {
		c.MaxFiles = DefaultMaxFiles
	}

	if c.MaxTotalBytes <= 0 {
		if bodyLimit > 0 {
			c.MaxTotalBytes = int64(bodyLimit)
		} else {
			c.MaxTotalBytes = DefaultMaxTotalBytes
		}
	}

	if c.MaxFileBytes <= 0 {
		c.MaxFileBytes = min(int64(DefaultMaxFileBytes), c.MaxTotalBytes)
	}

	if c.DateLayout == nil {
		layout := DefaultDateLayout
		c.DateLayout = &layout
	}

	if c.CreateDir == nil {
		create := true
		c.CreateDir = &create
	}

	if c.ServeCacheControl == "" {
		c.ServeCacheControl = DefaultServeCacheControl
	}

	for i, ext := range c.AllowedExtensions {
		ext = strings.ToLower(strings.TrimSpace(ext))
		if ext != "" && !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}

		c.AllowedExtensions[i] = ext
	}

	for i, prefix := range c.AllowedMIMEPrefixes {
		c.AllowedMIMEPrefixes[i] = strings.ToLower(strings.TrimSpace(prefix))
	}

	return c
}

// Validate reports a configuration the uploader cannot honor.
func (c *UploadConfig) Validate(bodyLimit int) error {
	if _, err := normalizePrefix(c.Prefix); err != nil {
		return fmt.Errorf("%w: prefix %q", err, c.Prefix)
	}

	if c.Dir == "" {
		return fmt.Errorf("%w: dir is required", ErrConfigInvalid)
	}

	if !validField(c.Field) {
		return fmt.Errorf("%w: invalid field %q", ErrConfigInvalid, c.Field)
	}

	if c.MaxFiles <= 0 {
		return fmt.Errorf("%w: max_files must be positive", ErrConfigInvalid)
	}

	if c.MaxFileBytes <= 0 || c.MaxTotalBytes <= 0 {
		return fmt.Errorf("%w: upload limits must be positive", ErrConfigInvalid)
	}

	if c.MaxFileBytes > c.MaxTotalBytes {
		return fmt.Errorf(
			"%w: max_file_bytes %d exceeds max_total_bytes %d",
			ErrConfigInvalid, c.MaxFileBytes, c.MaxTotalBytes,
		)
	}

	if bodyLimit > 0 && c.MaxTotalBytes > int64(bodyLimit) {
		return fmt.Errorf(
			"%w: max_total_bytes %d exceeds body_limit %d",
			ErrUploadExceedsBodyLimit, c.MaxTotalBytes, bodyLimit,
		)
	}

	for _, ext := range c.AllowedExtensions {
		if ext == "" || ext == "." || strings.ContainsAny(ext, "/\\") || hasControl(ext) {
			return fmt.Errorf("%w: invalid extension %q", ErrConfigInvalid, ext)
		}
	}

	for _, prefix := range c.AllowedMIMEPrefixes {
		if prefix == "" || !strings.Contains(prefix, "/") || hasControl(prefix) {
			return fmt.Errorf("%w: invalid mime prefix %q", ErrConfigInvalid, prefix)
		}
	}

	if err := validateDateLayout(c.DateLayout); err != nil {
		return err
	}

	if c.ServePrefix != "" {
		if _, err := normalizePrefix(c.ServePrefix); err != nil {
			return fmt.Errorf("%w: serve_prefix %q", err, c.ServePrefix)
		}

		if c.ServePrefix == c.Prefix {
			return fmt.Errorf("%w: serve_prefix must differ from prefix", ErrConfigInvalid)
		}

		if !c.AllowUnsafeServe && len(c.AllowedExtensions) == 0 && len(c.AllowedMIMEPrefixes) == 0 {
			return ErrUploadUnsafeServe
		}
	}

	if len(c.ServeCacheControl) > 256 || hasControl(c.ServeCacheControl) {
		return fmt.Errorf("%w: invalid serve_cache_control", ErrConfigInvalid)
	}

	if c.CreateDir != nil && !*c.CreateDir {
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

	return nil
}

// validateDateLayout formats the layout once and rejects a result that
// would escape the upload root.
func validateDateLayout(layout *string) error {
	if layout == nil || *layout == "" {
		return nil
	}

	stamp := time.Now().Format(*layout)
	if strings.HasPrefix(stamp, "/") || strings.ContainsAny(stamp, "\\") || hasControl(stamp) {
		return fmt.Errorf("%w: invalid date_layout %q", ErrConfigInvalid, *layout)
	}

	if slices.Contains(strings.Split(stamp, "/"), "..") {
		return fmt.Errorf("%w: invalid date_layout %q", ErrConfigInvalid, *layout)
	}

	return nil
}

// CreateDirEnabled reports the effective create-dir setting.
func (c *UploadConfig) CreateDirEnabled() bool {
	return c.CreateDir == nil || *c.CreateDir
}

// DateLayoutValue returns the effective date layout ("" means flat).
func (c *UploadConfig) DateLayoutValue() string {
	if c.DateLayout == nil {
		return DefaultDateLayout
	}

	return *c.DateLayout
}

// Uploader stores multipart files below an opened root.
type Uploader struct {
	cfg  *UploadConfig
	root *os.Root
	dir  string
}

// NewUploader validates cfg and opens (or creates) its directory.
func NewUploader(cfg *UploadConfig, bodyLimit int) (*Uploader, error) {
	cfg = cfg.Ensure(bodyLimit)
	if err := cfg.Validate(bodyLimit); err != nil {
		return nil, err
	}

	abs, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrConfigInvalid, cfg.Dir, err)
	}

	if cfg.CreateDirEnabled() {
		if err := os.MkdirAll(abs, DefaultDirMode); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrUploadRootUnavailable, cfg.Dir, err)
		}
	}

	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrUploadRootUnavailable, cfg.Dir, err)
	}

	return &Uploader{cfg: cfg, root: root, dir: abs}, nil
}

// Config returns the normalized configuration.
func (u *Uploader) Config() *UploadConfig {
	return u.cfg
}

// Dir returns the absolute upload directory.
func (u *Uploader) Dir() string {
	return u.dir
}

// Close releases the directory handle.
func (u *Uploader) Close() error {
	if u == nil || u.root == nil {
		return nil
	}

	return u.root.Close()
}

// Remove deletes one stored file. Adapters use it to roll back the files of
// a multi-file request when a later part is rejected.
func (u *Uploader) Remove(rel string) error {
	if rel == "" {
		return nil
	}

	return u.root.Remove(filepath.FromSlash(rel))
}

// Save reads one file from r, enforces the type and size rules, and stores
// it atomically. limit is the effective per-file cap (the caller narrows it
// so a multi-file request cannot exceed the total budget).
func (u *Uploader) Save(
	ctx context.Context,
	originalName string,
	declaredType string,
	r io.Reader,
	limit int64,
) (File, error) {
	if err := ctx.Err(); err != nil {
		return File{}, err
	}

	if limit <= 0 || limit > u.cfg.MaxFileBytes {
		limit = u.cfg.MaxFileBytes
	}

	name := path.Base(strings.ReplaceAll(originalName, "\\", "/"))
	if name == "" || name == "." || name == ".." || len(name) > 255 || hasControl(name) {
		return File{}, ErrUploadBadName
	}

	ext := strings.ToLower(filepath.Ext(name))
	if len(u.cfg.AllowedExtensions) > 0 && !slices.Contains(u.cfg.AllowedExtensions, ext) {
		return File{}, ErrUploadTypeRejected
	}

	// Sniff before writing so a rejected type never touches the disk.
	head := make([]byte, maxSniffBytes)

	n, readErr := io.ReadFull(r, head)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return File{}, readErr
	}

	mimeType := mediaType(http.DetectContentType(head[:n]))
	if mimeType == mediaTypeOctetStream && declaredType != "" {
		// DetectContentType is conservative for office documents and
		// archives; a specific declared type is a better guess there.
		mimeType = mediaType(declaredType)
	}

	if len(u.cfg.AllowedMIMEPrefixes) > 0 {
		allowed := false
		for _, prefix := range u.cfg.AllowedMIMEPrefixes {
			if strings.HasPrefix(mimeType, prefix) {
				allowed = true

				break
			}
		}

		if !allowed {
			return File{}, ErrUploadTypeRejected
		}
	}

	id, err := uuid.NewV7()
	if err != nil {
		return File{}, fmt.Errorf("%w: %w", ErrConfigInvalid, err)
	}

	stored := id.String()
	if ext != "" && ext != "." {
		stored += ext
	}

	sub := ""
	if layout := u.cfg.DateLayoutValue(); layout != "" {
		sub = path.Clean("/" + time.Now().Format(layout))
		if sub == "/" || sub == "." {
			sub = ""
		} else {
			sub = sub[1:]
		}
	}

	rel := path.Join(sub, stored)
	targetDir := path.Dir(rel)
	if targetDir == "." {
		targetDir = ""
	}

	if targetDir != "" {
		if err := u.root.MkdirAll(filepath.FromSlash(targetDir), DefaultDirMode); err != nil {
			return File{}, fmt.Errorf("%w: %w", ErrUploadRootUnavailable, err)
		}
	}

	tmpName := path.Join(targetDir, "."+id.String()+".upload")
	f, err := u.root.OpenFile(
		filepath.FromSlash(tmpName),
		os.O_WRONLY|os.O_CREATE|os.O_EXCL,
		0o600,
	)
	if err != nil {
		return File{}, fmt.Errorf("%w: %w", ErrUploadRootUnavailable, err)
	}

	committed := false

	defer func() {
		if !committed {
			_ = f.Close()
			_ = u.root.Remove(filepath.FromSlash(tmpName))
		}
	}()

	written, err := io.Copy(f, io.LimitReader(io.MultiReader(bytes.NewReader(head[:n]), r), limit+1))
	if err != nil {
		return File{}, err
	}

	if written > limit {
		return File{}, ErrUploadTooLarge
	}

	if err := ctx.Err(); err != nil {
		return File{}, err
	}

	if err := f.Sync(); err != nil {
		return File{}, fmt.Errorf("%w: %w", ErrUploadRootUnavailable, err)
	}

	if err := f.Chmod(DefaultFileMode); err != nil {
		return File{}, fmt.Errorf("%w: %w", ErrUploadRootUnavailable, err)
	}

	if err := f.Close(); err != nil {
		return File{}, fmt.Errorf("%w: %w", ErrUploadRootUnavailable, err)
	}

	if err := u.root.Rename(filepath.FromSlash(tmpName), filepath.FromSlash(rel)); err != nil {
		return File{}, fmt.Errorf("%w: %w", ErrUploadRootUnavailable, err)
	}

	committed = true

	file := File{
		ID:   id.String(),
		Name: name,
		Size: written,
		MIME: mimeType,
		Path: rel,
	}

	if u.cfg.ServePrefix != "" {
		file.URL = path.Join(u.cfg.ServePrefix, rel)
	}

	return file, nil
}

const mediaTypeOctetStream = "application/octet-stream"

// mediaType strips parameters and lowercases a media type.
func mediaType(value string) string {
	if i := strings.IndexByte(value, ';'); i >= 0 {
		value = value[:i]
	}

	return strings.ToLower(strings.TrimSpace(value))
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
