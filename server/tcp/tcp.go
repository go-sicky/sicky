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
 * @file tcp.go
 * @package tcp
 * @author Dr.NP <np@herewe.tech>
 * @since 01/17/2025
 */

package tcp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/go-sicky/sicky/metrics"
	"github.com/go-sicky/sicky/server"
	"github.com/go-sicky/sicky/utils"
)

// TCPServer is a tcp component.
type TCPServer struct {
	config        *Config
	ctx           context.Context
	options       *server.Options
	running       bool
	stopping      bool
	addr          net.Addr
	advertiseAddr net.Addr
	conn          net.Listener
	metadata      utils.Metadata
	// handlers is lock-free (atomic snapshot) so I/O goroutines never
	// block on registration and Stop can Wait without self-deadlock.
	handlers  atomic.Pointer[[]Handler]
	pool      *Pool
	purgeDone chan struct{}
	conns     map[net.Conn]struct{}
	connsMu   sync.Mutex

	sync.RWMutex
	// wg tracks live connections only. acceptWg tracks the accept loop
	// and the reaper: Stop waits for acceptWg first, after which no new
	// conn Add can occur, so the later wg.Wait is race-free. (A single
	// WaitGroup would allow Add concurrent with Wait.)
	wg       sync.WaitGroup
	acceptWg sync.WaitGroup
}

// New creates a new instance.
//
// An unresolvable address is a startup configuration error, so the default
// logger terminates the process. Use NewWithError when the caller needs to
// handle that error itself.
func New(opts *server.Options, cfg *Config) *TCPServer {
	srv, err := NewWithError(opts, cfg)
	if err != nil {
		opts = opts.Ensure()
		opts.Logger.Fatal(
			"tcp server create failed",
			"server", "tcp",
			"id", opts.ID,
			"name", opts.Name,
			"error", err.Error(),
		)

		return nil
	}

	return srv
}

// NewWithError creates the TCP server and reports an unresolvable address
// instead of exiting the process.
func NewWithError(opts *server.Options, cfg *Config) (*TCPServer, error) {
	opts = opts.Ensure()
	negRead, negWrite, negSessions, negMsg := cfg.ReadTimeout, cfg.WriteTimeout, cfg.MaxSessions, cfg.MaxMessageBytes
	cfg = cfg.Ensure()
	if negRead < 0 || negWrite < 0 {
		// Ensure clamps negatives to 0 (= disabled deadlines): loud here
		// so a typo does not silently widen Slowloris exposure.
		opts.Logger.ErrorContext(
			opts.Context,
			"negative timeout clamped to 0 (deadlines disabled)",
			"read_timeout", negRead,
			"write_timeout", negWrite,
		)
	}

	if negSessions < 0 {
		opts.Logger.ErrorContext(
			opts.Context,
			"negative max_sessions clamped to 0 (unlimited)",
			"max_sessions", negSessions,
		)
	}

	if negMsg < 0 {
		opts.Logger.ErrorContext(
			opts.Context,
			"negative max_message_bytes clamped to 0 (unlimited)",
			"max_message_bytes", negMsg,
		)
	}

	if cfg.ReadTimeout == 0 && cfg.MaxSessions == 0 {
		// Defaults keep 0 = off, but a production TCP endpoint without
		// read deadlines or a session cap is exposed to Slowloris
		// connection drip: warn loudly, never silently change the
		// default.
		opts.Logger.WarnContext(
			opts.Context,
			"tcp flood protections disabled: set read_timeout and max_sessions for production",
			"read_timeout", cfg.ReadTimeout,
			"max_sessions", cfg.MaxSessions,
		)
	}

	if cfg.RequireProductionGuards && (cfg.ReadTimeout == 0 || cfg.MaxSessions == 0) {
		return nil, fmt.Errorf("%w: tcp requires read_timeout and max_sessions", server.ErrInsecureProductionConfig)
	}

	var (
		addr          net.Addr
		advertiseAddr net.Addr
		err           error
	)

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
			"server", "tcp",
			"id", opts.ID,
			"name", opts.Name,
			"address", cfg.Address,
		)
	}

	srv := &TCPServer{
		config:        cfg,
		ctx:           opts.Context,
		addr:          addr,
		advertiseAddr: advertiseAddr,
		running:       false,
		options:       opts,
		metadata:      utils.NewMetadata(),
		pool:          NewPool(cfg.MaxIdleDuration),
		conns:         make(map[net.Conn]struct{}),
	}

	srv.handlers.Store(&[]Handler{})

	srv.options.Logger.InfoContext(
		srv.ctx,
		"tcp server created",
		"server", srv.String(),
		"id", srv.options.ID,
		"name", srv.options.Name,
		"network", addr.Network(),
		"address", addr.String(),
	)

	server.Set(srv)

	return srv, nil
}

