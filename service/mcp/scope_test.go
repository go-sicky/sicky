package mcp

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/go-sicky/sicky/auth/jwt"
	"github.com/go-sicky/sicky/metrics"
)

// scopeHandler exposes two scoped tools and one unscoped tool, and counts how
// often its CallTool runs so a denied call can be shown never to reach it.
type scopeHandler struct {
	calls atomic.Int64
}

func (*scopeHandler) Name() string        { return "scope" }
func (*scopeHandler) Description() string { return "scope enforcement test handler" }

func (*scopeHandler) Tools() []Tool {
	return []Tool{
		{Name: "read", RequiredScopes: []string{"mcp:read"}},
		{Name: "write", RequiredScopes: []string{"mcp:read", "mcp:write"}},
		{Name: "open"},
	}
}

func (h *scopeHandler) CallTool(name string, _ map[string]any) (*ToolsCallResult, error) {
	h.calls.Add(1)

	return &ToolsCallResult{Content: []ContentBlock{{Type: ContentTypeText, Text: "ran " + name}}}, nil
}

func (*scopeHandler) Resources() []Resource { return nil }

func (*scopeHandler) ReadResource(string) (*ResourcesReadResult, error) {
	return nil, errors.New("no resources")
}

func (*scopeHandler) Prompts() []Prompt { return nil }

func (*scopeHandler) GetPrompt(string, map[string]string) (*PromptsGetResult, error) {
	return nil, errors.New("no prompts")
}

