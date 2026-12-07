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
 * @file udp.go
 * @package udp
 * @author Dr.NP <np@herewe.tech>
 * @since 01/16/2025
 */

package udp

import (
	"context"
	"errors"
	"net"
	"sync"

	"github.com/google/uuid"

	"github.com/go-sicky/sicky/client"
)

// UDPClient is a udp component.
type UDPClient struct {
	config    *Config
	options   *client.Options
	ctx       context.Context
	conn      *net.UDPConn
	connected bool
	addr      *net.UDPAddr

	mu sync.Mutex
}

// New creates a new instance (nil on invalid config).
func New(opts *client.Options, cfg *Config) (*UDPClient, error) {
	opts = opts.Ensure()
	cfg = cfg.Ensure()

	addr, err := net.ResolveUDPAddr("udp", cfg.Addr)
	if err != nil {
		opts.Logger.ErrorContext(
			opts.Context,
			"udp client resolve address failed",
			"client", "udp",
			"id", opts.ID,
			"name", opts.Name,
			"addr", cfg.Addr,
			"error", err.Error(),
		)

		return nil, err
	}

	clt := &UDPClient{
		config:    cfg,
		ctx:       opts.Context,
		addr:      addr,
		connected: false,
		options:   opts,
	}

	clt.options.Logger.InfoContext(
		clt.ctx,
		"udp client created",
		"client", clt.String(),
		"id", clt.options.ID,
		"name", clt.options.Name,
		"addr", cfg.Addr,
	)

	client.Set(clt)

	return clt, nil
}

// Options returns the runtime options.
func (clt *UDPClient) Options() *client.Options {
	return clt.options
}

// Context returns the component context.
func (clt *UDPClient) Context() context.Context {
	return clt.ctx
}

// String returns a human-readable name.
func (clt *UDPClient) String() string {
	return "udp"
}

// ID returns the unique instance ID.
func (clt *UDPClient) ID() uuid.UUID {
	return clt.options.ID
}

// Name returns the component name.
func (clt *UDPClient) Name() string {
	return clt.options.Name
}

// Connect connects to the backend.
func (clt *UDPClient) Connect() error {
	clt.mu.Lock()
	defer clt.mu.Unlock()
	if clt.connected {
		return nil
	}

	ctx := clt.ctx
	if clt.config.DialTimeout > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, clt.config.DialTimeout)
		defer cancel()
	}

	conn, err := (&net.Dialer{Timeout: clt.config.DialTimeout}).DialContext(ctx, "udp", clt.addr.String())
	if err != nil {
		return err
	}

	udpConn, ok := conn.(*net.UDPConn)
	if !ok {
		_ = conn.Close()

		return errors.New("udp client: dial returned a non-UDP connection")
	}

	clt.conn = udpConn
	clt.connected = true

	return nil
}

// Disconnect disconnects from the backend.
func (clt *UDPClient) Disconnect() error {
	clt.mu.Lock()
	defer clt.mu.Unlock()
	if !clt.connected {
		return nil
	}

	err := clt.conn.Close()
	clt.conn = nil
	clt.connected = false

	return err
}

// Conn returns the live connection, or nil when the client is not connected.
// The caller owns framing and reconnection: the framework only dials and
// closes, so encoding, datagram layout, keepalives and redialling are the
// caller's responsibility. Close through Disconnect; closing the returned
// socket directly leaves the client reporting itself connected.
func (clt *UDPClient) Conn() *net.UDPConn {
	clt.mu.Lock()
	defer clt.mu.Unlock()

	return clt.conn
}

// Call implements client.Client and always fails: the signature carries no
// target, so it cannot perform a call. It used to return nil, reporting a
// delivery that never happened. Use Invoke/NewStream (gRPC) or Do (HTTP).
func (clt *UDPClient) Call() error {
	return client.ErrClientNotImplemented
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
