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
 * @file http.go
 * @package http
 * @author Dr.NP <np@herewe.tech>
 * @since 08/27/2025
 */

package http

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"

	"github.com/google/uuid"
	"github.com/uptrace/bunrouter"
	"go.opentelemetry.io/otel/trace"

	"github.com/go-sicky/sicky/server"
	"github.com/go-sicky/sicky/tracer"
	"github.com/go-sicky/sicky/utils"
)

// serverName is the server label and handler type.
const serverName = "http"

// ErrIncompleteTLSConfig is returned when only one of TLSCertPEM/TLSKeyPEM
// is set. Falling back to plaintext silently would be a security hole, so
// startup fails fast instead.
//
// Alias of server.ErrIncompleteTLSConfig, so a caller matching the condition
// with one errors.Is works across every implementation.
var ErrIncompleteTLSConfig = server.ErrIncompleteTLSConfig

/* {{{ [Server]. */
type HTTPServer struct {
	config          *Config
	ctx             context.Context
	options         *server.Options
	app             *http.Server
	router          *bunrouter.Router
	tracer          trace.Tracer
	handlers        []Handler
	extraMiddleware []bunrouter.MiddlewareFunc
	running         bool
	stopping        bool
	addr            net.Addr
	advertiseAddr   net.Addr
	metadata        utils.Metadata
	// listener is the socket we created in Start. Stop closes it
	// directly as a backstop: Shutdown before Serve tracks the socket
	// would otherwise leave Serve blocked on Accept forever.
	listener net.Listener

	// registerOnce guards the config-driven static/upload routes: the
	// router survives Stop, and bunrouter panics on a duplicate route.
	registerOnce sync.Once
	registerErr  error

	sync.RWMutex
	wg sync.WaitGroup
}

// New HTTP server (net/http).
//
// An unresolvable address is a startup configuration error, so the default
// logger terminates the process. Use NewWithError when the caller needs to
// handle that error itself.
func New(opts *server.Options, cfg *Config) *HTTPServer {
	srv, err := NewWithError(opts, cfg)
	if err != nil {
		opts = opts.Ensure()
		opts.Logger.Fatal(
			"http server create failed",
			"server", "http",
			"id", opts.ID,
			"name", opts.Name,
			"error", err.Error(),
		)

		return nil
	}

	return srv
}

// NewWithError creates the HTTP server and reports an unresolvable address
// instead of exiting the process.
func NewWithError(opts *server.Options, cfg *Config) (*HTTPServer, error) {
	opts = opts.Ensure()
	cfg = cfg.Ensure()

	if err := cfg.SecurityHeaders.Validate(); err != nil {
		return nil, fmt.Errorf("security headers: %w", err)
	}

	var (
		addr          net.Addr
		advertiseAddr net.Addr
		err           error
	)

	// TCP default
	addr, err = net.ResolveTCPAddr(cfg.Network, cfg.Address)
	if err != nil {
		return nil, fmt.Errorf("%w: %q: %w", server.ErrInvalidAddress, cfg.Address, err)
	}

	if cfg.AdvertiseAddress != "" {
		advertiseAddr, err = net.ResolveTCPAddr(cfg.Network, cfg.AdvertiseAddress)
		if err != nil {
			return nil, fmt.Errorf("%w: advertise %q: %w", server.ErrInvalidAddress, cfg.AdvertiseAddress, err)
		}
	} else {
		advertiseAddr = addr
	}

	if server.IsWildcardAddress(cfg.Address) {
		opts.Logger.WarnContext(
			opts.Context,
			"server binds to all interfaces; set a specific address for production",
			"server", "http",
			"id", opts.ID,
			"name", opts.Name,
			"address", cfg.Address,
		)
	}

	srv := &HTTPServer{
		config:        cfg,
		ctx:           opts.Context,
		addr:          addr,
		advertiseAddr: advertiseAddr,
		running:       false,
		options:       opts,
		metadata:      utils.NewMetadata(),
	}

	srv.app = srv.newApp()
	var tr trace.Tracer
	if tracer.Default() != nil {
		tr = tracer.Default().Tracer(srv.Name())
	}

	// Fail closed on illegal CORS (wildcard + credentials): deny all
	// cross-origin requests rather than emitting the combination.
	if err := cfg.CORS.Ensure().Validate(); err != nil {
		srv.options.Logger.ErrorContext(
			srv.ctx,
			"invalid CORS configuration, denying all origins",
			"server", srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
			"error", err.Error(),
		)
		cfg.CORS = (&CORSConfig{}).Ensure()
	}

	srv.tracer = tr
	srv.router = srv.newRouter()
	srv.options.Logger.InfoContext(
		srv.ctx,
		"http server created",
		"server", srv.String(),
		"id", srv.options.ID,
		"name", srv.options.Name,
		"addr", addr.String(),
	)

	server.Set(srv)

	return srv, nil
}

