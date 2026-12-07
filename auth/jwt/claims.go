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
 * @file claims.go
 * @package jwt
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package jwt

import (
	"context"
	"maps"
	"slices"
	"strings"

	jwtlib "github.com/golang-jwt/jwt/v5"
)

// Principal is the authenticated identity extracted from a token.
type Principal struct {
	Subject  string         `json:"subject"`
	Issuer   string         `json:"issuer,omitempty"`
	Audience []string       `json:"audience,omitempty"`
	Scopes   []string       `json:"scopes,omitempty"`
	Roles    []string       `json:"roles,omitempty"`
	Claims   map[string]any `json:"claims,omitempty"`
}

// HasScope reports whether scope is present.
func (p *Principal) HasScope(scope string) bool {
	return p != nil && slices.Contains(p.Scopes, scope)
}

// HasRole reports whether role is present.
func (p *Principal) HasRole(role string) bool {
	return p != nil && slices.Contains(p.Roles, role)
}

// HasAnyScope reports whether at least one requested scope is present.
func (p *Principal) HasAnyScope(scopes ...string) bool {
	if p == nil {
		return false
	}

	return slices.ContainsFunc(scopes, p.HasScope)
}

func principalFromClaims(claims jwtlib.MapClaims) *Principal {
	p := &Principal{Claims: make(map[string]any, len(claims))}

	maps.Copy(p.Claims, claims)

	if value, ok := claims["sub"].(string); ok {
		p.Subject = value
	}

	if value, ok := claims["iss"].(string); ok {
		p.Issuer = value
	}

	p.Audience = stringSlice(claims["aud"])
	p.Scopes = unique(append(stringSlice(claims["scp"]), strings.Fields(stringValue(claims["scope"]))...))
	p.Roles = unique(append(stringSlice(claims["roles"]), stringValue(claims["role"])))

	return p
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}

	if s, ok := value.(string); ok {
		return s
	}

	return ""
}

func stringSlice(value any) []string {
	switch typed := value.(type) {
	case string:
		return []string{typed}
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}

		return out
	default:
		return nil
	}
}

func unique(values []string) []string {
	out := make([]string, 0, len(values))

	for _, value := range values {
		if value == "" || slices.Contains(out, value) {
			continue
		}

		out = append(out, value)
	}

	return out
}

type principalContextKey struct{}

// WithPrincipal stores p in ctx.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFromContext returns the authenticated principal.
func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(principalContextKey{}).(*Principal)

	return p, ok
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
