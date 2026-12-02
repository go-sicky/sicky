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
 * @file consul.go
 * @package consul
 * @author Dr.NP <np@herewe.tech>
 * @since 08/04/2024
 */

package consul

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/consul/api"

	"github.com/go-sicky/sicky/metrics"
	"github.com/go-sicky/sicky/registry"
	"github.com/go-sicky/sicky/utils"
)

// ErrWatchStopped is returned by Watch after Stop: the watch plan is
// stopped permanently and a second Watch could only report a watcher that
// is not running.
var ErrWatchStopped = errors.New("consul registry: stopped, cannot watch again")

// ErrNoWatcher reports a registry constructed without a watcher (the watch
// plan failed to build): discovery would never refresh.
var ErrNoWatcher = errors.New("consul registry: no watcher configured")

// Consul is a consul component.
type Consul struct {
	config  *Config
	ctx     context.Context
	options *registry.Options
	client  *api.Client
	watcher *Watcher

	// watchOnce makes Watch idempotent: the orchestrator calls it both
	// directly (concrete type) and through registry.Watch() (default
	// registry), and a double watch would run two blocking-query loops.
	watchOnce sync.Once

	// stopped makes Watch after Stop report the truth instead of nil.
	stopped atomic.Bool
}

// New creates a new instance (nil on invalid config).
func New(opts *registry.Options, cfg *Config) *Consul {
	opts = opts.Ensure()
	cfg = cfg.Ensure()

	rg := &Consul{
		config:  cfg,
		ctx:     opts.Context,
		options: opts,
	}

	apiCfg := api.DefaultConfig()
	apiCfg.Address = cfg.Endpoint
	client, err := api.NewClient(apiCfg)
	if err != nil {
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"registry connection failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"error", err.Error(),
		)

		return nil
	}

	rg.client = client
	w, err := newWatcher(rg)
	if err != nil {
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"create watcher failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"error", err.Error(),
		)
	} else {
		rg.watcher = w
	}

	rg.options.Logger.InfoContext(
		rg.ctx,
		"registry created",
		"registry", rg.String(),
		"id", rg.options.ID,
		"name", rg.options.Name,
	)

	registry.Set(rg)

	return rg
}

// Context returns the component context.
func (rg *Consul) Context() context.Context {
	return rg.ctx
}

// Options returns the runtime options.
func (rg *Consul) Options() *registry.Options {
	return rg.options
}

// String returns a human-readable name.
func (rg *Consul) String() string {
	return "consul"
}

// ID returns the unique instance ID.
func (rg *Consul) ID() uuid.UUID {
	return rg.options.ID
}

// Name returns the component name.
func (rg *Consul) Name() string {
	return rg.options.Name
}

// Register registers the collector.
func (rg *Consul) Register(ins *registry.Instance) (err error) {
	start := time.Now()
	defer func() { metrics.ObserveRegistryOp("consul", "register", start, err) }()

	reg := &api.AgentServiceRegistration{
		Kind:    api.ServiceKindTypical,
		ID:      ins.ID.String(),
		Name:    ins.ServiceName,
		Address: ins.ManagerAddress,
		Port:    ins.ManagerPort,
		Meta:    make(map[string]string),
		Tags:    make([]string, 0),
	}

	if ins.Servers != nil {
		for name, v := range ins.Servers {
			data, merr := json.Marshal(v)
			if merr != nil {
				err = fmt.Errorf("consul register marshal (server %s): %w", name, merr)

				return err
			}

			reg.Tags = append(reg.Tags, string(data))
		}
	}

	if ins.Topics != nil {
		for n, v := range ins.Topics {
			data, merr := json.Marshal(v)
			if merr != nil {
				err = fmt.Errorf("consul register marshal (topic %s): %w", n, merr)

				return err
			}

			reg.Meta["topic-"+n] = string(data)
		}
	}

	if ins.Metadata != nil {
		for n, v := range ins.Metadata {
			reg.Meta["meta-"+n] = v
		}
	}

	// The Instance scalars consul's registration shape has no field for.
	// Without this they were dropped on the floor: an older record cannot be
	// recovered, but every one written from here on round-trips.
	if raw, present := encodeInstanceFields(ins); present {
		reg.Meta[instanceFieldsKey] = raw
	}

	if value, present := encodeTags(ins.Tags); present {
		reg.Meta[metaTagsKey] = value
	}

	err = rg.client.Agent().ServiceRegister(reg)
	if err != nil {
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"service register failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"manager_address", ins.ManagerAddress,
			"manager_port", ins.ManagerPort,
			"service_name", ins.ServiceName,
			"service_id", ins.ID.String(),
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

	return nil
}

// Deregister removes the registration.
func (rg *Consul) Deregister(id uuid.UUID) (err error) {
	start := time.Now()
	defer func() { metrics.ObserveRegistryOp("consul", "deregister", start, err) }()

	err = rg.client.Agent().ServiceDeregister(id.String())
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
		"service deregistered",
		"registry", rg.String(),
		"id", rg.options.ID,
		"name", rg.options.Name,
		"service_id", id.String(),
	)

	return nil
}

