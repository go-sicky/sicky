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
 * @file sicky.go
 * @package sicky
 * @author Dr.NP <np@herewe.tech>
 * @since 12/20/2025
 */

package sicky

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	_ "github.com/spf13/viper/remote"

	"github.com/google/uuid"

	"github.com/go-sicky/sicky/broker"
	brkJetstream "github.com/go-sicky/sicky/broker/jetstream"
	brkNats "github.com/go-sicky/sicky/broker/nats"
	brkNsq "github.com/go-sicky/sicky/broker/nsq"
	"github.com/go-sicky/sicky/client"
	"github.com/go-sicky/sicky/infra"
	"github.com/go-sicky/sicky/logger"
	"github.com/go-sicky/sicky/metrics"
	"github.com/go-sicky/sicky/registry"
	rgConsul "github.com/go-sicky/sicky/registry/consul"
	rgLocal "github.com/go-sicky/sicky/registry/local"
	rgRedis "github.com/go-sicky/sicky/registry/redis"
	"github.com/go-sicky/sicky/server"
	"github.com/go-sicky/sicky/service"
	"github.com/go-sicky/sicky/tracer"
	tracerGrpc "github.com/go-sicky/sicky/tracer/grpc"
	tracerHTTP "github.com/go-sicky/sicky/tracer/http"
	tracerStdout "github.com/go-sicky/sicky/tracer/stdout"
	tracerUptrace "github.com/go-sicky/sicky/tracer/uptrace"
	"github.com/go-sicky/sicky/utils"
)

type (
	// FlagSwitchCallback is a sicky component.
	FlagSwitchCallback func() error
	// FlagSwitch is a sicky component.
	FlagSwitch struct {
		Flag     string
		On       bool
		Usage    string
		Callback FlagSwitchCallback
	}
)

type (
	// TickerHandler is a sicky component.
	TickerHandler func(time.Time, uint64) error
	// Deprecated: misspelled, use TickerHandler.
	// TickerHander is a sicky component.
	TickerHander = TickerHandler
	// SickyWrapper is a sicky component.
	SickyWrapper func(context.Context) error
)

var (
	options *Options

	configLoc  = "config"
	configType = "json"
	configIns  = viper.New()
	verSw      = false

	// ErrVersionShown signals that --version was requested. Init handled
	// it by printing the version; the caller should exit 0. The library
	// itself never calls os.Exit.
	// ErrVersionShown is a shared sicky value.
	ErrVersionShown = errors.New("version shown")

	// ErrAlreadyInitialized is returned when Init is called twice.
	// Flag registration on the global pflag set is not idempotent.
	// ErrAlreadyInitialized is a shared sicky value.
	ErrAlreadyInitialized = errors.New("sicky already initialized")

	// ErrHelpShown signals that -h/--help was requested. Init returns it
	// instead of letting pflag terminate the process, so the caller owns
	// the exit status (0 for help). The library itself never calls
	// os.Exit.
	ErrHelpShown = errors.New("help shown")

	// ErrMustInfraNotInitialized signals a required infrastructure
	// dependency never became ready. Join with the infra name
	// (fmt.Errorf("%w: %s", ErrMustInfraNotInitialized, name)) so
	// callers can match with errors.Is.
	ErrMustInfraNotInitialized = errors.New("sicky: must infrastructure is not initialized")

	// ErrRegistryNotInitialized signals no registry backend was configured.
	// It aliases registry.ErrNotInitialized, which the package-level
	// registry.Load returns, so errors.Is matches both spellings.
	ErrRegistryNotInitialized = registry.ErrNotInitialized

	// ErrBrokerNotInitialized signals no broker backend was configured.
	// It aliases broker.ErrNotInitialized, which the package-level
	// broker.Publish and broker.Subscribe return, so errors.Is matches
	// both spellings.
	ErrBrokerNotInitialized = broker.ErrNotInitialized

	// ErrNATSBrokerNil signals the NATS broker constructor returned nil.
	ErrNATSBrokerNil = errors.New("sicky: nats broker init returned nil")

	// Deprecated: use ErrNATSBrokerNil.
	ErrNatsBrokerNil = ErrNATSBrokerNil

	// ErrNSQBrokerNil signals the NSQ broker constructor returned nil.
	ErrNSQBrokerNil = errors.New("sicky: nsq broker init returned nil")

	// Deprecated: use ErrNSQBrokerNil.
	ErrNsqBrokerNil = ErrNSQBrokerNil

	// ErrJetStreamBrokerNil signals the JetStream broker constructor returned nil.
	ErrJetStreamBrokerNil = errors.New("sicky: jetstream broker init returned nil")

	// Deprecated: use ErrJetStreamBrokerNil.
	ErrJetstreamBrokerNil = ErrJetStreamBrokerNil

	initMu      sync.Mutex
	initialized bool
	runMu       sync.Mutex
	wrapperMu   sync.RWMutex

	switchesVars = make(map[string]*FlagSwitch)
	// MustInfra is a shared sicky value.
	MustInfra = make(map[string]bool)
	// MustBroker is a shared sicky value.
	MustBroker = false
	// MustRegistry is a shared sicky value.
	MustRegistry = false

	beforeStartWrappers []SickyWrapper
	afterStartWrappers  []SickyWrapper
	beforeStopWrappers  []SickyWrapper
	afterStopWrappers   []SickyWrapper
	reloadWrappers      []SickyWrapper
)

// stopTracer stops the process-wide tracer and clears the tracer registry.
//
// The Clear is the point, and it is why this is a function rather than an
// inline pair of calls. tracer.Set is first-wins, so a leftover entry — live
// or already shut down — permanently blocks the next Run's tracer from
// becoming the default: the servers and clients resolve tracer.Default() and
// would keep exporting through a provider that Stop already shut down. That
// is the same reason broker.Clear and registry.Clear run a few lines above.
//
// Clearing happens whether or not Stop succeeded. A tracer that failed to
// stop is in no better a state to be the process default than one that did,
// and there is no path that can revive a shut-down provider.
func stopTracer() error {
	if tracer.Default() == nil {
		tracer.Clear()

		return nil
	}

	err := tracer.Default().Stop()
	tracer.Clear()

	return err
}

