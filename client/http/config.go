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
 * @package http
 * @author Dr.NP <np@herewe.tech>
 * @since 12/08/2023
 */

package http

import (
	"errors"
	"strings"
	"time"

	"github.com/go-sicky/sicky/server"
	"github.com/go-sicky/sicky/utils"
)

// ErrIncompleteTLSConfig is returned when only one half of a client
// certificate is configured. A half-configured TLS must never fall back to
// plaintext silently. Alias of the shared server sentinel so a caller can
// match the condition across implementations.
var ErrIncompleteTLSConfig = server.ErrIncompleteTLSConfig

// ErrInvalidTLSCA is returned when tls_ca_pem contains no usable
// certificate: trusting nothing would fail every request anyway, and
// falling back to the system pool would silently change the trust decision.
var ErrInvalidTLSCA = errors.New("http client: tls_ca_pem contains no certificate")

const (
	// DefaultNetwork is a http constant.
	DefaultNetwork = "tcp"
	// DefaultAddr is a http constant.
	DefaultAddr = "127.0.0.1:9990"

	// DefaultTimeout bounds a whole request, including redirects and body
	// reads. Without it a hung upstream holds a goroutine and a connection
	// forever.
	DefaultTimeout = 30 * time.Second
	// DefaultDialTimeout bounds one TCP connection attempt.
	DefaultDialTimeout = 10 * time.Second
	// DefaultIdleConnTimeout closes an idle pooled connection.
	DefaultIdleConnTimeout = 90 * time.Second
	// DefaultMaxIdleConns and DefaultMaxIdleConnsPerHost keep one client
	// from hoarding file descriptors across many destinations.
	DefaultMaxIdleConns        = 100
	DefaultMaxIdleConnsPerHost = 10
)

// Config is a http component.
type Config struct {
	Network string `json:"network" mapstructure:"network" yaml:"network"`
	Addr    string `json:"addr"    mapstructure:"addr"    yaml:"addr"`
	// Timeout bounds one request end-to-end. Zero selects DefaultTimeout;
	// negative values are clamped to the default (a client must not hang).
	Timeout time.Duration `json:"timeout" mapstructure:"timeout" yaml:"timeout"`
	// DialTimeout bounds one TCP connection attempt. Zero selects
	// DefaultDialTimeout.
	DialTimeout time.Duration `json:"dial_timeout" mapstructure:"dial_timeout" yaml:"dial_timeout"`
	// IdleConnTimeout closes idle pooled connections. Zero selects
	// DefaultIdleConnTimeout.
	IdleConnTimeout time.Duration `json:"idle_conn_timeout" mapstructure:"idle_conn_timeout" yaml:"idle_conn_timeout"`
	// MaxIdleConns and MaxIdleConnsPerHost size the idle pool. Zero selects
	// the defaults.
	MaxIdleConns        int `json:"max_idle_conns"          mapstructure:"max_idle_conns"          yaml:"max_idle_conns"`
	MaxIdleConnsPerHost int `json:"max_idle_conns_per_host" mapstructure:"max_idle_conns_per_host" yaml:"max_idle_conns_per_host"`
	// DisableKeepAlives trades connection reuse for one connection per
	// request.
	DisableKeepAlives bool `json:"disable_keep_alives" mapstructure:"disable_keep_alives" yaml:"disable_keep_alives"`
	// TLS material is optional. Any field turns TLS on; a CA or server name
	// alone verifies the server without presenting a client certificate.
	TLSCAPEM      string `json:"tls_ca_pem"      mapstructure:"tls_ca_pem"      yaml:"tls_ca_pem"`
	TLSCertPEM    string `json:"tls_cert_pem"    mapstructure:"tls_cert_pem"    yaml:"tls_cert_pem"`
	TLSKeyPEM     string `json:"tls_key_pem"     mapstructure:"tls_key_pem"     yaml:"tls_key_pem"`
	TLSServerName string `json:"tls_server_name" mapstructure:"tls_server_name" yaml:"tls_server_name"`
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		Network:             DefaultNetwork,
		Addr:                DefaultAddr,
		Timeout:             DefaultTimeout,
		DialTimeout:         DefaultDialTimeout,
		IdleConnTimeout:     DefaultIdleConnTimeout,
		MaxIdleConns:        DefaultMaxIdleConns,
		MaxIdleConnsPerHost: DefaultMaxIdleConnsPerHost,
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

	if c.Addr == "" {
		c.Addr = DefaultAddr
	}

	c.Timeout = utils.NormalizeDuration(c.Timeout)
	c.DialTimeout = utils.NormalizeDuration(c.DialTimeout)
	c.IdleConnTimeout = utils.NormalizeDuration(c.IdleConnTimeout)

	// Negative durations are a typo, not a request to disable the bound.
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}

	if c.DialTimeout <= 0 {
		c.DialTimeout = DefaultDialTimeout
	}

	if c.IdleConnTimeout <= 0 {
		c.IdleConnTimeout = DefaultIdleConnTimeout
	}

	if c.MaxIdleConns <= 0 {
		c.MaxIdleConns = DefaultMaxIdleConns
	}

	if c.MaxIdleConnsPerHost <= 0 {
		c.MaxIdleConnsPerHost = DefaultMaxIdleConnsPerHost
	}

	return c
}

// TLSEnabled reports whether any TLS material was configured.
func (c *Config) TLSEnabled() bool {
	if c == nil {
		return false
	}

	return strings.TrimSpace(c.TLSCAPEM) != "" ||
		strings.TrimSpace(c.TLSCertPEM) != "" ||
		strings.TrimSpace(c.TLSKeyPEM) != "" ||
		strings.TrimSpace(c.TLSServerName) != ""
}

// Validate rejects half-TLS before a client is constructed.
func (c *Config) Validate() error {
	if c == nil {
		return nil
	}

	certEmpty := strings.TrimSpace(c.TLSCertPEM) == ""
	keyEmpty := strings.TrimSpace(c.TLSKeyPEM) == ""
	if certEmpty != keyEmpty {
		return ErrIncompleteTLSConfig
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
