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
 * @file fiber.go
 * @package fiber
 * @author Dr.NP <np@herewe.tech>
 * @since 11/20/2023
 */

package fiber

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/etag"
	fiberrecover "github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"

	"github.com/go-sicky/sicky/server"
	"github.com/go-sicky/sicky/tracer"
	"github.com/go-sicky/sicky/utils"
)

// ErrIncompleteTLSConfig is returned when only one of TLSCertPEM/TLSKeyPEM
// is set. Falling back to plaintext silently would be a security hole, so
// startup fails fast instead.
//
// Alias of server.ErrIncompleteTLSConfig, so a caller matching the condition
// with one errors.Is works across every implementation.
var ErrIncompleteTLSConfig = server.ErrIncompleteTLSConfig

// serverName is the server label and handler type.
const serverName = "fiber"

// ErrShutdownTimeout is returned when graceful shutdown exceeds
// ShutdownTimeout; draining continues in the background.
var ErrShutdownTimeout = errors.New("graceful shutdown timed out")

/* {{{ [Server] */

// FiberServer : Server definition.
type FiberServer struct {
	config        *Config
	ctx           context.Context
	options       *server.Options
	app           *fiber.App
	running       bool
	stopping      bool
	addr          net.Addr
	advertiseAddr net.Addr
	metadata      utils.Metadata
	// listener is the socket we created in Start. Stop closes it
	// directly: relying solely on fasthttp shutdown races with Serve
	// registering the listener (shutdown first = Serve blocks forever).
	listener net.Listener

	// registerOnce guards the config-driven static/upload routes: the app
	// survives Stop and re-registering the same route would duplicate it.
	registerOnce sync.Once
	registerErr  error

	sync.RWMutex
	wg sync.WaitGroup
}

// New HTTP server (go-fiber).
//
// An unresolvable address is a startup configuration error, so the default
// logger terminates the process. Use NewWithError when the caller needs to
// handle that error itself.
func New(opts *server.Options, cfg *Config) *FiberServer {
	srv, err := NewWithError(opts, cfg)
	if err != nil {
		opts = opts.Ensure()
		opts.Logger.Fatal(
			"fiber server create failed",
			"server", "fiber",
			"id", opts.ID,
			"name", opts.Name,
			"error", err.Error(),
		)

		return nil
	}

	return srv
}

