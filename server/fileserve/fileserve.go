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
 * @file fileserve.go
 * @package fileserve
 * @author Dr.NP <np@herewe.tech>
 * @since 12/04/2026
 */

// Package fileserve implements the stack-neutral static file and upload
// policy shared by server/http and server/fiber. It only depends on the
// standard library and never imports either server package, so both can use
// it without an import cycle.
package fileserve

import (
	"errors"
	"fmt"
	"strings"
)

const (
	// DefaultIndex is the file served for a directory request when no
	// index is configured.
	DefaultIndex = "index.html"
	// DefaultCacheControl asks caches to revalidate; a static deployment
	// that fingerprints asset names should override it.
	DefaultCacheControl = "no-cache"
	// DefaultDateLayout shards uploads by day. Set date_layout to an empty
	// string to keep every file in the upload root.
	DefaultDateLayout = "2006/01/02"
	// DefaultField is the multipart field name an upload reads.
	DefaultField = "file"
	// DefaultMaxFiles bounds a single upload request.
	DefaultMaxFiles = 1
	// DefaultMaxFileBytes is the per-file cap when body_limit says nothing.
	DefaultMaxFileBytes = 10 << 20
	// DefaultMaxTotalBytes is the request cap when body_limit says nothing.
	DefaultMaxTotalBytes = 32 << 20
	// DefaultServeCacheControl is used by the read-only mount an upload
	// configuration can create. Uploaded names contain a UUIDv7, so a
	// replaced file never reuses a URL.
	DefaultServeCacheControl = "public, max-age=86400"
	// DefaultFileMode and DefaultDirMode keep uploaded files readable by
	// the service group only.
	DefaultFileMode = 0o640
	// DefaultDirMode keeps upload directories private to the service
	// group.
	DefaultDirMode = 0o750
	// maxSniffBytes is the prefix http.DetectContentType inspects.
	maxSniffBytes = 512
)

var (
	// ErrPrefixInvalid reports a mount or upload prefix that cannot be
	// served safely.
	ErrPrefixInvalid = errors.New("fileserve: invalid prefix")
	// ErrDirMissing reports a configured directory that does not exist.
	ErrDirMissing = errors.New("fileserve: directory does not exist")
	// ErrDirNotDirectory reports a configured path that is not a directory.
	ErrDirNotDirectory = errors.New("fileserve: path is not a directory")
	// ErrConfigInvalid reports a configuration that fails validation.
	ErrConfigInvalid = errors.New("fileserve: invalid configuration")
	// ErrNotMounted reports a request path outside the mount prefix.
	ErrNotMounted = errors.New("fileserve: path outside the mount")
	// ErrUnsafePath reports a request path that cannot be resolved safely.
	ErrUnsafePath = errors.New("fileserve: unsafe path")
	// ErrHiddenPath reports a dotfile request while dotfiles are denied.
	ErrHiddenPath = errors.New("fileserve: hidden path denied")
	// ErrUploadTooLarge reports a file or request beyond its size cap.
	ErrUploadTooLarge = errors.New("fileserve: upload exceeds the size limit")
	// ErrUploadTypeRejected reports a file outside the extension or MIME
	// allow list.
	ErrUploadTypeRejected = errors.New("fileserve: upload type rejected")
	// ErrUploadFieldMissing reports a request without the configured field.
	ErrUploadFieldMissing = errors.New("fileserve: upload field missing")
	// ErrUploadBadName reports a filename that cannot be stored or shown.
	ErrUploadBadName = errors.New("fileserve: upload name rejected")
	// ErrUploadTooManyFiles reports a request beyond max_files.
	ErrUploadTooManyFiles = errors.New("fileserve: too many uploaded files")
	// ErrUploadRootUnavailable reports an upload directory that cannot be
	// opened.
	ErrUploadRootUnavailable = errors.New("fileserve: upload root unavailable")
)

// normalizePrefix validates p and removes trailing slashes. The returned
// prefix is either "/" or starts with "/" and has no trailing slash.
func normalizePrefix(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || !strings.HasPrefix(p, "/") {
		return "", ErrPrefixInvalid
	}

	for _, r := range p {
		// Control characters, backslashes and route metacharacters would
		// either smuggle a second path or change what the router matches.
		if r < 0x20 || r == 0x7f || r == '\\' {
			return "", ErrPrefixInvalid
		}
	}

	if strings.ContainsAny(p, "?#*:") {
		return "", ErrPrefixInvalid
	}

	for len(p) > 1 && strings.HasSuffix(p, "/") {
		p = p[:len(p)-1]
	}

	if p == "/" {
		return p, nil
	}

	for seg := range strings.SplitSeq(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", ErrPrefixInvalid
		}
	}

	return p, nil
}

// validField reports whether name is usable as a multipart field name.
func validField(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}

	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' {
			return false
		}
	}

	return true
}

// hasControl rejects strings that would make a header or a path ambiguous.
func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}

	return false
}

// ValidateMounts validates every static mount and the optional upload
// configuration, and rejects prefix collisions. The configuration is
// normalized in place; callers may keep using the same values.
func ValidateMounts(statics []*StaticConfig, upload *UploadConfig, bodyLimit int) error {
	prefixes := make(map[string]string, len(statics)+2)

	for _, mount := range statics {
		if mount == nil {
			return fmt.Errorf("%w: nil static mount", ErrConfigInvalid)
		}

		mount.Ensure()
		if err := mount.Validate(); err != nil {
			return fmt.Errorf("static mount %q: %w", mount.Prefix, err)
		}

		if _, ok := prefixes[mount.Prefix]; ok {
			return fmt.Errorf("%w: duplicate prefix %q", ErrConfigInvalid, mount.Prefix)
		}

		prefixes[mount.Prefix] = "static"
	}

	if upload == nil {
		return nil
	}

	upload.Ensure(bodyLimit)
	if err := upload.Validate(bodyLimit); err != nil {
		return fmt.Errorf("upload %q: %w", upload.Prefix, err)
	}

	if _, ok := prefixes[upload.Prefix]; ok {
		return fmt.Errorf("%w: prefix %q already serves files", ErrConfigInvalid, upload.Prefix)
	}

	prefixes[upload.Prefix] = "upload"

	if upload.ServePrefix != "" {
		if _, ok := prefixes[upload.ServePrefix]; ok {
			return fmt.Errorf("%w: prefix %q already serves files", ErrConfigInvalid, upload.ServePrefix)
		}

		prefixes[upload.ServePrefix] = "upload"
	}

	return nil
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
