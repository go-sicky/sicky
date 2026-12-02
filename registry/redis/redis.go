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
 * @file redis.go
 * @package redis
 * @author Dr.NP <np@herewe.tech>
 * @since 12/26/2025
 */

package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/go-sicky/sicky/metrics"
	"github.com/go-sicky/sicky/registry"
)

// ErrWatchStopped is returned by Watch after Stop: the component context
// is canceled permanently, so no watcher can be started again.
var ErrWatchStopped = errors.New("redis registry: stopped, cannot watch again")

// Redis is a redis component.
type Redis struct {
	config  *Config
	ctx     context.Context
	cancel  context.CancelFunc
	options *registry.Options
	client  *redis.Client

	// watchOnce makes Watch idempotent: the orchestrator calls it both
	// directly (concrete type) and through registry.Watch() (default
	// registry), and every service also calls it on each attached
	// registry. Each call otherwise opened its own PubSub connection and
	// goroutine, permanently doubling HGETALL and PurgePool per change.
	watchOnce sync.Once
}

// New creates a new instance (nil on invalid config).
func New(opts *registry.Options, cfg *Config) *Redis {
	opts = opts.Ensure()
	cfg = cfg.Ensure()

	ctx, cancel := context.WithCancel(opts.Context)
	rg := &Redis{
		config:  cfg,
		ctx:     ctx,
		cancel:  cancel,
		options: opts,
	}

	rdb := redis.NewClient(&redis.Options{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
		PoolSize: cfg.PoolSize,
	})
	// Bound the ping: a server that accepts TCP but never answers must not
	// hang startup forever.
	pingCtx, pingCancel := context.WithTimeout(rg.ctx, 5*time.Second)
	err := rdb.Ping(pingCtx).Err()
	pingCancel()
	if err != nil {
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"registry connection failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"error", err.Error(),
		)

		// Close the half-open client: its pool and background goroutines
		// must not leak.
		_ = rdb.Close()

		return nil
	}

	rg.client = rdb
	rg.options.Logger.InfoContext(
		rg.ctx,
		"registry connected",
		"registry", rg.String(),
		"id", rg.options.ID,
		"name", rg.options.Name,
	)

	registry.Set(rg)

	return rg
}

// Context returns the component context.
func (rg *Redis) Context() context.Context {
	return rg.ctx
}

// Options returns the runtime options.
func (rg *Redis) Options() *registry.Options {
	return rg.options
}

// String returns a human-readable name.
func (rg *Redis) String() string {
	return "redis"
}

// ID returns the unique instance ID.
func (rg *Redis) ID() uuid.UUID {
	return rg.options.ID
}

// Name returns the component name.
func (rg *Redis) Name() string {
	return rg.options.Name
}

// Register registers the collector.
func (rg *Redis) Register(ins *registry.Instance) (err error) {
	start := time.Now()
	defer func() { metrics.ObserveRegistryOp("redis", "register", start, err) }()

	data, merr := json.Marshal(ins)
	if merr != nil {
		// A marshal failure must fail the registration instead of storing
		// an empty/corrupt value that every later Load() cannot parse.
		err = fmt.Errorf("redis registry marshal (instance %s): %w", ins.ID, merr)

		return err
	}

	_, err = rg.client.HSet(rg.ctx, rg.config.InstanceKey, ins.ID.String(), string(data)).Result()
	if err != nil {
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"register instance failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"instance_id", ins.ID.String(),
			"error", err.Error(),
		)

		return err
	}

	rg.options.Logger.InfoContext(
		rg.ctx,
		"instance registered",
		"registry", rg.String(),
		"id", rg.options.ID,
		"name", rg.options.Name,
		"manager_address", ins.ManagerAddress,
		"manager_port", ins.ManagerPort,
		"service_name", ins.ServiceName,
		"instance_id", ins.ID.String(),
	)

	// The notification is best-effort: HSet already succeeded, so the
	// instance is registered and discoverable through Load. A transient
	// Redis failover on the PUBLISH used to fail Register, and Run responds
	// by stopping and deregistering a healthy service. Watchers recover on
	// the next pool purge tick; reporting failure here only destroys a
	// working registration.
	if _, perr := rg.client.Publish(rg.ctx, rg.config.NotifyKey, ins.ID.String()).Result(); perr != nil {
		rg.options.Logger.WarnContext(
			rg.ctx,
			"publish register notification failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"instance_id", ins.ID.String(),
			"error", perr.Error(),
		)
	}

	return nil
}

