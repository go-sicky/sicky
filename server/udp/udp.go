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
 * @since 09/17/2024
 */

package udp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/go-sicky/sicky/metrics"
	"github.com/go-sicky/sicky/server"
	"github.com/go-sicky/sicky/utils"
)

// ErrObtainUDPAddress is a shared udp value.
var ErrObtainUDPAddress = errors.New("obtain UDP address failed")

// ErrServerNotRunning is returned when Send is called on a stopped server.
var ErrServerNotRunning = errors.New("udp server is not running")

// Structured-log and metadata field keys. Every log call in this file
// emits the same "server"/"name" pair, so the literals are named once
// rather than repeated (goconst) and cannot drift apart between call
// sites, which would silently break field-based log indexing.
const (
	logFieldServer = "server"
	logFieldName   = "name"
)

/* {{{ [Server] */

// UDPServer : Server definition.
type UDPServer struct {
	config        *Config
	ctx           context.Context
	options       *server.Options
	running       bool
	stopping      bool
	addr          net.Addr
	advertiseAddr net.Addr
	conn          *net.UDPConn
	metadata      utils.Metadata
	// handlers is lock-free (atomic snapshot) so the packet loop never
	// blocks on registration and Stop can Wait without self-deadlock.
	handlers  atomic.Pointer[[]Handler]
	pool      *Pool
	purgeDone chan struct{}
	// rateWindow/rateCounts implement a fixed-window per-source packet
	// limiter (reflection/amplification guard), guarded by rateMu.
	rateMu     sync.Mutex
	rateWindow time.Time
	rateCounts map[string]int
	// rateLog samples the source-table overflow warning so a sustained
	// spoofed-source flood logs at most once a second instead of once
	// per dropped key.
	rateLog *utils.LogSampler

	sync.RWMutex
	wg sync.WaitGroup
}

// New UDP server.
//
// An unresolvable address is a startup configuration error, so the default
// logger terminates the process. Use NewWithError when the caller needs to
// handle that error itself.
func New(opts *server.Options, cfg *Config) *UDPServer {
	srv, err := NewWithError(opts, cfg)
	if err != nil {
		opts = opts.Ensure()
		opts.Logger.Fatal(
			"udp server create failed",
			"server", "udp",
			"id", opts.ID,
			"name", opts.Name,
			"error", err.Error(),
		)

		return nil
	}

	return srv
}

// NewWithError creates the UDP server and reports an unresolvable address
// instead of exiting the process.
func NewWithError(opts *server.Options, cfg *Config) (*UDPServer, error) {
	opts = opts.Ensure()
	negRead, negWrite, negSessions, negRate := cfg.ReadTimeout, cfg.WriteTimeout, cfg.MaxSessions, cfg.MaxPacketsPerSecond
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

	if negSessions < 0 || negRate < 0 {
		opts.Logger.ErrorContext(
			opts.Context,
			"negative limit clamped to 0 (unlimited)",
			"max_sessions", negSessions,
			"max_packets_per_second", negRate,
		)
	}

	if cfg.MaxPacketsPerSecond == 0 || cfg.MaxSessions == 0 {
		// Defaults keep 0 = off, but a production UDP endpoint without
		// rate and session caps is exposed to spoofed-source floods and
		// amplification abuse: warn loudly, never silently change the
		// default.
		opts.Logger.WarnContext(
			opts.Context,
			"udp flood protections disabled: set max_packets_per_second and max_sessions for production",
			"max_sessions", cfg.MaxSessions,
			"max_packets_per_second", cfg.MaxPacketsPerSecond,
		)
	}

	if cfg.RequireProductionGuards && (cfg.MaxPacketsPerSecond == 0 || cfg.MaxSessions == 0) {
		return nil, fmt.Errorf("%w: udp requires max_sessions and max_packets_per_second", server.ErrInsecureProductionConfig)
	}

	var (
		addr          net.Addr
		advertiseAddr net.Addr
		err           error
	)

	addr, err = net.ResolveUDPAddr(cfg.Network, cfg.Address)
	if err != nil {
		return nil, fmt.Errorf("%w: %q: %w", server.ErrInvalidAddress, cfg.Address, err)
	}

	if cfg.AdvertiseAddress != "" {
		advertiseAddr, err = net.ResolveUDPAddr(cfg.Network, cfg.AdvertiseAddress)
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
			"server", "udp",
			"id", opts.ID,
			"name", opts.Name,
			"address", cfg.Address,
		)
	}

	srv := &UDPServer{
		config:        cfg,
		ctx:           opts.Context,
		addr:          addr,
		advertiseAddr: advertiseAddr,
		running:       false,
		options:       opts,
		metadata:      utils.NewMetadata(),
		pool:          NewPool(cfg.MaxIdleDuration),
		rateCounts:    make(map[string]int),
		rateLog:       utils.NewLogSampler(1, time.Second),
	}

	srv.handlers.Store(&[]Handler{})

	srv.options.Logger.InfoContext(
		srv.ctx,
		"udp server created",
		logFieldServer, srv.String(),
		"id", srv.options.ID,
		logFieldName, srv.options.Name,
		"network", addr.Network(),
		"address", addr.String(),
	)

	server.Set(srv)

	return srv, nil
}

