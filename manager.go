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
 * @file manager.go
 * @package sicky
 * @author Dr.NP <np@herewe.tech>
 * @since 12/16/2024
 */

package sicky

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/pprof"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"
	"golang.org/x/sync/singleflight"

	"github.com/go-sicky/sicky/infra"
	"github.com/go-sicky/sicky/logger"
	"github.com/go-sicky/sicky/metrics"
	"github.com/go-sicky/sicky/openapi"
	"github.com/go-sicky/sicky/registry"
	"github.com/go-sicky/sicky/utils"
)

type componentHealth struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// HealthCheck probes one business component. A nil error means healthy;
// any error means unhealthy (the text is redacted on the wire, details
// go to the server log).
type HealthCheck func(ctx context.Context) error

var (
	healthCheckers   = make(map[string]HealthCheck)
	healthCheckersMu sync.RWMutex

	infraProbes   = make(map[string]func(context.Context) error)
	infraProbesMu sync.RWMutex
)

// RegisterHealthChecker adds a business health check merged into the
// /health and /ready component lists. Names must be unique; re-registering
// replaces the previous check. Unregister with UnregisterHealthChecker.
func RegisterHealthChecker(name string, check HealthCheck) {
	if name == "" || check == nil {
		return
	}

	healthCheckersMu.Lock()
	defer healthCheckersMu.Unlock()

	healthCheckers[name] = check
}

// UnregisterHealthChecker removes a business health check.
func UnregisterHealthChecker(name string) {
	healthCheckersMu.Lock()
	defer healthCheckersMu.Unlock()

	delete(healthCheckers, name)
}

// RegisterInfraProbe adds a custom infrastructure probe to /health and
// /ready. The built-in Redis/Bun/... probes remain; use a distinct name.
func RegisterInfraProbe(name string, probe func(context.Context) error) {
	if name == "" || probe == nil {
		return
	}

	infraProbesMu.Lock()
	defer infraProbesMu.Unlock()

	infraProbes[name] = probe
}

// UnregisterInfraProbe removes a custom infrastructure probe.
func UnregisterInfraProbe(name string) {
	infraProbesMu.Lock()
	defer infraProbesMu.Unlock()

	delete(infraProbes, name)
}

func snapshotInfraProbes() map[string]func(context.Context) error {
	infraProbesMu.RLock()
	defer infraProbesMu.RUnlock()

	out := make(map[string]func(context.Context) error, len(infraProbes))
	maps.Copy(out, infraProbes)

	return out
}

func snapshotHealthCheckers() map[string]HealthCheck {
	healthCheckersMu.RLock()
	defer healthCheckersMu.RUnlock()

	out := make(map[string]HealthCheck, len(healthCheckers))
	maps.Copy(out, healthCheckers)

	return out
}

// Manager is a sicky component.
type Manager struct {
	ctx     context.Context
	config  *ManagerConfig
	srv     *http.Server
	running bool

	cfgVar     *Config
	appName    string
	appVersion string

	// auth throttles failed bearer attempts on the guarded endpoints.
	auth authThrottle

	// healthProbes collapses concurrent /health and /ready fan-outs into
	// a single pass. The endpoints are unauthenticated by design and each
	// pass spawns 10 goroutines issuing 6 backend pings, so without this
	// a few thousand anonymous requests per second multiply into tens of
	// thousands of backend pings. Concurrent callers share one result;
	// sequential callers still each get a real-time pass, so readiness
	// never reports a stale reading.
	healthProbes singleflight.Group

	healthCacheMu         sync.Mutex
	healthCacheUntil      time.Time
	healthCacheComponents []componentHealth

	metricsRegistry *prometheus.Registry

	sync.RWMutex
	wg sync.WaitGroup
}

// NewManager creates a new Manager.
func NewManager(cfg *ManagerConfig, appName, appVersion string) *Manager {
	if cfg == nil {
		cfg = DefaultManagerConfig()
	} else {
		cfg = cfg.Ensure()
	}

	m := &Manager{
		ctx:        context.Background(),
		config:     cfg,
		appName:    appName,
		appVersion: appVersion,
	}

	m.metricsRegistry = prometheus.NewRegistry()

	// Register one at a time instead of MustRegister: metrics.Register is
	// keyed by name, so an application that aliases a collector under a
	// second name puts the same collector in this slice twice and
	// MustRegister panics — a registration convenience that kills the
	// process on the next Run. AlreadyRegistered is exactly that case.
	for _, c := range slices.Collect(maps.Values(metrics.GetAll())) {
		if err := m.metricsRegistry.Register(c); err != nil {
			if _, ok := errors.AsType[prometheus.AlreadyRegisteredError](err); !ok {
				logger.Warn("metrics collector registration failed", "error", err.Error())
			}
		}
	}

	return m
}

// Context returns the component context.
func (m *Manager) Context() context.Context {
	return m.ctx
}

// Server is part of the public API.
func (m *Manager) Server() *http.Server {
	return m.srv
}

// Addr returns the address.
func (m *Manager) Addr() string {
	m.RLock()
	srv := m.srv
	cfg := m.config
	m.RUnlock()
	if srv == nil {
		return ""
	}

	return utils.Advertise(srv.Addr, cfg.AdvertiseAddress, "tcp").String()
}

