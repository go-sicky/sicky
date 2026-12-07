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
 * @file security.go
 * @package fiber
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package fiber

import (
	"strconv"

	"github.com/gofiber/fiber/v3"

	"github.com/go-sicky/sicky/server"
)

// NewSecurityHeadersMiddleware applies the opt-in security headers. A nil
// config is a pass-through, so existing projects keep their response headers.
func NewSecurityHeadersMiddleware(cfg *server.SecurityHeadersConfig) fiber.Handler {
	if cfg == nil {
		return func(c fiber.Ctx) error {
			return c.Next()
		}
	}

	return func(c fiber.Ctx) error {
		c.Set(fiber.HeaderXContentTypeOptions, "nosniff")

		if cfg.FrameOptions != "" {
			c.Set(fiber.HeaderXFrameOptions, cfg.FrameOptions)
		}

		if cfg.ContentSecurityPolicy != "" {
			c.Set(fiber.HeaderContentSecurityPolicy, cfg.ContentSecurityPolicy)
		}

		if cfg.ReferrerPolicy != "" {
			c.Set(fiber.HeaderReferrerPolicy, cfg.ReferrerPolicy)
		}

		if cfg.PermissionsPolicy != "" {
			c.Set(fiber.HeaderPermissionsPolicy, cfg.PermissionsPolicy)
		}

		if c.Protocol() == "https" && cfg.HSTSMaxAge > 0 {
			value := "max-age=" + strconv.Itoa(cfg.HSTSMaxAge)
			if cfg.HSTSIncludeSubDomains {
				value += "; includeSubDomains"
			}

			c.Set(fiber.HeaderStrictTransportSecurity, value)
		}

		return c.Next()
	}
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
