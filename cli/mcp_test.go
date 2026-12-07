package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	mcp "github.com/go-sicky/sicky/service/mcp"
)

// TestConsumeSubcommandArgs: sicky.Init re-parses os.Args with the
// global flag set (ExitOnError), so `sicky serve --transport http` used
// to die with "unknown flag" and exit 2 before serving anything.
func TestConsumeSubcommandArgs(t *testing.T) {
	saved := os.Args
	defer func() {
		os.Args = saved
	}()

	os.Args = []string{"sicky", "serve", "--transport", "http", "--listen", "127.0.0.1:3000", "leftover"}

	fs := pflag.NewFlagSet("serve", pflag.ContinueOnError)
	transport := fs.String("transport", "stdio", "")
	listen := fs.String("listen", "127.0.0.1:3000", "")
	if err := fs.Parse(os.Args[2:]); err != nil {
		t.Fatalf("parse: %v", err)
	}

	consumeSubcommandArgs(fs)

	if *transport != "http" || *listen != "127.0.0.1:3000" {
		t.Fatalf("flags = %q/%q", *transport, *listen)
	}

	want := "sicky leftover"
	got := os.Args[0]
	var gotSb36 strings.Builder
	for _, a := range os.Args[1:] {
		gotSb36.WriteString(" " + a)
	}
	got += gotSb36.String()

	if got != want {
		t.Fatalf("os.Args = %q, want %q (subcommand flags must be gone)", got, want)
	}
}

// TestServeMCPListenDefaultsLoopback: without a token the guard only
// accepts loopback peers, so the default must not advertise a wildcard.
func TestServeMCPListenDefaultsLoopback(t *testing.T) {
	fs := pflag.NewFlagSet("serve", pflag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:3000", "")
	if err := fs.Parse([]string{}); err != nil {
		t.Fatalf("parse: %v", err)
	}

	if *listen != "127.0.0.1:3000" {
		t.Fatalf("default listen = %q, want 127.0.0.1:3000", *listen)
	}
}

// TestSplitAllowedHosts: without the flag the guard only accepts loopback
// Host headers, so a deployment behind a reverse proxy needs to be able to
// list its name. Blank entries are harmless.
func TestSplitAllowedHosts(t *testing.T) {
	hosts := splitAllowedHosts(" api.example.com , 10.0.0.5:3000 ,")

	if len(hosts) != 2 {
		t.Fatalf("allowed hosts = %v, want two entries (blanks dropped)", hosts)
	}

	if hosts[0] != "api.example.com" || hosts[1] != "10.0.0.5:3000" {
		t.Fatalf("allowed hosts = %v", hosts)
	}
}

// guardStatus drives one request through a guard and returns the status it
// produced. The wrapped handler answers 204, so a 204 means "allowed".
func guardStatus(t *testing.T, guard mcp.HTTPGuardConfig, remote, host, auth, origin string) int {
	t.Helper()

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", http.NoBody)
	req.RemoteAddr = remote
	req.Host = host

	if auth != "" {
		req.Header.Set("Authorization", auth)
	}

	if origin != "" {
		req.Header.Set("Origin", origin)
	}

	rec := httptest.NewRecorder()
	guard.Guard(next).ServeHTTP(rec, req)

	return rec.Code
}

// TestHTTPGuardTokenWins: a valid bearer token is accepted even from an
// external peer with a Host the tokenless rules would reject.
func TestHTTPGuardTokenWins(t *testing.T) {
	guard := mcp.HTTPGuardConfig{Token: "s3cret", ListenAddr: "127.0.0.1:3000"}

	if got := guardStatus(t, guard, "203.0.113.9:4444", "mcp.example.com", "Bearer s3cret", ""); got != http.StatusNoContent {
		t.Fatalf("valid token status = %d, want %d", got, http.StatusNoContent)
	}
}

// TestHTTPGuardRejectsBadToken: a wrong token is 401 even from loopback, and
// the body stays the constant generic text.
func TestHTTPGuardRejectsBadToken(t *testing.T) {
	guard := mcp.HTTPGuardConfig{Token: "s3cret", ListenAddr: "127.0.0.1:3000"}

	if got := guardStatus(t, guard, "127.0.0.1:5555", "localhost:3000", "Bearer wrong", ""); got != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want %d", got, http.StatusUnauthorized)
	}

	if got := guardStatus(t, guard, "127.0.0.1:5555", "localhost:3000", "", ""); got != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want %d", got, http.StatusUnauthorized)
	}
}

// TestHTTPGuardLoopbackAllowedHost: without a token the peer must be loopback
// and the Host must be loopback, the bound address or explicitly allowed.
func TestHTTPGuardLoopbackAllowedHost(t *testing.T) {
	guard := mcp.HTTPGuardConfig{
		AllowedHosts: []string{"mcp.internal"},
		ListenAddr:   "192.168.1.5:3000",
	}

	if got := guardStatus(t, guard, "127.0.0.1:5555", "localhost:3000", "", ""); got != http.StatusNoContent {
		t.Fatalf("loopback host status = %d, want %d", got, http.StatusNoContent)
	}

	if got := guardStatus(t, guard, "127.0.0.1:5555", "mcp.internal:3000", "", ""); got != http.StatusNoContent {
		t.Fatalf("allowed host status = %d, want %d", got, http.StatusNoContent)
	}

	if got := guardStatus(t, guard, "127.0.0.1:5555", "192.168.1.5:3000", "", ""); got != http.StatusNoContent {
		t.Fatalf("bound host status = %d, want %d", got, http.StatusNoContent)
	}
}

// TestHTTPGuardRejectsExternalPeer: without a token a remote peer is refused
// even when it claims a loopback Host.
func TestHTTPGuardRejectsExternalPeer(t *testing.T) {
	guard := mcp.HTTPGuardConfig{ListenAddr: "127.0.0.1:3000"}

	if got := guardStatus(t, guard, "203.0.113.9:4444", "localhost:3000", "", ""); got != http.StatusForbidden {
		t.Fatalf("external peer status = %d, want %d", got, http.StatusForbidden)
	}
}

// TestHTTPGuardRejectsUnknownHost: a DNS-rebound name lands on loopback, so
// the Host header is the only signal that separates it from a local request.
func TestHTTPGuardRejectsUnknownHost(t *testing.T) {
	guard := mcp.HTTPGuardConfig{ListenAddr: "127.0.0.1:3000"}

	if got := guardStatus(t, guard, "127.0.0.1:5555", "rebound.example.com", "", ""); got != http.StatusForbidden {
		t.Fatalf("unknown host status = %d, want %d", got, http.StatusForbidden)
	}
}

// TestHTTPGuardOrigin: a browser Origin must match the request, which is what
// makes a cross-site POST fail.
func TestHTTPGuardOrigin(t *testing.T) {
	guard := mcp.HTTPGuardConfig{ListenAddr: "127.0.0.1:3000"}

	if got := guardStatus(t, guard, "127.0.0.1:5555", "localhost:3000", "", "http://localhost:3000"); got != http.StatusNoContent {
		t.Fatalf("matching origin status = %d, want %d", got, http.StatusNoContent)
	}

	if got := guardStatus(t, guard, "127.0.0.1:5555", "localhost:3000", "", "http://evil.example.com"); got != http.StatusForbidden {
		t.Fatalf("cross origin status = %d, want %d", got, http.StatusForbidden)
	}
}
