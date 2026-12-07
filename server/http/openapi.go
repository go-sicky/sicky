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
 * @file openapi.go
 * @package http
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package http

import (
	"bytes"
	"io"
	"net/http"

	"github.com/uptrace/bunrouter"

	sickyopenapi "github.com/go-sicky/sicky/openapi"
)

// maxOpenAPIBodyBytes bounds the body the validator buffers. The body is
// fully read to validate it and then restored for the handler; an endpoint
// larger than this needs its own validation instead of the middleware.
const maxOpenAPIBodyBytes = 4 << 20

// NewOpenAPIValidator validates registered request bodies before the handler
// runs. The operation is resolved from the matched route pattern and the
// request method, so the registry paths must use bunrouter's pattern syntax
// (/widgets/:id). Unregistered routes and operations without a request body
// pass through untouched.
//
// Only a generic message reaches the client; the validation detail is
// discarded rather than reflected into the response.
func NewOpenAPIValidator(reg *sickyopenapi.Registry) bunrouter.MiddlewareFunc {
	return func(next bunrouter.HandlerFunc) bunrouter.HandlerFunc {
		return func(w http.ResponseWriter, req bunrouter.Request) error {
			if reg == nil {
				return next(w, req)
			}

			op, ok := reg.Lookup(req.Method, req.Route())
			if !ok || op.RequestBody == nil {
				return next(w, req)
			}

			if req.Body == nil {
				req.Body = http.NoBody
			}

			raw, err := io.ReadAll(io.LimitReader(req.Body, maxOpenAPIBodyBytes+1))
			if err != nil {
				writeOpenAPIError(w, http.StatusBadRequest, `{"error":"invalid request body"}`)

				return nil //nolint:nilerr // the error response is already written
			}

			if len(raw) > maxOpenAPIBodyBytes {
				writeOpenAPIError(w, http.StatusRequestEntityTooLarge, `{"error":"request body too large"}`)

				return nil
			}

			// The handler owns the body again; it must see the same bytes the
			// validator inspected.
			req.Body = io.NopCloser(bytes.NewReader(raw))

			if _, err := sickyopenapi.ValidateBody(op, raw); err != nil {
				writeOpenAPIError(w, http.StatusBadRequest, `{"error":"invalid request body"}`)

				return nil //nolint:nilerr // the error response is already written
			}

			return next(w, req)
		}
	}
}

// writeOpenAPIError writes a pre-encoded JSON error response.
func writeOpenAPIError(w http.ResponseWriter, status int, payload string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, payload)
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
