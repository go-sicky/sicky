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
 * @file local.go
 * @package local
 * @author Dr.NP <np@herewe.tech>
 * @since 02/22/2026
 */

package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/go-sicky/sicky/metrics"
	"github.com/go-sicky/sicky/registry"
)

// Local is a local component.
type Local struct {
	config  *Config
	ctx     context.Context
	cancel  context.CancelFunc
	options *registry.Options

	// watchMu guards watcher and makes Watch/Stop idempotent: a second
	// Watch used to build another fsnotify watcher and orphan the first
	// one with its goroutine.
	watchMu sync.Mutex
	watcher *Watcher
	watched bool
}

// New creates a new instance (nil on invalid config).
func New(opts *registry.Options, cfg *Config) *Local {
	opts = opts.Ensure()
	cfg = cfg.Ensure()

	if err := cfg.Validate(); err != nil {
		opts.Logger.ErrorContext(
			opts.Context,
			"local registry config invalid",
			"registry", "local",
			"error", err.Error(),
		)

		return nil
	}

	ctx, cancel := context.WithCancel(opts.Context)
	rg := &Local{
		config:  cfg,
		ctx:     ctx,
		cancel:  cancel,
		options: opts,
	}

	if cfg.CleanupOnStart {
		rg.cleanupStaleFiles()
	}

	registry.Set(rg)

	rg.options.Logger.InfoContext(
		rg.ctx,
		"registry created",
		"registry", rg.String(),
		"id", rg.options.ID,
		"name", rg.options.Name,
	)

	return rg
}

// Context returns the component context.
func (rg *Local) Context() context.Context {
	return rg.ctx
}

// Options returns the runtime options.
func (rg *Local) Options() *registry.Options {
	return rg.options
}

// String returns a human-readable name.
func (rg *Local) String() string {
	return "local"
}

// ID returns the unique instance ID.
func (rg *Local) ID() uuid.UUID {
	return rg.options.ID
}

// Name returns the component name.
func (rg *Local) Name() string {
	return rg.options.Name
}

// Register registers the collector.
func (rg *Local) Register(ins *registry.Instance) (err error) {
	start := time.Now()
	defer func() { metrics.ObserveRegistryOp("local", "register", start, err) }()

	dir := rg.config.RegistryFilePath
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			rg.options.Logger.ErrorContext(
				rg.ctx,
				"register instance to local file failed",
				"registry", rg.String(),
				"instance_id", ins.ID.String(),
				"error", err.Error(),
			)

			err = fmt.Errorf("local registry mkdir (dir %s): %w", dir, err)

			return err
		}
	}

	// Validate() ran at construction, but the directory can be swapped
	// underneath us (the default lives under a shared temporary root):
	// re-check it before writing so a poisoned directory is refused.
	if cerr := checkRegistryDir(dir); cerr != nil {
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"local registry directory rejected",
			"registry", rg.String(),
			"instance_id", ins.ID.String(),
			"error", cerr.Error(),
		)

		err = cerr

		return err
	}

	file := filepath.Join(dir, ins.ID.String()+".json")

	// os.WriteFile follows symlinks: a planted link would push the
	// registration into an attacker-chosen file.
	if fi, lerr := os.Lstat(file); lerr == nil && fi.Mode()&fs.ModeSymlink != 0 {
		err = fmt.Errorf("local registry write (file %s): %w", file, ErrLocalPathSymlink)

		return err
	}

	data, merr := json.Marshal(ins)
	if merr != nil {
		// Never write a 0-byte file that every later Load() cannot parse.
		err = fmt.Errorf("local registry marshal (instance %s): %w", ins.ID, merr)

		return err
	}

	err = os.WriteFile(file, data, 0o600)
	if err != nil {
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"register instance to local file failed",
			"registry", rg.String(),
			"instance_id", ins.ID.String(),
			"file", file,
			"error", err.Error(),
		)

		return fmt.Errorf("local registry write (file %s): %w", file, err)
	}

	rg.options.Logger.InfoContext(
		rg.ctx,
		"instance registered to local file",
		"registry", rg.String(),
		"id", rg.options.ID,
		"name", rg.options.Name,
		"manager_address", ins.ManagerAddress,
		"manager_port", ins.ManagerPort,
		"service_name", ins.ServiceName,
		"instance_id", ins.ID.String(),
	)

	return nil
}

