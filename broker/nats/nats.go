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
 * @file nats.go
 * @package nats
 * @author Dr.NP <np@herewe.tech>
 * @since 08/04/2024
 */

package nats

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"

	"github.com/go-sicky/sicky/broker"
	"github.com/go-sicky/sicky/infra"
	"github.com/go-sicky/sicky/logger"
	"github.com/go-sicky/sicky/metrics"
)

var (
	// ErrBrokerNotConnected is a shared nats value.
	ErrBrokerNotConnected = errors.New("broker not connected")
	// ErrTopicAlreadySubscribed is a shared nats value.
	ErrTopicAlreadySubscribed = errors.New("topic already subscribed")
)

// Nats is a nats component.
type Nats struct {
	config  *Config
	ctx     context.Context
	options *broker.Options
	conn    *nats.Conn

	mu            sync.RWMutex
	subscriptions map[string]*nats.Subscription
	handlers      map[string]broker.Handler
}

// New creates a new instance (nil on invalid config).
func New(opts *broker.Options, cfg *Config) *Nats {
	opts = opts.Ensure()
	cfg = cfg.Ensure()

	if err := cfg.Validate(); err != nil {
		opts.Logger.ErrorContext(
			opts.Context,
			"nats broker config invalid",
			"error", err.Error(),
		)

		return nil
	}

	brk := &Nats{
		config:        cfg,
		ctx:           opts.Context,
		options:       opts,
		subscriptions: make(map[string]*nats.Subscription),
		handlers:      make(map[string]broker.Handler),
	}

	brk.options.Logger.InfoContext(
		brk.ctx,
		"nats broker created",
		"broker", brk.String(),
		"id", brk.options.ID,
		"name", brk.options.Name,
	)

	broker.Set(brk)

	return brk
}

// Context returns the component context.
func (brk *Nats) Context() context.Context {
	return brk.ctx
}

// Options returns the runtime options.
func (brk *Nats) Options() *broker.Options {
	return brk.options
}

// String returns a human-readable name.
func (brk *Nats) String() string {
	return "nats"
}

// ID returns the unique instance ID.
func (brk *Nats) ID() uuid.UUID {
	return brk.options.ID
}

// Name returns the component name.
func (brk *Nats) Name() string {
	return brk.options.Name
}

// Connect connects to the backend.
func (brk *Nats) Connect() error {
	nc, err := nats.Connect(
		brk.config.URL,
	)
	metrics.BrokerConnected.WithLabelValues("nats").Set(0)
	if err != nil {
		brk.options.Logger.ErrorContext(
			brk.ctx,
			"nats broker connect failed",
			"broker", brk.String(),
			"id", brk.options.ID,
			"name", brk.options.Name,
			"error", err.Error(),
		)

		return fmt.Errorf("nats broker connect (url %s): %w", infra.RedactDSN(brk.config.URL), err)
	}

	brk.options.Logger.InfoContext(
		brk.ctx,
		"nats broker connected",
		"broker", brk.String(),
		"id", brk.options.ID,
		"name", brk.options.Name,
		"url", infra.RedactDSN(brk.config.URL),
	)

	// Snapshot handlers under the lock; Disconnect must not race the
	// re-subscribe iteration.
	brk.mu.Lock()
	brk.conn = nc
	handlers := maps.Clone(brk.handlers)
	brk.mu.Unlock()
	metrics.BrokerConnected.WithLabelValues("nats").Set(1)

	// Handlers
	for topic, hdl := range handlers {
		err := brk.Subscribe(topic, hdl)
		if err != nil {
			brk.options.Logger.ErrorContext(
				brk.ctx,
				"nats broker subscribe failed",
				"broker", brk.String(),
				"id", brk.options.ID,
				"name", brk.options.Name,
				"topic", topic,
				"error", err.Error(),
			)
		}
	}

	return nil
}