// Port returns the port.
func (m *Manager) Port() int {
	m.RLock()
	srv := m.srv
	m.RUnlock()
	if srv == nil {
		return 0
	}

	_, port, _ := net.SplitHostPort(srv.Addr)
	portV, _ := strconv.Atoi(port)

	return portV
}

// ApplyReloadConfig applies the manager settings that can change without a
// restart and returns the names of those that cannot.
//
// The listener address, TLS material, timeouts and endpoint paths are bound
// when Start builds the http.Server and its mux, so a reload cannot apply
// them. They are reported rather than silently dropped: an operator who edits
// the bind address and sees a successful reload would otherwise believe the
// process moved.
func (m *Manager) ApplyReloadConfig(next *ManagerConfig) []string {
	if next == nil {
		return nil
	}

	next = next.Ensure()

	m.Lock()
	defer m.Unlock()

	if m.config == nil {
		m.config = next

		return nil
	}

	cur := m.config
	ignored := make([]string, 0, 12)

	if next.Address != cur.Address {
		ignored = append(ignored, "manager.address")
	}

	if next.AdvertiseAddress != cur.AdvertiseAddress {
		ignored = append(ignored, "manager.advertise_address")
	}

	if (next.Enable == nil) != (cur.Enable == nil) || (next.Enable != nil && *next.Enable != *cur.Enable) {
		ignored = append(ignored, "manager.enable")
	}

	if next.EnableSwagger != cur.EnableSwagger {
		ignored = append(ignored, "manager.enable_swagger")
	}

	if next.EnablePprof != cur.EnablePprof {
		ignored = append(ignored, "manager.enable_pprof")
	}

	if next.EnableOpenAPI != cur.EnableOpenAPI {
		ignored = append(ignored, "manager.enable_openapi")
	}

	if next.TLSCertPEM != cur.TLSCertPEM || next.TLSKeyPEM != cur.TLSKeyPEM {
		ignored = append(ignored, "manager.tls_cert_pem/manager.tls_key_pem")
	}

	if next.ReadTimeout != cur.ReadTimeout {
		ignored = append(ignored, "manager.read_timeout")
	}

	if next.WriteTimeout != cur.WriteTimeout {
		ignored = append(ignored, "manager.write_timeout")
	}

	if next.IdleTimeout != cur.IdleTimeout {
		ignored = append(ignored, "manager.idle_timeout")
	}

	if next.ShutdownTimeout != cur.ShutdownTimeout {
		ignored = append(ignored, "manager.shutdown_timeout")
	}

	paths := []struct {
		field string
		prev  string
		next  string
	}{
		{"manager.metrics_path", cur.MetricsPath, next.MetricsPath},
		{"manager.health_path", cur.HealthPath, next.HealthPath},
		{"manager.live_path", cur.LivePath, next.LivePath},
		{"manager.ready_path", cur.ReadyPath, next.ReadyPath},
		{"manager.version_path", cur.VersionPath, next.VersionPath},
		{"manager.info_path", cur.InfoPath, next.InfoPath},
		{"manager.swagger_path", cur.SwaggerPath, next.SwaggerPath},
		{"manager.config_path", cur.ConfigPath, next.ConfigPath},
		{"manager.service_pool_path", cur.ServicePoolPath, next.ServicePoolPath},
		{"manager.openapi_path", cur.OpenAPIPath, next.OpenAPIPath},
	}

	for _, p := range paths {
		if p.prev != p.next {
			ignored = append(ignored, p.field)
		}
	}

	cur.AuthToken = next.AuthToken
	cur.ProtectMetrics = next.ProtectMetrics
	cur.ExposeConfig = next.ExposeConfig
	cur.HealthCacheTTL = next.HealthCacheTTL
	cur.AllowedHosts = append([]string(nil), next.AllowedHosts...)

	return ignored
}

// SetRootConfig replaces the configuration /config exposes.
func (m *Manager) SetRootConfig(cfg *Config) {
	m.Lock()
	defer m.Unlock()

	m.cfgVar = cfg
}

