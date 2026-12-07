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
 * @package http
 * @author Dr.NP <np@herewe.tech>
 * @since 12/04/2026
 */

package http

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/uptrace/bunrouter"

	"github.com/go-sicky/sicky/metrics"
	"github.com/go-sicky/sicky/server/fileserve"
	"github.com/go-sicky/sicky/utils"
)

// StaticHandler serves one configured directory through bunrouter.
//
// The mount is registered as two routes (the prefix itself and
// prefix/*path) for GET and HEAD. bunrouter's tree matches a static
// segment before a wildcard, so a business route under another prefix is
// never shadowed regardless of registration order.
type StaticHandler struct {
	mount *fileserve.Mount
	name  string
}

// NewStatic validates cfg and opens its root.
func NewStatic(cfg *fileserve.StaticConfig) (*StaticHandler, error) {
	mount, err := fileserve.NewMount(cfg)
	if err != nil {
		return nil, err
	}

	return &StaticHandler{
		mount: mount,
		name:  "static:" + mount.Prefix(),
	}, nil
}

// Name returns the handler name.
func (h *StaticHandler) Name() string {
	return h.name
}

// Type returns the handler type.
func (h *StaticHandler) Type() string {
	return serverName
}

// Register registers the mount routes. A single wildcard route covers the
// mount point itself as well: bunrouter stores the wildcard handler on the
// parent node, so "/assets" and "/assets/x" both match "/assets/*path".
func (h *StaticHandler) Register(router *bunrouter.Router) {
	prefix := h.mount.Prefix()

	pattern := prefix + "/*path"
	if prefix == "/" {
		pattern = "/*path"
	}

	router.GET(pattern, h.handle)
	router.HEAD(pattern, h.handle)
}

// Close releases the mount root. A server-owned mount is kept for the life
// of the process; this exists for callers that create their own handler.
func (h *StaticHandler) Close() error {
	return h.mount.Close()
}

// Dir returns the absolute served directory, or "" for an fs.FS mount.
func (h *StaticHandler) Dir() string {
	return h.mount.Dir()
}

// handle serves one request and never returns an error: the response is
// already written, and the framework error middleware would replace a plain
// static 404 with a JSON envelope.
func (h *StaticHandler) handle(w http.ResponseWriter, req bunrouter.Request) error {
	r := req.Request

	w.Header().Set("X-Content-Type-Options", "nosniff")

	rel, err := h.mount.Resolve(r.URL.Path)
	if err != nil {
		h.plainNotFound(w, r)

		//nolint:nilerr // the 404 response is already written; returning the error would let the envelope middleware replace it
		return nil
	}

	if h.mount.IsSymlink(rel) {
		h.plainNotFound(w, r)

		return nil
	}

	info, err := h.mount.Stat(rel)
	if err != nil {
		h.notFound(w, r)

		//nolint:nilerr // the 404/SPA response is already written
		return nil
	}

	if info.IsDir() {
		if !strings.HasSuffix(r.URL.Path, "/") {
			h.redirectDir(w, r)

			return nil
		}

		for _, index := range h.mount.Config().Index {
			name := path.Join(rel, index)

			if fi, err := h.mount.Stat(name); err == nil && fi.Mode().IsRegular() {
				h.serveFile(w, r, name, fi, index)

				return nil
			}
		}

		if h.mount.Config().Browse {
			h.browse(w, r, rel)

			return nil
		}

		h.notFound(w, r)

		return nil
	}

	if !info.Mode().IsRegular() {
		h.notFound(w, r)

		return nil
	}

	h.serveFile(w, r, rel, info, path.Base(rel))

	return nil
}