// Context returns the component context.
func (srv *UDPServer) Context() context.Context {
	return srv.ctx
}

// Options returns the runtime options.
func (srv *UDPServer) Options() *server.Options {
	return srv.options
}

// String returns a human-readable name.
func (srv *UDPServer) String() string {
	return "udp"
}

// ID returns the unique instance ID.
func (srv *UDPServer) ID() uuid.UUID {
	return srv.options.ID
}

// Name returns the component name.
func (srv *UDPServer) Name() string {
	return srv.options.Name
}

// Start starts the component.
func (srv *UDPServer) Start() error {
	var err error

	srv.RLock()
	running := srv.running
	stopping := srv.stopping
	srv.RUnlock()

	if running {
		return nil
	}

	// A Stop that timed out leaves `stopping` set until the loop really
	// drains. Starting now would write srv.conn/srv.addr and call srv.wg.Go
	// while that loop is still reading them and inside the very WaitGroup
	// the drain is waiting on. Say so instead of reporting success.
	if stopping {
		return utils.ErrStopTimeout
	}

	// Hooks run unlocked: they may call accessors (Addr/Port/...) which
	// take the read lock and would self-deadlock under the write lock.
	srv.options.RunBeforeStart()

	srv.Lock()
	if srv.running {
		srv.Unlock()

		return nil
	}

	if srv.stopping {
		srv.Unlock()

		return utils.ErrStopTimeout
	}

	srv.metadata.Set(logFieldServer, srv.String())
	srv.metadata.Set("network", srv.addr.Network())
	srv.metadata.Set("address", srv.addr.String())
	srv.metadata.Set("advertise_address", srv.advertiseAddr.String())
	srv.metadata.Set(logFieldName, srv.options.Name)
	srv.metadata.Set("id", srv.options.ID.String())
	c, ok := srv.addr.(*net.UDPAddr)
	if !ok {
		srv.Unlock()
		srv.options.Logger.ErrorContext(
			srv.ctx,
			"obtain UDP address failed",
			logFieldServer, srv.String(),
			"id", srv.options.ID,
			logFieldName, srv.options.Name,
			"network", srv.addr.Network(),
			"address", srv.addr.String(),
		)

		return ErrObtainUDPAddress
	}

	srv.conn, err = net.ListenUDP(
		srv.addr.Network(),
		c,
	)
	if err != nil {
		srv.Unlock()
		srv.options.Logger.ErrorContext(
			srv.ctx,
			"network listen failed",
			logFieldServer, srv.String(),
			"id", srv.options.ID,
			logFieldName, srv.options.Name,
			"network", srv.addr.Network(),
			"address", srv.addr.String(),
			"error", err.Error(),
		)

		return err
	}

	// The bound socket owns the real port (`:0` only exists after the
	// bind); keep the address, the advertise address and the metadata in
	// step with it. An explicit advertise_address is left untouched.
	srv.addr = srv.conn.LocalAddr()
	if srv.config.AdvertiseAddress == "" {
		srv.advertiseAddr = srv.conn.LocalAddr()
	}

	srv.metadata.Set("network", srv.addr.Network())
	srv.metadata.Set("address", srv.addr.String())

	srv.startReaper()
	srv.wg.Go(func() {
		backoff := utils.NewBackoff(50*time.Millisecond, time.Second)
		errLog := utils.NewLogSampler(5, time.Second)
		capLog := utils.NewLogSampler(1, time.Second)

		buff := make([]byte, srv.config.BufferSize)
		for {
			if srv.config.ReadTimeout > 0 {
				_ = srv.conn.SetReadDeadline(time.Now().Add(time.Duration(srv.config.ReadTimeout) * time.Second))
			}

			n, addr, err := srv.conn.ReadFromUDP(buff)
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					// Network closed
					srv.options.Logger.InfoContext(
						srv.ctx,
						"udp connection closed",
						logFieldServer, srv.String(),
						"id", srv.options.ID,
						logFieldName, srv.options.Name,
						"network", srv.addr.Network(),
						"address", srv.addr.String(),
					)

					break
				}

				// Transient errors (ENOBUFS/ICMP refused/…) must not
				// kill the packet loop: log (sampled) and keep serving.
				// Read deadlines surface as timeouts: just re-arm and
				// continue; idle sessions are recycled by the reaper.
				var nerr net.Error
				if errors.As(err, &nerr) && nerr.Timeout() {
					backoff.Reset()
					continue
				}

				if allow, suppressed := errLog.Allow(); allow {
					args := []any{
						logFieldServer, srv.String(),
						"id", srv.options.ID,
						logFieldName, srv.options.Name,
						"network", srv.addr.Network(),
						"address", srv.addr.String(),
						"error", err.Error(),
					}

					if suppressed > 0 {
						args = append(args, "suppressed", suppressed)
					}

					srv.options.Logger.ErrorContext(srv.ctx, "udp ReadFromUDP failed", args...)
				}

				// Persistent read failures (e.g. ENOBUFS under flood)
				// back off so the loop cannot hot-spin.
				time.Sleep(backoff.Next())

				continue
			}

			backoff.Reset()
			if n > 0 {
				// One addrKey per packet, for the rate limiter. The
				// session lookup below reuses addr directly rather than
				// this string — see the comment there.
				srcKey := addrKey(addr)
				if !srv.allowPacketKey(srcKey) {
					metrics.ServerRejectedTotal.WithLabelValues("udp", "rate_limit").Inc()

					continue
				}

				// GetByAddr, not GetByKey: GetByKey reads p.keys, which
				// Pool.Put populates only from sess.Key, and nothing in the
				// framework calls SetKey on a UDP session. Asking for the key
				// therefore missed on every datagram and minted a fresh
				// session each time — one OnConnect per packet, the pool
				// growing at the packet rate, and a single client's own
				// earlier packets filling MaxSessions so its later ones were
				// dropped as over-cap.
				//
				// Put indexes by address (p.addrs) and the loop already has
				// the address, so this asks the question Put answered.
				sess := srv.pool.GetByAddr(addr)
				if sess == nil {
					if srv.config.MaxSessions > 0 && srv.pool.Length() >= srv.config.MaxSessions {
						// Sampled: a cap-drop storm under flood must not log-DoS.
						if allow, suppressed := capLog.Allow(); allow {
							args := []any{
								logFieldServer, srv.String(),
								"id", srv.options.ID,
								logFieldName, srv.options.Name,
								"max_sessions", srv.config.MaxSessions,
							}

							if suppressed > 0 {
								args = append(args, "suppressed", suppressed)
							}

							srv.options.Logger.ErrorContext(srv.ctx, "udp session cap reached, dropping datagram", args...)
						}

						metrics.ServerRejectedTotal.WithLabelValues("udp", "session_cap").Inc()

						continue
					}

					var writeTimeout time.Duration
					if srv.config.WriteTimeout > 0 {
						writeTimeout = time.Duration(srv.config.WriteTimeout) * time.Second
					}

					sess = NewSessionWithTimeout(srv.conn, addr, writeTimeout)
					srv.pool.Put(sess)
					metrics.ServerConnections.WithLabelValues("udp").Inc()
					for _, hdl := range srv.snapshotHandlers() {
						h := hdl
						s := sess
						srv.safelyInvoke("OnConnect", s, addr, func() error {
							return h.OnConnect(s)
						})
					}
				}

				sess.touch()

				dst := make([]byte, n)
				copy(dst, buff)
				start := time.Now()
				for _, hdl := range srv.snapshotHandlers() {
					h := hdl
					s := sess
					srv.safelyInvoke("OnData", s, addr, func() error {
						return h.OnData(s, dst)
					})
				}

				metrics.ObserveServerRequest("udp", "datagram", "datagram", "ok", time.Since(start))
				metrics.ServerIOBytesTotal.WithLabelValues("udp", "in").Add(float64(n))
			}
		}
	})

	srv.options.Logger.InfoContext(
		srv.ctx,
		"udp server listened",
		logFieldServer, srv.String(),
		"id", srv.options.ID,
		logFieldName, srv.options.Name,
		"network", srv.addr.Network(),
		"address", srv.addr.String(),
	)
	srv.running = true
	srv.Unlock()

	srv.options.RunAfterStart()

	return nil
}