// NewWithError creates the Fiber server and reports an unresolvable address
// instead of exiting the process.
func NewWithError(opts *server.Options, cfg *Config) (*FiberServer, error) {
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
			"server", "fiber",
			"id", opts.ID,
			"name", opts.Name,
			"address", cfg.Address,
		)
	}

	srv := &FiberServer{
		config:        cfg,
		ctx:           opts.Context,
		addr:          addr,
		advertiseAddr: advertiseAddr,
		running:       false,
		options:       opts,
		metadata:      utils.NewMetadata(),
	}

	// Set tracer
	var tr trace.Tracer
	if tracer.Default() != nil {
		tr = tracer.Default().Tracer(srv.Name())
	}

	trustProxy, proxyConfig := proxySettings(cfg)

	app := fiber.New(
		fiber.Config{
			ServerHeader:     opts.Name,
			AppName:          opts.Name,
			TrustProxy:       trustProxy,
			TrustProxyConfig: proxyConfig,
			DisableKeepalive: cfg.DisableKeepAlive,
			StrictRouting:    cfg.StrictRouting,
			CaseSensitive:    cfg.CaseSensitive,
			BodyLimit:        cfg.BodyLimit,
			Concurrency:      cfg.Concurrency,
			ReadBufferSize:   cfg.ReadBufferSize,
			WriteBufferSize:  cfg.WriteBufferSize,
			ReadTimeout:      cfg.ReadTimeout,
			WriteTimeout:     cfg.WriteTimeout,
			IdleTimeout:      cfg.IdleTimeout,
			// fiber's DefaultErrorHandler echoes err.Error() back to the
			// caller; ours only ever returns a generic body (errors.go).
			ErrorHandler: NewErrorHandler(),
		},
	)

	// Recovered panics answer with the same generic 500 as any other
	// failure: the panic value and the stack go to the structured logger
	// (NewPanicHandler), never to the client. EnableStackTrace keeps
	// fiber's own stderr dump as the old behavior did.
	//
	// This copy is the outer safety net for panics raised by the
	// middlewares below it; route handlers are caught by the innermost
	// copy registered after the access logger - a panic unwinding past
	// the access logger would skip its logging and metrics entirely.
	app.Use(fiberrecover.New(
		fiberrecover.Config{
			EnableStackTrace: cfg.EnableStackTrace,
			PanicHandler:     NewPanicHandler(opts.Logger),
		},
	))

	// ETag was a built-in router flag in v2; v3 ships it as middleware.
	// Mount it outermost so every response carries a validator when enabled.
	if cfg.Etag {
		app.Use(etag.New())
	}

	// The order of middlewares is important
	// Issue was resolved at dawn on the first day of 2025, thanks to the remote class reunion >_<!
	// CORS is deny-by-default: an empty whitelist skips the middleware
	// entirely instead of falling back to AllowOrigins "*". An illegal
	// combination (wildcard + credentials) fails closed the same way.
	corsCfg := cfg.CORS.Ensure()
	if err := corsCfg.Validate(); err != nil {
		opts.Logger.ErrorContext(
			opts.Context,
			"invalid CORS configuration, denying all origins",
			"server", srv.String(),
			"id", opts.ID,
			"name", opts.Name,
			"error", err.Error(),
		)
		corsCfg = (&CORSConfig{}).Ensure()
	}

	corsMiddleware := func(c fiber.Ctx) error {
		return c.Next()
	}

	if len(corsCfg.AllowedOrigins) > 0 {
		corsHandler := cors.New(cors.Config{
			AllowOrigins:     corsCfg.AllowedOrigins,
			AllowMethods:     corsMethods(corsCfg),
			AllowHeaders:     corsHeaderList(corsCfg.AllowedHeaders),
			ExposeHeaders:    corsHeaderList(corsCfg.ExposedHeaders),
			AllowCredentials: corsCfg.AllowCredentials,
			MaxAge:           corsCfg.MaxAge,
		})

		// Fiber echoes Access-Control-Request-Headers when AllowHeaders is
		// empty, but emits nothing when the preflight names none. Advertise
		// the framework default there, matching server/http's fallback, so
		// the two stacks answer the same preflight identically.
		corsMiddleware = func(c fiber.Ctx) error {
			if err := corsHandler(c); err != nil {
				return err
			}

			if len(corsCfg.AllowedHeaders) == 0 &&
				c.Method() == fiber.MethodOptions &&
				c.Get(fiber.HeaderOrigin) != "" &&
				c.Get(fiber.HeaderAccessControlRequestMethod) != "" &&
				c.Get(fiber.HeaderAccessControlRequestHeaders) == "" {
				c.Set(fiber.HeaderAccessControlAllowHeaders, strings.Join(defaultCORSAllowedHeaders, ", "))
			}

			return nil
		}
	}

	app.Use(
		corsMiddleware,
		NewSecurityHeadersMiddleware(cfg.SecurityHeaders),
		NewPropagationMiddleware(),
		NewTracerMiddleware(
			TracerConfig{
				Tracer: tr,
			},
		),
		NewMetadataMiddleware(),
		NewAccessLoggerMiddleware(
			AccessLoggerMiddlewareConfig{
				Logger:             opts.Logger,
				AccessLoggerConfig: cfg.AccessLogger,
			},
		),
	)

	// Innermost recovery: a route handler panic must be converted to an
	// error *below* the access logger, otherwise it unwinds past the
	// logger and the tracer and the request is never logged, counted or
	// observed - while the client still gets a 500 from the outer net.
	app.Use(fiberrecover.New(
		fiberrecover.Config{
			EnableStackTrace: cfg.EnableStackTrace,
			PanicHandler:     NewPanicHandler(opts.Logger),
		},
	))

	srv.app = app

	// Register swagger
	if cfg.EnableSwagger {
		srv.Handle(NewSwagger(
			cfg.SwaggerPageTitle,
			cfg.SwaggerValidatorURL,
		))
	}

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

// proxySettings returns the switch and the ranges fiber applies to
// forwarded headers.
//
// Only loopback is trusted by default. Trusting every private address
// (the old default) meant that in Docker, a container network or any LAN - where
// every peer is private - any same-segment client could forge
// X-Forwarded-For and rewrite the client IP the access log (and any
// IP-based decision) reports. A proxy on another host is listed
// explicitly in trust_proxy_proxies instead.
func proxySettings(cfg *Config) (trust bool, trusted fiber.TrustProxyConfig) {
	trust = cfg.TrustProxy == nil || *cfg.TrustProxy
	trusted = fiber.TrustProxyConfig{
		Loopback:  true,
		LinkLocal: false,
		Private:   false,
		Proxies:   cfg.TrustProxies,
	}

	return trust, trusted
}

// Context returns the component context.
func (srv *FiberServer) Context() context.Context {
	return srv.ctx
}

// Options returns the runtime options.
func (srv *FiberServer) Options() *server.Options {
	return srv.options
}

// String returns a human-readable name.
func (srv *FiberServer) String() string {
	return serverName
}

// ID returns the unique instance ID.
func (srv *FiberServer) ID() uuid.UUID {
	return srv.options.ID
}

// Name returns the component name.
func (srv *FiberServer) Name() string {
	return srv.options.Name
}

