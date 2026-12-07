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
 * @file config.go
 * @package sicky
 * @author Dr.NP <np@herewe.tech>
 * @since 12/20/2025
 */

package sicky

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-sicky/sicky/broker"
	"github.com/go-sicky/sicky/broker/jetstream"
	"github.com/go-sicky/sicky/broker/nats"
	"github.com/go-sicky/sicky/broker/nsq"
	"github.com/go-sicky/sicky/infra"
	"github.com/go-sicky/sicky/registry"
	"github.com/go-sicky/sicky/registry/consul"
	"github.com/go-sicky/sicky/registry/local"
	"github.com/go-sicky/sicky/registry/redis"
)

const (
	// DefaultManagerAddress is a sicky constant. It stays on loopback:
	// Run(nil) hands out this default, and a bare `:8888` would publish
	// /metrics, /version and /info on every interface without anyone
	// asking. An external bind is an explicit configuration choice.
	DefaultManagerAddress = "127.0.0.1:8888"
	// DefaultMetricsPath is a sicky constant.
	DefaultMetricsPath = "/metrics"
	// DefaultHealthPath is a sicky constant.
	DefaultHealthPath = "/health"
	// DefaultLivePath is a sicky constant.
	DefaultLivePath = "/live"
	// DefaultReadyPath is a sicky constant.
	DefaultReadyPath = "/ready"
	// DefaultVersionPath is a sicky constant.
	DefaultVersionPath = "/version"
	// DefaultInfoPath is a sicky constant.
	DefaultInfoPath = "/info"
	// DefaultSwaggerPath is a sicky constant.
	DefaultSwaggerPath = "/swagger.json"
	// DefaultConfigPath is a sicky constant.
	DefaultConfigPath = "/config"
	// DefaultServicePoolPath is a sicky constant.
	DefaultServicePoolPath = "/services"
	// DefaultOpenAPIPath is a sicky constant.
	DefaultOpenAPIPath = "/openapi.json"
	// DefaultShutdownTimeout is a sicky constant.
	DefaultShutdownTimeout = 5 // seconds

	// DefaultManagerReadTimeout is a sicky constant.
	DefaultManagerReadTimeout = 10 // seconds
	// DefaultManagerWriteTimeout is a sicky constant.
	DefaultManagerWriteTimeout = 10 // seconds
	// DefaultManagerIdleTimeout is a sicky constant.
	DefaultManagerIdleTimeout = 60 // seconds
)

// ErrManagerIncompleteTLSConfig is returned when only one of
// ManagerConfig.TLSCertPEM/TLSKeyPEM is set.
var ErrManagerIncompleteTLSConfig = errors.New("manager: tls_cert_pem and tls_key_pem must both be set or both empty")

// ErrManagerInvalidPath is returned when a config-driven endpoint path is
// not a valid http.ServeMux pattern (must start with "/") or conflicts
// with another path.
var ErrManagerInvalidPath = errors.New("manager: invalid endpoint path")

