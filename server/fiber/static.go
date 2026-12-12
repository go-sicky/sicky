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
 * @package fiber
 * @author Dr.NP <np@herewe.tech>
 * @since 12/04/2026
 */

package fiber

import (
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"

	"github.com/go-sicky/sicky/metrics"
	"github.com/go-sicky/sicky/server/fileserve"
	"github.com/go-sicky/sicky/utils"
)

const (
	notFoundBody     = "404 page not found\n"
	methodNotAllowed = "405 method not allowed"
)

// fileRequestKey carries the resolved mount path from handle to the
// fasthttp file server for the duration of one request.
type fileRequestKey struct{}

// invalidFilePath is what PathRewrite returns when the per-request path is
// missing. It names a file no mount can contain, so a bug cannot serve one.
const invalidFilePath = "/__sicky_static_invalid__"

// StaticHandler serves one configured directory.
//
// The mount is middleware - that is how fiber serves files - but it is
// wrapped in a Handler so the server controls registration order and runs
// it after every business route. The path policy (traversal, dotfiles,
// symlinks, index, browse, SPA) is fileserve's, and this handler passes the
// file server an already-resolved file path: fiber's own static middleware
// appends a trailing slash for non-strict routing, which fasthttp 1.82
// treats as a directory-only request and answers 404 for every file.
type StaticHandler struct {
	mount *fileserve.Mount
	name  string
	files fasthttp.RequestHandler
}

// NewStatic validates cfg and opens its root.
func NewStatic(cfg *fileserve.StaticConfig) (*StaticHandler, error) {
	mount, err := fileserve.NewMount(cfg)
	if err != nil {
		return nil, err
	}

	h := &StaticHandler{
		mount: mount,
		name:  "static:" + mount.Prefix(),
	}
	h.files = h.newFileHandler()

	return h, nil
}

// newFileHandler builds the fasthttp file server used for a resolved file.
// It never sees a directory or a request path: handle resolves the mount
// path, so index, redirect and SPA behavior stay in this package and the
// fileserve policy is the only path validation.
func (h *StaticHandler) newFileHandler() fasthttp.RequestHandler {
	cfg := h.mount.Config()

	files := &fasthttp.FS{
		Root:               "",
		FS:                 h.mount.FS(),
		AllowEmptyRoot:     true,
		AcceptByteRange:    cfg.ByteRange == nil || *cfg.ByteRange,
		SkipCache:          true,
		KeepHeadersOnError: true,
		PathRewrite: func(ctx *fasthttp.RequestCtx) []byte {
			rel, ok := ctx.UserValue(fileRequestKey{}).([]byte)
			if !ok {
				return []byte(invalidFilePath)
			}

			return rel
		},
	}

	return files.NewRequestHandler()
}

// Name returns the handler name.
func (h *StaticHandler) Name() string {
	return h.name
}

// Type returns the handler type.
func (h *StaticHandler) Type() string {
	return serverName
}