// Init is part of the public API.
func Init(opts *Options, switches ...*FlagSwitch) error {
	initMu.Lock()
	defer initMu.Unlock()

	if initialized {
		return ErrAlreadyInitialized
	}

	// Parse against a private FlagSet: pflag.CommandLine defaults to
	// ExitOnError, so an unknown flag used to terminate the process from a
	// library call that advertises an error return.
	fs := pflag.NewFlagSet(os.Args[0], pflag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVarP(&configLoc, "config", "C", configLoc, "Config definition, local filename or remote K/V store with format : REMOTE://ADDR/PATH (For example: consul://localhost:8500/app/config).")
	fs.StringVar(&configType, "config-type", configType, "Configuration data format.")
	fs.BoolVarP(&verSw, "version", "V", false, "Show version.")
	if len(switches) > 0 {
		for _, sw := range switches {
			if sw == nil || sw.Flag == "" {
				continue
			}

			if _, exists := switchesVars[sw.Flag]; exists {
				continue
			}

			// sw.On = false
			switchesVars[sw.Flag] = sw
			fs.BoolVar(&sw.On, sw.Flag, sw.On, sw.Usage)
		}
	}

	if err := fs.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return ErrHelpShown
		}

		return fmt.Errorf("parse flags: %w", err)
	}

	options = opts.Ensure()
	if options.Silence {
		logger.Logger.Level(logger.SilenceLevel)
	}

	if verSw {
		fmt.Println("  " + options.AppName + " -- Version : " + options.Version + " (" + options.Branch + ") Build : " + options.Commit + " (" + options.BuildTime + ")")

		return ErrVersionShown
	}

	if !options.DisableConfig {
		// Load config
		configIns.SetConfigType(configType)

		// Try config source
		u, err := url.Parse(configLoc)
		if err == nil && u != nil && u.Scheme != "" && u.Path != "" {
			// Remote config source
			configRemote = true
			remote := strings.ToLower(u.Scheme)
			err = configIns.AddRemoteProvider(remote, u.Host, u.Path)
			if err != nil {
				return fmt.Errorf("add remote config source: %w", err)
			}

			err = configIns.ReadRemoteConfig()
		} else {
			// Local file
			configRemote = false
			configIns.SetConfigName(configLoc)
			configIns.AddConfigPath("/etc")
			configIns.AddConfigPath("/etc/" + options.AppName)
			if home, herr := os.UserHomeDir(); herr == nil && home != "" {
				configIns.AddConfigPath(home + "/." + options.AppName)
			}

			configIns.AddConfigPath(".")

			err = configIns.ReadInConfig()
		}

		if err != nil {
			return fmt.Errorf("read config: %w", err)
		}

		configLoaded = true

		// The watcher is process-lifetime by design: viper owns its
		// goroutine and exposes no stop. It is opt-in for that reason,
		// and SIGHUP reload works without it.
		if options.WatchConfig && !configRemote {
			configIns.OnConfigChange(func(_ fsnotify.Event) {
				if _, rerr := Reload(); rerr != nil {
					logger.Logger.Error(
						"config watch reload failed",
						"error", rerr.Error(),
					)
				}
			})
			configIns.WatchConfig()
		}

		// Never log embedded credentials (e.g. consul://user:pass@host/path).
		location := configLoc
		if u, uerr := url.Parse(configLoc); uerr == nil && u != nil {
			location = u.Redacted()
		}

		logger.Logger.Info("config read", "location", location)
		if used := configIns.ConfigFileUsed(); used != "" {
			if cwd, cerr := os.Getwd(); cerr == nil {
				if sameDir, serr := filepath.Abs(filepath.Dir(used)); serr == nil {
					if cwdAbs, cerr2 := filepath.Abs(cwd); cerr2 == nil && sameDir == cwdAbs {
						logger.Logger.Warn("config loaded from working directory; ensure the CWD is trusted", "file", used)
					}
				}
			}
		}
	}

	// Read config from environment variables
	configIns.SetEnvPrefix(strings.ToUpper(options.EnvPrefix))
	configIns.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	configIns.AutomaticEnv()

	// Unmarshal only walks keys viper already knows about (override,
	// flags, bound env vars, the config file, defaults), so a SICKY_*
	// variable for a key missing from the file is dropped without a
	// trace - leaving the process on the file's values.
	//
	// Only the flat keys can be bound here: where the application nests
	// sicky.Config inside its own tree is only known once it hands the
	// target to ConfigUnmarshal, which binds the rest. See
	// configPrefixes.
	bindSensitiveEnv(configIns, options.EnvPrefix)
	warnIgnoredEnv(configIns, strings.ToUpper(options.EnvPrefix), nil)

	// MustInfra
	mustInfraPending(options.MustInfra, func(name string) {
		logger.Logger.Warn("unknown MustInfra entry ignored", "infra", name)
	})

	// MustBroker / MustRegistry
	setMustFlags(options.MustBroker, options.MustRegistry)

	initialized = true

	return nil
}

// Viper is part of the public API.
func Viper() *viper.Viper {
	return configIns
}

// ConfigUnmarshal is part of the public API.
// ErrConfigNilTarget is returned when ConfigUnmarshal is asked to
// unmarshal into a nil target, so callers can distinguish "nothing
// provided" from "unmarshaled".
var ErrConfigNilTarget = errors.New("config unmarshal target is nil")

func ConfigUnmarshal(raw any) error {
	if raw == nil {
		return ErrConfigNilTarget
	}

	// Remember the caller's type so Reload can parse into a fresh value of
	// it. The framework Config may be nested under an application envelope,
	// and only this type says where.
	if typ := reflect.TypeOf(raw); typ.Kind() == reflect.Pointer && typ.Elem().Kind() == reflect.Struct {
		reloadTargetMu.Lock()
		reloadTargetFactory = func() any {
			return reflect.New(typ.Elem()).Interface()
		}
		reloadTargetMu.Unlock()
	}

	// Bind the security-critical keys at every path where this target holds
	// a sicky.Config, so SICKY_MANAGER_AUTH_TOKEN and friends reach the value
	// they name whether the application nests the framework config at the top
	// level or under "sicky". Binding only the flat path — all this did until
	// now — left every one of them unread for every generated application.
	envPrefix := DefaultEnvPrefix
	if options != nil && options.EnvPrefix != "" {
		envPrefix = options.EnvPrefix
	}

	bound := bindSensitiveEnvFor(configIns, raw, strings.ToUpper(envPrefix))
	warnIgnoredEnv(configIns, strings.ToUpper(envPrefix), bound)

	if err := configIns.Unmarshal(raw); err != nil {
		return err
	}

	warnUnknownConfigKeys(configIns, raw)

	return nil
}