// Start starts the component.
func (m *Manager) Start() error {
	m.Lock()
	if m.running {
		m.Unlock()

		return nil
	}

	if m.config == nil {
		m.config = DefaultManagerConfig()
	} else {
		m.config = m.config.Ensure()
	}

	cfg := m.config
	m.Unlock()

	// A half-configured TLS must never silently serve plaintext, and
	// config-driven paths must never panic the mux registration.
	if err := cfg.Validate(); err != nil {
		logger.Logger.ErrorContext(
			m.ctx,
			"manager configuration invalid",
			"error", err.Error(),
		)

		return err
	}

	srv := &http.Server{
		Addr:              cfg.Address,
		ReadTimeout:       time.Duration(cfg.ReadTimeout) * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      time.Duration(cfg.WriteTimeout) * time.Second,
		IdleTimeout:       time.Duration(cfg.IdleTimeout) * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	// servePlaintext reports whether the listener runs without TLS.
	servePlaintext := true
	if cfg.TLSCertPEM != "" && cfg.TLSKeyPEM != "" {
		cert, err := tls.X509KeyPair([]byte(cfg.TLSCertPEM), []byte(cfg.TLSKeyPEM))
		if err != nil {
			logger.Logger.ErrorContext(
				m.ctx,
				"manager TLS certification failed",
				"error", err.Error(),
			)

			return err
		}

		srv.TLSConfig = &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
		}

		servePlaintext = false
	}

	metricsHandler := m.metrics()
	if cfg.ProtectMetrics {
		metricsHandler = m.guardSensitive(metricsHandler)
	}

	if cfg.EnablePprof {
		if err := pprofPathConflict(cfg); err != nil {
			return err
		}
	}

	mux := http.NewServeMux()
	mux.Handle(cfg.MetricsPath, metricsHandler)
	mux.Handle(cfg.HealthPath, m.health())
	mux.Handle(cfg.LivePath, m.live())
	mux.Handle(cfg.ReadyPath, m.ready())
	mux.Handle(cfg.VersionPath, m.version())
	mux.Handle(cfg.InfoPath, m.info())
	mux.Handle(cfg.ConfigPath, m.guardSensitive(m.cfg()))
	mux.Handle(cfg.ServicePoolPath, m.guardSensitive(m.servicePool()))

	if cfg.EnablePprof {
		pprofMux := http.NewServeMux()
		pprofMux.HandleFunc("/debug/pprof/", pprof.Index)
		pprofMux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		pprofMux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		pprofMux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		pprofMux.HandleFunc("/debug/pprof/trace", pprof.Trace)
		mux.Handle("/debug/pprof/", m.guardSensitive(pprofMux))
	}

	if cfg.EnableOpenAPI {
		mux.Handle(cfg.OpenAPIPath, openapi.Default().Handler(openapi.Info{
			Title:       m.appName,
			Version:     m.appVersion,
			Description: "Code-first OpenAPI document served by sicky.",
		}))
	}

	srv.Handler = mux

	// Bind synchronously so a port conflict is a real Start error instead
	// of a log-only failure the orchestrator never learns about.
	listener, err := net.Listen("tcp", cfg.Address)
	if err != nil {
		logger.Logger.ErrorContext(
			m.ctx,
			"manager listen failed",
			"address", cfg.Address,
			"error", err.Error(),
		)

		return err
	}

	srv.Addr = listener.Addr().String()

	// Publish server + running atomically so a concurrent Stop can never
	// orphan the listener (Stop either sees running=false and returns, or
	// sees the full state and shuts it down).
	m.Lock()
	if m.running {
		// A concurrent Start raced in and won; discard this listener.
		m.Unlock()
		_ = listener.Close()

		return nil
	}

	// Add to the wait group before publishing running: a Stop that lands
	// between the two would see running=true, Shut down a server that is
	// not serving yet, find the counter at zero and return - after which
	// this Add would race with its already-returned Wait (WaitGroup
	// misuse: Add called concurrently with Wait).
	m.wg.Add(1)
	m.srv = srv
	m.running = true
	m.healthCacheMu.Lock()
	m.healthCacheUntil = time.Time{}
	m.healthCacheComponents = nil
	m.healthCacheMu.Unlock()
	m.Unlock()

	if cfg.AuthToken == "" && isExternalListen(cfg.Address) {
		logger.Logger.WarnContext(
			m.ctx,
			"manager listens on external address without AuthToken; /config and /services are loopback-only",
			"address", cfg.Address,
		)
	}

	go func(s *http.Server, l net.Listener, useTLS bool) {
		defer m.wg.Done()

		var err error
		if useTLS {
			// Certificates are already loaded into s.TLSConfig;
			// empty cert/key file names keep ServeTLS from touching disk.
			err = s.ServeTLS(l, "", "")
		} else {
			err = s.Serve(l)
		}

		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Logger.ErrorContext(
				m.ctx,
				"manager server listen failed",
				"error", err.Error(),
			)
			m.Lock()
			m.running = false
			m.Unlock()

			return
		}

		logger.Logger.InfoContext(
			m.ctx,
			"manager server closed",
		)
	}(srv, listener, !servePlaintext)

	logger.Logger.InfoContext(
		m.ctx,
		"manager server started",
		"address", m.Addr(),
		"port", m.Port(),
		"tls", !servePlaintext,
	)

	return nil
}

// Stop stops the component and releases resources.
func (m *Manager) Stop() error {
	m.Lock()
	if !m.running {
		m.Unlock()

		return nil
	}

	srv := m.srv
	cfg := m.config
	m.Unlock()

	if srv == nil {
		m.Lock()
		m.running = false
		m.Unlock()

		return nil
	}

	timeout := 5 * time.Second
	if cfg != nil && cfg.ShutdownTimeout > 0 {
		timeout = time.Duration(cfg.ShutdownTimeout) * time.Second
	}

	// Defensive: never block forever on a cancelless context.
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	serr := srv.Shutdown(ctx)
	cancel()
	if serr != nil && !errors.Is(serr, http.ErrServerClosed) {
		// Force-close the listener and remaining connections so the
		// serve goroutine and the wait below always terminate.
		_ = srv.Close()
	}

	// Bound the wait: a stuck handler must never wedge shutdown forever.
	waitDone := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(waitDone)
	}()

	select {
	case <-waitDone:
	case <-time.After(timeout + time.Second):
		serr = errors.Join(serr, errors.New("manager shutdown timed out"))
	}

	logger.Logger.InfoContext(
		m.ctx,
		"manager server shutdown",
	)

	m.Lock()
	m.running = false
	m.Unlock()

	if serr != nil && !errors.Is(serr, http.ErrServerClosed) {
		return serr
	}

	return nil
}