// Register mounts the handler.
func (h *StaticHandler) Register(app *fiber.App) {
	app.Use(h.mount.Prefix(), h.handle)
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

// handle resolves the mount path and serves a file, the shared listing, the
// SPA fallback or a 404. Every path decision is fileserve's; the file
// server only opens the file this handler names.
func (h *StaticHandler) handle(c fiber.Ctx) error {
	cfg := h.mount.Config()

	c.Set(fiber.HeaderXContentTypeOptions, "nosniff")

	if c.Method() != fiber.MethodGet && c.Method() != fiber.MethodHead {
		return c.Status(fiber.StatusMethodNotAllowed).SendString(methodNotAllowed)
	}

	rel, err := h.mount.Resolve(c.Path())
	if err != nil || h.mount.IsSymlink(rel) {
		return h.plainNotFound(c)
	}

	info, err := h.mount.Stat(rel)
	if err != nil {
		return h.notFound(c)
	}

	if info.IsDir() {
		if !strings.HasSuffix(c.Path(), "/") {
			target := c.Path() + "/"
			if query := string(c.Request().URI().QueryString()); query != "" {
				target += "?" + query
			}

			return c.Redirect().Status(fiber.StatusMovedPermanently).To(target)
		}

		indexRel, indexInfo := h.indexFile(rel)
		if indexRel == "" {
			if cfg.Browse {
				return h.browse(c, rel)
			}

			return h.notFound(c)
		}

		rel, info = indexRel, indexInfo
	}

	if !info.Mode().IsRegular() {
		return h.notFound(c)
	}

	return h.serveFile(c, rel, info)
}

// serveFile stamps the response headers and lets fasthttp's file server
// stream the file, including If-Modified-Since and byte ranges.
func (h *StaticHandler) serveFile(c fiber.Ctx, rel string, info fs.FileInfo) error {
	cfg := h.mount.Config()

	tag := fileserve.ETag(info)
	c.Set(fiber.HeaderETag, tag)

	if cfg.CacheControl != "" {
		c.Set(fiber.HeaderCacheControl, cfg.CacheControl)
	}

	if cfg.Untrusted {
		c.Set(fiber.HeaderContentSecurityPolicy, "sandbox")
		if !fileserve.InlineSafe(path.Base(rel)) {
			c.Set(fiber.HeaderContentDisposition, "attachment")
		}
	}

	if h.notModified(c, info, tag) {
		c.Set(fiber.HeaderLastModified, info.ModTime().UTC().Format(http.TimeFormat))

		c.Status(fiber.StatusNotModified)

		return nil
	}

	// The conditional headers were evaluated above; removing them keeps the
	// file server from applying If-Modified-Since a second time (fasthttp
	// ignores If-None-Match unless it generated the ETag itself).
	c.Request().Header.Del(fiber.HeaderIfNoneMatch)
	c.Request().Header.Del(fiber.HeaderIfModifiedSince)

	ctx := c.RequestCtx()
	ctx.SetUserValue(fileRequestKey{}, []byte(rel))

	h.files(ctx)

	ctx.RemoveUserValue(fileRequestKey{})

	return nil
}

// notModified mirrors http.ServeContent's precondition rules: If-None-Match
// takes precedence, weak comparison is used for the ETag, and the
// If-Modified-Since comparison truncates the file time to whole seconds.
func (h *StaticHandler) notModified(c fiber.Ctx, info fs.FileInfo, tag string) bool {
	if inm := c.Get(fiber.HeaderIfNoneMatch); inm != "" {
		return fileserve.ETagMatches(inm, tag)
	}

	ims := c.Get(fiber.HeaderIfModifiedSince)
	if ims == "" {
		return false
	}

	t, err := http.ParseTime(ims)
	if err != nil {
		return false
	}

	return !info.ModTime().Truncate(time.Second).After(t)
}

// indexFile returns the first configured index that exists in rel.
func (h *StaticHandler) indexFile(rel string) (string, fs.FileInfo) {
	for _, name := range h.mount.Config().Index {
		candidate := path.Join(rel, name)

		if info, err := h.mount.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, info
		}
	}

	return "", nil
}

// browse writes the shared listing.
func (h *StaticHandler) browse(c fiber.Ctx, rel string) error {
	entries, err := h.mount.ReadDir(rel)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("internal server error")
	}

	cfg := h.mount.Config()

	c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
	c.Set(fiber.HeaderCacheControl, cfg.CacheControl)

	return c.Status(fiber.StatusOK).Send(fileserve.BrowseHTML(c.Path(), rel, entries, cfg.Dotfiles))
}