// Stop stops the component and releases resources.
func (srv *UDPServer) Stop() error {
	// Check-and-flag under lock, then release: holding Lock across the
	// wait would starve all RLock readers for the whole drain.
	srv.Lock()
	if !srv.running || srv.stopping {
		// Not running
		srv.Unlock()

		return nil
	}

	srv.stopping = true
	conn := srv.conn
	srv.Unlock()

	// Hooks run unlocked: they may call accessors which take the read
	// lock and would self-deadlock under the write lock.
	srv.options.RunBeforeStop()

	var errs error
	if err := conn.Close(); err != nil {
		srv.options.Logger.ErrorContext(
			srv.ctx,
			"network close failed",
			logFieldServer, srv.String(),
			"id", srv.options.ID,
			logFieldName, srv.options.Name,
			"network", srv.addr.Network(),
			"address", srv.addr.String(),
			"error", err.Error(),
		)
		errs = errors.Join(errs, err)
	}

	srv.stopReaper()

	// Drop stale sessions: they hold the just-closed conn, and after a
	// restart a returning client must re-fire OnConnect instead of
	// hitting a session whose Send fails with "use of closed connection".
	srv.pool.PurgeForce()
	metrics.ServerConnections.WithLabelValues("udp").Set(0)

	// Bound the drain: a blocking handler must never wedge Stop forever.
	//
	// onDrained clears `stopping`, and it must run only when the wait
	// actually returned. Clearing it unconditionally let a Start land while
	// the old loop was still inside a handler: that Start wrote srv.conn,
	// srv.addr and called srv.wg.Go — three data races against the live
	// loop, and a WaitGroup.Add concurrent with a Wait, which the runtime
	// may throw on. Same class as the guard added to server/websocket.
	stopTimeout := time.Duration(srv.config.ShutdownTimeout) * time.Second

	drained := utils.WaitGroupTimeout(&srv.wg, stopTimeout, func() {
		srv.Lock()
		srv.stopping = false
		srv.Unlock()
	})

	srv.Lock()
	srv.running = false
	srv.Unlock()

	if !drained {
		srv.options.Logger.WarnContext(
			srv.ctx,
			"udp packet loop did not stop within shutdown_timeout; continuing",
			logFieldServer, srv.String(),
			"id", srv.options.ID,
			"name", srv.options.Name,
			"timeout", stopTimeout.String(),
		)

		errs = errors.Join(errs, utils.ErrStopTimeout)
	}

	srv.options.Logger.InfoContext(
		srv.ctx,
		"udp server shutdown",
		logFieldServer, srv.String(),
		"id", srv.options.ID,
		logFieldName, srv.options.Name,
		"network", srv.addr.Network(),
		"address", srv.addr.String(),
	)
	srv.options.RunAfterStop()

	return errs
}