// warnUnknownConfigKeys reports configuration keys that fall under a sicky.Config
// but match no field on it.
//
// viper drops a key it cannot map, without a word. A misspelled `bun` or
// `auth_token` therefore produces a service that starts with the setting
// quietly absent — no database, no auth token — which is the worst shape a
// configuration mistake can take.
//
// This is a warning, not an error: refusing to start over a typo would be a
// worse outcome than a typo on a key nobody reads. Only keys under a prefix
// the framework owns are checked, because it cannot know what the application
// put under its own blocks.
func warnUnknownConfigKeys(v *viper.Viper, raw any) {
	schema := buildConfigSchema(raw)

	for _, key := range schema.unknownKeys(v.AllKeys()) {
		logger.Logger.Warn(
			"configuration key matches no field and will be ignored",
			"key", key,
			"hint", "check for a typo; an unrecognized key is silently dropped",
		)
	}
}

func registryName() string {
	rg := registry.Default()
	if rg == nil {
		return DefaultTracerType
	}

	return rg.String()
}

// registryAdvertiseAddr returns the address other services should dial
// for srv, or nil when none can be determined.
//
// The configured advertise address wins over the bind address. A
// wildcard bind (`:3000` with no advertise_address) yields 0.0.0.0 or
// [::], which must never reach the registry: a remote client dialing it
// would connect to itself, silently breaking service discovery.
func registryAdvertiseAddr(srv server.Server) net.Addr {
	addr := srv.AdvertiseAddr()
	if addr == nil {
		addr = srv.Addr()
	}
	if addr == nil {
		return nil
	}

	ip := utils.AddrToIP(addr)
	switch addr.Network() {
	case "tcp", "tcp4", "tcp6", "udp", "udp4", "udp6":
		port := utils.AddrToPort(addr)
		if port == 0 {
			// New() composes the advertise address before the OS picks an
			// ephemeral port: the bound address owns the real one.
			if bound := srv.Addr(); bound != nil {
				port = utils.AddrToPort(bound)
			}
		}
		if port == 0 {
			// Not started yet - a zero port is undialable, so register
			// nothing rather than something peers cannot reach.
			return nil
		}

		if ip == nil || ip.IsUnspecified() {
			// Wildcard bind (`:3000`): publish a routable interface
			// address, or every remote peer dialing 0.0.0.0 reaches
			// itself.
			ip = srv.AdvertiseIP()
			if ip == nil || ip.IsUnspecified() {
				return nil
			}
		}

		if strings.HasPrefix(addr.Network(), "udp") {
			return &net.UDPAddr{IP: ip, Port: port}
		}

		return &net.TCPAddr{IP: ip, Port: port}
	case "ip", "ip4", "ip6":
		if ip == nil || ip.IsUnspecified() {
			ip = srv.AdvertiseIP()
			if ip == nil || ip.IsUnspecified() {
				return nil
			}
		}

		return &net.IPAddr{IP: ip}
	default:
		// Not an IP address (unix socket and the like): keep as-is.
		return addr
	}
}

func serviceToRegistryInstance(svc service.Service) *registry.Instance {
	ins := &registry.Instance{
		ID:          svc.Options().ID,
		ServiceName: svc.Options().Name,
		Type:        svc.String(),
		Servers:     make(map[string]*registry.Server),
		Topics:      make(map[string]*registry.Topic),
		Metadata:    utils.NewMetadata(),
	}

	if mgr := currentManager(); mgr != nil {
		ins.ManagerAddress = mgr.Addr()
		ins.ManagerPort = mgr.Port()
	}

	// Servers (skip servers whose advertise address is unresolvable).
	for _, srv := range svc.Servers() {
		addr := registryAdvertiseAddr(srv)
		if addr == nil {
			logger.Logger.WarnContext(
				options.Context,
				"skip server with unresolvable advertise address",
				"server", srv.Name(),
			)

			continue
		}

		ins.Servers[srv.Name()] = &registry.Server{
			ID:               srv.ID(),
			InstanceID:       ins.ID,
			Type:             srv.String(),
			Name:             srv.Name(),
			AdvertiseAddress: addr.String(),
			Port:             utils.AddrToPort(addr),
		}
	}

	if svc.Options().Metadata != nil {
		ins.Metadata = svc.Options().Metadata.Clone()
		if ins.Metadata == nil {
			ins.Metadata = utils.NewMetadata()
		}
	}

	ins.Metadata.Set("AppName", options.AppName)
	ins.Metadata.Set("version", options.Version)
	ins.Metadata.Set("Commit", options.Commit)
	ins.Metadata.Set("BuildTime", options.BuildTime)
	ins.Metadata.Set("Branch", options.Branch)

	return ins
}