/* {{{ [Manager] */
// authMaxFailures is how many wrong bearer tokens are accepted inside
// one window before the endpoint answers 429 instead of 401.
const authMaxFailures = 10

// authWindow is the failure window; tests shorten it.
var authWindow = time.Minute

// authMaxSources caps the per-source throttle table. Bounded because the key
// is derived from a request attribute a caller controls, so an unauthenticated
// flood would otherwise grow it without limit — the same reasoning as
// server/udp's MaxRateLimitSources.
const authMaxSources = 4096

// authSourceKey returns the throttle key for a request: its remote IP without
// the ephemeral port, so one NAT-ed client shares a bucket rather than getting a
// fresh allowance on every reconnect. Returns "unknown" when RemoteAddr cannot
// be parsed, which lumps those together into one shared bucket.
func authSourceKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}

	if ip := net.ParseIP(strings.TrimSpace(host)); ip != nil {
		return ip.String()
	}

	return "unknown"
}

// authThrottle bounds failed bearer attempts on the debug endpoints.
//
// The comparison itself is constant-time, which keeps the cost per
// attempt flat - so brute force is limited by attempt count, not by
// timing. It never sleeps: a slow response would tie up a goroutine per
// attempt, while refusing outright has the same effect on an attacker
// and none on a legitimate client (which resets the counter on success).
// authThrottle bounds failed bearer attempts on the debug endpoints.
//
// Counters are per source. They used to be a single process-global counter, so
// ten wrong tokens from anywhere denied /config and /services to every caller
// for the rest of the window — a misconfigured scraper could take the manager's
// debug surface down for the whole network. The table is bounded because the
// key comes from a request attribute an attacker influences.
type authThrottle struct {
	mu      sync.Mutex
	sources map[string]*authSource
}

// authSource is one source's consecutive-failure record.
type authSource struct {
	failures int
	window   time.Time
}

// blocked reports whether source has exhausted its attempts inside the current
// window. It does not mutate: guardSensitive calls it only after the token
// comparison failed, so it never gates a valid credential.
func (t *authThrottle) blocked(source string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	s, ok := t.sources[source]
	if !ok {
		return false
	}

	if time.Since(s.window) >= authWindow {
		return false
	}

	return s.failures >= authMaxFailures
}

// fail records a rejected attempt for source.
func (t *authThrottle) fail(source string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.sources == nil {
		t.sources = make(map[string]*authSource, authMaxSources)
	}

	// Bound the table: drop expired entries first, and if it is still full,
	// start over. Both paths degrade the throttle rather than the memory bound,
	// which is the right trade — the comparison stays constant-time, so losing
	// per-source fidelity only costs a 429-vs-401 distinction.
	if len(t.sources) >= authMaxSources {
		for k, v := range t.sources {
			if time.Since(v.window) >= authWindow {
				delete(t.sources, k)
			}
		}

		if len(t.sources) >= authMaxSources {
			clear(t.sources)
		}
	}

	s, ok := t.sources[source]
	if !ok || time.Since(s.window) >= authWindow {
		s = &authSource{window: time.Now()}
		t.sources[source] = s
	}

	s.failures++
}

// reset clears the failure count after a successful authentication.
func (t *authThrottle) reset(source string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	delete(t.sources, source)
}

// guardSensitive enforces Bearer auth on debug/topology endpoints
// (/config, /services) when AuthToken is set. Without a token, only
// loopback clients may reach them, so a default external bind (:8888)
// does not leak config or topology. /metrics stays public unless
// ManagerConfig.ProtectMetrics opts into the same guard.
func (m *Manager) guardSensitive(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.RLock()
		token := ""
		listenAddr := ""
		var allowedHosts []string
		if m.config != nil {
			token = m.config.AuthToken
			listenAddr = m.config.Address
			allowedHosts = m.config.AllowedHosts
		}

		m.RUnlock()
		if token != "" {
			source := authSourceKey(r)

			got := r.Header.Get("Authorization")
			want := "Bearer " + token
			// Compare equal-length digests so a length mismatch does not
			// short-circuit into a timing oracle on the token length.
			gotSum := sha256.Sum256([]byte(got))
			wantSum := sha256.Sum256([]byte(want))
			if subtle.ConstantTimeCompare(gotSum[:], wantSum[:]) != 1 {
				// Throttle *after* the comparison, never before it. It used to
				// be checked first and the counter only cleared on success —
				// unreachable while blocked — so ten wrong tokens locked every
				// caller, valid credentials included, for a whole window with
				// no self-recovery. The comparison is constant-time and flat,
				// so gating it behind a counter bought no brute-force
				// resistance; it only denied service.
				if m.auth.blocked(source) {
					w.WriteHeader(http.StatusTooManyRequests)

					return
				}

				m.auth.fail(source)
				w.WriteHeader(http.StatusUnauthorized)

				return
			}

			m.auth.reset(source)
			next.ServeHTTP(w, r)

			return
		}

		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			w.WriteHeader(http.StatusForbidden)

			return
		}

		ip := net.ParseIP(strings.TrimSpace(host))
		if ip == nil || !ip.IsLoopback() {
			w.WriteHeader(http.StatusForbidden)

			return
		}

		// A rebound hostname still connects to loopback, so the peer check
		// above passes for a browser page that re-resolved to 127.0.0.1.
		// The Host header is the last signal separating that from a local
		// process or a reverse proxy on this machine.
		if !hostAllowed(r.Host, listenAddr, allowedHosts) {
			w.WriteHeader(http.StatusForbidden)

			return
		}

		next.ServeHTTP(w, r)
	})
}