// Context returns the component context.
func (srv *TCPServer) Context() context.Context {
	return srv.ctx
}

// Options returns the runtime options.
func (srv *TCPServer) Options() *server.Options {
	return srv.options
}

// String returns a human-readable name.
func (srv *TCPServer) String() string {
	return "tcp"
}

// ID returns the unique instance ID.
func (srv *TCPServer) ID() uuid.UUID {
	return srv.options.ID
}

// Name returns the component name.
func (srv *TCPServer) Name() string {
	return srv.options.Name
}

// Running reports whether the component is running.
func (srv *TCPServer) Running() bool {
	srv.RLock()
	defer srv.RUnlock()

	return srv.running
}

// Addr returns the address.
func (srv *TCPServer) Addr() net.Addr {
	srv.RLock()
	defer srv.RUnlock()

	return srv.addr
}

// IP returns the IP.
func (srv *TCPServer) IP() net.IP {
	try := utils.AddrToIP(srv.Addr())
	if try == nil || try.IsUnspecified() {
		try, _ = utils.ObtainPreferIP(true)
	}

	return try
}

// Port returns the port.
func (srv *TCPServer) Port() int {
	return utils.AddrToPort(srv.Addr())
}

// AdvertiseAddr returns the advertise address.
func (srv *TCPServer) AdvertiseAddr() net.Addr {
	srv.RLock()
	defer srv.RUnlock()

	return srv.advertiseAddr
}

// AdvertiseIP returns the advertise IP.
func (srv *TCPServer) AdvertiseIP() net.IP {
	try := utils.AddrToIP(srv.AdvertiseAddr())
	if try == nil || try.IsUnspecified() {
		try, _ = utils.ObtainPreferIP(true)
	}

	return try
}

// AdvertisePort returns the advertise port.
func (srv *TCPServer) AdvertisePort() int {
	return utils.AddrToPort(srv.AdvertiseAddr())
}

// Metadata returns the metadata.
func (srv *TCPServer) Metadata() utils.Metadata {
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
func (srv *TCPServer) App() net.Listener {
	return srv.conn
}

// Handle registers handlers.
func (srv *TCPServer) Handle(hdls ...Handler) {
	// Lock-free append: publish a new slice so concurrent I/O
	// goroutines keep iterating a stable snapshot. The CAS loop lives in
	// server.AppendAtomicSlice and compares against the snapshot the new
	// slice was built from - a second Load for the compare value would
	// succeed on top of a concurrent registration and drop it.
	server.AppendAtomicSlice(&srv.handlers, hdls...)

	for _, hdl := range hdls {
		srv.options.Logger.DebugContext(
			srv.ctx,
			"tcp handler registered",
			"server", srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
			"handler", hdl.Name(),
		)
	}
}

// startReaper launches the idle-session recycler. Callers must hold the
// server Lock (Start) so the done channel cannot race with Stop.
func (srv *TCPServer) startReaper() {
	if srv.config.MaxIdleDuration <= 0 {
		return
	}

	interval := time.Duration(srv.config.MaxIdleDuration) * time.Second / 2
	interval = max(interval, time.Duration(MinReapIntervalSeconds)*time.Second)

	srv.purgeDone = make(chan struct{})
	done := srv.purgeDone
	srv.acceptWg.Go(func() {
		srv.pool.RunReaper(interval, done)
	})
}

// stopReaper halts the recycler started by startReaper.
func (srv *TCPServer) stopReaper() {
	if srv.purgeDone != nil {
		close(srv.purgeDone)
		srv.purgeDone = nil
	}
}

// snapshotHandlers returns a stable handler slice for event dispatch.
func (srv *TCPServer) snapshotHandlers() []Handler {
	if p := srv.handlers.Load(); p != nil {
		return *p
	}

	return nil
}

// unknownRemote labels endpoints whose address is unavailable.
const unknownRemote = "unknown"

// remoteAddrString nil-guards addresses of half-closed connections.
func remoteAddrString(c net.Conn) string {
	if c == nil {
		return unknownRemote
	}

	if addr := c.RemoteAddr(); addr != nil {
		return addr.String()
	}

	return unknownRemote
}

// safelyInvoke runs a handler callback with panic isolation: a panicking
// business handler must never kill the accept loop or a connection.
func (srv *TCPServer) safelyInvoke(op string, sess *Session, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			srv.options.Logger.ErrorContext(
				srv.ctx,
				"tcp handler panicked",
				"server", srv.String(),
				"id", srv.options.ID,
				"name", srv.options.Name,
				"handler_op", op,
				"remote", remoteAddrString(sess.Conn()),
				"panic", r,
			)
			err = nil
		}
	}()

	if e := fn(); e != nil {
		srv.options.Logger.ErrorContext(
			srv.ctx,
			"tcp data process error",
			"server", srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
			"network", srv.Addr().Network(),
			"address", srv.Addr().String(),
			"remote", remoteAddrString(sess.Conn()),
			"error", e.Error(),
		)
	}

	return nil
}