// Run runs the component.
func Run(cfg *Config) error {
	runMu.Lock()
	defer runMu.Unlock()

	var (
		err    error
		errs   []error
		runErr error

		// hookErr collects SickyWrapper failures. They are reported to the
		// caller but must never be folded into runErr: runErr doubles as the
		// "fatal startup, skip the signal wait" flag at the shutdown label,
		// so a failing hook used to tear down a healthy process. AGENTS §3.3
		// documents the opposite ("hook failures log an error but do NOT
		// abort the process").
		hookErr error

		rgConsulIns  *rgConsul.Consul
		rgRedisIns   *rgRedis.Redis
		rgLocalIns   *rgLocal.Local
		rgTicker     *time.Ticker
		rgTickerDone chan struct{}
		rgTickerWg   sync.WaitGroup

		brkNatsIns      *brkNats.Nats
		brkNsqIns       *brkNsq.NSQ
		brkJetstreamIns *brkJetstream.JetStream

		// failedSvcs tracks services whose Start failed so the shutdown
		// path does not Stop them twice (already stopped inline).
		failedSvcs = make(map[service.Service]struct{})
		// startedIDs tracks services whose Start succeeded: the shutdown
		// path only Stops/Deregisters those, never never-started ones.
		startedIDs = make(map[uuid.UUID]struct{})

		beforeStart []SickyWrapper
		afterStart  []SickyWrapper
	)

	if options == nil {
		options = options.Ensure()
	}

	parentCtx := options.Context
	if parentCtx == nil {
		parentCtx = context.Background()
	}

	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()
	defer func() {
		// Restore parent so a second Run does not inherit a canceled ctx.
		options.Context = parentCtx
	}()
	options.Context = ctx

	cfg = cfg.Ensure()
	setActiveConfig(cfg)

	if !options.Silence {
		// Log level
		logger.Logger.Level(logger.LogLevel(cfg.LogLevel))
	}

	// MustBroker/MustRegistry are re-derived on every Run(): Init() runs
	// once, while a second Run() after shutdown finds the flags already
	// cleared to false by the first run's startup checks - which would
	// silently skip the "must have a broker/registry" requirement.
	setMustFlags(options.MustBroker, options.MustRegistry)

	// The requirement set is copied out of the exported globals and worked
	// on privately. Init() may never have run (Run is callable on its own,
	// with the list carried on Options), and a second Run after shutdown
	// finds the exported set already consumed — so merging into a snapshot
	// rather than resetting is what keeps "must have a broker" from being
	// silently skipped. Working on the copy is what keeps a concurrent
	// reader of MustInfraSnapshot from seeing a map write; see must.go.
	pendingMustInfra := mustInfraPending(options.MustInfra, func(name string) {
		logger.Logger.Warn("unknown MustInfra entry ignored", "infra", name)
	})

	validateConfig(cfg)

	// Wrappers
	wrapperMu.RLock()
	beforeStart = append([]SickyWrapper(nil), beforeStartWrappers...)
	wrapperMu.RUnlock()
	for _, fn := range beforeStart {
		if fn == nil {
			continue
		}

		err = fn(options.Context)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"before start wrapper failed",
				"error", err.Error(),
			)
			hookErr = errors.Join(hookErr, fmt.Errorf("before start wrapper: %w", err))
		}
	}

	// Infra
	if cfg.Infra == nil {
		cfg.Infra = &InfraConfig{}
	}

	if cfg.Infra.Badger != nil {
		_, err = infra.InitBadger(cfg.Infra.Badger)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"initialize badger failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("initialize badger: %w", err))
			goto shutdown
		}

		consumeMustInfra(pendingMustInfra, componentBadger)
	}

	if cfg.Infra.Bun != nil {
		_, err = infra.InitBun(cfg.Infra.Bun)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"initialize bun failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("initialize bun: %w", err))
			goto shutdown
		}

		consumeMustInfra(pendingMustInfra, componentBun)
	}

	if cfg.Infra.Clickhouse != nil {
		_, err = infra.InitClickHouse(cfg.Infra.Clickhouse)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"initialize clickhouse failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("initialize clickhouse: %w", err))
			goto shutdown
		}

		consumeMustInfra(pendingMustInfra, componentClickhouse)
	}

	if cfg.Infra.Elastic != nil {
		_, err = infra.InitElastic(cfg.Infra.Elastic)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"initialize elastic failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("initialize elastic: %w", err))
			goto shutdown
		}

		consumeMustInfra(pendingMustInfra, componentElastic)
	}

	if cfg.Infra.MQTT != nil {
		_, err = infra.InitMQTT(cfg.Infra.MQTT)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"initialize mqtt failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("initialize mqtt: %w", err))
			goto shutdown
		}

		consumeMustInfra(pendingMustInfra, componentMQTT)
	}

	if cfg.Infra.Mongo != nil {
		_, err = infra.InitMongo(cfg.Infra.Mongo)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"initialize mongo failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("initialize mongo: %w", err))
			goto shutdown
		}

		consumeMustInfra(pendingMustInfra, componentMongo)
	}

	if cfg.Infra.Nats != nil {
		_, err = infra.InitNATS(cfg.Infra.Nats)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"initialize nats failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("initialize nats: %w", err))
			goto shutdown
		}

		consumeMustInfra(pendingMustInfra, componentNATS)
	}

	if cfg.Infra.Redis != nil {
		_, err = infra.InitRedis(cfg.Infra.Redis)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"initialize redis failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("initialize redis: %w", err))
			goto shutdown
		}

		consumeMustInfra(pendingMustInfra, componentRedis)
	}

	if cfg.Infra.Ristretto != nil {
		_, err = infra.InitRistretto(cfg.Infra.Ristretto)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"initialize ristretto failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("initialize ristretto: %w", err))
			goto shutdown
		}

		consumeMustInfra(pendingMustInfra, componentRistretto)
	}

	if cfg.Infra.S3 != nil {
		_, err = infra.InitS3(cfg.Infra.S3)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"initialize s3 failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("initialize s3: %w", err))
			goto shutdown
		}

		consumeMustInfra(pendingMustInfra, componentS3)
	}

	// Check infra. A "component:instance" entry is satisfied only when that
	// exact named instance registered; a base component entry is consumed at
	// its Init* call above.
	for name, must := range pendingMustInfra {
		if !must {
			continue
		}

		if strings.Contains(name, ":") && mustInfraInstanceExists(name) {
			pendingMustInfra[name] = false

			continue
		}

		logger.Logger.ErrorContext(
			options.Context,
			"must infrastructure is not initialized",
			"infra", name,
		)
		runErr = errors.Join(runErr, fmt.Errorf("%w: %s", ErrMustInfraNotInitialized, name))
		goto shutdown
	}

	publishMustInfra(pendingMustInfra)

	// Tracer (dual-track: standard OTLP grpc/http/stdout vs Uptrace SDK).
	// ServiceName/Version fall back to AppName/Version when unset.
	// Scoped in a block so function-level `goto shutdown` calls above
	// never jump over its local declarations.
	{
		tracerSvc := cfg.Tracer.ServiceName
		if tracerSvc == "" {
			tracerSvc = options.AppName
		}

		tracerVer := cfg.Tracer.ServiceVersion
		if tracerVer == "" {
			tracerVer = options.Version
		}

		if err := cfg.Tracer.Validate(); err != nil {
			logger.Logger.Warn("invalid tracer config, continuing without tracing", "error", err.Error(), "type", cfg.Tracer.Type)
		} else if cfg.Tracer.Type != DefaultTracerType {
			var tcOk bool
			switch cfg.Tracer.Type {
			case tracerTypeGRPC:
				tc := tracerGrpc.New(nil, &tracerGrpc.Config{
					ServiceName:        tracerSvc,
					ServiceVersion:     tracerVer,
					Endpoint:           cfg.Tracer.Endpoint,
					Compress:           cfg.Tracer.Compress,
					Timeout:            cfg.Tracer.Timeout,
					Insecure:           cfg.Tracer.Insecure,
					Headers:            cfg.Tracer.Headers,
					SampleRate:         cfg.Tracer.SampleRate,
					TrustRemoteSampled: cfg.Tracer.TrustRemoteSampled,
				})
				tcOk = tc != nil
			case tracerTypeHTTP:
				tc := tracerHTTP.New(nil, &tracerHTTP.Config{
					ServiceName:        tracerSvc,
					ServiceVersion:     tracerVer,
					Endpoint:           cfg.Tracer.Endpoint,
					Compress:           cfg.Tracer.Compress,
					Timeout:            cfg.Tracer.Timeout,
					Insecure:           cfg.Tracer.Insecure,
					Headers:            cfg.Tracer.Headers,
					SampleRate:         cfg.Tracer.SampleRate,
					TrustRemoteSampled: cfg.Tracer.TrustRemoteSampled,
				})
				tcOk = tc != nil
			case tracerTypeStdout:
				tc := tracerStdout.New(nil, &tracerStdout.Config{
					ServiceName:        tracerSvc,
					ServiceVersion:     tracerVer,
					PrettyPrint:        cfg.Tracer.PrettyPrint,
					Timestamps:         cfg.Tracer.Timestamps,
					SampleRate:         cfg.Tracer.SampleRate,
					TrustRemoteSampled: cfg.Tracer.TrustRemoteSampled,
				})
				tcOk = tc != nil
			case tracerTypeUptrace:
				tc := tracerUptrace.New(nil, &tracerUptrace.Config{
					DSN:            cfg.Tracer.DSN,
					ServiceName:    tracerSvc,
					ServiceVersion: tracerVer,
				})
				tcOk = tc != nil
			default:
				logger.Logger.Warn("unknown tracer type", "type", cfg.Tracer.Type)
			}

			if tcOk {
				// sicky owns the global propagator: W3C + B3 dual emit.
				tracer.InstallPropagator()
				logger.Logger.Info("tracer initialized", "type", cfg.Tracer.Type)
			} else if cfg.Tracer.Type == tracerTypeGRPC || cfg.Tracer.Type == tracerTypeHTTP || cfg.Tracer.Type == tracerTypeStdout || cfg.Tracer.Type == tracerTypeUptrace {
				logger.Logger.Warn("tracer initialization failed, continuing without tracing", "type", cfg.Tracer.Type)
			}
		}
	}

	// Registries
	if cfg.Registry.Consul != nil {
		rgConsulIns = rgConsul.New(nil, cfg.Registry.Consul)
		if rgConsulIns != nil {
			if werr := rgConsulIns.Watch(); werr != nil {
				logger.Logger.WarnContext(options.Context, "consul watch failed", "error", werr.Error())
			}

			consumeMustFlag(false, true)
		} else {
			logger.Logger.WarnContext(options.Context, "consul registry init returned nil")
		}
	}

	if cfg.Registry.Redis != nil {
		rgRedisIns = rgRedis.New(nil, cfg.Registry.Redis)
		if rgRedisIns != nil {
			consumeMustFlag(false, true)
		} else {
			logger.Logger.WarnContext(options.Context, "redis registry init returned nil")
		}
	}

	if cfg.Registry.Local != nil {
		rgLocalIns = rgLocal.New(nil, cfg.Registry.Local)
		if rgLocalIns != nil {
			consumeMustFlag(false, true)
		} else {
			logger.Logger.WarnContext(options.Context, "local registry init returned nil")
		}
	}

	if MustRegistryRequired() {
		logger.Logger.ErrorContext(
			options.Context,
			"registry is not initialized",
		)
		runErr = errors.Join(runErr, ErrRegistryNotInitialized)
		goto shutdown
	}

	registry.InitPool()
	if err := registry.Watch(); err != nil {
		runErr = errors.Join(runErr, err)
		goto shutdown
	}

	if cfg.Registry.PoolPurgeInterval > 0 &&
		(rgRedisIns != nil || rgConsulIns != nil || rgLocalIns != nil) {
		rgTicker = time.NewTicker(time.Duration(cfg.Registry.PoolPurgeInterval) * time.Second)
		rgTickerDone = make(chan struct{})
		rgTickerWg.Go(func() {
			for {
				select {
				case <-rgTickerDone:
					return
				case <-rgTicker.C:
					ins, err := registry.Load()
					if err != nil {
						logger.ErrorContext(
							options.Context,
							"Registry pool purge failed",
							"error", err.Error(),
						)
					} else {
						registry.PurgePool(ins)
						logger.InfoContext(
							options.Context,
							"Registry pool purged",
						)
					}
				}
			}
		})
	}

	// Brokers
	if cfg.Broker.Nats != nil {
		brkNatsIns = brkNats.New(nil, cfg.Broker.Nats)
		if brkNatsIns == nil {
			runErr = errors.Join(runErr, ErrNATSBrokerNil)
			goto shutdown
		}

		err = brkNatsIns.Connect()
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"nats broker connect failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("nats broker connect: %w", err))
			goto shutdown
		}

		consumeMustFlag(true, false)
	}

	if cfg.Broker.Nsq != nil {
		brkNsqIns = brkNsq.New(nil, cfg.Broker.Nsq)
		if brkNsqIns == nil {
			runErr = errors.Join(runErr, ErrNSQBrokerNil)
			goto shutdown
		}

		err = brkNsqIns.Connect()
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"nsq broker connect failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("nsq broker connect: %w", err))
			goto shutdown
		}

		consumeMustFlag(true, false)
	}

	if cfg.Broker.Jetstream != nil {
		brkJetstreamIns = brkJetstream.New(nil, cfg.Broker.Jetstream)
		if brkJetstreamIns == nil {
			runErr = errors.Join(runErr, ErrJetStreamBrokerNil)
			goto shutdown
		}

		err = brkJetstreamIns.Connect()
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"jetstream broker connect failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("jetstream broker connect: %w", err))
			goto shutdown
		}

		consumeMustFlag(true, false)
	}

	if MustBrokerRequired() {
		logger.Logger.ErrorContext(
			options.Context,
			"broker is not initialized",
		)
		runErr = errors.Join(runErr, ErrBrokerNotInitialized)
		goto shutdown
	}

	// Command flags
	for flag, sw := range switchesVars {
		if sw.Flag == flag && sw.On && sw.Callback != nil {
			err := sw.Callback()
			if err != nil {
				logger.Logger.ErrorContext(
					options.Context,
					"call flag command failed",
					"flag", flag,
					"error", err.Error(),
				)
				runErr = errors.Join(runErr, fmt.Errorf("flag command %s: %w", flag, err))
				goto shutdown
			}
		}
	}

	// Start manager
	if cfg.Manager == nil && !options.DisableManager {
		// ManagerConfig.Enabled reads a nil block as disabled — presence is
		// the signal, because a bare bool cannot express both "the block is
		// here, run it" and "there is no block, do not". That is a deliberate
		// contract, but it makes an absent block indistinguishable from a
		// decision to disable, so say which one this is: a service with no
		// manager has no /metrics and no /health, and the operator would
		// otherwise find out from a monitoring alert.
		logger.Logger.WarnContext(
			options.Context,
			"no manager block in the configuration: /metrics, /health, /ready and /live will not be served",
			"hint", `add a "manager" object to the sicky configuration, or set "manager.enable" to false to acknowledge this`,
		)
	}

	if cfg.Manager.Enabled() && !options.DisableManager {
		mgr := NewManager(cfg.Manager, options.AppName, options.Version)
		mgr.cfgVar = cfg
		setManagerApp(mgr)
		err = mgr.Start()
		if err != nil {
			logger.ErrorContext(
				options.Context,
				"Manager start failed",
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("manager start: %w", err))
			goto shutdown
		}
	}

	// Services, in registration order: a service registered after one it
	// depends on must start after it. service.Services returns a map and
	// Go randomizes iteration per range, so ranging it made the startup
	// order a coin flip on every run.
	for _, svc := range service.Ordered() {
		id := svc.Options().ID

		logger.InfoContext(
			options.Context,
			"Starting service",
			"service", svc.String(),
			"id", id,
			"name", svc.Options().Name,
			"version", svc.Options().Version,
			"branch", svc.Options().Branch,
		)

		// Start service
		errs = svc.Start()
		if len(errs) > 0 {
			metrics.ServiceStartsTotal.WithLabelValues(svc.String(), "error").Inc()
			err = errors.Join(errs...)
			logger.ErrorContext(
				options.Context,
				"Service start failed",
				"service", svc.String(),
				"id", id,
				"name", svc.Options().Name,
				"version", svc.Options().Version,
				"branch", svc.Options().Branch,
				"errors", err.Error(),
			)

			if stopErrs := svc.Stop(); len(stopErrs) > 0 {
				err = errors.Join(err, errors.Join(stopErrs...))
			}

			// Mark so the shutdown path does not Stop it again.
			failedSvcs[svc] = struct{}{}
			runErr = errors.Join(runErr, err)

			goto shutdown
		}

		logger.InfoContext(
			options.Context,
			"Service started",
			"service", svc.String(),
			"id", id,
			"name", svc.Options().Name,
			"version", svc.Options().Version,
			"branch", svc.Options().Branch,
		)
		metrics.ServiceStartsTotal.WithLabelValues(svc.String(), "ok").Inc()

		// Registry instance
		ins := serviceToRegistryInstance(svc)
		err = registry.Register(ins)
		if err != nil {
			logger.ErrorContext(
				options.Context,
				"Registry instance failed",
				"service", svc.String(),
				"id", id,
				"name", svc.Options().Name,
				"version", svc.Options().Version,
				"branch", svc.Options().Branch,
				"registry", registryName(),
				"error", err.Error(),
			)

			// A service nobody can discover is worse than a stopped one:
			// deregister best-effort and stop it so startup is not half-broken.
			if derr := registry.Deregister(id); derr != nil {
				runErr = errors.Join(runErr, fmt.Errorf("deregister service %s: %w", id, derr))
			}

			if stopErrs := svc.Stop(); len(stopErrs) > 0 {
				runErr = errors.Join(runErr, errors.Join(stopErrs...))
			}

			failedSvcs[svc] = struct{}{}
			runErr = errors.Join(runErr, fmt.Errorf("registry register %s: %w", id, err))

			continue
		}

		startedIDs[id] = struct{}{}
	}

	// Wrappers
	wrapperMu.RLock()
	afterStart = append([]SickyWrapper(nil), afterStartWrappers...)
	wrapperMu.RUnlock()
	for _, fn := range afterStart {
		if fn == nil {
			continue
		}

		err = fn(options.Context)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"after start wrapper failed",
				"error", err.Error(),
			)
			hookErr = errors.Join(hookErr, fmt.Errorf("after start wrapper: %w", err))
		}
	}

	// Wait for signal