// hostAllowed reports whether a request's Host header identifies this
// manager: a loopback name, the address it listens on, or an explicitly
// allowed host.
func hostAllowed(host, listenAddr string, allowedHosts []string) bool {
	normalized := utils.NormalizeHost(host)
	if normalized == "" {
		// No Host at all: browsers always send one (HTTP/1.1 Host,
		// HTTP/2 :authority), so a rebound attack cannot land here - only
		// bare HTTP/1.0-style clients and tests omit it.
		return true
	}

	if utils.IsLoopbackHost(normalized) {
		return true
	}

	if bound := utils.NormalizeHost(listenAddr); bound != "" && bound == normalized {
		return true
	}

	for _, allowed := range allowedHosts {
		if utils.NormalizeHost(allowed) == normalized {
			return true
		}
	}

	return false
}

func pprofPathConflict(cfg *ManagerConfig) error {
	for _, path := range []string{
		cfg.MetricsPath,
		cfg.HealthPath,
		cfg.LivePath,
		cfg.ReadyPath,
		cfg.VersionPath,
		cfg.InfoPath,
		cfg.ConfigPath,
		cfg.ServicePoolPath,
		cfg.OpenAPIPath,
	} {
		if path == "/debug/pprof" || strings.HasPrefix(path, "/debug/pprof/") {
			return fmt.Errorf("%w: %q conflicts with the pprof subtree", ErrManagerInvalidPath, path)
		}
	}

	return nil
}

func isExternalListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		// ":8888" style or unparsable: treat bare ":port" as external.
		return strings.HasPrefix(strings.TrimSpace(addr), ":")
	}

	host = strings.TrimSpace(host)
	if host == "" || host == "0.0.0.0" || host == "::" {
		return true
	}

	ip := net.ParseIP(host)

	return ip == nil || !ip.IsLoopback()
}

// sanitizeValue redacts secret-looking keys/values before /config exposure.
// Connection-string keys (uri/url/broker/addresses/...) are redacted because
// they commonly embed userinfo; plain usernames/client IDs are left visible
// for debugging (/config itself is already auth-or-loopback gated).
//
// The implementation lives in utils.SanitizeValue so `sicky config show`
// redacts exactly the same tree - the CLI used to keep its own, shorter
// list and leaked private keys, access keys and array entries.
func sanitizeValue(key string, val any) any {
	return utils.SanitizeValue(key, val)
}

func (m *Manager) sanitizedConfig() any {
	m.RLock()
	cfgVar := m.cfgVar
	m.RUnlock()

	if cfgVar == nil {
		return nil
	}

	raw, err := json.Marshal(cfgVar)
	if err != nil {
		return map[string]any{errorField: "config marshal failed"}
	}

	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return map[string]any{errorField: "config unmarshal failed"}
	}

	return sanitizeValue("", decoded)
}

func (m *Manager) metrics() http.Handler {
	return promhttp.HandlerFor(
		m.metricsRegistry,
		promhttp.HandlerOpts{
			Registry: m.metricsRegistry,
		},
	)
}

func (m *Manager) health() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.writeHealth(w, m.collectComponentHealth(r.Context()))
	})
}

// live reports process liveness only: no dependency probes, always 200
// while the manager itself serves. Use it for orchestrator liveness;
// use /ready (or /health) for readiness.
func (m *Manager) live() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": statusHealthy, "version": m.appVersion})
	})
}

// ready aggregates the same component list as /health: only real
// failures degrade it to 503.
func (m *Manager) ready() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.writeHealth(w, m.collectComponentHealth(r.Context()))
	})
}

func (m *Manager) writeHealth(w http.ResponseWriter, components []componentHealth) {
	type status struct {
		Status     string            `json:"status"`
		Version    string            `json:"version"`
		Components []componentHealth `json:"components"`
	}

	// Only real failures degrade overall status. "not_configured"
	// components are reported but do not fail readiness.
	overall := statusHealthy
	for _, c := range components {
		if c.Status == statusUnhealthy {
			overall = "degraded"
			break
		}
	}

	w.Header().Set("Content-Type", "application/json")
	if overall == "degraded" {
		w.WriteHeader(http.StatusServiceUnavailable)
	}

	_ = json.NewEncoder(w).Encode(
		&status{
			Status:     overall,
			Version:    m.appVersion,
			Components: components,
		},
	)
}

// Health status literals and well-known component names shared by the
// collector, the check dispatch switch, and the JSON envelopes.
const (
	statusHealthy   = "healthy"
	statusUnhealthy = "unhealthy"

	// errorField is the JSON key for error envelopes (kept identical to
	// the slog "error" field name by convention).
	errorField = "error"

	componentRedis      = "redis"
	componentBun        = "bun"
	componentClickhouse = "clickhouse"
	componentMongo      = "mongo"
	componentElastic    = "elastic"
	componentS3         = "s3"
	componentRistretto  = "ristretto"
	componentBadger     = "badger"
	componentNATS       = "nats"
	componentMQTT       = "mqtt"
)

// healthCheckTimeout bounds one registered business checker.
const healthCheckTimeout = 2 * time.Second