// plainNotFound is the 404 for a path the mount refuses outright, with no
// SPA fallback: a hidden or traversal-shaped path must never receive the
// application shell.
func (h *StaticHandler) plainNotFound(c fiber.Ctx) error {
	c.Response().Header.Del(fiber.HeaderETag)
	c.Set(fiber.HeaderContentType, fiber.MIMETextPlainCharsetUTF8)
	c.Set(fiber.HeaderXContentTypeOptions, "nosniff")

	return c.Status(fiber.StatusNotFound).SendString(notFoundBody)
}

// notFound serves the SPA index for a browser navigation and a plain 404
// otherwise. fiber's default 404 body would be the only stack-specific
// difference in the parity table.
func (h *StaticHandler) notFound(c fiber.Ctx) error {
	cfg := h.mount.Config()

	// A 404 must never advertise a validator for a file it did not serve.
	c.Response().Header.Del(fiber.HeaderETag)

	if cfg.SPA &&
		path.Ext(c.Path()) == "" &&
		strings.Contains(strings.ToLower(c.Get(fiber.HeaderAccept)), "text/html") {
		data, _, err := h.mount.SPAIndex()
		if err == nil {
			c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
			c.Set(fiber.HeaderCacheControl, "no-cache")

			return c.Status(fiber.StatusOK).Send(data)
		}
	}

	c.Set(fiber.HeaderContentType, fiber.MIMETextPlainCharsetUTF8)
	c.Set(fiber.HeaderXContentTypeOptions, "nosniff")

	return c.Status(fiber.StatusNotFound).SendString(notFoundBody)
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
func (h *UploadHandler) Register(app *fiber.App) {
	app.Post(h.uploader.Config().Prefix, h.post)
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

func (h *UploadHandler) post(c fiber.Ctx) error {
	start := time.Now()

	result, err := h.receive(c)
	if err != nil {
		status, label, message := uploadError(err)

		metrics.ObserveUpload(serverName, label, 0, time.Since(start))

		env := utils.WrapHTTPResponse(nil).
			SetCode(status).
			SetStatus(status).
			SetMessage(message)

		return c.Status(status).JSON(env)
	}

	metrics.ObserveUpload(serverName, "ok", result.total, time.Since(start))

	return c.JSON(utils.WrapHTTPResponse(result.result))
}

type receivedUpload struct {
	result *fileserve.UploadResult
	total  int64
}

func (h *UploadHandler) receive(c fiber.Ctx) (*receivedUpload, error) {
	cfg := h.uploader.Config()
	req := c.Request()

	// fasthttp buffers the request body (bounded by BodyLimit), so the
	// multipart form is parsed from it; parts above the in-memory
	// threshold spill to temporary files that RemoveMultipartFormFiles
	// releases.
	form, err := req.MultipartForm()
	if err != nil {
		if errors.Is(err, fasthttp.ErrNoMultipartForm) {
			return nil, errNotMultipart
		}

		return nil, err
	}

	defer req.RemoveMultipartFormFiles()

	headers := form.File[cfg.Field]
	if len(headers) == 0 {
		return nil, fileserve.ErrUploadFieldMissing
	}

	if len(headers) > cfg.MaxFiles {
		return nil, fileserve.ErrUploadTooManyFiles
	}

	var (
		files []fileserve.File
		total int64
	)

	// rollback removes the files already stored by this request when a
	// later part is rejected; a failed request must not leave orphans.
	rollback := func() {
		for _, file := range files {
			_ = h.uploader.Remove(file.Path)
		}
	}

	for _, header := range headers {
		part, err := header.Open()
		if err != nil {
			rollback()

			return nil, err
		}

		remaining := cfg.MaxTotalBytes - total
		if remaining <= 0 {
			_ = part.Close()
			rollback()

			return nil, fileserve.ErrUploadTooLarge
		}

		limit := min(cfg.MaxFileBytes, remaining)

		file, err := h.uploader.Save(
			c.Context(),
			header.Filename,
			header.Header.Get("Content-Type"),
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
	case errors.Is(err, fileserve.ErrUploadTooLarge), errors.As(err, &maxBytes):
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