// serveFile writes one file through http.ServeContent, which owns range,
// If-Modified-Since and If-None-Match handling.
func (h *StaticHandler) serveFile(
	w http.ResponseWriter,
	r *http.Request,
	rel string,
	info fs.FileInfo,
	name string,
) {
	cfg := h.mount.Config()

	f, err := h.mount.Open(rel)
	if err != nil {
		h.plainNotFound(w, r)

		return
	}

	defer func() {
		_ = f.Close()
	}()

	w.Header().Set("ETag", fileserve.ETag(info))
	if cfg.CacheControl != "" {
		w.Header().Set("Cache-Control", cfg.CacheControl)
	}

	if cfg.Untrusted {
		w.Header().Set("Content-Security-Policy", "sandbox")
		if !fileserve.InlineSafe(name) {
			w.Header().Set("Content-Disposition", "attachment")
		}
	}

	body, ok := f.(io.ReadSeeker)
	if !ok {
		// embed.FS files are not seekers; ServeContent needs one, so the
		// file is buffered. Directory mounts (os.Root) never take this
		// path.
		data, err := io.ReadAll(f)
		if err != nil {
			http.Error(w, "internal server error", http.StatusInternalServerError)

			return
		}

		body = bytes.NewReader(data)
	}

	req := r
	writer := w
	if cfg.ByteRange != nil && !*cfg.ByteRange {
		// ServeContent reads the Range header directly; a shallow copy
		// with the header removed is the documented opt-out.
		clone := *r
		clone.Header = r.Header.Clone()
		clone.Header.Del("Range")
		req = &clone
		writer = noRangeWriter{w}
	}

	http.ServeContent(writer, req, name, info.ModTime(), body)
}

// noRangeWriter removes Accept-Ranges at header-write time.
// http.ServeContent always advertises byte ranges, so byte_range: false has
// no other way to keep the promise that Range is ignored.
type noRangeWriter struct {
	http.ResponseWriter
}

func (w noRangeWriter) WriteHeader(code int) {
	w.Header().Del("Accept-Ranges")
	w.ResponseWriter.WriteHeader(code)
}

func (w noRangeWriter) Write(p []byte) (int, error) {
	w.Header().Del("Accept-Ranges")

	return w.ResponseWriter.Write(p)
}

// notFound writes the plain 404 body, or the SPA index when the request
// looks like a browser navigation.
func (h *StaticHandler) notFound(w http.ResponseWriter, r *http.Request) {
	if h.spaFallback(w, r) {
		return
	}

	h.plainNotFound(w, r)
}

// plainNotFound is the 404 for a path the mount refuses outright, with no
// SPA fallback: a hidden, traversal-shaped or unreadable path must never
// receive the application shell.
func (h *StaticHandler) plainNotFound(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Del("ETag")
	w.Header().Del("Cache-Control")
	http.NotFound(w, r)
}

func (h *StaticHandler) spaFallback(w http.ResponseWriter, r *http.Request) bool {
	cfg := h.mount.Config()
	if !cfg.SPA || path.Ext(r.URL.Path) != "" {
		return false
	}

	if !strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html") {
		return false
	}

	data, _, err := h.mount.SPAIndex()
	if err != nil {
		return false
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)

	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}

	return true
}

func (h *StaticHandler) redirectDir(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Path + "/"
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}

	//nolint:gosec // target is the request path plus a trailing slash; no scheme or host is introduced
	http.Redirect(w, r, target, http.StatusMovedPermanently)
}

// browse renders a minimal, escaped directory listing.
func (h *StaticHandler) browse(w http.ResponseWriter, r *http.Request, rel string) {
	entries, err := h.mount.ReadDir(rel)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)

		return
	}

	body := fileserve.BrowseHTML(r.URL.Path, rel, entries, h.mount.Config().Dotfiles)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", h.mount.Config().CacheControl)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)

	if r.Method != http.MethodHead {
		//nolint:gosec // BrowseHTML html-escapes every label and URL segment
		_, _ = w.Write(body)
	}
}

/* {{{ [Upload]. */

// UploadHandler stores multipart uploads below one directory.
type UploadHandler struct {
	uploader *fileserve.Uploader
	name     string
}

// NewUpload validates cfg and opens its directory.
func NewUpload(cfg *fileserve.UploadConfig, bodyLimit int) (*UploadHandler, error) {
	uploader, err := fileserve.NewUploader(cfg, bodyLimit)
	if err != nil {
		return nil, err
	}

	return &UploadHandler{
		uploader: uploader,
		name:     "upload:" + uploader.Config().Prefix,
	}, nil
}

// Name returns the handler name.
func (h *UploadHandler) Name() string {
	return h.name
}

