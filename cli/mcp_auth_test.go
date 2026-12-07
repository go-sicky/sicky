package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/go-sicky/sicky/auth/jwt"
	mcp "github.com/go-sicky/sicky/service/mcp"
)

const (
	cliJWTSecret   = "cli-jwt-test-secret"
	cliJWTIssuer   = "sicky-cli"
	cliJWTAudience = "sicky-mcp"
)

// cliScopeHandler is the smallest Handler that declares scoped tools.
type cliScopeHandler struct {
	calls atomic.Int64
}

func (*cliScopeHandler) Name() string        { return "cli-scope" }
func (*cliScopeHandler) Description() string { return "cli jwt test handler" }

func (*cliScopeHandler) Tools() []mcp.Tool {
	return []mcp.Tool{
		{Name: "read", RequiredScopes: []string{"mcp:read"}},
		{Name: "write", RequiredScopes: []string{"mcp:read", "mcp:write"}},
	}
}

func (h *cliScopeHandler) CallTool(name string, _ map[string]any) (*mcp.ToolsCallResult, error) {
	h.calls.Add(1)

	return &mcp.ToolsCallResult{Content: []mcp.ContentBlock{{Type: mcp.ContentTypeText, Text: "ran " + name}}}, nil
}

func (*cliScopeHandler) Resources() []mcp.Resource { return nil }

func (*cliScopeHandler) ReadResource(string) (*mcp.ResourcesReadResult, error) {
	return nil, os.ErrNotExist
}

func (*cliScopeHandler) Prompts() []mcp.Prompt { return nil }

func (*cliScopeHandler) GetPrompt(string, map[string]string) (*mcp.PromptsGetResult, error) {
	return nil, os.ErrNotExist
}

// TestBuildMCPGuardRejectsInvalidJWTFlags: an unusable JWT configuration must
// fail before the transport binds instead of serving a server that answers 401
// to every request (or, worse, falls back to the loopback rules).
func TestBuildMCPGuardRejectsInvalidJWTFlags(t *testing.T) {
	dir := t.TempDir()

	keyPath := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(keyPath, []byte("not a pem"), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	cases := []struct {
		name  string
		flags mcpJWTFlags
		want  string
	}{
		{
			name:  "secret and key file",
			flags: mcpJWTFlags{Secret: "s3cret", PublicKeyFile: keyPath, Algorithm: "HS256"},
			want:  "mutually exclusive",
		},
		{
			name:  "no credential",
			flags: mcpJWTFlags{Issuer: "issuer"},
			want:  "--jwt-secret or --jwt-public-key-file is required",
		},
		{
			name:  "key file without algorithm",
			flags: mcpJWTFlags{PublicKeyFile: keyPath},
			want:  "--jwt-algorithm is required",
		},
		{
			name:  "hs algorithm with key file",
			flags: mcpJWTFlags{PublicKeyFile: keyPath, Algorithm: "HS256"},
			want:  "does not use --jwt-public-key-file",
		},
		{
			name:  "rs algorithm with secret",
			flags: mcpJWTFlags{Secret: "s3cret", Algorithm: "RS256"},
			want:  "requires --jwt-public-key-file",
		},
		{
			name:  "unreadable key file",
			flags: mcpJWTFlags{PublicKeyFile: filepath.Join(dir, "missing.pem"), Algorithm: "RS256"},
			want:  "--jwt-public-key-file",
		},
		{
			name:  "unparsable key file",
			flags: mcpJWTFlags{PublicKeyFile: keyPath, Algorithm: "RS256"},
			want:  "jwt: parse RSA public key",
		},
		{
			name:  "unsupported algorithm",
			flags: mcpJWTFlags{Secret: "s3cret", Algorithm: "none"},
			want:  "unsupported algorithm",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := buildMCPGuard("", &tc.flags, nil, "127.0.0.1:3000"); err == nil {
				t.Fatalf("buildMCPGuard accepted %+v", tc.flags)
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want it to mention %q", err, tc.want)
			}
		})
	}
}

// TestBuildMCPGuardWithoutJWT: with no JWT flag the guard keeps the static
// token and the loopback rules, exactly as before.
func TestBuildMCPGuardWithoutJWT(t *testing.T) {
	guard, err := buildMCPGuard("static-token", &mcpJWTFlags{}, []string{"mcp.internal"}, "127.0.0.1:3000")
	if err != nil {
		t.Fatalf("buildMCPGuard: %v", err)
	}

	if guard.Authenticator != nil {
		t.Fatal("authenticator set without any --jwt-* flag")
	}

	if guard.Token != "static-token" || guard.ListenAddr != "127.0.0.1:3000" || len(guard.AllowedHosts) != 1 {
		t.Fatalf("guard = %+v, want the token/listen/allowed-hosts carried through", guard)
	}
}