// Context returns the component context.
func (srv *HTTPServer) Context() context.Context {
	return srv.ctx
}

// Options returns the runtime options.
func (srv *HTTPServer) Options() *server.Options {
	return srv.options
}

// String returns a human-readable name.
func (srv *HTTPServer) String() string {
	return serverName
}

// ID returns the unique instance ID.
func (srv *HTTPServer) ID() uuid.UUID {
	return srv.options.ID
}

// Name returns the component name.
func (srv *HTTPServer) Name() string {
	return srv.options.Name
}

// newApp builds an *http.Server from the stored config. It is called on
// every Start because net/http.Server is single-use: after Shutdown, Serve
// returns ErrServerClosed forever. Reusing the instance made a restart
// report Running() == true while the port refused every connection.
func (srv *HTTPServer) newApp() *http.Server {
	app := &http.Server{
		Addr:              srv.addr.String(),
		ReadTimeout:       srv.config.ReadTimeout,
		ReadHeaderTimeout: srv.config.ReadHeaderTimeout,
		WriteTimeout:      srv.config.WriteTimeout,
		IdleTimeout:       srv.config.IdleTimeout,
		MaxHeaderBytes:    srv.config.MaxHeaderBytes,
	}

	app.SetKeepAlivesEnabled(!srv.config.DisableKeepAlive)

	return app
}

// Start starts the component.
func (srv *HTTPServer) Start() error {
	var (
		listener net.Listener
		cert     tls.Certificate
		err      error
	)

	srv.RLock()
	running := srv.running
	stopping := srv.stopping
	srv.RUnlock()
	if running || stopping {
		if stopping {
			// A Stop is still draining; reporting success here would
			// advertise a listener nothing serves.
			return utils.ErrStopTimeout
		}

		// running
		return nil
	}

	// Hooks run unlocked: they may call accessors (Addr/Port/...) which
	// take the read lock and would self-deadlock under the write lock.
	srv.options.RunBeforeStart()

	// Static/upload mounts register once, after user handlers and before
	// the listener is created: a bad configuration must fail Start
	// instead of leaving a bound port that serves nothing.
	if err := srv.registerStatic(); err != nil {
		srv.options.Logger.ErrorContext(
			srv.ctx,
			"static configuration failed",
			"server", srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
			"error", err.Error(),
		)

		return err
	}

	srv.Lock()

	if srv.running || srv.stopping {
		stopping := srv.stopping
		srv.Unlock()

		if stopping {
			return utils.ErrStopTimeout
		}

		// running
		return nil
	}

	// A half-configured TLS must never silently fall back to plaintext.
	if (srv.config.TLSCertPEM != "") != (srv.config.TLSKeyPEM != "") {
		srv.options.Logger.ErrorContext(
			srv.ctx,
			"tls configuration incomplete",
			"server", srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
		)

		srv.Unlock()

		return ErrIncompleteTLSConfig
	}

	// Try TLS
	if srv.config.TLSCertPEM != "" && srv.config.TLSKeyPEM != "" {
		cert, err = tls.X509KeyPair([]byte(srv.config.TLSCertPEM), []byte(srv.config.TLSKeyPEM))
		if err != nil {
			// Unlock before returning: the caller stops the server on a
			// failed Start, and Stop takes this same lock - holding it
			// here wedges shutdown until SIGKILL.
			srv.Unlock()
			srv.options.Logger.ErrorContext(
				srv.ctx,
				"tls certification failed",
				"server", srv.String(),
				"id", srv.options.ID,
				"name", srv.options.Name,
				"error", err.Error(),
			)

			return err
		}

		listener, err = tls.Listen(
			srv.addr.Network(),
			srv.addr.String(),
			&tls.Config{
				MinVersion:   tls.VersionTLS12,
				Certificates: []tls.Certificate{cert},
			},
		)
		if err != nil {
			srv.Unlock()
			srv.options.Logger.ErrorContext(
				srv.ctx,
				"network listen with TLS certificate failed",
				"server", srv.String(),
				"id", srv.options.ID,
				"name", srv.options.Name,
				"error", err.Error(),
			)

			return err
		}
	} else {
		listener, err = net.Listen(
			srv.addr.Network(),
			srv.addr.String(),
		)
		if err != nil {
			srv.Unlock()
			srv.options.Logger.ErrorContext(
				srv.ctx,
				"network listen failed",
				"server", srv.String(),
				"id", srv.options.ID,
				"name", srv.options.Name,
				"error", err.Error(),
			)

			return err
		}
	}

	srv.addr = listener.Addr()
	// New() composed the advertise address before the OS assigned an
	// ephemeral port; without this a `:0` bind would advertise port 0.
	// An explicit advertise_address is left untouched.
	if srv.config.AdvertiseAddress == "" {
		srv.advertiseAddr = listener.Addr()
	}

	srv.listener = listener
	srv.metadata.Set("server", srv.String())
	srv.metadata.Set("network", srv.addr.Network())
	srv.metadata.Set("address", srv.addr.String())
	srv.metadata.Set("advertise_address", srv.advertiseAddr.String())
	srv.metadata.Set("name", srv.options.Name)
	srv.metadata.Set("id", srv.options.ID.String())
	srv.wg.Add(1)
	// Fresh server per Start: http.Server is single-use after Shutdown.
	srv.app = srv.newApp()
	srv.app.Handler = srv.router
	go func() {
		defer srv.wg.Done()

		err := srv.app.Serve(listener)
		if err != nil && err != http.ErrServerClosed {
			srv.options.Logger.ErrorContext(
				srv.ctx,
				"http server listen failed",
				"server", srv.String(),
				"id", srv.options.ID,
				"name", srv.options.Name,
				"error", err.Error(),
			)
		} else {
			srv.options.Logger.InfoContext(
				srv.ctx,
				"http server closed",
				"server", srv.String(),
				"id", srv.options.ID,
				"name", srv.options.Name,
				"addr", srv.addr.String(),
			)
		}
	}()

	srv.options.Logger.InfoContext(
		srv.ctx,
		"http server listening",
		"server", srv.String(),
		"id", srv.options.ID,
		"name", srv.options.Name,
		"addr", srv.addr.String(),
	)
	srv.running = true
	srv.Unlock()

	srv.options.RunAfterStart()

	return nil
}