// Disconnect disconnects from the backend.
func (brk *Nats) Disconnect() error {
	var unsubErr error

	brk.mu.Lock()
	conn := brk.conn
	handlers := maps.Clone(brk.handlers)
	brk.mu.Unlock()

	if conn != nil && !conn.IsClosed() {
		for topic := range handlers {
			// forget=false: Disconnect tears down the live
			// subscriptions but keeps the desired-state list, so the
			// next Connect replays every handler. Passing the public
			// Unsubscribe here used to delete the replay list and make
			// a reconnect silently subscribe to nothing.
			if err := brk.unsubscribe(topic, false); err != nil {
				unsubErr = errors.Join(unsubErr, fmt.Errorf("nats broker unsubscribe (topic %s): %w", topic, err))
			}
		}

		conn.Close()
		brk.mu.Lock()
		brk.conn = nil
		brk.mu.Unlock()
		metrics.BrokerConnected.WithLabelValues("nats").Set(0)
		brk.options.Logger.InfoContext(
			brk.ctx,
			"nats broker disconnected",
			"broker", brk.String(),
			"id", brk.options.ID,
			"name", brk.options.Name,
			"url", infra.RedactDSN(brk.config.URL),
		)
	}

	return unsubErr
}

// Publish publishes a message.
func (brk *Nats) Publish(topic string, m *broker.Message) error {
	start := time.Now()

	// Snapshot the handle under the lock: Disconnect clears brk.conn
	// while holding it, and reading it here without the lock raced with
	// that write (undefined behavior under the Go memory model).
	brk.mu.RLock()
	conn := brk.conn
	brk.mu.RUnlock()

	if conn == nil || !conn.IsConnected() || conn.IsClosed() {
		metrics.ObserveBrokerPublish("nats", topic, start, ErrBrokerNotConnected)

		return ErrBrokerNotConnected
	}

	msg := nats.NewMsg(topic)
	if m != nil {
		for k, v := range m.Metadata {
			msg.Header.Add(k, v)
		}

		m.Topic = topic
		msg.Data = m.Raw()
	}

	err := conn.PublishMsg(msg)
	metrics.ObserveBrokerPublish("nats", topic, start, err)
	if err != nil {
		brk.options.Logger.ErrorContext(
			brk.ctx,
			"nats broker publish failed",
			"broker", brk.String(),
			"id", brk.options.ID,
			"name", brk.options.Name,
			"topic", topic,
			"error", err.Error(),
		)

		return fmt.Errorf("nats broker publish (topic %s): %w", topic, err)
	}

	brk.options.Logger.DebugContext(
		brk.ctx,
		"nats broker published",
		"broker", brk.String(),
		"id", brk.options.ID,
		"name", brk.options.Name,
		"topic", topic,
	)

	return nil
}

