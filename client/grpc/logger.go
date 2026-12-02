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
 * @file logger.go
 * @package grpc
 * @author Dr.NP <np@herewe.tech>
 * @since 03/03/2025
 */

package grpc

import (
	"context"

	"google.golang.org/grpc"

	"github.com/go-sicky/sicky/logger"
	"github.com/go-sicky/sicky/metrics"
)

// NewClientLoggerInterceptor creates a new ClientLoggerInterceptor.
func NewClientLoggerInterceptor(l logger.GeneralLogger) grpc.UnaryClientInterceptor {
	if l == nil {
		l = logger.Logger
	}

	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		// Guarded: this runs on every unary call, and the variadic call
		// allocates its argument slice even when the default InfoLevel
		// discards the record. Static key/value pairs also keep the field
		// order stable (a map ranged into a slice did not).
		if l.Enabled(logger.DebugLevel) {
			l.LogContext(ctx, logger.DebugLevel, "grpc.call",
				"method", method,
				"target", cc.Target(),
			)
		}

		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

// NewClientStreamLoggerInterceptor creates a new ClientStreamLoggerInterceptor.
func NewClientStreamLoggerInterceptor(l logger.GeneralLogger) grpc.StreamClientInterceptor {
	if l == nil {
		l = logger.Logger
	}

	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		cs, err := streamer(ctx, desc, cc, method, opts...)
		metrics.ClientStreamOpenTotal.WithLabelValues("grpc", method, metrics.ResultOf(err)).Inc()
		l.LogContext(ctx, logger.DebugLevel, "grpc.stream",
			"method", method,
			"target", cc.Target(),
			"client_stream", desc.ClientStreams,
			"server_stream", desc.ServerStreams,
		)
		if err != nil {
			l.LogContext(ctx, logger.ErrorLevel, "grpc.stream",
				"method", method,
				"target", cc.Target(),
				"error", err.Error(),
			)
		}

		return cs, err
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