shutdown:
	if runErr == nil {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGABRT)
		defer signal.Stop(ch)

		hupCh := make(chan os.Signal, 1)
		signal.Notify(hupCh, syscall.SIGHUP)
		defer signal.Stop(hupCh)

		reloadDone := make(chan struct{})
		var reloadCloseOnce sync.Once
		reloadDoneClose := func() {
			reloadCloseOnce.Do(func() { close(reloadDone) })
		}

		defer reloadDoneClose()
		var reloadWg sync.WaitGroup
		reloadWg.Go(func() {
			for {
				select {
				case <-reloadDone:
					return
				case <-hupCh:
					// Framework settings first: a user callback that reads
					// the new values must not observe the old ones.
					if configLoaded {
						if _, rerr := Reload(); rerr != nil && !errors.Is(rerr, ErrConfigReloadDisabled) {
							logger.Logger.ErrorContext(
								options.Context,
								"config reload failed; the previous configuration is still in force",
								"error", rerr.Error(),
							)
						}
					}

					wrapperMu.RLock()
					reload := append([]SickyWrapper(nil), reloadWrappers...)
					wrapperMu.RUnlock()
					for _, fn := range reload {
						if fn == nil {
							continue
						}

						if rerr := fn(options.Context); rerr != nil {
							metrics.ConfigReloadsTotal.WithLabelValues("error").Inc()
							logger.Logger.ErrorContext(
								options.Context,
								"reload wrapper failed",
								"error", rerr.Error(),
							)
						} else {
							metrics.ConfigReloadsTotal.WithLabelValues("ok").Inc()
						}
					}
				}
			}
		})

		select {
		case <-ch:
		case <-options.Context.Done():
		}

		// Join the reload goroutine so it cannot outlive Run() while
		// wrappers still touch options.Context.
		reloadDoneClose()
		reloadWg.Wait()

		forceTimeout := 30 * time.Second
		if cfg.Manager != nil && cfg.Manager.ShutdownTimeout > 0 {
			if d := time.Duration(cfg.Manager.ShutdownTimeout) * time.Second; d > forceTimeout {
				forceTimeout = d
			}
		}

		// No os.Exit in library: second signal only cancels, force timeout
		// only logs. Caller decides process exit from returned error.
		forceDone := make(chan struct{})
		defer close(forceDone)
		go func() {
			select {
			case <-ch:
				logger.Logger.Error("second signal received, canceling shutdown")
				cancel()
			case <-time.After(forceTimeout):
				logger.Logger.Error("shutdown timed out, canceling", "timeout", forceTimeout.String())
				cancel()
			case <-forceDone:
			}
		}()
	}

	// Stop the purge ticker and join its goroutine before tearing down
	// registries (Load() must not race registry.Stop()).
	if rgTickerDone != nil {
		close(rgTickerDone)
	}

	if rgTicker != nil {
		rgTicker.Stop()
	}

	rgTickerWg.Wait()

	// Wrappers
	wrapperMu.RLock()
	beforeStop := append([]SickyWrapper(nil), beforeStopWrappers...)
	wrapperMu.RUnlock()
	for _, fn := range beforeStop {
		if fn == nil {
			continue
		}

		err = fn(options.Context)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"before stop wrapper failed",
				"error", err.Error(),
			)
			hookErr = errors.Join(hookErr, fmt.Errorf("before stop wrapper: %w", err))
		}
	}

	// Stop in reverse registration order so teardown mirrors startup: a
	// service that was started after a dependency is stopped before it.
	svcs := service.Ordered()
	for i := range slices.Backward(svcs) {
		svc := svcs[i]
		id := svc.Options().ID

		if _, failed := failedSvcs[svc]; failed {
			// Already stopped inline at Start failure; do not stop twice.
			continue
		}

		if _, started := startedIDs[id]; !started {
			// Never started (e.g. shutdown from an infra/broker failure):
			// skip entirely instead of stopping a service that was not up.
			continue
		}

		// Deregistry instance
		err = registry.Deregister(id)
		if err != nil {
			logger.ErrorContext(
				options.Context,
				"Deregistry instance failed",
				"service", svc.String(),
				"id", id,
				"name", svc.Options().Name,
				"version", svc.Options().Version,
				"branch", svc.Options().Branch,
				"registry", registryName(),
				"error", err.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("deregister service %s: %w", id, err))
		}

		logger.InfoContext(
			options.Context,
			"Stopping service",
			"service", svc.String(),
			"id", id,
			"name", svc.Options().Name,
			"version", svc.Options().Version,
			"branch", svc.Options().Branch,
		)

		// Stop service
		errs = svc.Stop()
		if len(errs) > 0 {
			err = errors.Join(errs...)
			logger.ErrorContext(
				options.Context,
				"Service stop failed",
				"service", svc.String(),
				"id", id,
				"name", svc.Options().Name,
				"Version", svc.Options().Version,
				"Branch", svc.Options().Branch,
				"errors", err.Error(),
			)

			runErr = errors.Join(runErr, err)
		}

		logger.InfoContext(
			options.Context,
			"Service stopped",
			"service", svc.String(),
			"id", id,
			"name", svc.Options().Name,
			"version", svc.Options().Version,
			"branch", svc.Options().Branch,
		)
	}

	// Brokers
	if brkNatsIns != nil {
		if derr := brkNatsIns.Disconnect(); derr != nil {
			logger.Logger.ErrorContext(options.Context, "nats broker disconnect failed", "error", derr.Error())
			runErr = errors.Join(runErr, fmt.Errorf("nats broker disconnect: %w", derr))
		}
	}

	if brkNsqIns != nil {
		if derr := brkNsqIns.Disconnect(); derr != nil {
			logger.Logger.ErrorContext(options.Context, "nsq broker disconnect failed", "error", derr.Error())
			runErr = errors.Join(runErr, fmt.Errorf("nsq broker disconnect: %w", derr))
		}
	}

	if brkJetstreamIns != nil {
		if derr := brkJetstreamIns.Disconnect(); derr != nil {
			logger.Logger.ErrorContext(options.Context, "jetstream broker disconnect failed", "error", derr.Error())
			runErr = errors.Join(runErr, fmt.Errorf("jetstream broker disconnect: %w", derr))
		}
	}

	// Clients: outbound connections hold registry watchers and file
	// descriptors; release them before the registry stops so a watcher
	// cannot fire into a half-torn-down process, and so a second Run()
	// starts from a clean slate.
	for _, clt := range client.Clients() {
		if derr := clt.Disconnect(); derr != nil {
			logger.Logger.ErrorContext(options.Context, "client disconnect failed", "client", clt.String(), "error", derr.Error())
			runErr = errors.Join(runErr, fmt.Errorf("client %s disconnect: %w", clt.String(), derr))
		}
	}

	// Drop the registry too. client.Set is first-wins, so a stopped client
	// left registered pins Default() for the life of the process: a second
	// Run would build a fresh client, fail to promote it, and then
	// disconnect the already-closed one on its way out.
	client.Clear()

	// Registries
	if rerr := registry.Stop(); rerr != nil {
		logger.Logger.ErrorContext(options.Context, "registry stop failed", "error", rerr.Error())
		runErr = errors.Join(runErr, fmt.Errorf("registry stop: %w", rerr))
	}

	// Registry instances are stopped via registry.Stop() above;
	// per-implementation handles need no extra teardown.

	// Drop the process-wide broker/registry singletons: a second Run()
	// builds fresh ones, and the package helpers (broker.Publish,
	// registry.Register, ...) must never keep pointing at an
	// already-disconnected instance.
	broker.Clear()
	registry.Clear()

	// Tracer
	if err := stopTracer(); err != nil {
		logger.Logger.Error("tracer stop failed", "error", err.Error())
		runErr = errors.Join(runErr, fmt.Errorf("tracer stop: %w", err))
	}

	// Stop manager
	if mgr := currentManager(); mgr != nil {
		if merr := mgr.Stop(); merr != nil {
			logger.Logger.ErrorContext(options.Context, "manager stop failed", "error", merr.Error())
			runErr = errors.Join(runErr, fmt.Errorf("manager stop: %w", merr))
		}
	}

	// Drop the stopped manager. A later Run with the manager disabled
	// would otherwise publish this run's dead address into every
	// service's registry instance, which is exactly what the comment
	// above serviceToRegistryInstance says must never reach discovery.
	setManagerApp(nil)

	// Stop infra (errors are collected, never abort the sequence).
	// Each Shutdown* closes the shared singleton and every named instance
	// and clears their references so a later Run() builds fresh
	// connections instead of reusing closed ones.
	infraShutdowns := []struct {
		name string
		fn   func() error
	}{
		{"ristretto", infra.ShutdownRistretto},
		{"badger", infra.ShutdownBadger},
		{"elastic", infra.ShutdownElastic},
		{"nats", infra.ShutdownNATS},
		{"redis", infra.ShutdownRedis},
		{"bun", infra.ShutdownBun},
		{"clickhouse", infra.ShutdownClickHouse},
		{"s3", infra.ShutdownS3},
		{"mongo", infra.ShutdownMongo},
		{"mqtt", infra.ShutdownMQTT},
	}

	for _, shutdown := range infraShutdowns {
		if cerr := shutdown.fn(); cerr != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"infra shutdown failed",
				"infra", shutdown.name,
				"error", cerr.Error(),
			)
			runErr = errors.Join(runErr, fmt.Errorf("%s shutdown: %w", shutdown.name, cerr))
		}
	}

	// Wrappers
	wrapperMu.RLock()
	afterStop := append([]SickyWrapper(nil), afterStopWrappers...)
	wrapperMu.RUnlock()
	for _, fn := range afterStop {
		if fn == nil {
			continue
		}

		err = fn(options.Context)
		if err != nil {
			logger.Logger.ErrorContext(
				options.Context,
				"after stop wrapper failed",
				"error", err.Error(),
			)
			hookErr = errors.Join(hookErr, fmt.Errorf("after stop wrapper: %w", err))
		}
	}

	// Hook failures are surfaced to the caller, last, so they can never
	// influence the startup/shutdown control flow above.
	return errors.Join(runErr, hookErr)
}

