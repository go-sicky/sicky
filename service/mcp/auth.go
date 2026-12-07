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
 * @file auth.go
 * @package mcp
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package mcp

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"net"
	"net/http"
	"strings"

	"github.com/go-sicky/sicky/auth/jwt"
	"github.com/go-sicky/sicky/utils"
)

const (
	// guardMsgUnauthorized is the body for a failed bearer check. It says
	// nothing about the expected token.
	guardMsgUnauthorized = "unauthorized"

	// guardMsgForbidden is the body for an access denial. It deliberately
	// says nothing about which host/peer/origin rule failed.
	guardMsgForbidden = "forbidden"

	// guardSchemeHTTPS is the forwarded/plain scheme marker used by the
	// origin comparison.
	guardSchemeHTTPS = "https"
)

// HTTPGuardConfig is the access policy for the Streamable HTTP transport. It
// reproduces the rules the hand-written transport enforced before the
// official SDK took over:
//
//   - With an Authenticator, only a valid `Authorization: Bearer <JWT>` is
//     accepted, and the verified Principal is injected into the request
//     context (jwt.WithPrincipal) so a tool handler can read it. The static
//     Token is not consulted: JWT wins, and a deployment cannot fall back to a
//     long-lived shared secret by leaving both set.
//   - With a token and no Authenticator, only `Authorization: Bearer <token>`
//     is accepted. A valid token always wins, even from a remote peer and an
//     unexpected Host.
//   - With neither, the peer must be loopback, the Host header must name
//     loopback, the bound address or an explicitly allowed host (a rebound
//     hostname always connects to loopback, so the Host header is what tells
//     the two apart), and a browser Origin must match the request (a
//     cross-site POST is the CSRF shape).
//
// An empty HTTPGuardConfig disables the guard entirely.
type HTTPGuardConfig struct {
	// Authenticator, when set, requires a valid JWT in the Authorization
	// header. It takes precedence over Token, which is then ignored.
	Authenticator *jwt.Authenticator
	// Token, when set, must be presented as `Authorization: Bearer <token>`.
	Token string
	// AllowedHosts adds Host header values (host or host:port) accepted
	// without a token.
	AllowedHosts []string
	// ListenAddr is the address the transport is bound to. Its host part is
	// accepted as a Host header when it is not a wildcard; empty leaves the
	// rule inactive.
	ListenAddr string
}

// Guard wraps next with the access rules documented on HTTPGuardConfig.
// Denials carry a constant generic body so the response cannot be used to
// probe which rule failed.
func (c HTTPGuardConfig) Guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, code, msg := c.authorize(r)
		if code != http.StatusOK {
			http.Error(w, msg, code)

			return
		}

		if ctx != nil {
			r = r.WithContext(ctx)
		}

		next.ServeHTTP(w, r)
	})
}

// authorize evaluates the access rules and returns an HTTP status (200 when
// the request may proceed). A non-nil context replaces the request's own: the
// JWT path returns one carrying the verified principal, and every other path
// returns nil so the request is passed through unchanged.
func (c HTTPGuardConfig) authorize(r *http.Request) (ctx context.Context, status int, msg string) {
	if c.Authenticator != nil {
		principal, err := c.Authenticator.Authenticate(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			// The verifier error names the failing claim; it stays server-side.
			return nil, http.StatusUnauthorized, guardMsgUnauthorized
		}

		return jwt.WithPrincipal(r.Context(), principal), http.StatusOK, ""
	}

	if c.Token != "" {
		// Compare equal-length digests: no length oracle on the token.
		got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		want := sha256.Sum256([]byte("Bearer " + c.Token))
		if subtle.ConstantTimeCompare(got[:], want[:]) == 1 {
			return nil, http.StatusOK, ""
		}

		return nil, http.StatusUnauthorized, guardMsgUnauthorized
	}

	// No token: everything below must hold at once.
	if !isLoopbackPeer(r.RemoteAddr) {
		return nil, http.StatusForbidden, guardMsgForbidden
	}

	// A rebound hostname still connects to loopback, so the Host header is
	// what tells the two apart.
	if !c.hostAllowed(r.Host) {
		return nil, http.StatusForbidden, guardMsgForbidden
	}

	// A cross-site POST is the CSRF shape: the browser attaches the request
	// but cannot read the answer.
	if origin := r.Header.Get("Origin"); origin != "" && !sameOrigin(origin, r) {
		return nil, http.StatusForbidden, guardMsgForbidden
	}

	return nil, http.StatusOK, ""
}

// hostAllowed reports whether a Host header is acceptable without a token.
func (c HTTPGuardConfig) hostAllowed(host string) bool {
	normalized := utils.NormalizeHost(host)
	if normalized == "" {
		return false
	}

	for _, allowed := range c.AllowedHosts {
		if utils.NormalizeHost(allowed) == normalized {
			return true
		}
	}

	// What a browser resolves a rebound name to on this machine.
	if utils.IsLoopbackHost(normalized) {
		return true
	}

	// The address we are bound to is a legitimate Host when it is not a
	// wildcard.
	if bound := utils.NormalizeHost(boundHost(c.ListenAddr)); bound != "" && bound == normalized {
		return true
	}

	return false
}

// isLoopbackPeer reports whether a net.Conn RemoteAddr is loopback.
func isLoopbackPeer(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}

	ip := net.ParseIP(strings.TrimSpace(host))

	return ip != nil && ip.IsLoopback()
}

// sameOrigin reports whether an Origin header matches the request's own
// scheme and host.
func sameOrigin(origin string, r *http.Request) bool {
	u := strings.TrimSuffix(strings.ToLower(origin), "/")
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == guardSchemeHTTPS {
		scheme = guardSchemeHTTPS
	}

	if strings.HasPrefix(u, guardSchemeHTTPS+"://") {
		scheme = guardSchemeHTTPS
	} else if !strings.HasPrefix(u, "http://") {
		return false
	}

	return u == scheme+"://"+strings.ToLower(r.Host)
}

// boundHost returns the host part of a listen address ("" for wildcards).
func boundHost(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}

	return host
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