// TestBuildMCPGuardJWTFromFlags: the JWT flags produce a working authenticator,
// defaulting the algorithm to HS256 and splitting the audience list.
func TestBuildMCPGuardJWTFromFlags(t *testing.T) {
	guard, err := buildMCPGuard("static-token", &mcpJWTFlags{
		Secret:   cliJWTSecret,
		Issuer:   cliJWTIssuer,
		Audience: "sicky-mcp, other",
	}, nil, "127.0.0.1:3000")
	if err != nil {
		t.Fatalf("buildMCPGuard: %v", err)
	}

	if guard.Authenticator == nil {
		t.Fatal("no authenticator built from --jwt-secret")
	}

	// A token for the configured issuer and audience, and one for a different
	// audience: the verifier must accept only the first.
	signer, err := jwt.NewSigner(&jwt.Config{
		Algorithm: "HS256",
		Secret:    cliJWTSecret,
		Issuer:    cliJWTIssuer,
		Audience:  []string{"sicky-mcp", "other"},
	})
	if err != nil {
		t.Fatalf("signer: %v", err)
	}

	good, err := signer.Sign("cli-user", []string{"mcp:read"}, nil, nil)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	if _, err := guard.Authenticator.Authenticate(context.Background(), "Bearer "+good); err != nil {
		t.Fatalf("authenticate the configured token: %v", err)
	}

	otherAudience, err := jwt.NewSigner(&jwt.Config{
		Algorithm: "HS256",
		Secret:    cliJWTSecret,
		Issuer:    cliJWTIssuer,
		Audience:  []string{"someone-else"},
	})
	if err != nil {
		t.Fatalf("signer: %v", err)
	}

	wrongAudience, err := otherAudience.Sign("cli-user", []string{"mcp:read"}, nil, nil)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	if _, err := guard.Authenticator.Authenticate(context.Background(), "Bearer "+wrongAudience); err == nil {
		t.Fatal("a token for another audience was accepted")
	}
}

// cliBearerTransport adds the Authorization header to every SDK request and
// owns its Transport, so the test never shares http.DefaultTransport's pool.
type cliBearerTransport struct {
	base  *http.Transport
	token string
}

func (b *cliBearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+b.token)

	return b.base.RoundTrip(clone)
}

// TestMCPGuardJWTFromFlagsEnforcesToolScopes drives the CLI's own flag-built
// guard end to end: header → JWT → principal → tool RequiredScopes.
func TestMCPGuardJWTFromFlagsEnforcesToolScopes(t *testing.T) {
	guard, err := buildMCPGuard("", &mcpJWTFlags{
		Secret:   cliJWTSecret,
		Issuer:   cliJWTIssuer,
		Audience: cliJWTAudience,
	}, nil, "127.0.0.1:3000")
	if err != nil {
		t.Fatalf("buildMCPGuard: %v", err)
	}

	handler := &cliScopeHandler{}

	srv := mcp.NewSDKServer(mcp.ImplementationInfo{Name: "cli-jwt", Version: "0.0.1"})
	srv.Handle(handler)

	httpServer := httptest.NewServer(guard.Guard(srv.StreamableHTTPHandler()))
	// Registered first: the client cleanups below run before it, so httptest
	// does not wait on a live SSE stream.
	t.Cleanup(httpServer.Close)

	signer, err := jwt.NewSigner(&jwt.Config{
		Algorithm: "HS256",
		Secret:    cliJWTSecret,
		Issuer:    cliJWTIssuer,
		Audience:  []string{cliJWTAudience},
	})
	if err != nil {
		t.Fatalf("signer: %v", err)
	}

	full, err := signer.Sign("cli-writer", []string{"mcp:read", "mcp:write"}, nil, nil)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	readOnly, err := signer.Sign("cli-reader", []string{"mcp:read"}, nil, nil)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	callTool := func(t *testing.T, token, tool string) *sdkmcp.CallToolResult {
		t.Helper()

		ctx := context.Background()

		base := &http.Transport{}
		t.Cleanup(base.CloseIdleConnections)

		client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "cli-jwt-client", Version: "0.0.1"}, nil)

		cs, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{
			Endpoint:   httpServer.URL,
			HTTPClient: &http.Client{Transport: &cliBearerTransport{base: base, token: token}},
		}, nil)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}

		t.Cleanup(func() { _ = cs.Close() })

		result, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: tool})
		if err != nil {
			t.Fatalf("tools/call %s: %v", tool, err)
		}

		return result
	}

	result := callTool(t, full, "write")
	if result.IsError {
		t.Fatalf("write with both scopes was denied: %+v", result.Content)
	}

	result = callTool(t, readOnly, "write")
	if !result.IsError {
		t.Fatal("write without mcp:write was allowed")
	}

	if text, ok := result.Content[0].(*sdkmcp.TextContent); !ok || text.Text != "forbidden" {
		t.Fatalf("denied body = %#v, want the generic forbidden text", result.Content)
	}

	// The handler ran once: the denied call never reached it.
	if got := handler.calls.Load(); got != 1 {
		t.Fatalf("handler calls = %d, want 1", got)
	}

	// A bad token is rejected at the transport, before any MCP frame.
	req, err := http.NewRequest(http.MethodPost, httpServer.URL, strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("request: %v", err)
	}

	req.Header.Set("Authorization", "Bearer not-a-jwt")
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("bad token request: %v", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", resp.StatusCode)
	}
}