// TestSDKServerAuthorizeTool pins the default policy: no scopes declared means
// open, and otherwise every declared scope must be on the principal.
func TestSDKServerAuthorizeTool(t *testing.T) {
	srv := NewSDKServer(ImplementationInfo{Name: "authorize"})
	reader := jwt.WithPrincipal(context.Background(), &jwt.Principal{
		Subject: "reader",
		Scopes:  []string{"mcp:read"},
	})

	cases := []struct {
		name   string
		ctx    context.Context
		scopes []string
		want   error
	}{
		{"no scopes declared, anonymous", context.Background(), nil, nil},
		{"scopes declared, anonymous", context.Background(), []string{"mcp:read"}, ErrToolUnauthorized},
		{"scopes declared, scope missing", reader, []string{"mcp:read", "mcp:write"}, ErrToolForbidden},
		{"scopes declared, all present", reader, []string{"mcp:read"}, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := srv.authorizeTool(tc.ctx, "tool", tc.scopes)

			switch {
			case tc.want == nil && err != nil:
				t.Fatalf("authorizeTool = %v, want allowed", err)
			case tc.want != nil && !errors.Is(err, tc.want):
				t.Fatalf("authorizeTool = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestSDKServerToolScopesEnforced drives the registered tool closure through an
// SDK client session: the identity travels in the connection context, and a
// rejected call answers a tool error instead of invoking the handler.
func TestSDKServerToolScopesEnforced(t *testing.T) {
	handler := &scopeHandler{}
	srv := NewSDKServer(ImplementationInfo{Name: "scope"})
	srv.Handle(handler)

	call := func(t *testing.T, ctx context.Context, tool string) *sdkmcp.CallToolResult {
		t.Helper()

		cs := connectSDKInMemory(t, ctx, srv)

		result, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: tool})
		if err != nil {
			t.Fatalf("tools/call %s: %v", tool, err)
		}

		return result
	}

	// Rejected: no principal at all.
	result := call(t, context.Background(), "read")
	if !result.IsError {
		t.Fatal("scoped tool ran without a principal")
	}

	if got := toolErrorText(t, result); got != guardMsgUnauthorized {
		t.Fatalf("anonymous body = %q, want %q", got, guardMsgUnauthorized)
	}

	if got := handler.calls.Load(); got != 0 {
		t.Fatalf("handler calls = %d, want 0 (the anonymous call reached the handler)", got)
	}

	// Rejected: authenticated but missing one of the two scopes.
	partial := jwt.WithPrincipal(context.Background(), &jwt.Principal{Subject: "reader", Scopes: []string{"mcp:read"}})

	result = call(t, partial, "write")
	if !result.IsError || toolErrorText(t, result) != guardMsgForbidden {
		t.Fatalf("partial principal = %+v, want the forbidden tool error", result)
	}

	if got := handler.calls.Load(); got != 0 {
		t.Fatalf("handler calls = %d, want 0 (the unauthorized call reached the handler)", got)
	}

	// Allowed: every required scope present.
	result = call(t, partial, "read")
	if result.IsError || toolErrorText(t, result) != "ran read" {
		t.Fatalf("read with mcp:read = %+v, want it to run", result)
	}

	// Allowed: an unscoped tool stays open to anonymous callers.
	result = call(t, context.Background(), "open")
	if result.IsError || toolErrorText(t, result) != "ran open" {
		t.Fatalf("unscoped tool = %+v, want it to run", result)
	}

	if got := handler.calls.Load(); got != 2 {
		t.Fatalf("handler calls = %d, want 2", got)
	}
}

// TestSDKServerToolScopesDoNotLeak: RequiredScopes is server-side policy and is
// not advertised in tools/list.
func TestSDKServerToolScopesDoNotLeak(t *testing.T) {
	ctx := context.Background()
	srv := NewSDKServer(ImplementationInfo{Name: "scope-list"})
	srv.Handle(&scopeHandler{})

	cs := connectSDKInMemory(t, ctx, srv)

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}

	for _, tool := range tools.Tools {
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("%s input schema = %T", tool.Name, tool.InputSchema)
		}

		if _, leaked := schema["requiredScopes"]; leaked {
			t.Fatalf("%s advertises requiredScopes: %+v", tool.Name, schema)
		}
	}
}

// TestSDKServerCustomToolAuthorizer: SetToolAuthorizer replaces the scope check
// entirely, so it can both loosen and tighten the default policy.
func TestSDKServerCustomToolAuthorizer(t *testing.T) {
	handler := &scopeHandler{}
	srv := NewSDKServer(ImplementationInfo{Name: "custom-authorizer"})
	srv.Handle(handler)

	call := func(t *testing.T, ctx context.Context, tool string) *sdkmcp.CallToolResult {
		t.Helper()

		cs := connectSDKInMemory(t, ctx, srv)

		result, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: tool})
		if err != nil {
			t.Fatalf("tools/call %s: %v", tool, err)
		}

		return result
	}

	// Allow everything, including a scoped tool with no principal: the default
	// check is not consulted.
	var seen []string

	srv.SetToolAuthorizer(func(_ context.Context, tool string) error {
		seen = append(seen, tool)

		return nil
	})

	if result := call(t, context.Background(), "write"); result.IsError {
		t.Fatalf("allow-all authorizer denied write: %+v", result.Content)
	}

	if len(seen) != 1 || seen[0] != "write" {
		t.Fatalf("authorizer saw %v, want [write]", seen)
	}

	// Deny everything, including a caller that carries every scope.
	srv.SetToolAuthorizer(func(context.Context, string) error {
		return fmt.Errorf("%w: policy", ErrToolForbidden)
	})

	full := jwt.WithPrincipal(context.Background(), &jwt.Principal{
		Subject: "writer",
		Scopes:  []string{"mcp:read", "mcp:write"},
	})

	result := call(t, full, "write")
	if !result.IsError || toolErrorText(t, result) != guardMsgForbidden {
		t.Fatalf("deny-all authorizer = %+v, want the forbidden tool error", result)
	}

	// A nil authorizer restores the default policy.
	srv.SetToolAuthorizer(nil)

	result = call(t, context.Background(), "read")
	if !result.IsError || toolErrorText(t, result) != guardMsgUnauthorized {
		t.Fatalf("default after reset = %+v, want unauthorized", result)
	}
}

// TestSDKServerDeniedToolNotCountedAsSuccess: a denial must not inflate the
// success series an operator reads as healthy traffic.
func TestSDKServerDeniedToolNotCountedAsSuccess(t *testing.T) {
	srv := NewSDKServer(ImplementationInfo{Name: "denied-metrics"})
	srv.Handle(&scopeHandler{})

	okBefore := metricValue(t, "read", mcpToolResultOK)
	errBefore := metricValue(t, "read", mcpToolResultError)

	cs := connectSDKInMemory(t, context.Background(), srv)

	if _, err := cs.CallTool(context.Background(), &sdkmcp.CallToolParams{Name: "read"}); err != nil {
		t.Fatalf("tools/call: %v", err)
	}

	if got := metricValue(t, "read", mcpToolResultOK); got != okBefore {
		t.Fatalf("ok counter = %v, want %v (a denial was counted as a success)", got, okBefore)
	}

	if got := metricValue(t, "read", mcpToolResultError); got != errBefore+1 {
		t.Fatalf("error counter = %v, want %v", got, errBefore+1)
	}
}

// metricValue reads one MCP tool counter.
func metricValue(t *testing.T, tool, result string) float64 {
	t.Helper()

	return testutil.ToFloat64(metrics.MCPToolCallsTotal.WithLabelValues(tool, result))
}
