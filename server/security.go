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
 * @package server
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package server

import (
	"errors"
	"fmt"
	"strings"
)

// SecurityHeadersConfig enables the opt-in security-header middleware on the
// two HTTP stacks. A nil block leaves the server untouched, so existing
// projects keep their exact response headers until they opt in.
//
// HSTSMaxAge is in seconds; zero selects the default and -1 disables HSTS.
// HSTS is emitted only on a TLS request, never on plaintext.
type SecurityHeadersConfig struct {
	HSTSMaxAge            int    `json:"hsts_max_age"            mapstructure:"hsts_max_age"            yaml:"hsts_max_age"`
	HSTSIncludeSubDomains bool   `json:"hsts_include_subdomains" mapstructure:"hsts_include_subdomains" yaml:"hsts_include_subdomains"`
	FrameOptions          string `json:"frame_options"           mapstructure:"frame_options"           yaml:"frame_options"`
	ContentSecurityPolicy string `json:"content_security_policy" mapstructure:"content_security_policy" yaml:"content_security_policy"`
	ReferrerPolicy        string `json:"referrer_policy"         mapstructure:"referrer_policy"         yaml:"referrer_policy"`
	PermissionsPolicy     string `json:"permissions_policy"      mapstructure:"permissions_policy"      yaml:"permissions_policy"`
}

const (
	// DefaultHSTSMaxAge is one year.
	DefaultHSTSMaxAge = 31536000
	// DefaultFrameOptions is the conservative clickjacking default.
	DefaultFrameOptions = "DENY"
	// DefaultReferrerPolicy avoids leaking full URLs cross-origin.
	DefaultReferrerPolicy = "no-referrer"
	// DefaultPermissionsPolicy disables the common device permissions.
	DefaultPermissionsPolicy = "geolocation=(), microphone=(), camera=()"
	// maxSecurityHeaderValue bounds a configured header value.
	maxSecurityHeaderValue = 4096
)

// DefaultSecurityHeadersConfig returns the opt-in defaults.
func DefaultSecurityHeadersConfig() *SecurityHeadersConfig {
	return &SecurityHeadersConfig{
		HSTSMaxAge:        DefaultHSTSMaxAge,
		FrameOptions:      DefaultFrameOptions,
		ReferrerPolicy:    DefaultReferrerPolicy,
		PermissionsPolicy: DefaultPermissionsPolicy,
	}
}

// Ensure fills defaults for a present block. A nil block stays nil: presence
// is the opt-in signal.
func (c *SecurityHeadersConfig) Ensure() *SecurityHeadersConfig {
	if c == nil {
		return nil
	}

	if c.HSTSMaxAge == 0 {
		c.HSTSMaxAge = DefaultHSTSMaxAge
	}

	if c.FrameOptions == "" {
		c.FrameOptions = DefaultFrameOptions
	}

	if c.ReferrerPolicy == "" {
		c.ReferrerPolicy = DefaultReferrerPolicy
	}

	if c.PermissionsPolicy == "" {
		c.PermissionsPolicy = DefaultPermissionsPolicy
	}

	return c
}

// Validate rejects values that would corrupt a response header.
func (c *SecurityHeadersConfig) Validate() error {
	if c == nil {
		return nil
	}

	if c.HSTSMaxAge < -1 {
		return errors.New("security headers: hsts_max_age must be -1 or non-negative")
	}

	for name, value := range map[string]string{
		"frame_options":           c.FrameOptions,
		"content_security_policy": c.ContentSecurityPolicy,
		"referrer_policy":         c.ReferrerPolicy,
		"permissions_policy":      c.PermissionsPolicy,
	} {
		if len(value) > maxSecurityHeaderValue || strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("security headers: invalid %s", name)
		}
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
