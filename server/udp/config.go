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
 * @package udp
 * @author Dr.NP <np@herewe.tech>
 * @since 09/17/2024
 */

package udp

const (
	// DefaultNetwork is a udp constant.
	DefaultNetwork = "udp"
	// DefaultAddress is a udp constant. It must differ from server/http's
	// :9980: enabling both default servers used to collide on the same port.
	DefaultAddress = ":9982"
	// DefaultBufferSize is a udp constant.
	DefaultBufferSize = 4096
	// DefaultMaxIdleDuration is a udp constant.
	DefaultMaxIdleDuration = 60

	// MaxBufferSizeCap bounds the datagram BufferSize so a single
	// misconfiguration cannot OOM the process at startup.
	// MaxBufferSizeCap is a udp constant.
	MaxBufferSizeCap = 1 << 20
	// MinReapIntervalSeconds floors the idle-session reaper tick.
	// MinReapIntervalSeconds is a udp constant.
	MinReapIntervalSeconds = 5
	// DefaultShutdownTimeout is a udp constant.
	DefaultShutdownTimeout = 10
	// MaxRateLimitSources bounds the per-source packet-rate table. The
	// keys are client-supplied source addresses and UDP lets a client
	// spoof them, so an unbounded table turns the flood guard into the
	// memory-exhaustion vector it was meant to prevent. It is a constant
	// rather than a config field because it only caps attacker-controlled
	// bookkeeping: raising it costs one map entry per distinct source per
	// second and never changes the limit a tracked source is held to.
	// MaxRateLimitSources is a udp constant.
	MaxRateLimitSources = 1 << 16
)

// Config is a udp component.
type Config struct {
	Network          string `json:"network"           mapstructure:"network"           yaml:"network"`
	Address          string `json:"address"           mapstructure:"address"           yaml:"address"`
	AdvertiseAddress string `json:"advertise_address" mapstructure:"advertise_address" yaml:"advertise_address"`
	BufferSize       int    `json:"buffer_size"       mapstructure:"buffer_size"       yaml:"buffer_size"`
	MaxIdleDuration  int    `json:"max_idle_duration" mapstructure:"max_idle_duration" yaml:"max_idle_duration"`
	// ReadTimeout is the per-read deadline in seconds. 0 disables it.
	ReadTimeout int `json:"read_timeout" mapstructure:"read_timeout" yaml:"read_timeout"`
	// WriteTimeout is the per-write deadline in seconds. 0 disables it.
	WriteTimeout int `json:"write_timeout" mapstructure:"write_timeout" yaml:"write_timeout"`
	// MaxSessions caps tracked sessions (spoofed-source state explosion
	// guard). 0 means unlimited. New sources beyond the cap are dropped.
	MaxSessions int `json:"max_sessions" mapstructure:"max_sessions" yaml:"max_sessions"`
	// MaxPacketsPerSecond caps datagrams per source per second
	// (reflection/amplification guard). 0 means unlimited.
	MaxPacketsPerSecond int `json:"max_packets_per_second" mapstructure:"max_packets_per_second" yaml:"max_packets_per_second"`
	// ShutdownTimeout bounds the Stop drain in seconds. A blocking
	// handler must never wedge shutdown forever.
	ShutdownTimeout int `json:"shutdown_timeout" mapstructure:"shutdown_timeout" yaml:"shutdown_timeout"`
	// RequireProductionGuards is opt-in. When true, NewWithError refuses a
	// configuration without max_sessions and max_packets_per_second instead
	// of only warning. The default false preserves historical behavior.
	RequireProductionGuards bool `json:"require_production_guards" mapstructure:"require_production_guards" yaml:"require_production_guards"`
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		Network:         DefaultNetwork,
		Address:         DefaultAddress,
		BufferSize:      DefaultBufferSize,
		MaxIdleDuration: DefaultMaxIdleDuration,
		ShutdownTimeout: DefaultShutdownTimeout,
	}
}

// Ensure fills zero-valued fields with defaults and returns the receiver (nil-safe).
func (c *Config) Ensure() *Config {
	if c == nil {
		c = DefaultConfig()
	}

	if c.Network == "" {
		c.Network = DefaultNetwork
	}

	if c.Address == "" {
		c.Address = DefaultAddress
	}

	if c.BufferSize <= 0 {
		c.BufferSize = DefaultBufferSize
	}

	if c.BufferSize > MaxBufferSizeCap {
		c.BufferSize = MaxBufferSizeCap
	}

	if c.MaxIdleDuration <= 0 {
		c.MaxIdleDuration = DefaultMaxIdleDuration
	}

	if c.ReadTimeout < 0 {
		c.ReadTimeout = 0
	}

	if c.WriteTimeout < 0 {
		c.WriteTimeout = 0
	}

	if c.MaxSessions < 0 {
		c.MaxSessions = 0
	}

	if c.MaxPacketsPerSecond < 0 {
		c.MaxPacketsPerSecond = 0
	}

	if c.ShutdownTimeout <= 0 {
		c.ShutdownTimeout = DefaultShutdownTimeout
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
