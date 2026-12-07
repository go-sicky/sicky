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
 * @file grpc.go
 * @package grpc
 * @author Dr.NP <np@herewe.tech>
 * @since 11/20/2023
 */

package grpc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/resolver"
	"google.golang.org/grpc/resolver/manual"
	"google.golang.org/grpc/status"

	"github.com/go-sicky/sicky/client"
	"github.com/go-sicky/sicky/metrics"
	"github.com/go-sicky/sicky/registry"
	"github.com/go-sicky/sicky/tracer"
)

// How often the discovery loop retries while the registry pool is not
// initialized yet, and how often it re-syncs as a fallback in case a
// pool notification is missed.
const (
	discoveryRetryInterval  = 5 * time.Second
	discoveryResyncInterval = 30 * time.Second
)

// ErrClientDisconnected reports a lifecycle call on a client whose
// connection is already closed. A gRPC ClientConn is single-use: Connect
// used to flip a field nothing reads and report success for a client that
// could never carry another RPC.
var ErrClientDisconnected = errors.New("grpc client: disconnected")

// GRPCClient : Client definition.
type GRPCClient struct {
	config  *Config
	options *client.Options
	ctx     context.Context
	conn    *grpc.ClientConn

	// mu guards the connection state written by Connect/Disconnect.
	mu        sync.Mutex
	connected bool

	// Closed on Disconnect to stop the service-discovery goroutine.
	done      chan struct{}
	closeOnce sync.Once
}

// New GRPC client.
func New(opts *client.Options, cfg *Config) *GRPCClient {
	opts = opts.Ensure()
	cfg = cfg.Ensure()

	clt := &GRPCClient{
		config:    cfg,
		ctx:       opts.Context,
		connected: false,
		options:   opts,
		done:      make(chan struct{}),
	}

	// A half-configured TLS must never silently fall back to plaintext.
	if err := cfg.Validate(); err != nil {
		clt.options.Logger.ErrorContext(
			clt.ctx,
			"grpc client TLS configuration incomplete",
			"client", clt.String(),
			"id", clt.options.ID,
			"name", clt.options.Name,
			"error", err.Error(),
		)

		return nil
	}

	gopts := make([]grpc.DialOption, 0)

	var tlsCfg *tls.Config
	if cfg.TLSEnabled() {
		built, tlsErr := clientTLSConfig(cfg)
		if tlsErr != nil {
			clt.options.Logger.ErrorContext(
				clt.ctx,
				"grpc client TLS configuration invalid",
				"client", clt.String(),
				"id", clt.options.ID,
				"name", clt.options.Name,
				"error", tlsErr.Error(),
			)

			return nil
		}

		tlsCfg = built
	}

	if tlsCfg != nil {
		gopts = append(gopts, grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)))
	} else {
		// Plaintext is a deliberate but unencrypted choice: say so at
		// dial time instead of leaving it implicit in the logs.
		clt.options.Logger.WarnContext(
			clt.ctx,
			"grpc client dialing in plaintext; set tls_ca_pem to enable TLS",
			"client", clt.String(),
			"id", clt.options.ID,
			"name", clt.options.Name,
			"address", cfg.Addr,
		)

		gopts = append(gopts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	}

	if cfg.ConnectionTimeout > 0 {
		clt.options.Logger.WarnContext(
			clt.ctx,
			"grpc client connection_timeout is deprecated and ignored; use dial_timeout or call_timeout",
			"client", clt.String(),
			"id", clt.options.ID,
			"name", clt.options.Name,
			"connection_timeout", cfg.ConnectionTimeout.String(),
		)
	}

	if cfg.DialTimeout > 0 {
		dialer := &net.Dialer{Timeout: cfg.DialTimeout}
		gopts = append(gopts,
			grpc.WithContextDialer(func(ctx context.Context, addr string) (net.Conn, error) {
				return dialer.DialContext(ctx, cfg.Network, addr)
			}),
			grpc.WithConnectParams(grpc.ConnectParams{
				MinConnectTimeout: cfg.DialTimeout,
			}),
		)
	}

	if cfg.MaxHeaderListSize > 0 {
		gopts = append(gopts, grpc.WithMaxHeaderListSize(cfg.MaxHeaderListSize))
	}

	if cfg.MaxMsgSize != 0 {
		gopts = append(gopts, grpc.WithDefaultCallOptions(
			grpc.MaxCallRecvMsgSize(cfg.MaxMsgSize),
			grpc.MaxCallSendMsgSize(cfg.MaxMsgSize),
		))
	}

	if cfg.ReadBufferSize != 0 {
		gopts = append(gopts, grpc.WithReadBufferSize(cfg.ReadBufferSize))
	}

	if cfg.WriteBufferSize != 0 {
		gopts = append(gopts, grpc.WithWriteBufferSize(cfg.WriteBufferSize))
	}

	// Set tracer
	var tr trace.Tracer
	if tracer.Default() != nil {
		tr = tracer.Default().Tracer(clt.Name())
	}

	// Tracing (outer) + logger (inner), single chain each. The tracing
	// entry is only appended when a tracer exists; the logger always runs.
	unaryChain := make([]grpc.UnaryClientInterceptor, 0, 3)
	streamChain := make([]grpc.StreamClientInterceptor, 0, 2)
	if tr != nil {
		unaryChain = append(unaryChain, NewClientTracingInterceptor(tr))
		streamChain = append(streamChain, NewClientStreamTracingInterceptor(tr))
	}

	if cfg.CallTimeout > 0 {
		unaryChain = append(unaryChain, NewClientTimeoutInterceptor(cfg.CallTimeout))
	}

	unaryChain = append(unaryChain, NewClientLoggerInterceptor(clt.options.Logger))
	streamChain = append(streamChain, NewClientStreamLoggerInterceptor(clt.options.Logger))
	gopts = append(gopts,
		grpc.WithChainUnaryInterceptor(unaryChain...),
		grpc.WithChainStreamInterceptor(streamChain...),
	)

	// Resolver
	r := manual.NewBuilderWithScheme("sicky")
	r.ResolveNowCallback = sickyResolveNow
	r.UpdateStateCallback = sickyUpdateState
	r.BuildCallback = sickyBuild
	r.CloseCallback = sickyClose
	r.InitialState(resolver.State{})

	sc := &grpcServiceConfig{}

	// Client connection
	var (
		conn *grpc.ClientConn
		err  error
	)

	if cfg.Addr != "" {
		// Override default service config
		b, _ := json.Marshal(sc)
		gopts = append(gopts, grpc.WithDefaultServiceConfig(string(b)))

		conn, err = grpc.NewClient(cfg.Addr, gopts...)
	} else {
		// Balancer
		balancer := make(map[string]map[string]any)
		balancer[cfg.Balancer] = make(map[string]any)
		sc.LoadBalancingConfig = append(sc.LoadBalancingConfig, balancer)

		// Override default service config
		b, _ := json.Marshal(sc)
		gopts = append(gopts,
			grpc.WithDefaultServiceConfig(string(b)),
			grpc.WithResolvers(r),
		)

		conn, err = grpc.NewClient("sicky:///"+cfg.Service, gopts...)
	}

	if err != nil {
		clt.options.Logger.ErrorContext(
			clt.ctx,
			"grpc client dial failed",
			"client", clt.String(),
			"id", clt.options.ID,
			"name", clt.options.Name,
			"balancer", cfg.Balancer,
			"error", err.Error(),
		)

		return nil
	}

	conn.Connect()
	clt.conn = conn
	clt.options.Logger.InfoContext(
		clt.ctx,
		"grpc client created",
		"client", clt.String(),
		"id", clt.options.ID,
		"name", clt.options.Name,
		"balancer", cfg.Balancer,
		"service", cfg.Service,
		"address", cfg.Addr,
	)

	client.Set(clt)

	// Service discovery: in Service mode (no static Addr) keep the manual
	// resolver in sync with the registry pool. Direct-Addr mode needs no
	// updates.
	if cfg.Addr == "" && cfg.Service != "" {
		r.InitialState(resolver.State{Addresses: resolveGRPCAddrs(cfg.Service)})
		go watchRegistryPool(clt, r, cfg.Service)
	}

	return clt
}