// ManagerConfig is a sicky component.
type ManagerConfig struct {
	// Enable is tri-state on purpose. A nil Enable means the config
	// block is present, so the manager runs (the same
	// presence-means-enabled rule the infra and registry configs use);
	// only an explicit false turns it off, spelled new(false) in Go. A
	// plain bool cannot express both halves: presence-means-enabled
	// alone would ignore {"manager": {"enable": false, "address":
	// "0.0.0.0:8888"}} and start a publicly bound manager that exposes
	// /metrics and /health, while "Enable must be set to true" would
	// silently skip the manager for any Go-built config that sets only
	// Address.
	Enable           *bool  `json:"enable"            mapstructure:"enable"            yaml:"enable"`
	Address          string `json:"address"           mapstructure:"address"           yaml:"address"`
	AdvertiseAddress string `json:"advertise_address" mapstructure:"advertise_address" yaml:"advertise_address"`
	EnableSwagger    bool   `json:"enable_swagger"    mapstructure:"enable_swagger"    yaml:"enable_swagger"`
	ExposeConfig     bool   `json:"expose_config"     mapstructure:"expose_config"     yaml:"expose_config"`
	// AuthToken guards debug/topology endpoints (/config, /services)
	// with `Authorization: Bearer <token>`. Empty means no token auth, in
	// which case /config and /services only accept loopback clients.
	// /metrics stays public unless ProtectMetrics is set.
	AuthToken string `json:"auth_token" mapstructure:"auth_token" yaml:"auth_token"`
	// ProtectMetrics applies the same Bearer-or-loopback guard to
	// /metrics. Default false keeps Prometheus scraping unauthenticated;
	// enable it when the manager is reachable from an untrusted network.
	ProtectMetrics bool `json:"protect_metrics" mapstructure:"protect_metrics" yaml:"protect_metrics"`
	// EnablePprof exposes /debug/pprof/ through the manager. It is off by
	// default and uses the same Bearer-or-loopback guard as /config.
	EnablePprof bool `json:"enable_pprof" mapstructure:"enable_pprof" yaml:"enable_pprof"`
	// HealthCacheTTL caches /health and /ready component results for this
	// many seconds. Zero keeps the historical fresh-probe behavior.
	HealthCacheTTL int `json:"health_cache_ttl" mapstructure:"health_cache_ttl" yaml:"health_cache_ttl"`
	// AllowedHosts lists extra Host header values accepted without a
	// token (host or host:port). Loopback names and the listen address
	// are always accepted; a reverse proxy sitting in front of the
	// manager on this host needs its public name listed here, because a
	// rebound hostname is otherwise indistinguishable from it.
	AllowedHosts []string `json:"allowed_hosts" mapstructure:"allowed_hosts" yaml:"allowed_hosts"`
	// HTTP server timeouts in seconds (Slowloris mitigation).
	ReadTimeout     int `json:"read_timeout"     mapstructure:"read_timeout"     yaml:"read_timeout"`
	WriteTimeout    int `json:"write_timeout"    mapstructure:"write_timeout"    yaml:"write_timeout"`
	IdleTimeout     int `json:"idle_timeout"     mapstructure:"idle_timeout"     yaml:"idle_timeout"`
	ShutdownTimeout int `json:"shutdown_timeout" mapstructure:"shutdown_timeout" yaml:"shutdown_timeout"`
	// Optional TLS for the manager listener (PEM-encoded). Both fields are
	// required together; a half-configured pair fails Start fast instead of
	// silently serving plaintext. Empty means plaintext (default).
	TLSCertPEM      string `json:"tls_cert_pem"      mapstructure:"tls_cert_pem"      yaml:"tls_cert_pem"`
	TLSKeyPEM       string `json:"tls_key_pem"       mapstructure:"tls_key_pem"       yaml:"tls_key_pem"`
	MetricsPath     string `json:"metrics_path"      mapstructure:"metrics_path"      yaml:"metrics_path"`
	HealthPath      string `json:"health_path"       mapstructure:"health_path"       yaml:"health_path"`
	LivePath        string `json:"live_path"         mapstructure:"live_path"         yaml:"live_path"`
	ReadyPath       string `json:"ready_path"        mapstructure:"ready_path"        yaml:"ready_path"`
	VersionPath     string `json:"version_path"      mapstructure:"version_path"      yaml:"version_path"`
	InfoPath        string `json:"info_path"         mapstructure:"info_path"         yaml:"info_path"`
	SwaggerPath     string `json:"swagger_path"      mapstructure:"swagger_path"      yaml:"swagger_path"`
	ConfigPath      string `json:"config_path"       mapstructure:"config_path"       yaml:"config_path"`
	ServicePoolPath string `json:"service_pool_path" mapstructure:"service_pool_path" yaml:"service_pool_path"`
	// EnableOpenAPI serves the code-first OpenAPI document registered
	// through the openapi package. It is off by default; there is no
	// Swagger UI, only the document.
	EnableOpenAPI bool   `json:"enable_openapi" mapstructure:"enable_openapi" yaml:"enable_openapi"`
	OpenAPIPath   string `json:"openapi_path"   mapstructure:"openapi_path"   yaml:"openapi_path"`
}