// Deregister removes the registration.
func (rg *Redis) Deregister(id uuid.UUID) (err error) {
	start := time.Now()
	defer func() { metrics.ObserveRegistryOp("redis", "deregister", start, err) }()

	_, err = rg.client.HDel(rg.ctx, rg.config.InstanceKey, id.String()).Result()
	if err != nil {
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"deregister instance failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"instance_id", id.String(),
			"error", err.Error(),
		)

		return err
	}

	rg.options.Logger.InfoContext(
		rg.ctx,
		"instance deregistered",
		"registry", rg.String(),
		"id", rg.options.ID,
		"name", rg.options.Name,
		"instance_id", id.String(),
	)

	// Best-effort for the same reason as Register: the entry is already
	// gone, and a failed PUBLISH must not turn a clean shutdown into a
	// reported error.
	if _, perr := rg.client.Publish(rg.ctx, rg.config.NotifyKey, id.String()).Result(); perr != nil {
		rg.options.Logger.WarnContext(
			rg.ctx,
			"publish deregister notification failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"instance_id", id.String(),
			"error", perr.Error(),
		)
	}

	return nil
}

// CheckInstance checks instance liveness.
func (rg *Redis) CheckInstance(id uuid.UUID) bool {
	exists, err := rg.client.HExists(rg.ctx, rg.config.InstanceKey, id.String()).Result()
	if err != nil {
		metrics.RegistryOpsTotal.WithLabelValues("redis", "check", "error").Inc()
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"check instance failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"instance_id", id.String(),
			"error", err.Error(),
		)

		return false
	}

	result := "ok"
	if !exists {
		result = "missing"
	}

	metrics.RegistryOpsTotal.WithLabelValues("redis", "check", result).Inc()

	return exists
}

// Load loads persisted state.
func (rg *Redis) Load() (instances []*registry.Instance, err error) {
	start := time.Now()
	defer func() {
		metrics.ObserveRegistryOp("redis", "load", start, err)
		if err == nil {
			metrics.RegistryInstances.WithLabelValues("redis").Set(float64(len(instances)))
		}
	}()

	var res map[string]string
	res, err = rg.client.HGetAll(rg.ctx, rg.config.InstanceKey).Result()
	if err != nil {
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"load instances failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"error", err.Error(),
		)

		return nil, err
	}

	// The decode cannot touch the named err: see decode.go. One unreadable
	// value must not turn every later Load into a recorded failure and stop
	// the instance gauge.
	instances = decodeInstances(res, func(field string, derr error) {
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"unmarshal instance failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"instance_field", field,
			"error", derr.Error(),
		)
	})

	return instances, nil
}

// Watch watches for changes. It is idempotent: repeated calls return nil
// without opening a second PubSub subscription.
//
// After Stop the component context is canceled for good, so a Watch that
// reported success would leave discovery on the purge tick (or on nothing)
// while every signal said the watcher was live. This mirrors
// registry/local.
func (rg *Redis) Watch() (err error) {
	defer func() { metrics.RegistryOpsTotal.WithLabelValues("redis", "watch", metrics.ResultOf(err)).Inc() }()

	if rg.ctx.Err() != nil {
		return ErrWatchStopped
	}

	rg.watchOnce.Do(func() {
		rg.startWatch()
	})

	return nil
}

// startWatch subscribes to the notify key and reloads the pool whenever a
// notification arrives. It runs at most once per instance; see watchOnce.
func (rg *Redis) startWatch() {
	pubsub := rg.client.Subscribe(rg.ctx, rg.config.NotifyKey)

	go func() {
		ch := pubsub.Channel()
		for {
			select {
			case <-rg.ctx.Done():
				_ = pubsub.Close()

				return
			case <-ch:
				// Reload services list
				ins, err := rg.Load()
				if err != nil {
					metrics.RegistryWatchEventsTotal.WithLabelValues("redis", "error").Inc()
					rg.options.Logger.ErrorContext(
						rg.ctx,
						"reload services list failed",
						"registry", rg.String(),
						"id", rg.options.ID,
						"name", rg.options.Name,
						"error", err.Error(),
					)
					continue
				}

				rg.options.Logger.InfoContext(
					rg.ctx,
					"watcher triggered",
					"registry", rg.String(),
				)

				registry.PurgePool(ins)
				metrics.RegistryWatchEventsTotal.WithLabelValues("redis", "reload").Inc()
			}
		}
	}()
}

// Stop stops the component and releases resources.
func (rg *Redis) Stop() error {
	if rg.cancel != nil {
		rg.cancel()
	}

	if rg.client != nil {
		if err := rg.client.Close(); err != nil {
			rg.options.Logger.ErrorContext(
				rg.ctx,
				"redis client close failed",
				"registry", rg.String(),
				"id", rg.options.ID,
				"name", rg.options.Name,
				"error", err.Error(),
			)

			return err
		}

		rg.options.Logger.InfoContext(
			rg.ctx,
			"redis registry stopped",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
		)
	}

	return nil
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
