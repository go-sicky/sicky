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
 * @file mcp_tools.go
 * @package cli
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package cli

import (
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"runtime"
	"strings"

	mcp "github.com/go-sicky/sicky/service/mcp"
)

// metaHandler exposes the read-only parts of the CLI to an MCP client.
// Every tool here is local and side-effect free: it reads version/runtime
// data, probes the toolchain, or validates a config file. Code generation
// and migrations stay behind explicit CLI commands.
type metaHandler struct{}

func newMetaHandler() *metaHandler {
	return &metaHandler{}
}

// Name returns the handler name.
func (h *metaHandler) Name() string {
	return "sicky"
}

// Description returns the handler description.
func (h *metaHandler) Description() string {
	return "sicky framework introspection"
}

// Tools returns the read-only tools. Every one is annotated as read-only and
// idempotent so a client may call it without confirmation and retry it safely.
func (h *metaHandler) Tools() []mcp.Tool {
	return []mcp.Tool{
		{
			Name:           "sicky_version",
			Description:    "Return the sicky CLI version, branch, commit and build time.",
			InputSchema:    mcp.InputSchema{Type: "object", Properties: map[string]mcp.Property{}},
			ReadOnlyHint:   true,
			IdempotentHint: true,
		},
		{
			Name:           "sicky_info",
			Description:    "Return the Go runtime, module and current project information.",
			InputSchema:    mcp.InputSchema{Type: "object", Properties: map[string]mcp.Property{}},
			ReadOnlyHint:   true,
			IdempotentHint: true,
		},
		{
			Name:           "sicky_doctor",
			Description:    "Check the local Go/protoc/docker toolchain, go.mod and common ports.",
			InputSchema:    mcp.InputSchema{Type: "object", Properties: map[string]mcp.Property{}},
			ReadOnlyHint:   true,
			IdempotentHint: true,
		},
		{
			Name:           "sicky_config_validate",
			Description:    "Validate a sicky config file and return the warnings. Secrets are never returned.",
			ReadOnlyHint:   true,
			IdempotentHint: true,
			InputSchema: mcp.InputSchema{
				Type: "object",
				Properties: map[string]mcp.Property{
					"config":      {Type: "string", Description: "Config base name or path (default config)."},
					"config_type": {Type: "string", Description: "Config format (default json)."},
				},
			},
		},
	}
}

// CallTool dispatches one tool call.
func (h *metaHandler) CallTool(name string, args map[string]any) (*mcp.ToolsCallResult, error) {
	var (
		payload any
		err     error
	)

	switch name {
	case "sicky_version":
		payload = map[string]string{
			"version":    Version,
			"branch":     Branch,
			"commit":     Commit,
			"build_time": BuildTime,
		}
	case "sicky_info":
		payload = map[string]string{
			"version": Version,
			"go":      runtime.Version(),
			"os":      runtime.GOOS,
			"arch":    runtime.GOARCH,
			"module":  detectModule(),
			"project": detectProjectName(),
		}
	case "sicky_doctor":
		payload = metaDoctor()
	case "sicky_config_validate":
		payload, err = metaConfigValidate(args)
	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}

	if err != nil {
		return nil, err
	}

	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, err
	}

	return &mcp.ToolsCallResult{
		Content: []mcp.ContentBlock{{Type: "text", Text: string(data)}},
	}, nil
}

// Resources returns no resources.
func (h *metaHandler) Resources() []mcp.Resource {
	return nil
}

// ReadResource returns an error: the meta handler exposes no resources.
func (h *metaHandler) ReadResource(uri string) (*mcp.ResourcesReadResult, error) {
	return nil, fmt.Errorf("sicky: resource %q is not implemented", uri)
}

// Prompts returns no prompts.
func (h *metaHandler) Prompts() []mcp.Prompt {
	return nil
}

// GetPrompt returns an error: the meta handler exposes no prompts.
func (h *metaHandler) GetPrompt(name string, args map[string]string) (*mcp.PromptsGetResult, error) {
	return nil, fmt.Errorf("sicky: prompt %q is not implemented", name)
}

type metaCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

func metaDoctor() []metaCheck {
	checks := make([]metaCheck, 0, 6)

	if p, err := exec.LookPath("go"); err != nil {
		checks = append(checks, metaCheck{Name: "go", OK: false, Detail: "not in PATH"})
	} else {
		out, _ := exec.Command("go", "version").CombinedOutput()
		checks = append(checks, metaCheck{Name: "go", OK: true, Detail: strings.TrimSpace(string(out)) + " (" + p + ")"})
	}

	for _, tool := range []string{"protoc", "docker"} {
		if _, err := exec.LookPath(tool); err != nil {
			checks = append(checks, metaCheck{Name: tool, OK: true, Detail: "not found (optional)"})
		} else {
			checks = append(checks, metaCheck{Name: tool, OK: true, Detail: "found"})
		}
	}

	checks = append(checks, metaCheck{Name: "go.mod", OK: true, Detail: moduleDetail()})

	for _, port := range []string{":3000", ":8888"} {
		ln, err := net.Listen("tcp", port)
		if err != nil {
			checks = append(checks, metaCheck{Name: "port " + port, OK: true, Detail: "in use"})

			continue
		}

		_ = ln.Close()
		checks = append(checks, metaCheck{Name: "port " + port, OK: true, Detail: "free"})
	}

	return checks
}

func moduleDetail() string {
	module := detectModule()
	if module == "" {
		return "not found (run inside a project)"
	}

	return "found (" + module + ")"
}

func metaConfigValidate(args map[string]any) (map[string]any, error) {
	configName := stringArg(args, "config", "config")
	configType := stringArg(args, "config_type", "json")

	v, file, err := loadConfigFile(configName, configType)
	if err != nil {
		return nil, err
	}

	warnings := lintConfig(v)

	return map[string]any{
		"ok":       true,
		"file":     file,
		"warnings": warnings,
	}, nil
}

func stringArg(args map[string]any, key, fallback string) string {
	if args == nil {
		return fallback
	}

	value, ok := args[key].(string)
	if !ok || strings.TrimSpace(value) == "" {
		return fallback
	}

	return value
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