// DefaultManagerConfig is part of the public API.
func DefaultManagerConfig() *ManagerConfig {
	return &ManagerConfig{
		// Enable stays nil, which Enabled reads as "the block is
		// present, run the manager". This function only ever builds a
		// present block, so pinning true here would add a pointer
		// field for no decision.
		Address:         DefaultManagerAddress,
		MetricsPath:     DefaultMetricsPath,
		HealthPath:      DefaultHealthPath,
		LivePath:        DefaultLivePath,
		ReadyPath:       DefaultReadyPath,
		VersionPath:     DefaultVersionPath,
		InfoPath:        DefaultInfoPath,
		SwaggerPath:     DefaultSwaggerPath,
		ConfigPath:      DefaultConfigPath,
		ServicePoolPath: DefaultServicePoolPath,
		OpenAPIPath:     DefaultOpenAPIPath,
		// ExposeConfig stays false by default: /config dumps secrets.
		ReadTimeout:     DefaultManagerReadTimeout,
		WriteTimeout:    DefaultManagerWriteTimeout,
		IdleTimeout:     DefaultManagerIdleTimeout,
		ShutdownTimeout: DefaultShutdownTimeout,
	}
}

// Enabled reports whether the manager should run. It is total, so both
// Run call sites can use it directly on a possibly-nil config: a nil
// receiver means no manager block, which is off; a nil Enable means the
// block is present, which is on; only an explicit false turns it off.
func (c *ManagerConfig) Enabled() bool {
	if c == nil {
		return false
	}

	return c.Enable == nil || *c.Enable
}

// Ensure fills zero-valued fields with defaults and returns the receiver (nil-safe).
func (c *ManagerConfig) Ensure() *ManagerConfig {
	if c == nil {
		c = DefaultManagerConfig()
	}

	if c.Address == "" {
		c.Address = DefaultManagerAddress
	}

	if c.MetricsPath == "" {
		c.MetricsPath = DefaultMetricsPath
	}

	if c.HealthPath == "" {
		c.HealthPath = DefaultHealthPath
	}

	if c.LivePath == "" {
		c.LivePath = DefaultLivePath
	}

	if c.ReadyPath == "" {
		c.ReadyPath = DefaultReadyPath
	}

	if c.VersionPath == "" {
		c.VersionPath = DefaultVersionPath
	}

	if c.InfoPath == "" {
		c.InfoPath = DefaultInfoPath
	}

	if c.SwaggerPath == "" {
		c.SwaggerPath = DefaultSwaggerPath
	}

	if c.ConfigPath == "" {
		c.ConfigPath = DefaultConfigPath
	}

	if c.ServicePoolPath == "" {
		c.ServicePoolPath = DefaultServicePoolPath
	}

	if c.OpenAPIPath == "" {
		c.OpenAPIPath = DefaultOpenAPIPath
	}

	if c.ShutdownTimeout == 0 {
		c.ShutdownTimeout = DefaultShutdownTimeout
	}

	if c.HealthCacheTTL < 0 {
		c.HealthCacheTTL = 0
	}

	if c.ReadTimeout == 0 {
		c.ReadTimeout = DefaultManagerReadTimeout
	}

	if c.WriteTimeout == 0 {
		c.WriteTimeout = DefaultManagerWriteTimeout
	}

	if c.IdleTimeout == 0 {
		c.IdleTimeout = DefaultManagerIdleTimeout
	}

	return c
}

// Validate rejects a half-configured TLS pair and invalid endpoint paths.
func (c *ManagerConfig) Validate() error {
	if c == nil {
		return nil
	}

	if (c.TLSCertPEM != "") != (c.TLSKeyPEM != "") {
		return ErrManagerIncompleteTLSConfig
	}

	return c.validatePaths()
}