// runCheck runs a health checker with its own deadline and reports a
// timeout instead of waiting for it.
//
// A checker that ignores its context (a bare mutex, a blocking dial with
// no timeout) would otherwise pin the endpoint for every caller: the
// response returns on the deadline and the orphaned goroutine is bounded
// by the caller's context, which the request cancels.
func runCheck(ctx context.Context, timeout time.Duration, check func(context.Context) error) error {
	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		// Business checkers are user code: a panic on this goroutine
		// would take the process down, since nothing above recovers it.
		defer func() {
			if rec := recover(); rec != nil {
				logger.Logger.ErrorContext(checkCtx,
					"health check panicked",
					"check", "business",
					"panic", fmt.Sprint(rec),
					"stack", string(debug.Stack()),
				)

				done <- fmt.Errorf("health check panicked: %v", rec)
			}
		}()

		done <- check(checkCtx)
	}()

	select {
	case err := <-done:
		return err
	case <-checkCtx.Done():
		return fmt.Errorf("health check did not return within %s: %w", timeout, checkCtx.Err())
	}
}

// collectComponentHealth returns a component probe.
//
// /health and /ready are unauthenticated and each probe fans out to 10
// goroutines issuing up to 6 backend pings, so concurrent scrapes (an
// orchestrator, a container probe, a load balancer and a human with curl all
// hitting it at once) used to multiply that fan-out. Concurrent callers
// share a single in-flight pass.
//
// The result is cached only when ManagerConfig.HealthCacheTTL is positive.
// The default (0) keeps the historical fresh-probe behavior: a caller that
// arrives after the previous pass finished gets its own probe, so readiness
// reports real state rather than a value up to a TTL old. The cache and the
// singleflight collapse are independent; enabling the cache does not turn
// deduplication into a staleness window by itself.
func (m *Manager) collectComponentHealth(reqCtx context.Context) []componentHealth {
	ttl := m.healthCacheTTL()

	if ttl > 0 {
		m.healthCacheMu.Lock()
		if time.Now().Before(m.healthCacheUntil) {
			components := append([]componentHealth(nil), m.healthCacheComponents...)
			m.healthCacheMu.Unlock()

			return components
		}
		m.healthCacheMu.Unlock()
	}

	// singleflight shares the first caller's result with the others, so the
	// leader's context would otherwise govern the probes for every waiter.
	//
	// Detach from it first. The leader's reqCtx is one scraper's HTTP request
	// context: if that scraper hangs up mid-probe, a bound leader would fail
	// every other scraper's fan-out too, and all of them would report
	// unhealthy for backends that are fine. WithoutCancel keeps the request's
	// values (trace and deadline metadata) while dropping its cancellation;
	// probeComponents then applies the real 2s bound.
	probeCtx := context.WithoutCancel(reqCtx)

	res, _, _ := m.healthProbes.Do("components", func() (any, error) {
		return m.probeComponents(probeCtx), nil
	})

	components, _ := res.([]componentHealth)

	if ttl > 0 {
		m.healthCacheMu.Lock()
		m.healthCacheUntil = time.Now().Add(ttl)
		m.healthCacheComponents = append([]componentHealth(nil), components...)
		m.healthCacheMu.Unlock()
	}

	return components
}

func (m *Manager) healthCacheTTL() time.Duration {
	m.RLock()
	defer m.RUnlock()

	if m.config == nil || m.config.HealthCacheTTL <= 0 {
		return 0
	}

	return time.Duration(m.config.HealthCacheTTL) * time.Second
}

// sortedInstanceNames returns the map keys in sorted order, so /health and
// the probe fan-out are deterministic across requests.
func sortedInstanceNames[T any](instances map[string]T) []string {
	names := make([]string, 0, len(instances))
	for name := range instances {
		names = append(names, name)
	}

	slices.Sort(names)

	return names
}