// CheckInstance checks instance liveness.
func (rg *Consul) CheckInstance(id uuid.UUID) bool {
	svcs, err := rg.client.Agent().Services()
	if err != nil {
		metrics.RegistryOpsTotal.WithLabelValues("consul", "check", "error").Inc()
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"get consul services failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"error", err.Error(),
		)

		return false
	}

	_, ok := svcs[id.String()]
	result := "ok"
	if !ok {
		result = "missing"
	}

	metrics.RegistryOpsTotal.WithLabelValues("consul", "check", result).Inc()

	return ok
}

// Load loads persisted state.
func (rg *Consul) Load() (instances []*registry.Instance, err error) {
	start := time.Now()
	defer func() {
		metrics.ObserveRegistryOp("consul", "load", start, err)
		if err == nil {
			metrics.RegistryInstances.WithLabelValues("consul").Set(float64(len(instances)))
		}
	}()

	svcs, err := rg.client.Agent().Services()
	if err != nil {
		rg.options.Logger.ErrorContext(
			rg.ctx,
			"get consul services failed",
			"registry", rg.String(),
			"id", rg.options.ID,
			"name", rg.options.Name,
			"error", err.Error(),
		)

		return nil, err
	}

	for _, svc := range svcs {
		// Per-entry failures get their own variable. Load's named err is
		// read by the metrics defer, and a single unparseable entry used to
		// leave it non-nil, recording every later Load as a failure and
		// stopping the instance gauge, while Load returned nil.
		id, derr := uuid.Parse(svc.ID)
		if derr != nil {
			rg.options.Logger.WarnContext(
				rg.ctx,
				"parse service ID failed",
				"registry", rg.String(),
				"id", rg.options.ID,
				"name", rg.options.Name,
				"service_id", svc.ID,
				"error", derr.Error(),
			)

			continue
		}

		instance := &registry.Instance{
			ID:             id,
			ServiceName:    svc.Service,
			ManagerAddress: svc.Address,
			ManagerPort:    svc.Port,
			Servers:        make(map[string]*registry.Server),
			Topics:         make(map[string]*registry.Topic),
			Tags:           make([]string, 0),
			Metadata:       make(utils.Metadata),
		}

		for _, v := range svc.Tags {
			var server registry.Server

			if derr := json.Unmarshal([]byte(v), &server); derr != nil {
				rg.options.Logger.WarnContext(
					rg.ctx,
					"parse service server failed",
					"registry", rg.String(),
					"id", rg.options.ID,
					"name", rg.options.Name,
					"service_id", svc.ID,
					"error", derr.Error(),
				)

				continue
			}

			instance.Servers[server.Name] = &server
		}

		for k, v := range svc.Meta {
			if after, ok := strings.CutPrefix(k, "meta-"); ok {
				key := after
				instance.Metadata.Set(key, v)
			}

			if after, ok := strings.CutPrefix(k, "topic-"); ok {
				key := after

				var topic registry.Topic

				if derr := json.Unmarshal([]byte(v), &topic); derr != nil {
					rg.options.Logger.WarnContext(
						rg.ctx,
						"parse service topic failed",
						"registry", rg.String(),
						"id", rg.options.ID,
						"name", rg.options.Name,
						"service_id", svc.ID,
						"error", derr.Error(),
					)

					continue
				}

				instance.Topics[key] = &topic
			}
		}

		// Tags are read outside the per-key loop: the legacy per-index keys
		// are ordered by index, not by map iteration, so collecting them as
		// the loop ran produced a different order on every call. See
		// encode.go.
		instance.Tags = instanceTags(svc.Meta)

		// The scalars consul carries only because Register now writes them.
		// A record from an older writer simply lacks the key and keeps its
		// zero values, which is what it always had.
		if _, present := svc.Meta[instanceFieldsKey]; present && !decodeInstanceFields(svc.Meta, instance) {
			rg.options.Logger.WarnContext(
				rg.ctx,
				"parse service instance fields failed",
				"registry", rg.String(),
				"id", rg.options.ID,
				"name", rg.options.Name,
				"service_id", svc.ID,
			)
		}

		instances = append(instances, instance)
	}

	return instances, nil
}

// Watch watches for changes.
func (rg *Consul) Watch() error {
	if rg.stopped.Load() {
		return ErrWatchStopped
	}

	var werr error

	rg.watchOnce.Do(func() {
		if rg.watcher != nil {
			if err := rg.watcher.Start(); err != nil {
				werr = err

				return
			}

			rg.options.Logger.InfoContext(
				rg.ctx,
				"consul registry watcher start",
				"registry", rg.String(),
				"id", rg.options.ID,
				"name", rg.options.Name,
			)
		} else {
			werr = ErrNoWatcher
			rg.options.Logger.WarnContext(
				rg.ctx,
				"consul registry has no watcher",
				"registry", rg.String(),
				"id", rg.options.ID,
				"name", rg.options.Name,
			)
		}
	})
	metrics.RegistryOpsTotal.WithLabelValues("consul", "watch", metrics.ResultOf(werr)).Inc()

	return werr
}

// Stop stops the component and releases resources.
func (rg *Consul) Stop() error {
	rg.stopped.Store(true)

	if rg.watcher != nil {
		if err := rg.watcher.Stop(); err != nil {
			return err
		}

		rg.options.Logger.InfoContext(
			rg.ctx,
			"consul registry watcher stop",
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
