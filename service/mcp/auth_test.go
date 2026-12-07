package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/go-sicky/sicky/auth/jwt"
)

// authTestSecret is the HS256 key both the signer and the verifier use.
const authTestSecret = "mcp-auth-test-secret"

// newAuthTestSigner builds an HS256 signer over the test secret.
func newAuthTestSigner(t *testing.T, secret string) *jwt.Signer {
	t.Helper()

	signer, err := jwt.NewSigner(&jwt.Config{Algorithm: "HS256", Secret: secret})
	if err != nil {
		t.Fatalf("signer: %v", err)
	}

	return signer
}

// newAuthTestAuthenticator builds the JWT authenticator the guard consumes.
func newAuthTestAuthenticator(t *testing.T) *jwt.Authenticator {
	t.Helper()

	verifier, err := jwt.NewVerifier(&jwt.Config{Algorithm: "HS256", Secret: authTestSecret})
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}

	return jwt.NewAuthenticator(verifier)
}

// guardOutcome drives one request through the guard and reports the status, the
// body and whether the wrapped handler ran.
func guardOutcome(t *testing.T, guard HTTPGuardConfig, remote, host, authorization string) (status int, body string, reached bool) {
	t.Helper()

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true

		w.WriteHeader(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", http.NoBody)
	req.RemoteAddr = remote
	req.Host = host

	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}

	rec := httptest.NewRecorder()
	guard.Guard(next).ServeHTTP(rec, req)

	return rec.Code, rec.Body.String(), reached
}

// TestHTTPGuardJWTInjectsPrincipal: a JWT wins over the loopback/Host rules
// (the same reach a static token has) and the verified principal is in the
// request context the SDK tool handler reads.
func TestHTTPGuardJWTInjectsPrincipal(t *testing.T) {
	signer := newAuthTestSigner(t, authTestSecret)

	token, err := signer.Sign("user-42", []string{"mcp:read", "mcp:write"}, nil, nil)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	guard := HTTPGuardConfig{Authenticator: newAuthTestAuthenticator(t), ListenAddr: "127.0.0.1:3000"}

	var (
		got    *jwt.Principal
		marker any
	)

	type markerKey struct{}

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = jwt.PrincipalFromContext(r.Context())
		marker = r.Context().Value(markerKey{})

		w.WriteHeader(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, "http://mcp.example.com/mcp", http.NoBody)
	// A remote peer and a Host the tokenless rules would refuse: the JWT alone
	// must be enough, exactly like a static token.
	req.RemoteAddr = "203.0.113.9:4444"
	req.Host = "mcp.example.com"
	req.Header.Set("Authorization", "Bearer "+token)
	// The injected context must be derived from the request's own, so values a
	// preceding middleware set survive.
	req = req.WithContext(context.WithValue(req.Context(), markerKey{}, "kept"))

	rec := httptest.NewRecorder()
	guard.Guard(next).ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusNoContent, rec.Body.String())
	}

	if got == nil {
		t.Fatal("no principal in the request context")
	}

	if got.Subject != "user-42" {
		t.Fatalf("subject = %q, want user-42", got.Subject)
	}

	if !got.HasScope("mcp:read") || !got.HasScope("mcp:write") {
		t.Fatalf("scopes = %v, want mcp:read and mcp:write", got.Scopes)
	}

	if marker != "kept" {
		t.Fatal("the guard must derive the new context from the request's own")
	}
}

// TestHTTPGuardJWTRejects: every unusable credential answers 401 with the
// constant generic body and never reaches the handler.
func TestHTTPGuardJWTRejects(t *testing.T) {
	guard := HTTPGuardConfig{Authenticator: newAuthTestAuthenticator(t), ListenAddr: "127.0.0.1:3000"}

	valid, err := newAuthTestSigner(t, authTestSecret).Sign("user-42", []string{"mcp:read"}, nil, nil)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	other, err := newAuthTestSigner(t, "another-secret").Sign("user-42", []string{"mcp:read"}, nil, nil)
	if err != nil {
		t.Fatalf("sign other: %v", err)
	}

	expired, err := newAuthTestSigner(t, authTestSecret).SignAt(time.Now().Add(-time.Hour), "user-42", nil, nil, nil)
	if err != nil {
		t.Fatalf("sign expired: %v", err)
	}

	cases := []struct {
		name          string
		authorization string
	}{
		{"missing", ""},
		{"not a bearer", "Basic dXNlcjpwYXNz"},
		{"garbage", "Bearer not-a-jwt"},
		{"wrong key", "Bearer " + other},
		{"expired", "Bearer " + expired},
		{"tampered", "Bearer " + valid[:len(valid)-2] + "aa"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body, reached := guardOutcome(t, guard, "127.0.0.1:5555", "localhost:3000", tc.authorization)
			if status != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d", status, http.StatusUnauthorized)
			}

			if reached {
				t.Fatal("a rejected request reached the handler")
			}

			// Constant generic body: the response must not say which rule failed.
			if body != guardMsgUnauthorized+"\n" {
				t.Fatalf("body = %q, want %q", body, guardMsgUnauthorized+"\n")
			}
		})
	}
}