// probeComponents performs one real fan-out over the configured
// components. It is the singleflight leader body; see
// collectComponentHealth.
func (m *Manager) probeComponents(reqCtx context.Context) []componentHealth {
	ctx, cancel := context.WithTimeout(reqCtx, 2*time.Second)
	defer cancel()

	type checkDef struct {
		name string
		ping func(ctx context.Context) error
		// local reports configured-but-local-only state (no remote ping).
		local func() (configured bool, unhealthy bool)
		// configured reports whether the component/instance exists. It is
		// nil for local checks, which determine it themselves.
		configured func() bool
	}

	defs := []checkDef{
		{
			name:       componentRedis,
			configured: func() bool { return infra.GetRedis() != nil },
			ping: func(ctx context.Context) error {
				rdb := infra.GetRedis()
				if rdb == nil {
					return nil
				}

				return rdb.Ping(ctx).Err()
			},
		},
		{
			name:       componentBun,
			configured: func() bool { return infra.GetBun() != nil },
			ping: func(ctx context.Context) error {
				db := infra.GetBun()
				if db == nil {
					return nil
				}

				return db.PingContext(ctx)
			},
		},
		{
			name:       componentClickhouse,
			configured: func() bool { return infra.GetClickHouse() != nil },
			ping: func(ctx context.Context) error {
				ch := infra.GetClickHouse()
				if ch == nil {
					return nil
				}

				return ch.Ping(ctx)
			},
		},
		{
			name:       componentMongo,
			configured: func() bool { return infra.GetMongo() != nil },
			ping: func(ctx context.Context) error {
				mg := infra.GetMongo()
				if mg == nil {
					return nil
				}

				return mg.Ping(ctx, readpref.Primary())
			},
		},
		{
			name:       componentElastic,
			configured: func() bool { return infra.GetElastic() != nil },
			ping:       func(ctx context.Context) error { return infra.PingElastic(ctx) },
		},
		{
			// A bucket-less S3 client cannot be probed: PingS3 returns nil
			// for want of a bucket to HeadBucket, and reporting that as
			// "healthy" claimed a working endpoint that was never contacted.
			// not_configured is the honest status.
			name:       componentS3,
			configured: func() bool { return infra.GetS3() != nil && infra.GetS3Bucket() != "" },
			ping:       func(ctx context.Context) error { return infra.PingS3(ctx) },
		},
		{name: componentRistretto, local: func() (bool, bool) { return infra.GetRistretto() != nil, false }},
		{name: componentBadger, local: func() (bool, bool) { return infra.GetBadger() != nil, false }},
		{name: componentNATS, local: func() (bool, bool) {
			nc := infra.GetNATS()
			if nc == nil {
				return false, false
			}

			return true, !nc.IsConnected()
		}},
		{name: componentMQTT, local: func() (bool, bool) {
			mc := infra.GetMQTT()
			if mc == nil {
				return false, false
			}

			return true, !mc.IsConnected()
		}},
	}

	customProbes := snapshotInfraProbes()
	for _, name := range sortedInstanceNames(customProbes) {
		probe := customProbes[name]
		defs = append(defs, checkDef{
			name: name,
			ping: probe,
		})
	}

	// Named instances. The default alias is also in its component's snapshot,
	// so /health reports both "s3" and "s3:gallery" for the same client.
	redisNamed := infra.GetRedisInstances()
	for _, name := range sortedInstanceNames(redisNamed) {
		client := redisNamed[name]
		instanceName := name
		defs = append(defs, checkDef{
			name:       componentRedis + ":" + name,
			configured: func() bool { return infra.GetRedis(instanceName) != nil },
			ping:       func(ctx context.Context) error { return client.Ping(ctx).Err() },
		})
	}

	bunNamed := infra.GetBunInstances()
	for _, name := range sortedInstanceNames(bunNamed) {
		instance := bunNamed[name]
		instanceName := name
		defs = append(defs, checkDef{
			name:       componentBun + ":" + name,
			configured: func() bool { return infra.GetBun(instanceName) != nil },
			ping:       func(ctx context.Context) error { return instance.PingContext(ctx) },
		})
	}

	clickHouseNamed := infra.GetClickHouseInstances()
	for _, name := range sortedInstanceNames(clickHouseNamed) {
		instance := clickHouseNamed[name]
		instanceName := name
		defs = append(defs, checkDef{
			name:       componentClickhouse + ":" + name,
			configured: func() bool { return infra.GetClickHouse(instanceName) != nil },
			ping:       func(ctx context.Context) error { return instance.Ping(ctx) },
		})
	}

	mongoNamed := infra.GetMongoInstances()
	for _, name := range sortedInstanceNames(mongoNamed) {
		instance := mongoNamed[name]
		instanceName := name
		defs = append(defs, checkDef{
			name:       componentMongo + ":" + name,
			configured: func() bool { return infra.GetMongo(instanceName) != nil },
			ping:       func(ctx context.Context) error { return instance.Ping(ctx, readpref.Primary()) },
		})
	}

	elasticNamed := infra.GetElasticInstances()
	for _, name := range sortedInstanceNames(elasticNamed) {
		instance := name
		defs = append(defs, checkDef{
			name:       componentElastic + ":" + instance,
			configured: func() bool { return infra.GetElastic(instance) != nil },
			ping:       func(ctx context.Context) error { return infra.PingElastic(ctx, instance) },
		})
	}

	s3Named := infra.GetS3Instances()
	for _, name := range sortedInstanceNames(s3Named) {
		instance := name
		defs = append(defs, checkDef{
			name:       componentS3 + ":" + instance,
			configured: func() bool { return infra.GetS3(instance) != nil && infra.GetS3Bucket(instance) != "" },
			ping:       func(ctx context.Context) error { return infra.PingS3(ctx, instance) },
		})
	}

	ristrettoNamed := infra.GetRistrettoInstances()
	for _, name := range sortedInstanceNames(ristrettoNamed) {
		instanceName := name
		defs = append(defs, checkDef{
			name: componentRistretto + ":" + name,
			local: func() (bool, bool) {
				return infra.GetRistretto(instanceName) != nil, false
			},
		})
	}

	badgerNamed := infra.GetBadgerInstances()
	for _, name := range sortedInstanceNames(badgerNamed) {
		instanceName := name
		defs = append(defs, checkDef{
			name: componentBadger + ":" + name,
			local: func() (bool, bool) {
				return infra.GetBadger(instanceName) != nil, false
			},
		})
	}

	natsNamed := infra.GetNATSInstances()
	for _, name := range sortedInstanceNames(natsNamed) {
		instance := natsNamed[name]
		instanceName := name
		defs = append(defs, checkDef{
			name: componentNATS + ":" + name,
			local: func() (bool, bool) {
				if infra.GetNATS(instanceName) == nil {
					return false, false
				}

				return true, !instance.IsConnected()
			},
		})
	}

	mqttNamed := infra.GetMQTTInstances()
	for _, name := range sortedInstanceNames(mqttNamed) {
		instance := mqttNamed[name]
		instanceName := name
		defs = append(defs, checkDef{
			name: componentMQTT + ":" + name,
			local: func() (bool, bool) {
				if infra.GetMQTT(instanceName) == nil {
					return false, false
				}

				return true, !instance.IsConnected()
			},
		})
	}

	// Snapshot business checkers once: sizing + fill share the same snapshot
	// so a concurrent Register/Unregister cannot skew the slice bounds.
	bizChecks := snapshotHealthCheckers()
	cs := make([]componentHealth, len(defs)+len(bizChecks))
	var wg sync.WaitGroup
	for i, d := range defs {
		wg.Add(1)
		go func(i int, d checkDef) {
			// /health is unauthenticated and reachable by anyone: a
			// panicking probe must degrade that component, not the
			// process (this runs on its own goroutine, where nothing
			// recovers it).
			defer func() {
				if rec := recover(); rec != nil {
					logger.Logger.ErrorContext(ctx,
						"health check panicked",
						"component", d.name,
						"panic", fmt.Sprint(rec),
						"stack", string(debug.Stack()),
					)

					cs[i] = componentHealth{Name: d.name, Status: statusUnhealthy, Error: statusUnhealthy}
				}

				wg.Done()
			}()

			ch := componentHealth{Name: d.name, Status: "not_configured"}
			if d.ping != nil {
				// Determine configured state first without blocking.
				configured := true
				if d.configured != nil {
					configured = d.configured()
				}

				if !configured {
					cs[i] = ch

					return
				}

				start := time.Now()
				derr := d.ping(ctx)
				metrics.ManagerHealthCheckDuration.WithLabelValues(d.name).Observe(time.Since(start).Seconds())
				if err := derr; err != nil {
					ch.Status = statusUnhealthy
					// Never expose backend error text on the unauthenticated
					// /health endpoint (it leaks addresses/auth details).
					// The detail goes to the server log only.
					logger.Logger.ErrorContext(
						ctx,
						"health check failed",
						"component", d.name,
						"error", err.Error(),
					)
					ch.Error = statusUnhealthy
				} else {
					ch.Status = statusHealthy
				}

				cs[i] = ch

				return
			}

			if d.local != nil {
				configured, unhealthy := d.local()
				if !configured {
					cs[i] = ch

					return
				}

				ch.Status = statusHealthy
				if unhealthy {
					ch.Status = statusUnhealthy
					ch.Error = "disconnected"
				}

				cs[i] = ch
			}
		}(i, d)
	}

	wg.Wait()

	// Business checkers registered via RegisterHealthChecker join the
	// component list after the infra checks, on their own budget.
	//
	// Reusing the infra ctx made this phase start with whatever the ping
	// fan-out left of the 2s: one slow backend expired it, and every
	// checker then failed instantly with "did not return within 2s"
	// without ever running. /ready answered 503 for an application that
	// was never measured.
	bizCtx, bizCancel := context.WithTimeout(context.WithoutCancel(reqCtx), healthCheckTimeout)
	defer bizCancel()

	j := len(defs)
	for name, check := range bizChecks {
		ch := componentHealth{Name: name, Status: statusHealthy}
		start := time.Now()
		cerr := runCheck(bizCtx, healthCheckTimeout, check)
		metrics.ManagerHealthCheckDuration.WithLabelValues(name).Observe(time.Since(start).Seconds())
		if err := cerr; err != nil {
			ch.Status = statusUnhealthy
			ch.Error = statusUnhealthy
			logger.Logger.ErrorContext(
				ctx,
				"health check failed",
				"component", name,
				"error", err.Error(),
			)
		}

		cs[j] = ch
		j++
	}

	return cs
}

