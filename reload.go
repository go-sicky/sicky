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
 * @file reload.go
 * @package sicky
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package sicky

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"

	"github.com/go-sicky/sicky/logger"
	"github.com/go-sicky/sicky/metrics"
)

var (
	// ErrConfigReloadDisabled is returned by Reload when Options.DisableConfig
	// is set: there is no configuration source to re-read.
	ErrConfigReloadDisabled = errors.New("sicky: config reload is disabled")

	// ErrReloadNotInitialized is returned by Reload before Init has loaded a
	// configuration source.
	ErrReloadNotInitialized = errors.New("sicky: no config source loaded")

	// reloadMu serializes reload passes. A reload reads the source, parses a
	// complete new tree and only then applies it, so two concurrent passes
	// would otherwise interleave their reads and their application.
	reloadMu sync.Mutex

	// reloadTargetFactory rebuilds the type the application handed to
	// ConfigUnmarshal. Reload must parse into a fresh value of that same type:
	// the framework Config may be nested under an application envelope, and
	// only the caller's type says where.
	reloadTargetMu      sync.RWMutex
	reloadTargetFactory func() any

	// activeConfig is the last configuration applied by Run or Reload. It is
	// the baseline a reload diffs against to report settings it cannot change
	// without a restart.
	activeConfigMu sync.RWMutex
	activeConfig   *Config

	// configLoaded records that Init found and read a configuration source.
	// Run is callable without Init, and Reload must not pretend to re-read a
	// file that was never loaded.
	configLoaded bool
	// configRemote records that the source is a remote K/V store, so Reload
	// re-reads it through ReadRemoteConfig rather than ReadInConfig.
	configRemote bool

	reloadablesMu sync.RWMutex
	reloadables   = map[string]func(*Config) error{}
)

// RegisterReloadable registers a callback invoked by Reload after the
// framework settings have been applied. The callback receives the freshly
// parsed Config and should apply only the settings its component can change
// without a restart; a failure is logged and does not roll back the
// framework settings already applied. Registering the same name twice
// replaces the previous callback. A callback runs inside the reload pass,
// so it must not call Reload itself.
func RegisterReloadable(name string, fn func(*Config) error) {
	if name == "" || fn == nil {
		return
	}

	reloadablesMu.Lock()
	defer reloadablesMu.Unlock()

	reloadables[name] = fn
}

// UnregisterReloadable removes a reload callback.
func UnregisterReloadable(name string) {
	reloadablesMu.Lock()
	defer reloadablesMu.Unlock()

	delete(reloadables, name)
}

// Reload re-reads the configured source (local file or remote K/V store),
// parses a complete new Config and applies the framework settings that can
// change without a restart. The previous configuration stays in force when
// the source cannot be read or parsed: nothing is mutated before a complete
// new tree exists.
//
// Reloadable today: log_level, and the manager settings auth_token,
// protect_metrics, expose_config, allowed_hosts and health_cache_ttl. Infra,
// tracer, registry and broker connections, server and manager listeners, TLS
// material, timeouts and endpoint paths need a restart; a change to any of
// them is reported and ignored. SIGHUP calls Reload automatically, and so
// does the file watcher when Options.WatchConfig is set.
//
// The returned Config is the new tree. An application that nests sicky.Config
// inside its own struct can unmarshal it from Viper itself to refresh its own
// fields, or register a callback with RegisterReloadable.
func Reload() (*Config, error) {
	reloadMu.Lock()
	defer reloadMu.Unlock()

	if options == nil {
		metrics.ConfigReloadsTotal.WithLabelValues("error").Inc()

		return nil, ErrReloadNotInitialized
	}

	if options.DisableConfig {
		return nil, ErrConfigReloadDisabled
	}

	if !configLoaded {
		metrics.ConfigReloadsTotal.WithLabelValues("error").Inc()

		return nil, ErrReloadNotInitialized
	}

	var err error
	if configRemote {
		err = configIns.ReadRemoteConfig()
	} else {
		err = configIns.ReadInConfig()
	}

	if err != nil {
		metrics.ConfigReloadsTotal.WithLabelValues("error").Inc()

		return nil, fmt.Errorf("reload config: %w", err)
	}

	cfg, err := parseReloadedConfig()
	if err != nil {
		metrics.ConfigReloadsTotal.WithLabelValues("error").Inc()

		return nil, err
	}

	cfg = cfg.Ensure()
	validateConfig(cfg)
	applyReloadedConfig(cfg)
	metrics.ConfigReloadsTotal.WithLabelValues("ok").Inc()

	return cfg, nil
}

// parseReloadedConfig unmarshals the current source into a fresh value of the
// type ConfigUnmarshal last received, then returns its Config portion.
//
// Unmarshaling into a fresh value is deliberate: the application's live
// struct may be read concurrently, and a half-written reload would leave it
// describing a configuration that was rejected. The framework only consumes
// its own Config here; the application refreshes its fields through
// RegisterReloadable.
func parseReloadedConfig() (*Config, error) {
	reloadTargetMu.RLock()
	factory := reloadTargetFactory
	reloadTargetMu.RUnlock()

	if factory == nil {
		var cfg Config
		if err := configIns.Unmarshal(&cfg); err != nil {
			return nil, fmt.Errorf("unmarshal config: %w", err)
		}

		return &cfg, nil
	}

	target := factory()
	if err := configIns.Unmarshal(target); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}

	// The reloaded file can introduce a typo the startup pass never saw.
	warnUnknownConfigKeys(configIns, target)

	if cfg, ok := findConfigValue(reflect.ValueOf(target), 0); ok {
		return cfg, nil
	}

	// The target holds no Config at all (a plain application struct). Fall
	// back to the flat layout, exactly like ConfigUnmarshal does.
	var cfg Config
	if err := configIns.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}

	return &cfg, nil
}

