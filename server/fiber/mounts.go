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
 * @file mounts.go
 * @package fiber
 * @author Dr.NP <np@herewe.tech>
 * @since 12/04/2026
 */

package fiber

import (
	"fmt"

	"github.com/go-sicky/sicky/server/fileserve"
)

// registerStatic registers the config-driven static mounts and the upload
// endpoint exactly once. The error is sticky: a configuration that failed
// validation will fail every later Start too.
func (srv *FiberServer) registerStatic() error {
	srv.registerOnce.Do(func() {
		srv.registerErr = srv.registerConfiguredMounts()
	})

	return srv.registerErr
}

func (srv *FiberServer) registerConfiguredMounts() error {
	cfg := srv.config
	if len(cfg.Static) == 0 && cfg.Upload == nil {
		return nil
	}

	if err := fileserve.ValidateMounts(cfg.Static, cfg.Upload, cfg.BodyLimit); err != nil {
		return err
	}

	for _, mount := range cfg.Static {
		handler, err := NewStatic(mount)
		if err != nil {
			return fmt.Errorf("static mount %q: %w", mount.Prefix, err)
		}

		srv.Handle(handler)
		srv.options.Logger.InfoContext(
			srv.ctx,
			"static mount registered",
			"server", srv.String(),
			"prefix", mount.Prefix,
			"dir", handler.Dir(),
			"index", mount.Index,
			"browse", mount.Browse,
			"spa", mount.SPA,
		)
	}

	if cfg.Upload == nil {
		return nil
	}

	upload, err := NewUpload(cfg.Upload, cfg.BodyLimit)
	if err != nil {
		return fmt.Errorf("upload %q: %w", cfg.Upload.Prefix, err)
	}

	srv.Handle(upload)
	srv.options.Logger.InfoContext(
		srv.ctx,
		"upload endpoint registered",
		"server", srv.String(),
		"prefix", cfg.Upload.Prefix,
		"dir", upload.Dir(),
		"max_files", cfg.Upload.MaxFiles,
		"max_file_bytes", cfg.Upload.MaxFileBytes,
		"max_total_bytes", cfg.Upload.MaxTotalBytes,
	)

	if len(cfg.Upload.AllowedExtensions) == 0 && len(cfg.Upload.AllowedMIMEPrefixes) == 0 {
		srv.options.Logger.WarnContext(
			srv.ctx,
			"upload type allow lists are empty, accepting any file type",
			"server", srv.String(),
			"prefix", cfg.Upload.Prefix,
		)
	}

	// The endpoint itself carries no authentication; saying so once at
	// startup is the only place an operator is guaranteed to look.
	srv.options.Logger.WarnContext(
		srv.ctx,
		"upload endpoint has no built-in authentication, place it behind an auth middleware or gateway",
		"server", srv.String(),
		"prefix", cfg.Upload.Prefix,
	)

	if cfg.Upload.ServePrefix == "" {
		return nil
	}

	readOnly, err := NewStatic(&fileserve.StaticConfig{
		Prefix:       cfg.Upload.ServePrefix,
		Dir:          cfg.Upload.Dir,
		CacheControl: cfg.Upload.ServeCacheControl,
		Untrusted:    true,
	})
	if err != nil {
		return fmt.Errorf("upload serve mount %q: %w", cfg.Upload.ServePrefix, err)
	}

	srv.Handle(readOnly)
	srv.options.Logger.InfoContext(
		srv.ctx,
		"upload serve mount registered",
		"server", srv.String(),
		"prefix", cfg.Upload.ServePrefix,
		"dir", readOnly.Dir(),
	)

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