// Deregister removes the registration.
func (rg *Local) Deregister(id uuid.UUID) (err error) {
	start := time.Now()
	defer func() { metrics.ObserveRegistryOp("local", "deregister", start, err) }()

	file := filepath.Join(rg.config.RegistryFilePath, id.String()+".json")
	err = os.Remove(file)

	// Already absent is success, not a failure: consul's agent answers 200 for
	// an unknown service id and redis's HDel on a missing field returns 0, nil.
	// Returning an error here made the three backends disagree about one
	// benign event, and sicky.Run joins a Deregister error into its return —
	// so a double shutdown, or the register-failure cleanup path that calls
	// Deregister for an instance that may never have been written, turned a
	// clean shutdown into a failed one.
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"deregister instance from local file failed",
			"registry", rg.String(),
			"instance_id", id.String(),
			"file", file,
			"error", err.Error(),
		)

		return fmt.Errorf("local registry remove (file %s): %w", file, err)
	}

	rg.options.Logger.InfoContext(
		rg.ctx,
		"instance deregistered from local file",
		"registry", rg.String(),
		"id", rg.options.ID,
		"name", rg.options.Name,
		"instance_id", id.String(),
	)

	return nil
}

// CheckInstance checks instance liveness.
//
// A registration whose file has outlived StaleAfter is reported as missing:
// it is not discoverable any more, and widening the metric label set with a
// separate "stale" value would change series every dashboard already reads.
func (rg *Local) CheckInstance(id uuid.UUID) bool {
	file := filepath.Join(rg.config.RegistryFilePath, id.String()+".json")

	ok := false
	if fi, err := os.Stat(file); err == nil {
		ok = !rg.staleSince(fi.ModTime())
	}

	result := "ok"
	if !ok {
		result = "missing"
	}

	metrics.RegistryOpsTotal.WithLabelValues("local", "check", result).Inc()

	return ok
}

// staleSince reports whether mod is older than StaleAfter. A zero (or
// negative, which Validate refuses) StaleAfter disables the check, keeping
// the historical behavior where a registration never expires.
func (rg *Local) staleSince(mod time.Time) bool {
	after := rg.config.StaleAfter
	if after <= 0 {
		return false
	}

	return time.Since(mod) > after
}

// isStaleFile reports whether a directory entry is past StaleAfter. An
// unreadable timestamp is not evidence of staleness: the entry is kept and
// the read path reports the error instead, so a transient stat failure
// cannot evict a live instance from discovery.
func (rg *Local) isStaleFile(file fs.DirEntry) bool {
	if rg.config.StaleAfter <= 0 {
		return false
	}

	info, err := file.Info()
	if err != nil {
		rg.options.Logger.WarnContext(
			rg.ctx,
			"stat registry file failed",
			"registry", rg.String(),
			"file", file.Name(),
			"error", err.Error(),
		)

		return false
	}

	return rg.staleSince(info.ModTime())
}

// readInstanceFile reads one registry file under a hard size cap: the
// watcher loads every *.json in the directory, and an unbounded read
// would let a single planted file exhaust memory.
func readInstanceFile(path string) ([]byte, error) {
	//nolint:gosec // G304: path comes from a ReadDir listing under the validated absolute registry dir, not user input
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}

	defer func() {
		_ = f.Close()
	}()

	data, err := io.ReadAll(io.LimitReader(f, maxInstanceBytes+1))
	if err != nil {
		return nil, err
	}

	if len(data) > maxInstanceBytes {
		return nil, fmt.Errorf("%w: %s", ErrLocalInstanceTooLarge, path)
	}

	return data, nil
}

// Load loads persisted state, skipping symlinked, unreadable, corrupt and
// stale registrations: a caller must never receive an endpoint that stopped
// refreshing itself.
func (rg *Local) Load() (instances []*registry.Instance, err error) {
	start := time.Now()
	defer func() {
		metrics.ObserveRegistryOp("local", "load", start, err)
		if err == nil {
			metrics.RegistryInstances.WithLabelValues("local").Set(float64(len(instances)))
		}
	}()

	dir := rg.config.RegistryFilePath
	files, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return instances, nil
		}

		return nil, fmt.Errorf("local registry read dir (dir %s): %w", dir, err)
	}

	for _, file := range files {
		if file.IsDir() || filepath.Ext(file.Name()) != ".json" {
			continue
		}

		// Only real files: a symlink planted in the directory could point
		// at anything on the host.
		if file.Type()&fs.ModeSymlink != 0 {
			rg.options.Logger.WarnContext(
				rg.Context(),
				"skipping symlinked registry file",
				"file", file.Name(),
			)

			continue
		}

		// A registration past StaleAfter is not refreshed by anything, so
		// it describes an instance that stopped writing: skip it instead of
		// handing a dead endpoint to every client that loads the pool.
		if rg.isStaleFile(file) {
			rg.options.Logger.DebugContext(
				rg.Context(),
				"skipping stale registry file",
				"file", file.Name(),
				"stale_after", rg.config.StaleAfter.String(),
			)

			continue
		}

		path := filepath.Join(dir, file.Name())
		data, err := readInstanceFile(path)
		if err != nil {
			rg.options.Logger.ErrorContext(
				rg.Context(),
				"read instance file failed",
				"file", path,
				"error", err.Error(),
			)

			continue
		}

		var ins registry.Instance
		if err := json.Unmarshal(data, &ins); err != nil {
			rg.options.Logger.ErrorContext(
				rg.Context(),
				"unmarshal instance failed",
				"file", path,
				"error", err.Error(),
			)

			continue
		}

		instances = append(instances, &ins)
	}

	return instances, nil
}