// Stop stops the component and releases resources.
func (srv *HTTPServer) Stop() error {
	// Check-and-flag under lock, then release: holding Lock across
	// Shutdown/Wait would starve all RLock readers for the whole drain.
	srv.Lock()
	if !srv.running || srv.stopping {
		// Not running
		srv.Unlock()

		return nil
	}

	srv.stopping = true
	app := srv.app
	timeout := srv.config.ShutdownTimeout
	srv.Unlock()

	// Hooks run unlocked: they may call accessors which take the read
	// lock and would self-deadlock under the write lock.
	srv.options.RunBeforeStop()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var errs error
	if err := app.Shutdown(ctx); err != nil {
		srv.options.Logger.ErrorContext(
			srv.ctx,
			"http server shutdown failed",
			"server", srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
			"error", err.Error(),
		)
		errs = errors.Join(errs, err)
	}

	// Backstop for the shutdown-vs-Serve registration race: closing our
	// own socket unblocks Accept even if Shutdown ran before Serve
	// tracked it. Double-close is harmless (logged at debug).
	if ln := srv.listener; ln != nil {
		if err := ln.Close(); err != nil {
			srv.options.Logger.DebugContext(
				srv.ctx,
				"http listener close (already closed by shutdown)",
				"server", srv.String(),
				"id", srv.options.ID,
				"name", srv.options.Name,
				"error", err.Error(),
			)
		}
	}

	srv.wg.Wait()

	srv.Lock()
	srv.running = false
	srv.stopping = false
	srv.Unlock()

	srv.options.Logger.InfoContext(
		srv.ctx,
		"http server shutdown",
		"server", srv.String(),
		"id", srv.options.ID,
		"name", srv.options.Name,
		"addr", srv.addr.String(),
	)
	srv.options.RunAfterStop()

	return errs
}

// Running reports whether the component is running.
func (srv *HTTPServer) Running() bool {
	srv.RLock()
	defer srv.RUnlock()

	return srv.running
}

// Addr returns the address.
func (srv *HTTPServer) Addr() net.Addr {
	srv.RLock()
	defer srv.RUnlock()

	return srv.addr
}

// IP returns the IP.
func (srv *HTTPServer) IP() net.IP {
	try := utils.AddrToIP(srv.Addr())
	if try == nil || try.IsUnspecified() {
		try, _ = utils.ObtainPreferIP(true)
	}

	return try
}

