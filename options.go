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
 * @file options.go
 * @package sicky
 * @author Dr.NP <np@herewe.tech>
 * @since 12/29/2025
 */

package sicky

import "context"

const (
	// DefaultAppName is a sicky constant.
	DefaultAppName = "sicky"
	// DefaultVersion is a sicky constant.
	DefaultVersion = "latest"
	// DefaultBranch is a sicky constant.
	DefaultBranch = "main"
	// DefaultEnvPrefix is a sicky constant.
	DefaultEnvPrefix = "SICKY"
)

// Options is a sicky component.
type Options struct {
	AppName        string
	Version        string
	Branch         string
	Commit         string
	BuildTime      string
	EnvPrefix      string
	DisableConfig  bool
	DisableManager bool
	// WatchConfig enables a file watcher on a local configuration file.
	// A change calls Reload. Remote sources reload on SIGHUP only, and the
	// watcher is off by default because viper owns its goroutine for the
	// lifetime of the process.
	WatchConfig bool

	Silence bool
	// MustInfra lists required infrastructure. An entry is a component name
	// ("s3", "redis") or a named instance ("s3:public"); the latter requires
	// that exact instance to be registered.
	MustInfra    []string
	MustBroker   bool
	MustRegistry bool
	Context      context.Context
}

// Ensure fills zero-valued fields with defaults and returns the receiver (nil-safe).
func (o *Options) Ensure() *Options {
	if o == nil {
		o = new(Options)
	}

	if o.Context == nil {
		o.Context = context.Background()
	}

	if o.AppName == "" {
		o.AppName = DefaultAppName
	}

	if o.Version == "" {
		o.Version = DefaultVersion
	}

	if o.Branch == "" {
		o.Branch = DefaultBranch
	}

	if o.EnvPrefix == "" {
		o.EnvPrefix = DefaultEnvPrefix
	}

	if o.Context == nil {
		o.Context = context.Background()
	}

	return o
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