// Start starts the component.
func (srv *FiberServer) Start() error {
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

	// Config-driven mounts register once, after the business routes and
	// before the listener exists. Order matters here: fiber matches in
	// registration order, so a root SPA mount must come last.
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

	// Try TLS first
	if srv.config.TLSCertPEM != "" && srv.config.TLSKeyPEM != "" {
		cert, err = tls.X509KeyPair([]byte(srv.config.TLSCertPEM), []byte(srv.config.TLSKeyPEM))
		if err != nil {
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
	srv.wg.Go(func() {
		err := srv.app.Listener(listener, fiber.ListenConfig{
			DisableStartupMessage: true,
			ListenerNetwork:       srv.config.Network,
		})
		if err != nil {
			srv.options.Logger.ErrorContext(
				srv.ctx,
				"http server listen failed",
				"server", srv.String(),
				"id", srv.options.ID,
				"name", srv.options.Name,
				"error", err.Error(),
			)

			return
		}

		srv.options.Logger.InfoContext(
			srv.ctx,
			"http server closed",
			"server", srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
			"addr", srv.addr.String(),
		)
	})

	srv.options.Logger.InfoContext(
		srv.ctx,
		"http server listened",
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
func (srv *FiberServer) Stop() error {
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

	// Use the fiber-level shutdown, then close our own listener as a
	// backstop: if Stop wins the race against Serve registering the
	// socket with fasthttp, shutdown alone never unblocks Accept.
	// Closing an already-closed listener only logs; double-close via
	// fasthttp + us is harmless (second Close returns an error we log).
	var errs error
	if err := app.ShutdownWithTimeout(timeout); err != nil && !utils.IsClosedConnError(err) {
		srv.options.Logger.ErrorContext(
			srv.ctx,
			"fiber server shutdown failed",
			"server", srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
			"error", err.Error(),
		)
		errs = errors.Join(errs, err)
		// fasthttp reports an exceeded ShutdownWithTimeout as
		// context.DeadlineExceeded; surface it as ErrShutdownTimeout
		// (mirrors the gRPC server) so callers can errors.Is on it.
		if errors.Is(err, context.DeadlineExceeded) {
			errs = errors.Join(errs, ErrShutdownTimeout)
		}
	}

	if ln := srv.listener; ln != nil {
		if err := ln.Close(); err != nil {
			srv.options.Logger.DebugContext(
				srv.ctx,
				"fiber listener close (already closed by shutdown)",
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
func (srv *FiberServer) Running() bool {
	srv.RLock()
	defer srv.RUnlock()

	return srv.running
}

// Addr returns the address.
func (srv *FiberServer) Addr() net.Addr {
	srv.RLock()
	defer srv.RUnlock()

	return srv.addr
}

// IP returns the IP.
func (srv *FiberServer) IP() net.IP {
	try := utils.AddrToIP(srv.Addr())
	if try == nil || try.IsUnspecified() {
		try, _ = utils.ObtainPreferIP(true)
	}

	return try
}

// Port returns the port.
func (srv *FiberServer) Port() int {
	return utils.AddrToPort(srv.Addr())
}

// AdvertiseAddr returns the advertise address.
func (srv *FiberServer) AdvertiseAddr() net.Addr {
	srv.RLock()
	defer srv.RUnlock()

	return srv.advertiseAddr
}

// AdvertiseIP returns the advertise IP.
func (srv *FiberServer) AdvertiseIP() net.IP {
	try := utils.AddrToIP(srv.AdvertiseAddr())
	if try == nil || try.IsUnspecified() {
		try, _ = utils.ObtainPreferIP(true)
	}

	return try
}

// AdvertisePort returns the advertise port.
func (srv *FiberServer) AdvertisePort() int {
	return utils.AddrToPort(srv.AdvertiseAddr())
}

// Metadata returns the metadata.
func (srv *FiberServer) Metadata() utils.Metadata {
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
func (srv *FiberServer) App() *fiber.App {
	return srv.app
}

// Use appends caller middleware. It must be called before Start and before
// Handle: Fiber matches routes in registration order, so a Use after a route
// would be shadowed by that route.
func (srv *FiberServer) Use(middleware ...fiber.Handler) error {
	if len(middleware) == 0 {
		return nil
	}

	srv.Lock()
	defer srv.Unlock()

	if srv.running || srv.stopping {
		return server.ErrServerRunning
	}

	args := make([]any, len(middleware))
	for i, handler := range middleware {
		args[i] = handler
	}

	srv.app.Use(args...)

	return nil
}

// Handle registers handlers.
func (srv *FiberServer) Handle(hdls ...Handler) {
	for _, hdl := range hdls {
		hdl.Register(srv.app)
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
	Register(app *fiber.App)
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
