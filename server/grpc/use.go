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
 * @file use.go
 * @package grpc
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package grpc

import (
	"context"
	"slices"

	"google.golang.org/grpc"
)

// unaryInterceptorChain is an immutable snapshot of the application unary
// interceptors. Use replaces the whole chain instead of mutating it, so a
// running RPC always sees one consistent list.
type unaryInterceptorChain struct {
	interceptors []grpc.UnaryServerInterceptor
}

// wrap composes the chain around handler. It mirrors
// grpc.ChainUnaryInterceptor: the first interceptor is outermost and each one
// decides whether to call the next.
func (c *unaryInterceptorChain) wrap(info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) grpc.UnaryHandler {
	if c == nil {
		return handler
	}

	for _, interceptor := range slices.Backward(c.interceptors) {
		next := handler

		handler = func(ctx context.Context, req any) (any, error) {
			return interceptor(ctx, req, info, next)
		}
	}

	return handler
}

// streamInterceptorChain is the streaming counterpart of
// unaryInterceptorChain.
type streamInterceptorChain struct {
	interceptors []grpc.StreamServerInterceptor
}

// wrap composes the stream chain around handler, passing the stream a
// previous interceptor wrapped to the next one.
func (c *streamInterceptorChain) wrap(info *grpc.StreamServerInfo, handler grpc.StreamHandler) grpc.StreamHandler {
	if c == nil {
		return handler
	}

	for _, interceptor := range slices.Backward(c.interceptors) {
		next := handler

		handler = func(srv any, stream grpc.ServerStream) error {
			return interceptor(srv, stream, info, next)
		}
	}

	return handler
}

// Use appends unary interceptors to the application chain.
//
// It is safe before and after Start: the server installs a single dispatcher
// interceptor at construction and Use swaps an atomic chain, so a running
// gRPC server does not need to be rebuilt (a *grpc.Server is single-use and
// registering a service after Serve is fatal). The next RPC sees the new
// interceptors; an RPC already in flight keeps the chain it started with.
//
// Interceptors run after the built-in recovery, tracing and access-logging
// chain, in the order they were registered. Config.UnaryInterceptors seed
// the same chain, so they run first. A nil interceptor is ignored with a
// warning instead of panicking the way grpc.ChainUnaryInterceptor does.
func (srv *GRPCServer) Use(interceptors ...grpc.UnaryServerInterceptor) {
	if srv == nil || len(interceptors) == 0 {
		return
	}

	srv.useMu.Lock()
	defer srv.useMu.Unlock()

	current := srv.unaryChain.Load()
	next := make([]grpc.UnaryServerInterceptor, 0, len(interceptors))

	if current != nil {
		next = append(next, current.interceptors...)
	}

	for _, interceptor := range interceptors {
		if interceptor == nil {
			srv.options.Logger.WarnContext(
				srv.ctx,
				"nil grpc unary interceptor ignored",
				"server", srv.String(),
			)

			continue
		}

		next = append(next, interceptor)
	}

	srv.unaryChain.Store(&unaryInterceptorChain{interceptors: next})
}

// UseStream appends streaming interceptors to the application chain. It has
// the same ordering and lifecycle rules as Use.
func (srv *GRPCServer) UseStream(interceptors ...grpc.StreamServerInterceptor) {
	if srv == nil || len(interceptors) == 0 {
		return
	}

	srv.useMu.Lock()
	defer srv.useMu.Unlock()

	current := srv.streamChain.Load()
	next := make([]grpc.StreamServerInterceptor, 0, len(interceptors))

	if current != nil {
		next = append(next, current.interceptors...)
	}

	for _, interceptor := range interceptors {
		if interceptor == nil {
			srv.options.Logger.WarnContext(
				srv.ctx,
				"nil grpc stream interceptor ignored",
				"server", srv.String(),
			)

			continue
		}

		next = append(next, interceptor)
	}

	srv.streamChain.Store(&streamInterceptorChain{interceptors: next})
}

// dispatchUnary is the construction-time interceptor that resolves the
// current dynamic chain. It is the only interceptor gRPC needs to know about.
func (srv *GRPCServer) dispatchUnary() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		return srv.unaryChain.Load().wrap(info, handler)(ctx, req)
	}
}

// dispatchStream is the streaming counterpart of dispatchUnary.
func (srv *GRPCServer) dispatchStream() grpc.StreamServerInterceptor {
	return func(srvAny any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		return srv.streamChain.Load().wrap(info, handler)(srvAny, stream)
	}
}

// compactUnary drops nil entries from a construction-time interceptor list.
func compactUnary(interceptors []grpc.UnaryServerInterceptor) []grpc.UnaryServerInterceptor {
	out := make([]grpc.UnaryServerInterceptor, 0, len(interceptors))
	for _, interceptor := range interceptors {
		if interceptor != nil {
			out = append(out, interceptor)
		}
	}

	return out
}

// compactStream drops nil entries from a construction-time interceptor list.
func compactStream(interceptors []grpc.StreamServerInterceptor) []grpc.StreamServerInterceptor {
	out := make([]grpc.StreamServerInterceptor, 0, len(interceptors))
	for _, interceptor := range interceptors {
		if interceptor != nil {
			out = append(out, interceptor)
		}
	}

	return out
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