// validatePaths requires every endpoint path to be an exact http.ServeMux
// match, then dry-runs the registration.
//
// The dry-run alone was not enough, and this is a guard bypass. ServeMux
// raises no panic when an exact pattern and a subtree pattern coexist, so
// configuring metrics_path="/config/" next to the default config_path="/config"
// left "/config" behind guardSensitive while "/config/" and "/config/*" were
// served by the unguarded metrics handler — validation returned nil and the
// operator had no signal. Forbidding the trailing slash (and the Go 1.22+
// wildcard segment, which shadows the same way) makes shadowing
// unrepresentable instead of merely unlikely.
//
// The dry-run is kept as a second line of defense: it still catches duplicate
// exact patterns and any ServeMux rule added later.
func (c *ManagerConfig) validatePaths() (err error) {
	paths := []struct {
		field string
		value string
	}{
		{"metrics_path", c.MetricsPath},
		{"health_path", c.HealthPath},
		{"live_path", c.LivePath},
		{"ready_path", c.ReadyPath},
		{"version_path", c.VersionPath},
		{"info_path", c.InfoPath},
		{"config_path", c.ConfigPath},
		{"service_pool_path", c.ServicePoolPath},
		{"openapi_path", c.OpenAPIPath},
	}

	for _, p := range paths {
		switch {
		case !strings.HasPrefix(p.value, "/"):
			return fmt.Errorf("%w: %s=%q must start with %q", ErrManagerInvalidPath, p.field, p.value, "/")
		case strings.HasSuffix(p.value, "/"):
			return fmt.Errorf(
				"%w: %s=%q must not end with %q — a trailing slash makes it a subtree "+
					"pattern and would shadow another endpoint's guard",
				ErrManagerInvalidPath, p.field, p.value, "/",
			)
		case strings.ContainsAny(p.value, "{}"):
			return fmt.Errorf(
				"%w: %s=%q must not contain a wildcard segment — it shadows other endpoints",
				ErrManagerInvalidPath, p.field, p.value,
			)
		}
	}

	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: %v", ErrManagerInvalidPath, r)
		}
	}()

	mux := http.NewServeMux()
	for _, p := range paths {
		mux.Handle(p.value, http.NotFoundHandler())
	}

	return nil
}

// InfraConfig is a sicky component.
type InfraConfig struct {
	Badger     *infra.BadgerConfig     `json:"badger"     mapstructure:"badger"     yaml:"badger"`
	Bun        *infra.BunConfig        `json:"bun"        mapstructure:"bun"        yaml:"bun"`
	Clickhouse *infra.ClickHouseConfig `json:"clickhouse" mapstructure:"clickhouse" yaml:"clickhouse"`
	Elastic    *infra.ElasticConfig    `json:"elastic"    mapstructure:"elastic"    yaml:"elastic"`
	Mongo      *infra.MongoConfig      `json:"mongo"      mapstructure:"mongo"      yaml:"mongo"`
	MQTT       *infra.MQTTConfig       `json:"mqtt"       mapstructure:"mqtt"       yaml:"mqtt"`
	Nats       *infra.NATSConfig       `json:"nats"       mapstructure:"nats"       yaml:"nats"`
	Redis      *infra.RedisConfig      `json:"redis"      mapstructure:"redis"      yaml:"redis"`
	Ristretto  *infra.RistrettoConfig  `json:"ristretto"  mapstructure:"ristretto"  yaml:"ristretto"`
	S3         *infra.S3Config         `json:"s3"         mapstructure:"s3"         yaml:"s3"`
}

// TracerConfig is a sicky component.
type TracerConfig struct {
	Type           string            `json:"type"            mapstructure:"type"            yaml:"type"`
	DSN            string            `json:"dsn"             mapstructure:"dsn"             yaml:"dsn"`
	Endpoint       string            `json:"endpoint"        mapstructure:"endpoint"        yaml:"endpoint"`
	ServiceName    string            `json:"service_name"    mapstructure:"service_name"    yaml:"service_name"`
	ServiceVersion string            `json:"service_version" mapstructure:"service_version" yaml:"service_version"`
	Compress       bool              `json:"compress"        mapstructure:"compress"        yaml:"compress"`
	Timeout        int               `json:"timeout"         mapstructure:"timeout"         yaml:"timeout"`
	Insecure       bool              `json:"insecure"        mapstructure:"insecure"        yaml:"insecure"`
	Headers        map[string]string `json:"headers"         mapstructure:"headers"         yaml:"headers"`
	PrettyPrint    bool              `json:"pretty_print"    mapstructure:"pretty_print"    yaml:"pretty_print"`
	Timestamps     bool              `json:"timestamps"      mapstructure:"timestamps"      yaml:"timestamps"`
	SampleRate     float64           `json:"sample_rate"     mapstructure:"sample_rate"     yaml:"sample_rate"`

	// TrustRemoteSampled lets an upstream sampled flag decide sampling
	// here. Default false: a client-chosen traceparent would otherwise
	// bypass sample_rate (and the export budget that goes with it).
	TrustRemoteSampled bool `json:"trust_remote_sampled" mapstructure:"trust_remote_sampled" yaml:"trust_remote_sampled"`
}

