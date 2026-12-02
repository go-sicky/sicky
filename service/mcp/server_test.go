package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/go-sicky/sicky/service/mcp/protocol"
)

// failingHandler fails every call with an error that carries internal
// detail, the way a real tool would.
type failingHandler struct{}

func (failingHandler) Name() string        { return "failing" }
func (failingHandler) Description() string { return "test handler" }

func (failingHandler) Tools() []protocol.Tool {
	return []protocol.Tool{{Name: "boom", Description: "always fails"}}
}

func (failingHandler) CallTool(string, map[string]any) (*protocol.ToolsCallResult, error) {
	return nil, errors.New("query failed: dsn=postgres://app:s3cr3t@db:5432/app")
}

func (failingHandler) Resources() []protocol.Resource {
	return []protocol.Resource{{URI: "secret://x", Name: "x"}}
}

func (failingHandler) ReadResource(string) (*protocol.ResourcesReadResult, error) {
	return nil, errors.New("read failed: /etc/shadow is not a resource")
}

func (failingHandler) Prompts() []protocol.Prompt {
	return []protocol.Prompt{{Name: "p"}}
}

func (failingHandler) GetPrompt(string, map[string]string) (*protocol.PromptsGetResult, error) {
	return nil, errors.New("prompt failed: credential=abc123")
}

func newTestServer() *MCPServer {
	return NewMCPServer(
		protocol.ImplementationInfo{Name: "test", Version: "1.0.0"},
		protocol.ServerCapabilities{},
	)
}

func parseRequest(t *testing.T, raw string) *protocol.Request {
	t.Helper()

	req, err := protocol.ParseRequest([]byte(raw))
	if err != nil {
		t.Fatalf("parse request: %v", err)
	}

	return req
}