// resolveGRPCAddrs snapshots the registry pool for service and returns the
// advertised grpc endpoints as resolver addresses.
func resolveGRPCAddrs(service string) []resolver.Address {
	ins := registry.GetInstances(service)
	addrs := make([]resolver.Address, 0, len(ins))
	for _, in := range ins {
		if in == nil {
			continue
		}

		for _, srv := range in.Servers {
			if srv == nil || srv.Type != "grpc" {
				continue
			}

			addr := srv.AdvertiseAddress
			if addr == "" {
				addr = in.AdvertiseAddress
			}

			if addr == "" || srv.Port <= 0 {
				continue
			}

			addrs = append(addrs, resolver.Address{
				Addr: fmt.Sprintf("%s:%d", addr, srv.Port),
			})
		}
	}

	return addrs
}

// watchRegistryPool pushes registry pool updates into the manual resolver
// until the client is disconnected. A periodic resync guards against a
// missed notification; the loop never blocks shutdown.
func watchRegistryPool(clt *GRPCClient, r *manual.Resolver, service string) {
	resync := time.NewTicker(discoveryResyncInterval)
	defer resync.Stop()

	for {
		ch := registry.NotifyChan()
		if ch == nil {
			// Pool not initialized yet (client created before InitPool):
			// retry instead of exiting so discovery still comes up.
			select {
			case <-clt.done:
				return
			case <-time.After(discoveryRetryInterval):
				r.UpdateState(resolver.State{Addresses: resolveGRPCAddrs(service)})
			}

			continue
		}

		select {
		case <-clt.done:
			return
		case ev := <-ch:
			if ev.Changed {
				r.UpdateState(resolver.State{Addresses: resolveGRPCAddrs(service)})
			}
		case <-resync.C:
			r.UpdateState(resolver.State{Addresses: resolveGRPCAddrs(service)})
		}
	}
}