// Subscribe subscribes a handler.
func (brk *Nats) Subscribe(topic string, h broker.Handler) error {
	brk.mu.Lock()
	defer brk.mu.Unlock()
	if brk.conn == nil || !brk.conn.IsConnected() || brk.conn.IsClosed() {
		metrics.BrokerSubscribeTotal.WithLabelValues("nats", topic, "error").Inc()

		return ErrBrokerNotConnected
	}

	// Check-and-insert under the same lock: two concurrent Subscribe calls
	// for one topic must not both pass the existence check.
	_, exists := brk.subscriptions[topic]
	if exists {
		metrics.BrokerSubscribeTotal.WithLabelValues("nats", topic, "dup").Inc()

		return ErrTopicAlreadySubscribed
	}

	sub, err := brk.conn.Subscribe(topic, func(msg *nats.Msg) {
		start := time.Now()
		result := "ok"
		defer func() {
			if r := recover(); r != nil {
				result = "panic"
				brk.options.Logger.ErrorContext(
					brk.ctx,
					"nats broker handler panicked",
					"broker", brk.String(),
					"id", brk.options.ID,
					"name", brk.options.Name,
					"topic", topic,
					"panic", r,
				)
			}

			metrics.ObserveBrokerHandler("nats", topic, result, time.Since(start))
		}()
		if h != nil {
			m := broker.NewMessage(msg.Data)
			err := h(m)
			if err != nil {
				result = "error"
				brk.options.Logger.ErrorContext(
					brk.ctx,
					"nats broker handler error",
					"broker", brk.String(),
					"id", brk.options.ID,
					"name", brk.options.Name,
					"topic", topic,
					"error", err.Error(),
				)
			} else if brk.options.Logger.Enabled(logger.DebugLevel) {
				// Guarded: this runs once per delivered message, and
				// the variadic call would otherwise allocate the
				// argument slice on every message even when the
				// default InfoLevel discards it.
				brk.options.Logger.DebugContext(
					brk.ctx,
					"nats broker handler processed",
					"broker", brk.String(),
					"id", brk.options.ID,
					"name", brk.options.Name,
					"topic", topic,
				)
			}
		}
	})
	if err != nil {
		metrics.BrokerSubscribeTotal.WithLabelValues("nats", topic, "error").Inc()
		brk.options.Logger.ErrorContext(
			brk.ctx,
			"nats broker subscribe failed",
			"broker", brk.String(),
			"id", brk.options.ID,
			"name", brk.options.Name,
			"topic", topic,
			"error", err.Error(),
		)

		return fmt.Errorf("nats broker subscribe (topic %s): %w", topic, err)
	}

	metrics.BrokerSubscribeTotal.WithLabelValues("nats", topic, "ok").Inc()
	brk.options.Logger.DebugContext(
		brk.ctx,
		"nats broker subscribed",
		"broker", brk.String(),
		"id", brk.options.ID,
		"name", brk.options.Name,
		"topic", topic,
	)

	brk.subscriptions[topic] = sub

	if h != nil {
		// Desired state: Connect replays this list, so an explicitly
		// subscribed topic must survive a Disconnect/Connect cycle just
		// like one registered through Handle.
		brk.handlers[topic] = h
	}

	return nil
}

// Unsubscribe removes a subscription.
//
// It forgets the topic as well: the handler is dropped from the replay list
// Connect iterates, otherwise the next reconnect would resubscribe it and
// retain the closure (and whatever it captures) for the process lifetime.
// Disconnect wants the opposite and calls unsubscribe(topic, false).
func (brk *Nats) Unsubscribe(topic string) error {
	return brk.unsubscribe(topic, true)
}

// unsubscribe tears down the live subscription, optionally forgetting the
// desired state as well.
func (brk *Nats) unsubscribe(topic string, forget bool) error {
	// Take the subscription out under the lock, then unsubscribe outside
	// it: sub.Unsubscribe is a NATS server round-trip, and holding the
	// write lock across it stalls every publish, handler and connect for
	// the duration. Removing the map entries first also lets a
	// re-Subscribe proceed while the old subscription is still closing.
	brk.mu.Lock()
	sub := brk.subscriptions[topic]
	delete(brk.subscriptions, topic)

	if forget {
		delete(brk.handlers, topic)
	}

	brk.mu.Unlock()

	if sub == nil {
		return nil
	}

	if err := sub.Unsubscribe(); err != nil {
		return fmt.Errorf("nats broker unsubscribe (topic %s): %w", topic, err)
	}

	return nil
}

// Handle registers handlers.
func (brk *Nats) Handle(hdls ...Handler) {
	brk.mu.Lock()
	defer brk.mu.Unlock()
	for _, hdl := range hdls {
		if hdl == nil {
			continue
		}

		list := hdl.Register()
		maps.Copy(brk.handlers, list)
		brk.options.Logger.DebugContext(
			brk.ctx,
			"nats handler registered",
			"broker", brk.String(),
			"id", brk.options.ID,
			"name", brk.options.Name,
			"handler", hdl.Name(),
		)
	}
}

/* {{{ [Handler]. */
type Handler interface {
	Name() string
	Type() string
	Register() map[string]broker.Handler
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