// Running reports whether the component is running.
func (srv *UDPServer) Running() bool {
	srv.RLock()
	defer srv.RUnlock()

	return srv.running
}

// Addr returns the address.
func (srv *UDPServer) Addr() net.Addr {
	srv.RLock()
	defer srv.RUnlock()

	return srv.addr
}

// IP returns the IP.
func (srv *UDPServer) IP() net.IP {
	try := utils.AddrToIP(srv.Addr())
	if try == nil || try.IsUnspecified() {
		try, _ = utils.ObtainPreferIP(true)
	}

	return try
}

// Port returns the port.
func (srv *UDPServer) Port() int {
	return utils.AddrToPort(srv.Addr())
}

// AdvertiseAddr returns the advertise address.
func (srv *UDPServer) AdvertiseAddr() net.Addr {
	srv.RLock()
	defer srv.RUnlock()

	return srv.advertiseAddr
}

// AdvertiseIP returns the advertise IP.
func (srv *UDPServer) AdvertiseIP() net.IP {
	try := utils.AddrToIP(srv.AdvertiseAddr())
	if try == nil || try.IsUnspecified() {
		try, _ = utils.ObtainPreferIP(true)
	}

	return try
}

// AdvertisePort returns the advertise port.
func (srv *UDPServer) AdvertisePort() int {
	return utils.AddrToPort(srv.AdvertiseAddr())
}