// Options returns the runtime options.
func (clt *GRPCClient) Options() *client.Options {
	return clt.options
}

// Context returns the component context.
func (clt *GRPCClient) Context() context.Context {
	return clt.ctx
}

// clientTLSConfig builds the TLS configuration for a gRPC client that
// asked for TLS (see Config.TLSEnabled); callers dial plaintext when no
// TLS material is configured. The client certificate is optional:
// tls_ca_pem/tls_server_name alone verify the server, while a
// half-configured certificate pair stays fatal.
func clientTLSConfig(cfg *Config) (*tls.Config, error) {
	if (cfg.TLSCertPEM != "") != (cfg.TLSKeyPEM != "") {
		return nil, ErrIncompleteTLSConfig
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: cfg.TLSServerName,
	}

	if cfg.TLSCAPEM != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(cfg.TLSCAPEM)) {
			return nil, ErrInvalidTLSCA
		}

		tlsCfg.RootCAs = pool
	}

	if cfg.TLSCertPEM != "" {
		cert, err := tls.X509KeyPair([]byte(cfg.TLSCertPEM), []byte(cfg.TLSKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("grpc client: load key pair: %w", err)
		}

		tlsCfg.Certificates = []tls.Certificate{cert}
	}

	return tlsCfg, nil
}

// Connect connects to the backend.
//
// The underlying grpc.ClientConn is built once in New and cannot be
// revived after Disconnect, so a Connect after that point reports it
// instead of flipping a flag nothing reads.
func (clt *GRPCClient) Connect() error {
	select {
	case <-clt.done:
		return ErrClientDisconnected
	default:
	}

	clt.mu.Lock()
	clt.connected = true
	clt.mu.Unlock()

	return nil
}

// Disconnect disconnects from the backend.
//
// Idempotent: grpc.ClientConn.Close returns ErrClientConnClosing on a
// second call, which used to make a second shutdown pass report a failure
// for a client that was already down.
func (clt *GRPCClient) Disconnect() error {
	clt.mu.Lock()
	clt.connected = false
	clt.mu.Unlock()

	var err error

	clt.closeOnce.Do(func() {
		close(clt.done)

		if clt.conn != nil {
			err = clt.conn.Close()
		}
	})

	return err
}

// Call implements client.Client and always fails: the signature carries no
// target, so it cannot perform a call. It used to return nil, reporting a
// delivery that never happened. Use Invoke/NewStream (gRPC) or Do (HTTP).
func (clt *GRPCClient) Call() error {
	return client.ErrClientNotImplemented
}

// String returns a human-readable name.
func (clt *GRPCClient) String() string {
	return "grpc"
}

// Name returns the component name.
func (clt *GRPCClient) Name() string {
	return clt.options.Name
}

// ID returns the unique instance ID.
func (clt *GRPCClient) ID() uuid.UUID {
	return clt.options.ID
}

// For GRPC client connection.
func (clt *GRPCClient) Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error {
	// Invoke logger. Request/reply payloads carry credentials/PII and are
	// never logged, not even at debug level.
	clt.options.Logger.DebugContext(
		ctx,
		"invoke GRPC call",
		"client", clt.options.ID,
		"name", clt.options.Name,
		"method", method,
	)
	start := time.Now()
	err := clt.conn.Invoke(ctx, method, args, reply, opts...)
	code := status.Code(err).String()
	metrics.ObserveClientRequest("grpc", method, clt.conn.Target(), code, time.Since(start))
	if err != nil {
		metrics.ClientErrorsTotal.WithLabelValues("grpc", method, "invoke").Inc()
		clt.options.Logger.ErrorContext(
			ctx,
			"invoke GRPC call failed",
			"client", clt.options.ID,
			"name", clt.options.Name,
			"method", method,
			"error", err.Error(),
		)

		return fmt.Errorf("grpc client invoke (method %s): %w", method, err)
	}

	return nil
}

// NewStream creates a new Stream.
func (clt *GRPCClient) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	// Stream call
	clt.options.Logger.DebugContext(
		ctx,
		"stream GRPC call",
		"client", clt.options.ID,
		"name", clt.options.Name,
		"method", method,
	)
	stream, err := clt.conn.NewStream(ctx, desc, method, opts...)
	if err != nil {
		clt.options.Logger.ErrorContext(
			ctx,
			"stream GRPC call failed",
			"client", clt.options.ID,
			"name", clt.options.Name,
			"method", method,
			"error", err.Error(),
		)

		return nil, fmt.Errorf("grpc client new stream (method %s): %w", method, err)
	}

	return stream, nil
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