func validateConfig(cfg *Config) {
	if cfg == nil {
		return
	}

	// Clamp invalid values back to defaults (Viper env coercion zeroes
	// int fields silently) and warn. Never aborts startup.
	if cfg.Tracer != nil && cfg.Tracer.Type != DefaultTracerType {
		if cfg.Tracer.Timeout < 0 {
			logger.Logger.Warn("tracer timeout is invalid (possibly zeroed by environment variable), clamped to 0 (exporter default)",
				"old", cfg.Tracer.Timeout)
			cfg.Tracer.Timeout = 0
		}

		if cfg.Tracer.SampleRate < 0 || cfg.Tracer.SampleRate > 1 {
			logger.Logger.Warn("tracer sample rate out of range [0,1], clamped to 1.0",
				"old", cfg.Tracer.SampleRate)
			cfg.Tracer.SampleRate = 1.0
		}
	}

	if cfg.Manager.Enabled() {
		if cfg.Manager.ShutdownTimeout <= 0 {
			logger.Logger.Warn("manager shutdown timeout is invalid (possibly zeroed by environment variable), clamped to default",
				"old", cfg.Manager.ShutdownTimeout, "new", DefaultShutdownTimeout)
			cfg.Manager.ShutdownTimeout = DefaultShutdownTimeout
		}

		if cfg.Manager.ReadTimeout <= 0 {
			logger.Logger.Warn("manager read timeout is invalid, clamped to default",
				"old", cfg.Manager.ReadTimeout, "new", DefaultManagerReadTimeout)
			cfg.Manager.ReadTimeout = DefaultManagerReadTimeout
		}

		if cfg.Manager.WriteTimeout <= 0 {
			logger.Logger.Warn("manager write timeout is invalid, clamped to default",
				"old", cfg.Manager.WriteTimeout, "new", DefaultManagerWriteTimeout)
			cfg.Manager.WriteTimeout = DefaultManagerWriteTimeout
		}

		if cfg.Manager.IdleTimeout <= 0 {
			logger.Logger.Warn("manager idle timeout is invalid, clamped to default",
				"old", cfg.Manager.IdleTimeout, "new", DefaultManagerIdleTimeout)
			cfg.Manager.IdleTimeout = DefaultManagerIdleTimeout
		}
	}

	// Infra presence-without-config precheck. A non-nil sub-config means
	// "enable this infra"; missing required fields abort startup in Run()
	// via Init*. This only warns early so misconfigurations surface in
	// logs before the shutdown sequence runs.
	if cfg.Infra != nil {
		infraCfgs := map[string]func() error{
			componentBadger:     func() error { return cfg.Infra.Badger.Ensure().Validate() },
			componentBun:        func() error { return cfg.Infra.Bun.Ensure().Validate() },
			componentClickhouse: func() error { return cfg.Infra.Clickhouse.Ensure().Validate() },
			componentElastic:    func() error { return cfg.Infra.Elastic.Ensure().Validate() },
			componentMongo:      func() error { return cfg.Infra.Mongo.Ensure().Validate() },
			componentMQTT:       func() error { return cfg.Infra.MQTT.Ensure().Validate() },
			componentNATS:       func() error { return cfg.Infra.Nats.Ensure().Validate() },
			componentRedis:      func() error { return cfg.Infra.Redis.Ensure().Validate() },
			componentRistretto:  func() error { return cfg.Infra.Ristretto.Ensure().Validate() },
			componentS3:         func() error { return cfg.Infra.S3.Ensure().Validate() },
		}

		enabled := map[string]bool{
			componentBadger:     cfg.Infra.Badger != nil,
			componentBun:        cfg.Infra.Bun != nil,
			componentClickhouse: cfg.Infra.Clickhouse != nil,
			componentElastic:    cfg.Infra.Elastic != nil,
			componentMongo:      cfg.Infra.Mongo != nil,
			componentMQTT:       cfg.Infra.MQTT != nil,
			componentNATS:       cfg.Infra.Nats != nil,
			componentRedis:      cfg.Infra.Redis != nil,
			componentRistretto:  cfg.Infra.Ristretto != nil,
			componentS3:         cfg.Infra.S3 != nil,
		}

		for name, check := range infraCfgs {
			if !enabled[name] {
				continue
			}

			if err := check(); err != nil {
				logger.Logger.Warn("infra config invalid, startup will abort",
					"infra", name,
					"error", err.Error(),
				)
			}
		}
	}

	switch cfg.LogLevel {
	case "trace", "debug", "info", "notice", "warn", "error", "fatal", "silence", "":
		// Known levels ("silence" is honored via Options.Silence, and an
		// empty level is defaulted to info by Ensure).
	default:
		logger.Logger.Warn("unknown log level, it will behave as info",
			"log_level", cfg.LogLevel)
	}
}