// TestDispatchRequiresInitialize: without the handshake every API method
// would be served to a stream that never introduced itself.
func TestDispatchRequiresInitialize(t *testing.T) {
	s := newTestServer()
	ctx := context.Background()

	resp := s.dispatchRequest(ctx, parseRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if resp == nil || resp.Error == nil || resp.Error.Code != protocol.ErrCodeInvalidRequest {
		t.Fatalf("tools/list before initialize = %+v, want ErrCodeInvalidRequest", resp)
	}

	// Ping is allowed before the handshake (liveness check).
	resp = s.dispatchRequest(ctx, parseRequest(t, `{"jsonrpc":"2.0","id":2,"method":"ping"}`))
	if resp == nil || resp.Error != nil {
		t.Fatalf("ping before initialize = %+v, want success", resp)
	}

	// Run the handshake.
	resp = s.dispatchRequest(ctx, parseRequest(t, `{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`))
	if resp == nil || resp.Error != nil {
		t.Fatalf("initialize = %+v, want success", resp)
	}

	s.dispatchNotification(ctx, &protocol.Notification{Method: protocol.MethodInitialized})
	if !s.isInitialized() {
		t.Fatal("initialized notification must open the gate")
	}

	resp = s.dispatchRequest(ctx, parseRequest(t, `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`))
	if resp == nil || resp.Error != nil {
		t.Fatalf("tools/list after initialize = %+v, want success", resp)
	}
}

// TestHandlerErrorsAreMasked: tool errors used to reach the client
// verbatim (`err.Error()`), handing over DSNs, paths and credentials.
func TestHandlerErrorsAreMasked(t *testing.T) {
	s := newTestServer()
	s.Handle(failingHandler{})
	ctx := context.Background()

	// Handshake first so the gate is open.
	_ = s.dispatchRequest(ctx, parseRequest(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`))
	s.dispatchNotification(ctx, &protocol.Notification{Method: protocol.MethodInitialized})

	secrets := []string{"s3cr3t", "postgres", "/etc/shadow", "abc123"}
	calls := []string{
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"boom","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"secret://x"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"prompts/get","params":{"name":"p"}}`,
	}

	for _, call := range calls {
		resp := s.dispatchRequest(ctx, parseRequest(t, call))
		if resp == nil || resp.Error == nil || resp.Error.Code != protocol.ErrCodeInternalError {
			t.Fatalf("%s = %+v, want an internal error", call, resp)
		}

		for _, secret := range secrets {
			if strings.Contains(resp.Error.Message, secret) {
				t.Errorf("%s leaked %q: %q", call, secret, resp.Error.Message)
			}
		}

		if resp.Error.Message != "internal error" {
			t.Errorf("%s message = %q, want the generic text", call, resp.Error.Message)
		}
	}
}

// panicHandler panics inside CallTool. Before the fix the recover in
// safelyHandleMessage logged and returned, so the request id was never
// answered and the client waited forever.
type panicHandler struct{}

func (panicHandler) Name() string        { return "panicking" }
func (panicHandler) Description() string { return "test handler" }

func (panicHandler) Tools() []protocol.Tool {
	return []protocol.Tool{{Name: "panic", Description: "always panics"}}
}

func (panicHandler) CallTool(string, map[string]any) (*protocol.ToolsCallResult, error) {
	panic("boom")
}

func (panicHandler) Resources() []protocol.Resource { return nil }

func (panicHandler) ReadResource(string) (*protocol.ResourcesReadResult, error) { return nil, nil }

func (panicHandler) Prompts() []protocol.Prompt { return nil }

func (panicHandler) GetPrompt(string, map[string]string) (*protocol.PromptsGetResult, error) {
	return nil, nil
}

// captureTransport records what the server writes. read blocks until stop
// is closed, modeling a transport with no traffic.
type captureTransport struct {
	writes  chan []byte
	stop    chan struct{}
	started chan struct{}
}

func newCaptureTransport() *captureTransport {
	return &captureTransport{
		writes:  make(chan []byte, 8),
		stop:    make(chan struct{}),
		started: make(chan struct{}),
	}
}

func (c *captureTransport) Start() error {
	close(c.started)

	return nil
}

func (c *captureTransport) Stop() error {
	select {
	case <-c.stop:
	default:
		close(c.stop)
	}

	return nil
}

func (c *captureTransport) Read() ([]byte, error) {
	<-c.stop

	return nil, io.EOF
}

func (c *captureTransport) Write(data []byte) error {
	c.writes <- data

	return nil
}

// TestPanicAnswersTheRequest: a panicking tool must produce exactly one
// internal-error frame carrying the request id.
func TestPanicAnswersTheRequest(t *testing.T) {
	s := newTestServer()
	s.Handle(panicHandler{})
	trans := newCaptureTransport()
	s.transport = trans

	// Open the handshake gate directly: this test is about the panic path,
	// not about initialize.
	s.mu.Lock()
	s.initialized = true
	s.mu.Unlock()

	s.safelyHandleMessage(context.Background(), []byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"panic","arguments":{}}}`))

	select {
	case raw := <-trans.writes:
		var parsed protocol.Response
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatalf("parse response %s: %v", raw, err)
		}

		if parsed.ID == nil || parsed.ID.String() != "7" {
			t.Fatalf("response id = %v, want 7 (raw %s)", parsed.ID, raw)
		}

		if parsed.Error == nil || parsed.Error.Code != protocol.ErrCodeInternalError {
			t.Fatalf("response = %+v, want an internal error", parsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a panicking handler produced no response")
	}
}

// TestServeStopsOnContextCancel: Read blocks, so the old ctx.Done() poll
// before it never observed cancellation and Serve never returned.
func TestServeStopsOnContextCancel(t *testing.T) {
	s := newTestServer()
	trans := newCaptureTransport()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() {
		done <- s.Serve(ctx, trans)
	}()

	// Give Serve time to reach the blocking Read.
	select {
	case <-trans.started:
	case <-time.After(2 * time.Second):
		t.Fatal("Serve never started the transport")
	}

	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Serve returned %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after context cancellation")
	}
}
