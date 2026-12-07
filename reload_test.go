package sicky

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
)

// reloadTarget mirrors a generated project: sicky.Config nested under an
// application envelope, so the reload parser has to find it by type.
type reloadTarget struct {
	Sicky Config `mapstructure:"sicky"`
}

// reloadEnv points the package at a temporary config file and restores every
// global it touches. The root package keeps process-wide state (configIns,
// options, managerApp), so a test that swaps it must put it back.
func reloadEnv(t *testing.T, body string) string {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	previousViper := configIns
	previousOptions := options
	previousLoaded := configLoaded
	previousRemote := configRemote
	previousActive := activeConfig
	previousManager := currentManager()

	previousFactory := reloadTargetFactory

	t.Cleanup(func() {
		configIns = previousViper
		options = previousOptions
		configLoaded = previousLoaded
		configRemote = previousRemote
		activeConfig = previousActive
		setManagerApp(previousManager)
		reloadTargetFactory = previousFactory
	})

	ins := viper.New()
	ins.SetConfigFile(path)
	ins.SetConfigType("json")
	if err := ins.ReadInConfig(); err != nil {
		t.Fatalf("read config: %v", err)
	}

	configIns = ins
	options = &Options{EnvPrefix: DefaultEnvPrefix}
	configLoaded = true
	configRemote = false
	activeConfig = nil
	setManagerApp(nil)
	reloadTargetFactory = nil

	return path
}

func writeConfig(t *testing.T, path, body string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("rewrite config: %v", err)
	}
}

func TestReloadAppliesReloadableSettings(t *testing.T) {
	path := reloadEnv(t, `{"sicky":{"log_level":"info","manager":{"auth_token":"one","health_cache_ttl":0}}}`)

	var target reloadTarget
	if err := ConfigUnmarshal(&target); err != nil {
		t.Fatalf("ConfigUnmarshal: %v", err)
	}

	setManagerApp(NewManager(target.Sicky.Manager, "app", "v1"))
	setActiveConfig(target.Sicky.Ensure())

	writeConfig(t, path, `{"sicky":{"log_level":"debug","manager":{"auth_token":"two","health_cache_ttl":3}}}`)

	cfg, err := Reload()
	if err != nil {
		t.Fatalf("Reload: %v", err)
	}

	if cfg.LogLevel != "debug" {
		t.Fatalf("log level = %q, want debug", cfg.LogLevel)
	}

	if got := currentManager().config.AuthToken; got != "two" {
		t.Fatalf("manager auth token = %q, want two", got)
	}

	if got := currentManager().config.HealthCacheTTL; got != 3 {
		t.Fatalf("health cache ttl = %d, want 3", got)
	}
}

func TestReloadKeepsPreviousConfigOnParseError(t *testing.T) {
	path := reloadEnv(t, `{"sicky":{"manager":{"auth_token":"one"}}}`)

	var target reloadTarget
	if err := ConfigUnmarshal(&target); err != nil {
		t.Fatalf("ConfigUnmarshal: %v", err)
	}

	setManagerApp(NewManager(target.Sicky.Manager, "app", "v1"))
	setActiveConfig(target.Sicky.Ensure())

	writeConfig(t, path, `{"sicky":`)

	if _, err := Reload(); err == nil {
		t.Fatal("Reload accepted a truncated config")
	}

	if got := currentManager().config.AuthToken; got != "one" {
		t.Fatalf("manager auth token = %q after failed reload, want one", got)
	}

	activeConfigMu.RLock()
	active := activeConfig
	activeConfigMu.RUnlock()

	if active == nil || active.Manager == nil || active.Manager.AuthToken != "one" {
		t.Fatal("active config changed after a failed reload")
	}
}

func TestReloadIgnoresNonReloadableSections(t *testing.T) {
	path := reloadEnv(t, `{"sicky":{"infra":{"bun":{"dsn":"postgres://old"}}}}`)

	var target reloadTarget
	if err := ConfigUnmarshal(&target); err != nil {
		t.Fatalf("ConfigUnmarshal: %v", err)
	}

	setActiveConfig(target.Sicky.Ensure())

	writeConfig(t, path, `{"sicky":{"infra":{"bun":{"dsn":"postgres://new"}}}}`)

	cfg, err := Reload()
	if err != nil {
		t.Fatalf("Reload: %v", err)
	}

	if cfg.Infra == nil || cfg.Infra.Bun == nil || cfg.Infra.Bun.DSN != "postgres://new" {
		t.Fatal("parsed config should carry the new DSN")
	}

	activeConfigMu.RLock()
	active := activeConfig
	activeConfigMu.RUnlock()

	if active == nil || active.Infra == nil || active.Infra.Bun == nil {
		t.Fatal("active config lost its infra section")
	}

	if got := active.Infra.Bun.DSN; got != "postgres://old" {
		t.Fatalf("active infra DSN = %q, want the previous postgres://old", got)
	}
}

func TestReloadWithoutSource(t *testing.T) {
	previousOptions := options
	previousLoaded := configLoaded

	t.Cleanup(func() {
		options = previousOptions
		configLoaded = previousLoaded
	})

	options = &Options{}
	configLoaded = false

	if _, err := Reload(); !errors.Is(err, ErrReloadNotInitialized) {
		t.Fatalf("Reload error = %v, want ErrReloadNotInitialized", err)
	}

	configLoaded = true
	options = &Options{DisableConfig: true}

	if _, err := Reload(); !errors.Is(err, ErrConfigReloadDisabled) {
		t.Fatalf("Reload error = %v, want ErrConfigReloadDisabled", err)
	}
}

func TestRegisterReloadable(t *testing.T) {
	path := reloadEnv(t, `{"sicky":{"log_level":"info"}}`)

	var target reloadTarget
	if err := ConfigUnmarshal(&target); err != nil {
		t.Fatalf("ConfigUnmarshal: %v", err)
	}

	var got string

	RegisterReloadable("test-callback", func(cfg *Config) error {
		got = cfg.LogLevel

		return nil
	})
	t.Cleanup(func() { UnregisterReloadable("test-callback") })

	writeConfig(t, path, `{"sicky":{"log_level":"warn"}}`)

	if _, err := Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	if got != "warn" {
		t.Fatalf("callback saw log level %q, want warn", got)
	}
}