// Tracer validation sentinels (presence-means-enabled aborts like infra).
var (
	ErrTracerUnknownType = errors.New("unknown tracer type")
	ErrTracerNoDSN       = errors.New("uptrace tracer DSN is required")
	ErrTracerNoEndpoint  = errors.New("otlp tracer endpoint is required")
)

// Validate checks the tracer selection. Uptrace requires DSN (abort);
// OTLP grpc/http require an endpoint (abort) — a typed OTLP tracer with no
// endpoint would otherwise construct a nil tracer that Run() can only
// downgrade to a Warn, leaving the process silently untraced.
func (c *TracerConfig) Validate() error {
	if c == nil {
		return nil
	}

	switch c.Type {
	case "", DefaultTracerType, tracerTypeGRPC, tracerTypeHTTP, tracerTypeStdout, tracerTypeUptrace:
	default:
		return fmt.Errorf("%w: %s", ErrTracerUnknownType, c.Type)
	}

	if c.Type == tracerTypeUptrace && c.DSN == "" {
		return ErrTracerNoDSN
	}

	// "none" and "stdout" are local and need no endpoint.
	switch c.Type {
	case tracerTypeGRPC, tracerTypeHTTP:
		if strings.TrimSpace(c.Endpoint) == "" {
			return ErrTracerNoEndpoint
		}
	}

	return nil
}

// Ensure fills tracer defaults: empty type -> "none", unset or
// out-of-range sample rate -> 1.0. ServiceName/Version stay empty here so
// the orchestrator can fall back to AppName/Version at runtime.
//
// A zero SampleRate is the value viper produces for an absent float64 key,
// so it means "unset" — not "sample nothing". Leaving it at 0 reached
// sdktrace.TraceIDRatioBased(0), which exports nothing while Run() still
// logs "tracer initialized".
//
// Deliberate 0% sampling is therefore not expressible anywhere in the
// family: the root config and all four concrete configs refill a non-positive
// rate with DefaultSampleRate. (An earlier version of this comment pointed at
// the concrete packages as the workaround; they refill 0 the same way, so the
// advice produced a 100%-sampling tracer instead of the 0% one asked for.)
func (c *TracerConfig) Ensure() *TracerConfig {
	if c == nil {
		c = &TracerConfig{Type: DefaultTracerType}
	}

	if c.Type == "" {
		c.Type = DefaultTracerType
	}

	if c.SampleRate <= 0.0 || c.SampleRate > 1.0 {
		c.SampleRate = DefaultTracerSampleRate
	}

	return c
}

const (
	// DefaultLogLevel is a sicky constant.
	DefaultLogLevel = "info"
	// DefaultTracerType is a sicky constant.
	DefaultTracerType = "none"
	// DefaultTracerSampleRate is a sicky constant. TracerConfig.SampleRate
	// is a float64 with no viper-level zero sentinel, so 0 is read as
	// "unset" and refilled with this.
	DefaultTracerSampleRate = 1.0

	// Tracer backend selectors (unexported: config surface stays stringly
	// typed for viper/mapstructure compat).
	tracerTypeGRPC    = "grpc"
	tracerTypeHTTP    = "http"
	tracerTypeStdout  = "stdout"
	tracerTypeUptrace = "uptrace"
)

