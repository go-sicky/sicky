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
 * @file cron.go
 * @package cron
 * @author Dr.NP <np@herewe.tech>
 * @since 08/18/2024
 */

package cron

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-co-op/gocron/v2"
	"github.com/google/uuid"

	jobpkg "github.com/go-sicky/sicky/job"
	"github.com/go-sicky/sicky/metrics"
	"github.com/go-sicky/sicky/utils"
)

// Cron is a cron component.
type Cron struct {
	config  *Config
	ctx     context.Context
	options *jobpkg.Options
	running bool
	// draining is set when Stop gave up waiting for the scheduler: Start
	// must not schedule a second copy of every job over the first.
	draining  atomic.Bool
	tasks     []*Task
	scheduler gocron.Scheduler

	sync.RWMutex
}

// New cron job schedular.
func New(opts *jobpkg.Options, cfg *Config) *Cron {
	opts = opts.Ensure()
	cfg = cfg.Ensure()

	j := &Cron{
		config:  cfg,
		ctx:     opts.Context,
		options: opts,
		running: false,
		tasks:   make([]*Task, 0),
	}

	j.options.Logger.InfoContext(
		j.ctx,
		"job created",
		"job", j.String(),
		"id", j.options.ID,
		"name", j.options.Name,
	)

	jobpkg.Set(j)

	return j
}

// Context returns the component context.
func (job *Cron) Context() context.Context {
	return job.ctx
}

// Options returns the runtime options.
func (job *Cron) Options() *jobpkg.Options {
	return job.options
}

// String returns a human-readable name.
func (job *Cron) String() string {
	return "cron"
}

// ID returns the unique instance ID.
func (job *Cron) ID() uuid.UUID {
	return job.options.ID
}

// Name returns the component name.
func (job *Cron) Name() string {
	return job.options.Name
}

// Add is part of the public API.
func (job *Cron) Add(task *Task) error {
	job.Lock()
	defer job.Unlock()

	if task == nil {
		return errors.New("cron task is nil")
	}

	if task.ID == uuid.Nil {
		task.ID = uuid.New()
	}

	if job.running && job.scheduler != nil && task.Handler != nil {
		if _, err := job.scheduler.NewJob(
			gocron.CronJob(task.Expression, true),
			gocron.NewTask(job.runWithTimeout(task, task.Handler)),
		); err != nil {
			metrics.JobRegisteredTotal.WithLabelValues("cron", "error").Inc()

			// Do not keep a task that failed registration: the next Start
			// would retry it, and a later Add of the same task would run
			// it twice.
			return err
		}
	}

	job.tasks = append(job.tasks, task)

	metrics.JobRegisteredTotal.WithLabelValues("cron", "ok").Inc()

	return nil
}

// Start starts the component.
func (job *Cron) Start() error {
	job.Lock()
	defer job.Unlock()

	if job.running {
		return nil
	}

	if job.draining.Load() {
		// The previous Stop timed out: the old scheduler is still firing.
		return utils.ErrStopTimeout
	}

	sch, err := gocron.NewScheduler()
	if err != nil {
		return err
	}

	job.scheduler = sch

	var regErrs []error

	// Register all pre-added tasks
	for _, task := range job.tasks {
		if task == nil || task.Handler == nil {
			continue
		}

		_, err := job.scheduler.NewJob(
			gocron.CronJob(task.Expression, true),
			gocron.NewTask(
				job.runWithTimeout(task, task.Handler),
			),
		)
		if err != nil {
			metrics.JobRegisteredTotal.WithLabelValues("cron", "error").Inc()
			job.options.Logger.ErrorContext(
				job.ctx,
				"register cron task failed",
				"job", job.String(),
				"id", job.options.ID,
				"name", job.options.Name,
				"task_id", task.ID.String(),
				"error", err.Error(),
			)

			regErrs = append(regErrs, fmt.Errorf("cron task %s (expression %q): %w", task.ID, task.Expression, err))
		} else {
			metrics.JobRegisteredTotal.WithLabelValues("cron", "ok").Inc()
		}
	}

	if len(regErrs) > 0 {
		// Report instead of starting a scheduler that silently lacks a
		// task. The orchestrator treats a nil Start as success and would
		// advertise a service whose job never fires.
		job.scheduler = nil

		if serr := sch.Shutdown(); serr != nil {
			regErrs = append(regErrs, fmt.Errorf("cron scheduler shutdown after failed registration: %w", serr))
		}

		return errors.Join(regErrs...)
	}

	job.scheduler.Start()

	job.running = true
	metrics.JobRunning.WithLabelValues("cron").Set(1)

	job.options.Logger.InfoContext(
		job.ctx,
		"cron job started",
		"job", job.String(),
		"id", job.options.ID,
		"name", job.options.Name,
		"tasks", len(job.tasks),
	)

	return nil
}