// Send sends data.
//
// It routes through the pooled session when the connection is known:
// Session.Send serializes concurrent writes and applies the configured
// write deadline. Writing the raw conn interleaved frames with a concurrent
// sess.Send and could block forever on a peer that stopped reading — the
// exact failure the session mutex exists to prevent.
func (srv *TCPServer) Send(c net.Conn, data []byte) error {
	if sess := srv.pool.GetByConn(c); sess != nil {
		if err := sess.Send(data); err != nil {
			return fmt.Errorf("tcp send (remote %s): %w", remoteAddrString(c), err)
		}

		return nil
	}

	// Unknown connection (not accepted by this server): no session exists
	// to lend a mutex or deadline, so write directly.
	if _, err := c.Write(data); err != nil {
		return fmt.Errorf("tcp send (remote %s): %w", remoteAddrString(c), err)
	}

	return nil
}

// Start starts the component.
func (srv *TCPServer) Start() error {
	var err error

	srv.RLock()
	running := srv.running
	stopping := srv.stopping
	srv.RUnlock()
	if running || stopping {
		if stopping {
			return utils.ErrStopTimeout
		}

		return nil
	}

	// Hooks run unlocked: they may call accessors (Addr/Port/...) which
	// take the read lock and would self-deadlock under the write lock.
	srv.options.RunBeforeStart()

	srv.Lock()
	if srv.running || srv.stopping {
		stopping := srv.stopping
		srv.Unlock()

		if stopping {
			return utils.ErrStopTimeout
		}

		return nil
	}

	srv.metadata.Set("server", srv.String())
	srv.metadata.Set("network", srv.addr.Network())
	srv.metadata.Set("address", srv.addr.String())
	srv.metadata.Set("advertise_address", srv.advertiseAddr.String())
	srv.metadata.Set("name", srv.options.Name)
	srv.metadata.Set("id", srv.options.ID.String())

	srv.conn, err = net.Listen(srv.addr.Network(), srv.addr.String())
	if err != nil {
		srv.Unlock()
		srv.options.Logger.ErrorContext(
			srv.ctx,
			"network listen failed",
			"server", srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
			"network", srv.addr.Network(),
			"address", srv.addr.String(),
			"error", err.Error(),
		)

		return fmt.Errorf("tcp listen (network %s address %s): %w", srv.addr.Network(), srv.addr.String(), err)
	}

	srv.addr = srv.conn.Addr()
	// New() composed the advertise address before the OS assigned an
	// ephemeral port; without this a `:0` bind would advertise port 0.
	// An explicit advertise_address is left untouched.
	if srv.config.AdvertiseAddress == "" {
		srv.advertiseAddr = srv.conn.Addr()
	}

	srv.startReaper()
	srv.acceptWg.Go(func() {
		backoff := utils.NewBackoff(50*time.Millisecond, time.Second)
		errLog := utils.NewLogSampler(5, time.Second)
		capLog := utils.NewLogSampler(1, time.Second)

		for {
			client, err := srv.conn.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					// Network closed
					srv.options.Logger.InfoContext(
						srv.ctx,
						"tcp connection closed",
						"server", srv.String(),
						"id", srv.options.ID,
						"name", srv.options.Name,
						"network", srv.addr.Network(),
						"address", srv.addr.String(),
					)

					break
				}

				// Transient errors (EMFILE/EINTR/…) must not kill the
				// accept loop: capped exponential backoff with jitter,
				// sampled logging so a persistent failure cannot log-DoS.
				if allow, suppressed := errLog.Allow(); allow {
					args := []any{
						"server", srv.String(),
						"id", srv.options.ID,
						"name", srv.options.Name,
						"network", srv.addr.Network(),
						"address", srv.addr.String(),
						"error", err.Error(),
					}

					if suppressed > 0 {
						args = append(args, "suppressed", suppressed)
					}

					srv.options.Logger.ErrorContext(srv.ctx, "tcp Accept failed", args...)
				}

				time.Sleep(backoff.Next())

				continue
			}

			backoff.Reset()

			var writeTimeout time.Duration
			if srv.config.WriteTimeout > 0 {
				writeTimeout = time.Duration(srv.config.WriteTimeout) * time.Second
			}

			// Enforce the session cap before allocating anything for
			// the peer (mirrors the UDP datagram-drop policy).
			if srv.config.MaxSessions > 0 && srv.pool.Length() >= srv.config.MaxSessions {
				// Sampled: a cap-reject storm under flood must not log-DoS.
				if allow, suppressed := capLog.Allow(); allow {
					args := []any{
						"server", srv.String(),
						"id", srv.options.ID,
						"name", srv.options.Name,
						"remote", remoteAddrString(client),
						"max_sessions", srv.config.MaxSessions,
					}

					if suppressed > 0 {
						args = append(args, "suppressed", suppressed)
					}

					srv.options.Logger.ErrorContext(srv.ctx, "tcp session cap reached, rejecting connection", args...)
				}

				_ = client.Close()
				metrics.ServerRejectedTotal.WithLabelValues("tcp", "session_cap").Inc()

				continue
			}

			sess := NewSessionWithTimeout(client, writeTimeout)
			srv.pool.Put(sess)
			hdls := srv.snapshotHandlers()
			for _, hdl := range hdls {
				h := hdl
				_ = srv.safelyInvoke("OnConnect", sess, func() error {
					return h.OnConnect(sess)
				})
			}

			// Register before spawning so Stop's Wait cannot miss the
			// connection: Stop holds the server Lock across Wait, and
			// the Add below is sequenced before the goroutine starts.
			srv.connsMu.Lock()
			srv.conns[client] = struct{}{}
			srv.connsMu.Unlock()
			metrics.ServerConnections.WithLabelValues("tcp").Inc()
			srv.wg.Add(1)
			go func(c net.Conn, sess *Session) {
				defer srv.wg.Done()
				defer metrics.ServerConnections.WithLabelValues("tcp").Dec()
				defer func() {
					srv.connsMu.Lock()
					delete(srv.conns, c)
					srv.connsMu.Unlock()
				}()
				// Remove the session from the pool immediately: ghost
				// entries pollute MaxSessions accounting and keep dead
				// connections alive until the idle reaper fires.
				defer srv.pool.RemoveByID(sess.ID)
				defer func() { _ = c.Close() }()
				// Last-resort panic guard; per-callback guards above
				// already isolate handler panics.
				defer func() {
					if r := recover(); r != nil {
						srv.options.Logger.ErrorContext(
							srv.ctx,
							"tcp connection panicked",
							"server", srv.String(),
							"id", srv.options.ID,
							"name", srv.options.Name,
							"remote", remoteAddrString(c),
							"panic", r,
						)
					}
				}()

				buff := make([]byte, srv.config.BufferSize)
				reader := bufio.NewReader(c)
				var totalBytes int64
			read: //nolint:gocritic // unlabelStmt: label documents the connection-read loop; break reads span 60 lines
				for {
					if srv.config.ReadTimeout > 0 {
						_ = c.SetReadDeadline(time.Now().Add(time.Duration(srv.config.ReadTimeout) * time.Second))
					}

					n, err := reader.Read(buff)
					if err != nil {
						if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) {
							break read
						}

						var nerr net.Error
						if errors.As(err, &nerr) && nerr.Timeout() {
							// Idle read deadline: keep the connection
							// until the pool reaper recycles it.
							continue
						}

						srv.options.Logger.ErrorContext(
							srv.ctx,
							"tcp Read error",
							"server", srv.String(),
							"id", srv.options.ID,
							"name", srv.options.Name,
							"network", srv.addr.Network(),
							"address", srv.addr.String(),
							"remote", remoteAddrString(c),
							"error", err.Error(),
						)
						for _, hdl := range srv.snapshotHandlers() {
							h := hdl
							_ = srv.safelyInvoke("OnError", sess, func() error {
								return h.OnError(sess, err)
							})
						}

						break read
					} else {
						sess.touch()
						if n > 0 {
							totalBytes += int64(n)
							if srv.config.MaxMessageBytes > 0 && totalBytes > srv.config.MaxMessageBytes {
								srv.options.Logger.ErrorContext(
									srv.ctx,
									"tcp connection exceeded message cap, closing",
									"server", srv.String(),
									"id", srv.options.ID,
									"name", srv.options.Name,
									"remote", remoteAddrString(c),
									"total_bytes", totalBytes,
									"max_message_bytes", srv.config.MaxMessageBytes,
								)
								metrics.ServerRejectedTotal.WithLabelValues("tcp", "message_cap").Inc()

								break read
							}

							dst := make([]byte, n)
							copy(dst, buff)
							start := time.Now()
							for _, hdl := range srv.snapshotHandlers() {
								h := hdl
								_ = srv.safelyInvoke("OnData", sess, func() error {
									return h.OnData(sess, dst)
								})
							}

							metrics.ObserveServerRequest("tcp", "data", "data", "ok", time.Since(start))
							metrics.ServerIOBytesTotal.WithLabelValues("tcp", "in").Add(float64(n))
						}
					}
				}

				for _, hdl := range srv.snapshotHandlers() {
					h := hdl
					_ = srv.safelyInvoke("OnClose", sess, func() error {
						return h.OnClose(sess)
					})
				}
			}(client, sess)
		}
	})

	srv.options.Logger.InfoContext(
		srv.ctx,
		"tcp server listened",
		"server", srv.String(),
		"id", srv.options.ID,
		"name", srv.options.Name,
		"network", srv.addr.Network(),
		"address", srv.addr.String(),
	)
	srv.running = true
	srv.Unlock()

	srv.options.RunAfterStart()

	return nil
}