// Metadata returns the metadata.
func (srv *UDPServer) Metadata() utils.Metadata {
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
func (srv *UDPServer) App() *net.UDPConn {
	return srv.conn
}

// Handle registers handlers.
func (srv *UDPServer) Handle(hdls ...Handler) {
	// Lock-free append: publish a new slice so the packet loop keeps
	// iterating a stable snapshot. The CAS loop lives in
	// server.AppendAtomicSlice and compares against the snapshot the new
	// slice was built from - a second Load for the compare value would
	// succeed on top of a concurrent registration and drop it.
	server.AppendAtomicSlice(&srv.handlers, hdls...)

	for _, hdl := range hdls {
		srv.options.Logger.DebugContext(
			srv.ctx,
			"udp handler registered",
			logFieldServer, srv.String(),
			"id", srv.options.ID,
			logFieldName, srv.options.Name,
			"handler", hdl.Name(),
		)
	}
}

// snapshotHandlers returns a stable handler slice for event dispatch.
func (srv *UDPServer) snapshotHandlers() []Handler {
	if p := srv.handlers.Load(); p != nil {
		return *p
	}

	return nil
}

// startReaper launches the idle-session recycler. Callers must hold the
// server Lock (Start) so the done channel cannot race with Stop.
func (srv *UDPServer) startReaper() {
	if srv.config.MaxIdleDuration <= 0 {
		return
	}

	interval := time.Duration(srv.config.MaxIdleDuration) * time.Second / 2
	interval = max(interval, time.Duration(MinReapIntervalSeconds)*time.Second)

	srv.purgeDone = make(chan struct{})
	done := srv.purgeDone
	srv.wg.Go(func() {
		srv.pool.RunReaper(interval, done)
	})
}

// stopReaper halts the recycler started by startReaper.
func (srv *UDPServer) stopReaper() {
	if srv.purgeDone != nil {
		close(srv.purgeDone)
		srv.purgeDone = nil
	}
}

// allowPacket enforces the fixed-window per-source packet limit. A
// non-positive limit disables it.
func (srv *UDPServer) allowPacket(addr *net.UDPAddr) bool {
	return srv.allowPacketKey(addrKey(addr))
}

// allowPacketKey is allowPacket on a precomputed addrKey: the hot packet
// loop computes the key once and shares it with the session lookup so a
// packet formats the source address at most once.
func (srv *UDPServer) allowPacketKey(key string) bool {
	limit := srv.config.MaxPacketsPerSecond
	if limit <= 0 {
		return true
	}

	now := time.Now()
	srv.rateMu.Lock()
	defer srv.rateMu.Unlock()

	if now.Sub(srv.rateWindow) >= time.Second {
		srv.rateWindow = now
		clear(srv.rateCounts)
	}

	if srv.rateCounts[key] >= limit {
		return false
	}

	// The key is a client-supplied source address, and UDP lets a client
	// spoof it freely, so the table is bounded before it grows: once the
	// source table is full, an unseen key is dropped for the rest of the
	// window instead of inserting another entry. Without this a
	// spoofed-source flood of N distinct addresses inserted N entries
	// (plus N addrKey strings) per second, so the "mitigation" itself
	// became the memory-exhaustion vector. Known sources keep counting.
	if _, known := srv.rateCounts[key]; !known && len(srv.rateCounts) >= MaxRateLimitSources {
		if allow, suppressed := srv.rateLog.Allow(); allow {
			args := []any{
				logFieldServer, srv.String(),
				"id", srv.options.ID,
				logFieldName, srv.options.Name,
				"max_rate_limit_sources", MaxRateLimitSources,
			}

			if suppressed > 0 {
				args = append(args, "suppressed", suppressed)
			}

			srv.options.Logger.WarnContext(
				srv.ctx,
				"udp rate limit source table full, dropping packets from untracked sources",
				args...,
			)
		}

		return false
	}

	srv.rateCounts[key]++

	return true
}

// unknownRemote labels endpoints whose address is unavailable.
const unknownRemote = "unknown"

// safelyInvoke runs a handler callback with panic isolation: a panicking
// business handler must never kill the single packet loop.
func (srv *UDPServer) safelyInvoke(op string, sess *Session, addr *net.UDPAddr, fn func() error) {
	sessID := unknownRemote
	if sess != nil {
		sessID = sess.ID.String()
	}

	defer func() {
		if r := recover(); r != nil {
			remote := unknownRemote
			if addr != nil {
				remote = addr.String()
			}

			srv.options.Logger.ErrorContext(
				srv.ctx,
				"udp handler panicked",
				logFieldServer, srv.String(),
				"id", srv.options.ID,
				logFieldName, srv.options.Name,
				"handler_op", op,
				"session_id", sessID,
				"remote", remote,
				"panic", r,
			)
		}
	}()

	if err := fn(); err != nil {
		remote := unknownRemote
		if addr != nil {
			remote = addr.String()
		}

		srv.options.Logger.ErrorContext(
			srv.ctx,
			"udp data process error",
			logFieldServer, srv.String(),
			"id", srv.options.ID,
			logFieldName, srv.options.Name,
			"handler_op", op,
			"session_id", sessID,
			"remote", remote,
			"error", err.Error(),
		)
	}
}

// Send sends data.
func (srv *UDPServer) Send(c *net.UDPAddr, data []byte) error {
	srv.RLock()
	conn := srv.conn
	running := srv.running
	srv.RUnlock()

	if !running || conn == nil {
		return ErrServerNotRunning
	}

	if c == nil {
		return ErrNilSessionAddr
	}

	_, err := conn.WriteToUDP(data, c)

	return err
}

/* }}} */

/* {{{ [Handler]. */
type Handler interface {
	Name() string
	Type() string
	OnConnect(sess *Session) error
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
