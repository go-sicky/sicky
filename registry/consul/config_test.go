package consul

import (
	"errors"
	"testing"

	"github.com/go-sicky/sicky/registry"
)

func TestConfigEnsureDefaults(t *testing.T) {
	c := (&Config{}).Ensure()
	if c.Endpoint != DefaultConsulEndpoint {
		t.Fatalf("endpoint = %q, want %q", c.Endpoint, DefaultConsulEndpoint)
	}

	var nilCfg *Config
	if nilCfg.Ensure() == nil {
		t.Fatal("nil Ensure must return non-nil")
	}
}

// TestWatchAfterStopReportsStopped: Watch set the watch plan up behind a
// sync.Once and always reported nil, so a Watch after Stop looked live while
// the plan was already stopped.
func TestWatchAfterStopReportsStopped(t *testing.T) {
	rg := New(&registry.Options{Name: "consul-watch-after-stop"}, &Config{})
	if rg == nil {
		t.Fatal("New returned nil")
	}

	if err := rg.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}

	if err := rg.Watch(); !errors.Is(err, ErrWatchStopped) {
		t.Fatalf("Watch after Stop = %v, want ErrWatchStopped", err)
	}
}
