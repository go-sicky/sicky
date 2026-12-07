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
 * @package jwt
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package jwt

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/uptrace/bunrouter"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// ErrInsufficientScope and ErrInsufficientRole are authorization failures
// distinct from authentication failures.
var (
	ErrInsufficientScope = errors.New("jwt: insufficient scope")
	ErrInsufficientRole  = errors.New("jwt: insufficient role")
)

// Authenticator extracts and verifies bearer tokens for the three transports.
type Authenticator struct {
	verifier *Verifier
	header   string
}

// NewAuthenticator wraps a verifier. The default header is Authorization.
func NewAuthenticator(verifier *Verifier) *Authenticator {
	return &Authenticator{verifier: verifier, header: "Authorization"}
}

// SetHeader changes the HTTP/Fiber header name. gRPC always reads the
// lowercase authorization metadata key.
func (a *Authenticator) SetHeader(header string) *Authenticator {
	if strings.TrimSpace(header) != "" {
		a.header = header
	}

	return a
}

// Authenticate validates one raw header value.
func (a *Authenticator) Authenticate(ctx context.Context, header string) (*Principal, error) {
	if a == nil || a.verifier == nil {
		return nil, ErrInvalidToken
	}

	token, err := bearerToken(header)
	if err != nil {
		return nil, err
	}

	return a.verifier.Verify(ctx, token)
}

func bearerToken(header string) (string, error) {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", ErrMissingToken
	}

	return parts[1], nil
}

// HTTP is bunrouter middleware.
func (a *Authenticator) HTTP(next bunrouter.HandlerFunc) bunrouter.HandlerFunc {
	return func(w http.ResponseWriter, r bunrouter.Request) error {
		principal, err := a.Authenticate(r.Context(), r.Header.Get(a.header))
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="api"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)

			//nolint:nilerr // the response is already written; returning the auth error would let the outer middleware replace it
			return nil
		}

		r.Request = r.Request.WithContext(WithPrincipal(r.Context(), principal))

		return next(w, r)
	}
}

// RequireScopeHTTP checks a principal already placed by HTTP.
func RequireScopeHTTP(scope string) bunrouter.MiddlewareFunc {
	return func(next bunrouter.HandlerFunc) bunrouter.HandlerFunc {
		return func(w http.ResponseWriter, r bunrouter.Request) error {
			principal, ok := PrincipalFromContext(r.Context())
			if !ok {
				http.Error(w, "unauthorized", http.StatusUnauthorized)

				return nil
			}

			if !principal.HasScope(scope) {
				http.Error(w, "forbidden", http.StatusForbidden)

				return nil
			}

			return next(w, r)
		}
	}
}

// RequireRoleHTTP checks a principal already placed by HTTP.
func RequireRoleHTTP(role string) bunrouter.MiddlewareFunc {
	return func(next bunrouter.HandlerFunc) bunrouter.HandlerFunc {
		return func(w http.ResponseWriter, r bunrouter.Request) error {
			principal, ok := PrincipalFromContext(r.Context())
			if !ok {
				http.Error(w, "unauthorized", http.StatusUnauthorized)

				return nil
			}

			if !principal.HasRole(role) {
				http.Error(w, "forbidden", http.StatusForbidden)

				return nil
			}

			return next(w, r)
		}
	}
}

// Fiber is Fiber middleware. Register it with app.Use(auth.Fiber).
func (a *Authenticator) Fiber(c fiber.Ctx) error {
	principal, err := a.Authenticate(c.Context(), c.Get(a.header))
	if err != nil {
		c.Set(fiber.HeaderWWWAuthenticate, `Bearer realm="api"`)

		return c.Status(fiber.StatusUnauthorized).SendString("unauthorized")
	}

	c.SetContext(WithPrincipal(c.Context(), principal))

	return c.Next()
}