// BeforeStart is part of the public API.
func BeforeStart(wrappers ...SickyWrapper) []SickyWrapper {
	wrapperMu.Lock()
	defer wrapperMu.Unlock()
	beforeStartWrappers = append(beforeStartWrappers, wrappers...)

	return append([]SickyWrapper(nil), beforeStartWrappers...)
}

// AfterStart is part of the public API.
func AfterStart(wrappers ...SickyWrapper) []SickyWrapper {
	wrapperMu.Lock()
	defer wrapperMu.Unlock()
	afterStartWrappers = append(afterStartWrappers, wrappers...)

	return append([]SickyWrapper(nil), afterStartWrappers...)
}

// BeforeStop is part of the public API.
func BeforeStop(wrappers ...SickyWrapper) []SickyWrapper {
	wrapperMu.Lock()
	defer wrapperMu.Unlock()
	beforeStopWrappers = append(beforeStopWrappers, wrappers...)

	return append([]SickyWrapper(nil), beforeStopWrappers...)
}

// OnReload registers callbacks invoked on SIGHUP. Reload handlers run in a
// dedicated goroutine while the process keeps serving; failures are logged
// and never abort the process. The framework's own Reload runs first, so a
// callback observes the newly applied settings.
func OnReload(wrappers ...SickyWrapper) []SickyWrapper {
	wrapperMu.Lock()
	defer wrapperMu.Unlock()
	reloadWrappers = append(reloadWrappers, wrappers...)

	return append([]SickyWrapper(nil), reloadWrappers...)
}

// AfterStop is part of the public API.
func AfterStop(wrappers ...SickyWrapper) []SickyWrapper {
	wrapperMu.Lock()
	defer wrapperMu.Unlock()
	afterStopWrappers = append(afterStopWrappers, wrappers...)

	return append([]SickyWrapper(nil), afterStopWrappers...)
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