// Config is a sicky component.
type Config struct {
	LogLevel string         `json:"log_level" mapstructure:"log_level" yaml:"log_level"`
	Manager  *ManagerConfig `json:"manager"   mapstructure:"manager"   yaml:"manager"`
	Infra    *InfraConfig   `json:"infra"     mapstructure:"infra"     yaml:"infra"`
	Tracer   *TracerConfig  `json:"tracer"    mapstructure:"tracer"    yaml:"tracer"`
	Registry struct {
		// Squashed for viper/mapstructure only; encoding/json+yaml keep the
		// outer "registry" envelope (no inline support), which is intended.
		registry.Config `mapstructure:",squash"`

		Consul *consul.Config `json:"consul" mapstructure:"consul" yaml:"consul"`
		Redis  *redis.Config  `json:"redis"  mapstructure:"redis"  yaml:"redis"`
		Local  *local.Config  `json:"local"  mapstructure:"local"  yaml:"local"`
	} `json:"registry" mapstructure:"registry" yaml:"registry"`
	Broker struct {
		// Same squash note as Registry above.
		broker.Config `mapstructure:",squash"`

		Nats      *nats.Config      `json:"nats"      mapstructure:"nats"      yaml:"nats"`
		Nsq       *nsq.Config       `json:"nsq"       mapstructure:"nsq"       yaml:"nsq"`
		Jetstream *jetstream.Config `json:"jetstream" mapstructure:"jetstream" yaml:"jetstream"`
	} `json:"broker" mapstructure:"broker" yaml:"broker"`
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		LogLevel: DefaultLogLevel,
		Manager:  DefaultManagerConfig(),
		Infra:    &InfraConfig{},
		Tracer: &TracerConfig{
			Type: DefaultTracerType,
		},
	}
}

// Ensure fills zero-valued fields with defaults and returns the receiver (nil-safe).
func (c *Config) Ensure() *Config {
	if c == nil {
		c = DefaultConfig()
	}

	if c.LogLevel == "" {
		c.LogLevel = DefaultLogLevel
	}

	// nil Manager means disabled (BREAKING: previously nil became enabled).
	// Only fill defaults when caller provided a non-nil Manager.
	if c.Manager != nil {
		c.Manager = c.Manager.Ensure()
		if c.Manager.AdvertiseAddress == "" {
			c.Manager.AdvertiseAddress = c.Manager.Address
		}
	}

	if c.Infra == nil {
		c.Infra = &InfraConfig{}
	}

	if c.Infra.Badger != nil {
		c.Infra.Badger.Ensure()
	}

	if c.Infra.Bun != nil {
		c.Infra.Bun.Ensure()
	}

	if c.Infra.Clickhouse != nil {
		c.Infra.Clickhouse.Ensure()
	}

	if c.Infra.Elastic != nil {
		c.Infra.Elastic.Ensure()
	}

	if c.Infra.Mongo != nil {
		c.Infra.Mongo.Ensure()
	}

	if c.Infra.MQTT != nil {
		c.Infra.MQTT.Ensure()
	}

	if c.Infra.Nats != nil {
		c.Infra.Nats.Ensure()
	}

	if c.Infra.Redis != nil {
		c.Infra.Redis.Ensure()
	}

	if c.Infra.Ristretto != nil {
		c.Infra.Ristretto.Ensure()
	}

	if c.Infra.S3 != nil {
		c.Infra.S3.Ensure()
	}

	if c.Tracer == nil {
		c.Tracer = &TracerConfig{
			Type: DefaultTracerType,
		}
	}

	c.Tracer.Ensure()

	c.Registry.Ensure()
	if c.Registry.Consul != nil {
		c.Registry.Consul.Ensure()
	}

	if c.Registry.Redis != nil {
		c.Registry.Redis.Ensure()
	}

	if c.Registry.Local != nil {
		c.Registry.Local.Ensure()
	}

	c.Broker.Ensure()
	if c.Broker.Nats != nil {
		c.Broker.Nats.Ensure()
	}

	if c.Broker.Nsq != nil {
		c.Broker.Nsq.Ensure()
	}

	if c.Broker.Jetstream != nil {
		c.Broker.Jetstream.Ensure()
	}

	return c
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