// FiberWrap wraps one Fiber handler when the middleware cannot be mounted
// globally.
func (a *Authenticator) FiberWrap(next fiber.Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		principal, err := a.Authenticate(c.Context(), c.Get(a.header))
		if err != nil {
			c.Set(fiber.HeaderWWWAuthenticate, `Bearer realm="api"`)

			return c.Status(fiber.StatusUnauthorized).SendString("unauthorized")
		}

		c.SetContext(WithPrincipal(c.Context(), principal))

		return next(c)
	}
}

// RequireScopeFiber checks a principal already placed by Fiber.
func RequireScopeFiber(scope string) fiber.Handler {
	return func(c fiber.Ctx) error {
		principal, ok := PrincipalFromContext(c.Context())
		if !ok {
			return c.Status(fiber.StatusUnauthorized).SendString("unauthorized")
		}

		if !principal.HasScope(scope) {
			return c.Status(fiber.StatusForbidden).SendString("forbidden")
		}

		return c.Next()
	}
}

// RequireRoleFiber checks a principal already placed by Fiber.
func RequireRoleFiber(role string) fiber.Handler {
	return func(c fiber.Ctx) error {
		principal, ok := PrincipalFromContext(c.Context())
		if !ok {
			return c.Status(fiber.StatusUnauthorized).SendString("unauthorized")
		}

		if !principal.HasRole(role) {
			return c.Status(fiber.StatusForbidden).SendString("forbidden")
		}

		return c.Next()
	}
}

// Unary is a gRPC unary interceptor. It reads the authorization metadata key.
func (a *Authenticator) Unary() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		principal, err := a.authenticateMetadata(ctx)
		if err != nil {
			return nil, status.Error(codes.Unauthenticated, "unauthenticated")
		}

		return handler(WithPrincipal(ctx, principal), req)
	}
}

// Stream is a gRPC stream interceptor.
func (a *Authenticator) Stream() grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		principal, err := a.authenticateMetadata(stream.Context())
		if err != nil {
			return status.Error(codes.Unauthenticated, "unauthenticated")
		}

		return handler(srv, &principalStream{ServerStream: stream, ctx: WithPrincipal(stream.Context(), principal)})
	}
}

func (a *Authenticator) authenticateMetadata(ctx context.Context) (*Principal, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return nil, ErrMissingToken
	}

	values := md.Get("authorization")
	if len(values) == 0 {
		return nil, ErrMissingToken
	}

	return a.Authenticate(ctx, values[0])
}

type principalStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *principalStream) Context() context.Context {
	return s.ctx
}

// RequireScopeUnary checks a principal placed by Unary. Add it after Unary.
func RequireScopeUnary(scope string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		principal, ok := PrincipalFromContext(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "unauthenticated")
		}

		if !principal.HasScope(scope) {
			return nil, status.Error(codes.PermissionDenied, "forbidden")
		}

		return handler(ctx, req)
	}
}

// RequireRoleUnary checks a principal placed by Unary. Add it after Unary.
func RequireRoleUnary(role string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		principal, ok := PrincipalFromContext(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "unauthenticated")
		}

		if !principal.HasRole(role) {
			return nil, status.Error(codes.PermissionDenied, "forbidden")
		}

		return handler(ctx, req)
	}
}

// RequireScopeStream checks a principal placed by Stream. Add it after Stream.
func RequireScopeStream(scope string) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		principal, ok := PrincipalFromContext(stream.Context())
		if !ok {
			return status.Error(codes.Unauthenticated, "unauthenticated")
		}

		if !principal.HasScope(scope) {
			return status.Error(codes.PermissionDenied, "forbidden")
		}

		return handler(srv, stream)
	}
}

// RequireRoleStream checks a principal placed by Stream. Add it after Stream.
func RequireRoleStream(role string) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		principal, ok := PrincipalFromContext(stream.Context())
		if !ok {
			return status.Error(codes.Unauthenticated, "unauthenticated")
		}

		if !principal.HasRole(role) {
			return status.Error(codes.PermissionDenied, "forbidden")
		}

		return handler(srv, stream)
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