// Stop stops the component and releases resources.
func (job *Cron) Stop() error {
	job.Lock()
	if !job.running {
		job.Unlock()

		return nil
	}

	sch := job.scheduler
	// Reset the flag even when Shutdown fails: leaving it set would make
	// the next Start() return early against an already dead scheduler, so
	// every task would stop firing while the metrics still said "running".
	job.running = false
	// Set under the lock Start checks: storing it after Unlock let a Start
	// build a scheduler this Stop then shut down, reporting success while
	// the new scheduler kept firing — or timing out and leaving draining
	// set forever.
	job.draining.Store(true)
	metrics.JobRunning.WithLabelValues("cron").Set(0)
	job.Unlock()

	// Shutdown waits for in-flight jobs: bound it, and never hold the
	// lock while waiting - a concurrent Start would block on it, which is
	// the same unbounded shutdown wait this bound exists to remove.

	shutdownErr := make(chan error, 1)
	drained := utils.WaitTimeout(func() { shutdownErr <- sch.Shutdown() }, utils.StopTimeout, func() {
		job.draining.Store(false)
	})

	if !drained {
		job.options.Logger.WarnContext(
			job.ctx,
			"cron stop timed out; jobs are still running",
			"job", job.String(),
			"id", job.options.ID,
			"name", job.options.Name,
			"timeout", utils.StopTimeout.String(),
		)

		return utils.ErrStopTimeout
	}

	return <-shutdownErr
}

/* {{{ [Task]. */
type CronHandler func() error

// Task is a cron component.
type Task struct {
	ID         uuid.UUID
	Expression string
	Handler    CronHandler
	// Timeout bounds one run. Zero disables. On expiry the run is
	// reported as failed but the handler goroutine cannot be killed —
	// it leaks until it returns, and overlapping runs may pile up.
	// Prefer short, idempotent handlers.
	Timeout time.Duration
}

// runWithTimeout executes h with the task timeout watchdog.
func (job *Cron) runWithTimeout(task *Task, h CronHandler) CronHandler {
	if task == nil || h == nil {
		return h
	}

	taskID := task.ID.String()

	if task.Timeout <= 0 {
		// No watchdog: still count runs. Panics propagate to the
		// scheduler unchanged after being recorded.
		return func() (err error) {
			start := time.Now()
			defer func() {
				if r := recover(); r != nil {
					metrics.ObserveJobRun("cron", taskID, jobpkg.ResultPanic, time.Since(start))

					panic(r)
				}
			}()

			err = h()
			metrics.ObserveJobRun("cron", taskID, jobpkg.Classify(err), time.Since(start))

			return err
		}
	}

	timeout := task.Timeout

	return func() error {
		start := time.Now()
		done := make(chan error, 1)
		go func() {
			// A panicking handler must not leave the watchdog hanging
			// forever with an invisible failure.
			defer func() {
				if rec := recover(); rec != nil {
					job.options.Logger.ErrorContext(
						job.ctx,
						"cron task panicked",
						"job", job.String(),
						"id", job.options.ID,
						"name", job.options.Name,
						"task_id", task.ID.String(),
						"panic", rec,
					)
					done <- fmt.Errorf("%w (task %s): %v", jobpkg.ErrTaskPanic, task.ID.String(), rec)
				}
			}()

			done <- h()
		}()
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case err := <-done:
			metrics.ObserveJobRun("cron", taskID, jobpkg.Classify(err), time.Since(start))

			return err
		case <-timer.C:
			job.options.Logger.ErrorContext(
				job.ctx,
				"cron task timed out; leaked run continues in background",
				"job", job.String(),
				"id", job.options.ID,
				"name", job.options.Name,
				"task_id", task.ID.String(),
				"timeout", timeout.String(),
			)
			metrics.ObserveJobRun("cron", taskID, jobpkg.ResultTimeout, time.Since(start))

			return fmt.Errorf("%w (task %s) after %s", jobpkg.ErrTaskTimeout, task.ID.String(), timeout.String())
		}
	}
}

/* }}} */

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