// findConfigValue locates the Config inside a caller's unmarshal target.
// Depth is bounded so a self-referential type cannot spin.
func findConfigValue(v reflect.Value, depth int) (*Config, bool) {
	if depth > 12 || !v.IsValid() {
		return nil, false
	}

	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil, false
		}

		v = v.Elem()
	}

	if v.Kind() != reflect.Struct {
		return nil, false
	}

	configType := reflect.TypeFor[Config]()
	if v.Type() == configType {
		if v.CanAddr() {
			cfg, ok := reflect.TypeAssert[*Config](v.Addr())

			return cfg, ok
		}

		cfg, ok := reflect.TypeAssert[Config](v)
		if !ok {
			return nil, false
		}

		return &cfg, true
	}

	for i := range v.NumField() {
		field := v.Type().Field(i)
		if !field.IsExported() {
			continue
		}

		value := v.Field(i)

		// A *Config left nil by mapstructure (the reloaded source has no
		// framework block) still has to be returned, or Reload would report
		// "no config" for a valid target. Allocate it; Ensure fills defaults.
		if value.Kind() == reflect.Pointer && value.Type().Elem() == configType {
			if value.IsNil() && value.CanSet() {
				value.Set(reflect.New(configType))
			}

			if !value.IsNil() {
				cfg, ok := reflect.TypeAssert[*Config](value)

				return cfg, ok
			}

			continue
		}

		if cfg, ok := findConfigValue(value, depth+1); ok {
			return cfg, true
		}
	}

	return nil, false
}

// applyReloadedConfig applies the new tree to the running process and records
// it as the baseline for the next diff.
func applyReloadedConfig(cfg *Config) {
	logger.Logger.Level(logger.LogLevel(cfg.LogLevel))

	activeConfigMu.RLock()
	prev := activeConfig
	activeConfigMu.RUnlock()

	// applied is what the process is actually running: reloadable settings
	// from the new tree, non-reloadable sections from the previous one. It
	// becomes both the next diff baseline and what /config reports, so the
	// exposed configuration never claims a change that was ignored.
	applied := *cfg
	if prev != nil {
		warnNonReloadable(prev, cfg)

		applied.Infra = prev.Infra
		applied.Tracer = prev.Tracer
		applied.Registry = prev.Registry
		applied.Broker = prev.Broker
	}

	applyManagerReload(cfg)

	if mgr := currentManager(); mgr != nil {
		mgr.RLock()
		applied.Manager = mgr.config
		mgr.RUnlock()
		mgr.SetRootConfig(&applied)
	}

	activeConfigMu.Lock()
	activeConfig = &applied
	activeConfigMu.Unlock()

	reloadablesMu.RLock()
	names := make([]string, 0, len(reloadables))
	for name := range reloadables {
		names = append(names, name)
	}
	sort.Strings(names)

	callbacks := make(map[string]func(*Config) error, len(names))
	for _, name := range names {
		callbacks[name] = reloadables[name]
	}
	reloadablesMu.RUnlock()

	for _, name := range names {
		if err := callbacks[name](cfg); err != nil {
			logger.Logger.Error(
				"config reload callback failed",
				"callback", name,
				"error", err.Error(),
			)
		}
	}
}

// applyManagerReload forwards the reloadable manager settings to the running
// manager and reports the ones that need a restart.
func applyManagerReload(cfg *Config) {
	// Snapshot once: shutdown clears the global, and a reload racing it must
	// not dereference nil halfway through.
	mgr := currentManager()

	if cfg.Manager == nil {
		if mgr != nil {
			logger.Logger.Warn(
				"manager block removed from configuration; the running manager keeps its settings until restart",
			)
		}

		return
	}

	if err := cfg.Manager.Validate(); err != nil {
		logger.Logger.Warn(
			"manager configuration invalid; only the reloadable settings are applied",
			"error", err.Error(),
		)
	}

	if mgr == nil {
		if cfg.Manager.Enabled() && !options.DisableManager {
			logger.Logger.Warn(
				"manager enabled by reload but it was not started; restart to run it",
			)
		}

		return
	}

	for _, field := range mgr.ApplyReloadConfig(cfg.Manager) {
		logger.Logger.Warn(
			"manager setting requires a restart and was ignored",
			"field", field,
		)
	}
}

// warnNonReloadable reports top-level sections whose change a reload cannot
// apply. Silent acceptance is the dangerous outcome here: an operator who
// edits the database DSN and sees a successful reload would believe the
// process is talking to the new database.
func warnNonReloadable(prev, next *Config) {
	sections := []struct {
		name string
		old  any
		new  any
	}{
		{"infra", prev.Infra, next.Infra},
		{"tracer", prev.Tracer, next.Tracer},
		{"registry", prev.Registry, next.Registry},
		{"broker", prev.Broker, next.Broker},
	}

	for _, section := range sections {
		if !reflect.DeepEqual(section.old, section.new) {
			logger.Logger.Warn(
				"configuration section changed but requires a restart; the running value is kept",
				"section", section.name,
			)
		}
	}
}

// setActiveConfig records the configuration Run started with, so the first
// reload has a baseline to diff against.
func setActiveConfig(cfg *Config) {
	activeConfigMu.Lock()
	defer activeConfigMu.Unlock()

	activeConfig = cfg
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