// Type returns the handler type.
func (h *UploadHandler) Type() string {
	return serverName
}

// Register registers the upload route.
func (h *UploadHandler) Register(router *bunrouter.Router) {
	router.POST(h.uploader.Config().Prefix, h.post)
}

// Close releases the upload root.
func (h *UploadHandler) Close() error {
	return h.uploader.Close()
}

// Dir returns the absolute upload directory.
func (h *UploadHandler) Dir() string {
	return h.uploader.Dir()
}

// Config returns the normalized upload configuration.
func (h *UploadHandler) Config() *fileserve.UploadConfig {
	return h.uploader.Config()
}

func (h *UploadHandler) post(w http.ResponseWriter, req bunrouter.Request) error {
	start := time.Now()

	result, err := h.receive(req.Request)
	if err != nil {
		status, label, message := uploadError(err)

		metrics.ObserveUpload(serverName, label, 0, time.Since(start))

		env := utils.WrapHTTPResponse(nil).
			SetCode(status).
			SetStatus(status).
			SetMessage(message)
		_ = utils.BunAutoFormatWithStatus(w, status, req, env)

		return nil
	}

	metrics.ObserveUpload(serverName, "ok", result.total, time.Since(start))
	_ = utils.BunAutoFormatWithStatus(w, http.StatusOK, req, utils.WrapHTTPResponse(result.result))

	return nil
}

type receivedUpload struct {
	result *fileserve.UploadResult
	total  int64
}

func (h *UploadHandler) receive(r *http.Request) (*receivedUpload, error) {
	cfg := h.uploader.Config()

	mr, err := r.MultipartReader()
	if err != nil {
		return nil, errNotMultipart
	}

	var (
		files []fileserve.File
		total int64
		count int
	)

	// rollback removes the files already stored by this request when a
	// later part is rejected; a failed request must not leave orphans.
	rollback := func() {
		for _, file := range files {
			_ = h.uploader.Remove(file.Path)
		}
	}

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			rollback()

			return nil, err
		}

		if part.FormName() != cfg.Field {
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()

			continue
		}

		count++
		if count > cfg.MaxFiles {
			_ = part.Close()
			rollback()

			return nil, fileserve.ErrUploadTooManyFiles
		}

		remaining := cfg.MaxTotalBytes - total
		if remaining <= 0 {
			_ = part.Close()
			rollback()

			return nil, fileserve.ErrUploadTooLarge
		}

		limit := min(cfg.MaxFileBytes, remaining)

		file, err := h.uploader.Save(
			r.Context(),
			part.FileName(),
			part.Header.Get("Content-Type"),
			part,
			limit,
		)
		_ = part.Close()

		if err != nil {
			rollback()

			return nil, err
		}

		total += file.Size
		files = append(files, file)
	}

	if len(files) == 0 {
		return nil, fileserve.ErrUploadFieldMissing
	}

	return &receivedUpload{
		result: &fileserve.UploadResult{Files: files},
		total:  total,
	}, nil
}

// errNotMultipart reports a body that is not a multipart request.
var errNotMultipart = errors.New("request is not multipart/form-data")

// uploadError maps an internal error to a status, a metric label and a
// client-safe message.
func uploadError(err error) (status int, label, message string) {
	var maxBytes *http.MaxBytesError

	switch {
	case errors.Is(err, fileserve.ErrUploadTooLarge),
		errors.Is(err, multipart.ErrMessageTooLarge),
		errors.As(err, &maxBytes):
		return http.StatusRequestEntityTooLarge, "too_large", "upload exceeds the size limit"
	case errors.Is(err, fileserve.ErrUploadTypeRejected):
		return http.StatusUnsupportedMediaType, "type_rejected", "upload type rejected"
	case errors.Is(err, fileserve.ErrUploadBadName),
		errors.Is(err, fileserve.ErrUploadFieldMissing),
		errors.Is(err, fileserve.ErrUploadTooManyFiles),
		errors.Is(err, errNotMultipart):
		return http.StatusBadRequest, "bad_request", "invalid upload request"
	default:
		return http.StatusInternalServerError, "io_error", "internal server error"
	}
}

/* }}} */

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