func (m *Manager) version() http.Handler {
	type version struct {
		Version string `json:"version"`
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(
			&version{
				Version: m.appVersion,
			},
		)
	})
}

func (m *Manager) info() http.Handler {
	type info struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(
			&info{
				Name:    m.appName,
				Version: m.appVersion,
			},
		)
	})
}

func (m *Manager) cfg() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Start reassigns m.config under the write lock; reading it here
		// unlocked raced with a restart.
		m.RLock()
		expose := m.config.ExposeConfig
		m.RUnlock()

		if !expose {
			w.WriteHeader(http.StatusForbidden)

			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(m.sanitizedConfig())
	})
}

func (m *Manager) servicePool() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(registry.GetPool()); err != nil {
			// A marshal failure (e.g. a non-serializable instance) must
			// not silently produce an empty body.
			logger.Logger.ErrorContext(
				m.ctx,
				"service pool marshal failed",
				"error", err.Error(),
			)
		}
	})
}

/* }}} */

var (
	// managerApp is the running manager, if any. It is guarded because a
	// reload may read it while shutdown clears it.
	managerApp   *Manager
	managerAppMu sync.RWMutex
)

// currentManager returns the running manager, or nil.
func currentManager() *Manager {
	managerAppMu.RLock()
	defer managerAppMu.RUnlock()

	return managerApp
}

// setManagerApp publishes or clears the running manager.
func setManagerApp(m *Manager) {
	managerAppMu.Lock()
	defer managerAppMu.Unlock()

	managerApp = m
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
