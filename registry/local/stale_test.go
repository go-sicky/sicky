package local

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/go-sicky/sicky/registry"
)

// age sets a file's modification time into the past so the staleness
// threshold can be exercised without waiting for a clock.
func age(t *testing.T, path string, d time.Duration) {
	t.Helper()

	when := time.Now().Add(-d)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatalf("age %s: %v", path, err)
	}
}

// A registration past StaleAfter describes an instance that stopped
// re-writing its file, so Load must not hand it to the discovery pool. A
// fresh registration in the same directory still loads, and the same aged
// file loads when the threshold is disabled — the historical behavior.
func TestLoadSkipsStaleInstance(t *testing.T) {
	dir := t.TempDir()
	rg := New(&registry.Options{}, &Config{RegistryFilePath: dir, StaleAfter: time.Hour})
	if rg == nil {
		t.Fatal("New must succeed")
	}

	stale := &registry.Instance{ID: uuid.New(), ServiceName: "stale"}
	if err := rg.Register(stale); err != nil {
		t.Fatalf("register stale: %v", err)
	}

	fresh := &registry.Instance{ID: uuid.New(), ServiceName: "fresh"}
	if err := rg.Register(fresh); err != nil {
		t.Fatalf("register fresh: %v", err)
	}

	age(t, filepath.Join(dir, stale.ID.String()+".json"), 2*time.Hour)

	loaded, err := rg.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(loaded) != 1 || loaded[0].ID != fresh.ID {
		t.Fatalf("Load = %v, want only the fresh instance %s", ids(loaded), fresh.ID)
	}

	// Threshold disabled: the aged file is a registration like any other.
	rg.config.StaleAfter = 0

	loaded, err = rg.Load()
	if err != nil {
		t.Fatalf("Load without stale_after: %v", err)
	}

	if len(loaded) != 2 {
		t.Fatalf("Load without stale_after = %v, want both registrations", ids(loaded))
	}
}

// CheckInstance is what the health aggregator reads; a stale registration
// must not be reported live while Load already excludes it.
func TestCheckInstanceRejectsStaleFile(t *testing.T) {
	dir := t.TempDir()
	rg := New(&registry.Options{}, &Config{RegistryFilePath: dir, StaleAfter: time.Hour})
	if rg == nil {
		t.Fatal("New must succeed")
	}

	ins := &registry.Instance{ID: uuid.New(), ServiceName: "svc"}
	if err := rg.Register(ins); err != nil {
		t.Fatalf("Register: %v", err)
	}

	if !rg.CheckInstance(ins.ID) {
		t.Fatal("CheckInstance must find a fresh registration")
	}

	age(t, filepath.Join(dir, ins.ID.String()+".json"), 2*time.Hour)

	if rg.CheckInstance(ins.ID) {
		t.Fatal("CheckInstance must report a stale registration as missing")
	}
}

// CleanupOnStart with a threshold removes only registrations older than it:
// the point of the threshold is that a peer which restarted recently keeps
// its registration while a crashed peer's file is collected.
func TestCleanupHonorsStaleAfter(t *testing.T) {
	dir := t.TempDir()

	stale := filepath.Join(dir, uuid.New().String()+".json")
	if err := os.WriteFile(stale, []byte("{}"), 0o600); err != nil {
		t.Fatalf("fixture: %v", err)
	}

	fresh := filepath.Join(dir, uuid.New().String()+".json")
	if err := os.WriteFile(fresh, []byte("{}"), 0o600); err != nil {
		t.Fatalf("fixture: %v", err)
	}

	age(t, stale, 2*time.Hour)

	rg := New(&registry.Options{}, &Config{
		RegistryFilePath: dir,
		CleanupOnStart:   true,
		StaleAfter:       time.Hour,
	})
	if rg == nil {
		t.Fatal("New must succeed")
	}

	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale registration must be removed, stat err = %v", err)
	}

	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh registration must be kept: %v", err)
	}
}

// A negative threshold is a configuration mistake: honoring it would mark
// every registration stale and empty the pool. Refuse it at construction.
func TestValidateRejectsNegativeStaleAfter(t *testing.T) {
	cfg := (&Config{RegistryFilePath: t.TempDir(), StaleAfter: -time.Second}).Ensure()
	if err := cfg.Validate(); !errors.Is(err, ErrLocalStaleAfterInvalid) {
		t.Fatalf("Validate() = %v, want ErrLocalStaleAfterInvalid", err)
	}

	if rg := New(&registry.Options{}, cfg); rg != nil {
		t.Fatal("New must return nil for a negative stale_after")
	}
}

// A bare count in JSON/YAML decodes to nanoseconds; Ensure must read it as
// seconds so `stale_after: 300` means five minutes, not no time at all.
func TestEnsureNormalizesStaleAfter(t *testing.T) {
	cfg := (&Config{RegistryFilePath: t.TempDir(), StaleAfter: 300}).Ensure()
	if cfg.StaleAfter != 300*time.Second {
		t.Fatalf("StaleAfter = %s, want 300s", cfg.StaleAfter)
	}
}

func ids(instances []*registry.Instance) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(instances))
	for _, ins := range instances {
		out = append(out, ins.ID)
	}

	return out
}
