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
 * @package fiber
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package fiber

import (
	"github.com/gofiber/fiber/v3"

	sickyopenapi "github.com/go-sicky/sicky/openapi"
)

// NewOpenAPIValidator validates registered request bodies before the handler
// runs. The operation is resolved from the endpoint route pattern and the
// request method, so the registry paths must use fiber's route syntax
// (/widgets/:id). Unregistered routes and operations without a request body
// pass through untouched.
//
// Mount it with app.Use before registering handlers. Only a generic message
// reaches the client; validation detail is not echoed.
func NewOpenAPIValidator(reg *sickyopenapi.Registry) fiber.Handler {
	return func(c fiber.Ctx) error {
		if reg == nil {
			return c.Next()
		}

		op, ok := reg.Lookup(c.Method(), openAPIRoutePath(c))
		if !ok || op.RequestBody == nil {
			return c.Next()
		}

		if _, err := sickyopenapi.ValidateBody(op, c.Body()); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid request body"})
		}

		return c.Next()
	}
}

// openAPIRoutePath returns the registered endpoint pattern. Route reports the
// middleware itself while a Use handler runs, so Endpoint is preferred; Route
// is the fallback for a validator mounted directly on a route.
func openAPIRoutePath(c fiber.Ctx) string {
	if endpoint := c.Endpoint(); endpoint != nil {
		return endpoint.Path
	}

	if route := c.Route(); route != nil {
		return route.Path
	}

	return ""
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