// TestHTTPGuardJWTIgnoresStaticToken: with an authenticator configured the
// guard is JWT-only, so a stale --token cannot quietly remain a second way in.
func TestHTTPGuardJWTIgnoresStaticToken(t *testing.T) {
	signer := newAuthTestSigner(t, authTestSecret)

	token, err := signer.Sign("user-42", []string{"mcp:read"}, nil, nil)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	guard := HTTPGuardConfig{
		Authenticator: newAuthTestAuthenticator(t),
		Token:         "static-token",
		ListenAddr:    "127.0.0.1:3000",
	}

	if status, _, _ := guardOutcome(t, guard, "127.0.0.1:5555", "localhost:3000", "Bearer static-token"); status != http.StatusUnauthorized {
		t.Fatalf("static token status = %d, want %d (JWT wins when configured)", status, http.StatusUnauthorized)
	}

	if status, _, _ := guardOutcome(t, guard, "127.0.0.1:5555", "localhost:3000", "Bearer "+token); status != http.StatusNoContent {
		t.Fatalf("jwt status = %d, want %d", status, http.StatusNoContent)
	}
}

// TestHTTPGuardLoopbackFallbackWithoutJWT: with neither an authenticator nor a
// static token the loopback/Host/Origin rules still apply unchanged.
func TestHTTPGuardLoopbackFallbackWithoutJWT(t *testing.T) {
	guard := HTTPGuardConfig{ListenAddr: "127.0.0.1:3000"}

	status, _, reached := guardOutcome(t, guard, "127.0.0.1:5555", "localhost:3000", "")
	if status != http.StatusNoContent || !reached {
		t.Fatalf("loopback status = %d (reached %t), want 204", status, reached)
	}

	status, body, reached := guardOutcome(t, guard, "203.0.113.9:4444", "localhost:3000", "")
	if status != http.StatusForbidden || reached {
		t.Fatalf("remote peer status = %d (reached %t), want 403", status, reached)
	}

	if body != guardMsgForbidden+"\n" {
		t.Fatalf("body = %q, want %q", body, guardMsgForbidden+"\n")
	}
}

// bearerTransport adds an Authorization header to every request the SDK client
// makes. It owns a dedicated Transport so the test never shares the process-wide
// idle pool of http.DefaultTransport.
type bearerTransport struct {
	base  *http.Transport
	token string
}

func (b *bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+b.token)

	return b.base.RoundTrip(clone)
}

// TestHTTPGuardJWTReachesToolScopeCheck drives the whole chain the deployment
// relies on: the guard verifies the JWT, injects the principal, the SDK session
// carries it into the tool handler context, and the tool's RequiredScopes is
// enforced.
func TestHTTPGuardJWTReachesToolScopeCheck(t *testing.T) {
	signer := newAuthTestSigner(t, authTestSecret)

	handler := &scopeHandler{}
	srv := NewSDKServer(ImplementationInfo{Name: "jwt-scope"})
	srv.Handle(handler)

	guard := HTTPGuardConfig{Authenticator: newAuthTestAuthenticator(t), ListenAddr: "127.0.0.1:3000"}

	httpServer := httptest.NewServer(guard.Guard(srv.StreamableHTTPHandler()))
	// Registered before the clients below, so their sessions close first and
	// httptest does not wait on a live SSE stream.
	t.Cleanup(httpServer.Close)

	callTool := func(t *testing.T, token, tool string) *sdkmcp.CallToolResult {
		t.Helper()

		ctx := context.Background()

		base := &http.Transport{}
		t.Cleanup(base.CloseIdleConnections)

		httpClient := &http.Client{Transport: &bearerTransport{base: base, token: token}}
		client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "jwt-scope-client", Version: "0.0.1"}, nil)

		cs, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{
			Endpoint:   httpServer.URL,
			HTTPClient: httpClient,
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

	full, err := signer.Sign("writer", []string{"mcp:read", "mcp:write"}, nil, nil)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	readOnly, err := signer.Sign("reader", []string{"mcp:read"}, nil, nil)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	result := callTool(t, full, "write")
	if result.IsError {
		t.Fatalf("write with both scopes was denied: %+v", result.Content)
	}

	result = callTool(t, readOnly, "write")
	if !result.IsError || toolErrorText(t, result) != guardMsgForbidden {
		t.Fatalf("write without mcp:write = %+v, want the forbidden tool error", result)
	}

	// The handler must not have run for the denied call: one success only.
	if got := handler.calls.Load(); got != 1 {
		t.Fatalf("handler calls = %d, want 1 (the denied call reached the handler)", got)
	}
}

// toolErrorText returns the single text block of an error result.
func toolErrorText(t *testing.T, result *sdkmcp.CallToolResult) string {
	t.Helper()

	if len(result.Content) != 1 {
		t.Fatalf("error result content = %d blocks, want 1", len(result.Content))
	}

	text, ok := result.Content[0].(*sdkmcp.TextContent)
	if !ok {
		t.Fatalf("error result content = %T, want *TextContent", result.Content[0])
	}

	return text.Text
}

// TestHTTPGuardJWTAuthenticateErrorStaysOpaque pins that the verifier's error
// never reaches the client, even when it names the failing claim.
func TestHTTPGuardJWTAuthenticateErrorStaysOpaque(t *testing.T) {
	guard := HTTPGuardConfig{Authenticator: newAuthTestAuthenticator(t)}

	status, body, _ := guardOutcome(t, guard, "127.0.0.1:5555", "localhost:3000", "Bearer x.y.z")
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", status)
	}

	if strings.Contains(body, "jwt") || strings.Contains(body, "token") {
		t.Fatalf("body = %q, want the constant generic text", body)
	}
}