// Stop stops the component and releases resources.
func (srv *TCPServer) Stop() error {
	// Check-and-flag under lock, then release: holding Lock across the
	// waits would starve all RLock readers for the whole drain.
	srv.Lock()
	if !srv.running || srv.stopping {
		srv.Unlock()

		return nil
	}

	srv.stopping = true
	listener := srv.conn
	srv.Unlock()

	// Hooks run unlocked: they may call accessors which take the read
	// lock and would self-deadlock under the write lock.
	srv.options.RunBeforeStop()

	var errs []error
	if err := listener.Close(); err != nil && !utils.IsClosedConnError(err) {
		srv.options.Logger.ErrorContext(
			srv.ctx,
			"network close failed",
			"server", srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
			"network", srv.addr.Network(),
			"address", srv.addr.String(),
			"error", err.Error(),
		)
		errs = append(errs, err)
	}

	// Phase 1: stop intake. Waiting for acceptWg first guarantees no
	// further conn wg.Add can occur, keeping the phase-2 Wait race-free.
	// The accept loop can be stuck inside a blocking OnConnect (it runs
	// inline), so this wait is bounded like phase 2 - otherwise a single
	// bad handler wedges the whole shutdown.
	srv.stopReaper()

	// tcp config stores seconds as int (see AGENTS duration-unit note).
	stopTimeout := time.Duration(srv.config.ShutdownTimeout) * time.Second
	drained := true

	if !utils.WaitGroupTimeout(&srv.acceptWg, stopTimeout, nil) {
		srv.options.Logger.WarnContext(
			srv.ctx,
			"tcp accept loop did not stop within shutdown_timeout; continuing",
			"server", srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
			"timeout", stopTimeout.String(),
		)

		errs = append(errs, utils.ErrStopTimeout)

		drained = false
	}

	// Phase 2: close tracked connections so handler goroutines observe
	// EOF and exit, then wait for them.
	srv.connsMu.Lock()
	for c := range srv.conns {
		// A connection the peer (or the session reaper) already closed
		// answers with ErrClosed; that is a completed close, not a failure.
		if err := c.Close(); err != nil && !utils.IsClosedConnError(err) {
			errs = append(errs, err)
		}
	}

	srv.connsMu.Unlock()

	// Bound the drain: a blocking handler must never wedge Stop forever.
	if !utils.WaitGroupTimeout(&srv.wg, stopTimeout, nil) {
		errs = append(errs, utils.ErrStopTimeout)

		drained = false
	}

	srv.Lock()
	srv.running = false

	// Clear stopping only when the drain actually finished. Clearing it
	// after a timeout let a Start bind a new listener while the old accept
	// loop was still alive and re-reading srv.conn, and let Start add to
	// the WaitGroup this Stop had already issued a Wait on.
	if drained {
		srv.stopping = false
	}

	srv.Unlock()

	srv.options.Logger.InfoContext(
		srv.ctx,
		"tcp server shutdown",
		"server", srv.String(),
		"id", srv.options.ID,
		"name", srv.options.Name,
		"network", srv.addr.Network(),
		"address", srv.addr.String(),
	)
	srv.options.RunAfterStop()

	return errors.Join(errs...)
}

/* {{{ [Handler]. */
type Handler interface {
	Name() string
	Type() string
	OnConnect(sess *Session) error
	OnClose(sess *Session) error
	OnError(sess *Session, err error) error
	OnData(sess *Session, data []byte) error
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