// Port returns the port.
func (srv *HTTPServer) Port() int {
	return utils.AddrToPort(srv.Addr())
}

// AdvertiseAddr returns the advertise address.
//
// Before Start it is the configured address (with port 0 for an
// ephemeral `:0` bind); Start refreshes it from the listener once the OS
// has picked a port. Registry registration happens after Start, so it
// always sees the bound port.
func (srv *HTTPServer) AdvertiseAddr() net.Addr {
	srv.RLock()
	defer srv.RUnlock()

	return srv.advertiseAddr
}

// AdvertiseIP returns the advertise IP.
func (srv *HTTPServer) AdvertiseIP() net.IP {
	try := utils.AddrToIP(srv.AdvertiseAddr())
	if try == nil || try.IsUnspecified() {
		try, _ = utils.ObtainPreferIP(true)
	}

	return try
}

// AdvertisePort returns the advertise port: the configured one before
// Start (0 for an ephemeral `:0` bind), the bound one after.
func (srv *HTTPServer) AdvertisePort() int {
	return utils.AddrToPort(srv.AdvertiseAddr())
}

// Metadata returns the metadata.
func (srv *HTTPServer) Metadata() utils.Metadata {
	// Snapshot under the read lock: the map is written during Start while
	// handlers may read it concurrently; returning the live map would race.
	srv.RLock()
	defer srv.RUnlock()

	if srv.metadata == nil {
		return utils.NewMetadata()
	}

	return srv.metadata.Clone()
}

// App returns the app.
func (srv *HTTPServer) App() *http.Server {
	return srv.app
}

// newRouter builds the fixed chain plus any caller middleware. Extra
// middleware runs after body-limit and before propagation, so it sees a
// bounded request and can short-circuit before tracing/logging.
func (srv *HTTPServer) newRouter() *bunrouter.Router {
	opts := make([]bunrouter.Option, 0, 10+len(srv.extraMiddleware))
	opts = append(opts,
		bunrouter.Use(NewStatusMiddleware()),
		bunrouter.Use(NewRecoveryMiddleware(srv.options.Logger)),
		bunrouter.Use(NewCORSMiddleware(srv.config.CORS)),
		bunrouter.Use(NewSecurityHeadersMiddleware(srv.config.SecurityHeaders)),
		bunrouter.Use(NewBodyLimitMiddleware(srv.config.BodyLimit)),
	)

	for _, middleware := range srv.extraMiddleware {
		opts = append(opts, bunrouter.Use(middleware))
	}

	opts = append(opts,
		bunrouter.Use(NewPropagationMiddleware()),
		bunrouter.Use(NewMetadataMiddleware()),
		bunrouter.Use(NewTracerMiddleware(TracerConfig{Tracer: srv.tracer})),
		bunrouter.Use(NewAccessLoggerMiddleware(AccessLoggerMiddlewareConfig{
			AccessLoggerConfig: srv.config.AccessLogger,
			Logger:             srv.options.Logger,
		})),
		bunrouter.Use(NewErrorMiddleware(srv.options.Logger)),
	)

	return bunrouter.New(opts...)
}

// Use appends caller middleware. It must be called before Start; the router
// is rebuilt and every already-registered handler is re-attached, so calling
// Use before or after Handle is equivalent.
func (srv *HTTPServer) Use(middleware ...bunrouter.MiddlewareFunc) error {
	if len(middleware) == 0 {
		return nil
	}

	srv.Lock()
	defer srv.Unlock()

	if srv.running || srv.stopping {
		return server.ErrServerRunning
	}

	srv.extraMiddleware = append(srv.extraMiddleware, middleware...)
	srv.router = srv.newRouter()

	for _, hdl := range srv.handlers {
		hdl.Register(srv.router)
	}

	return nil
}

// Handle registers handlers.
func (srv *HTTPServer) Handle(hdls ...Handler) {
	srv.Lock()
	defer srv.Unlock()

	for _, hdl := range hdls {
		srv.handlers = append(srv.handlers, hdl)
		hdl.Register(srv.router)
		srv.options.Logger.DebugContext(
			srv.ctx,
			"http handler registered",
			"server", srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
			"handler", hdl.Name(),
		)
	}
}

/* }}} */

/* {{{ [Handler]. */
type Handler interface {
	Name() string
	Type() string
	Register(router *bunrouter.Router)
}

/* }}} */

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