// ErrWatchStopped is returned by Watch after Stop. The component context is
// canceled permanently by Stop and never re-derived, so a watcher rebuilt
// after it would exit on its first select — reporting a watcher that is not
// running. Saying so beats the false "started/ok" it used to emit.
var ErrWatchStopped = errors.New("local registry: stopped, cannot watch again")

// Watch watches for changes.
func (rg *Local) Watch() error {
	rg.watchMu.Lock()
	defer rg.watchMu.Unlock()

	if rg.watched {
		// Already watching: a second fsnotify watcher on the same
		// directory would only leak its goroutine.
		return nil
	}

	// Stop canceled rg.ctx for good. Without this check the branch below
	// built a watcher, logged "local registry watcher started", counted an
	// ok and returned nil — and its goroutine then returned on the first
	// select, so discovery was dead while every signal said otherwise.
	if err := rg.ctx.Err(); err != nil {
		metrics.RegistryOpsTotal.WithLabelValues("local", "watch", "error").Inc()

		return fmt.Errorf("%w: %w", ErrWatchStopped, err)
	}

	w, err := newWatcher(rg)
	if err != nil {
		metrics.RegistryOpsTotal.WithLabelValues("local", "watch", "error").Inc()
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"create watcher failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"error", err.Error(),
		)

		return fmt.Errorf("local registry create watcher: %w", err)
	}

	rg.watcher = w
	rg.watched = true
	w.Start()
	metrics.RegistryOpsTotal.WithLabelValues("local", "watch", "ok").Inc()

	rg.options.Logger.InfoContext(
		rg.ctx,
		"local registry watcher started",
		"registry", rg.String(),
		"id", rg.options.ID,
		"name", rg.options.Name,
	)

	return nil
}

// Stop stops the component and releases resources.
func (rg *Local) Stop() error {
	rg.watchMu.Lock()
	w := rg.watcher
	rg.watcher = nil
	rg.watched = false
	rg.watchMu.Unlock()

	if w != nil {
		w.Stop()

		rg.options.Logger.InfoContext(
			rg.ctx,
			"local registry watcher stopped",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
		)
	}

	if rg.cancel != nil {
		rg.cancel()
	}

	return nil
}

// cleanupStaleFiles removes registrations at startup. A positive StaleAfter
// bounds the removal to files older than that threshold; a zero one removes
// every <uuid>.json, which is what CleanupOnStart always did.
func (rg *Local) cleanupStaleFiles() {
	dir := rg.config.RegistryFilePath
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return
	}

	files, err := os.ReadDir(dir)
	if err != nil {
		rg.options.Logger.WarnContext(
			rg.ctx,
			"cleanup stale registry files failed",
			"registry", rg.String(),
			"error", err.Error(),
		)

		return
	}

	count := 0
	for _, file := range files {
		if file.IsDir() || filepath.Ext(file.Name()) != ".json" {
			continue
		}

		// Only remove files this registry could have written
		// (<uuid>.json). Anything else is left alone so a misconfigured
		// directory never causes collateral deletes.
		base := file.Name()[:len(file.Name())-len(".json")]
		if _, err := uuid.Parse(base); err != nil {
			continue
		}

		// With a threshold configured, only registrations past it are
		// removed; without one, every uuid-named registration is removed on
		// start (the historical behavior).
		if rg.config.StaleAfter > 0 && !rg.isStaleFile(file) {
			continue
		}

		path := filepath.Join(dir, file.Name())
		if err := os.Remove(path); err != nil {
			rg.options.Logger.WarnContext(
				rg.ctx,
				"remove stale registry file failed",
				"registry", rg.String(),
				"file", path,
				"error", err.Error(),
			)
		} else {
			count++
		}
	}

	if count > 0 {
		rg.options.Logger.InfoContext(
			rg.ctx,
			"cleaned up stale registry files",
			"registry", rg.String(),
			"count", count,
		)
	}
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
