package protocol

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAuthorizeRequestRules(t *testing.T) {
	tr := NewHTTPTransport(":3000")

	newReq := func(remote, host, origin, auth string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp/message", http.NoBody)
		r.RemoteAddr = remote
		r.Host = host
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}

		return r
	}

	// No token: loopback + loopback Host + no foreign Origin.
	if code, _ := tr.authorizeRequest(newReq("127.0.0.1:40000", "localhost:3000", "", "")); code != http.StatusOK {
		t.Fatalf("loopback request = %d, want 200", code)
	}

	// Remote peer without a token: refused.
	if code, _ := tr.authorizeRequest(newReq("192.168.1.9:40000", "localhost:3000", "", "")); code != http.StatusForbidden {
		t.Fatalf("remote request = %d, want 403", code)
	}

	// DNS rebinding: still loopback, but the Host is the attacker's
	// domain - the only signal left that distinguishes the two.
	if code, _ := tr.authorizeRequest(newReq("127.0.0.1:40000", "evil.example:3000", "", "")); code != http.StatusForbidden {
		t.Fatalf("rebound host = %d, want 403", code)
	}

	// Cross-site browser request: refused even on loopback.
	if code, _ := tr.authorizeRequest(newReq("127.0.0.1:40000", "localhost:3000", "http://evil.example", "")); code != http.StatusForbidden {
		t.Fatalf("cross-site origin = %d, want 403", code)
	}

	// Same-origin browser request is fine.
	if code, _ := tr.authorizeRequest(newReq("127.0.0.1:40000", "localhost:3000", "http://localhost:3000", "")); code != http.StatusOK {
		t.Fatalf("same-origin = %d, want 200", code)
	}

	// With a token the remote peer is accepted, wrong token is not.
	tr.AuthToken = "s3cr3t"
	if code, _ := tr.authorizeRequest(newReq("192.168.1.9:40000", "api.internal:3000", "", "Bearer s3cr3t")); code != http.StatusOK {
		t.Fatalf("remote with token = %d, want 200", code)
	}

	if code, _ := tr.authorizeRequest(newReq("192.168.1.9:40000", "api.internal:3000", "", "Bearer wrong")); code != http.StatusUnauthorized {
		t.Fatalf("wrong token = %d, want 401", code)
	}
}

// TestHTTPTransportSessionIsolation: responses must reach only the
// client whose message is being processed - a shared buffer let any
// connected SSE stream read (and drain) another client's answers.
func TestHTTPTransportSessionIsolation(t *testing.T) {
	tr := NewHTTPTransport("127.0.0.1:0")
	if err := tr.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	defer func() {
		if err := tr.Stop(); err != nil {
			t.Errorf("stop: %v", err)
		}
	}()

	base := "http://" + tr.ln.Addr().String()
	// A dedicated transport, not http.DefaultTransport: the default one's
	// idle-connection pool is process-global, so every pooled connection
	// outlives this test with its readLoop and writeLoop still parked. Under
	// load that is the difference between a clean run and a goleak report
	// naming net/http internals, and it depends on how long Shutdown happens
	// to take.
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}

	defer client.CloseIdleConnections()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Client A opens the stream and learns its session.
	sseA, sessionA := openSSE(t, client, ctx, base)
	defer func() {
		_ = sseA.Close()
	}()

	if sessionA == "" {
		t.Fatal("endpoint event did not announce a session")
	}

	// Client B connects too: it must get its own session.
	sseB, sessionB := openSSE(t, client, ctx, base)
	defer func() {
		_ = sseB.Close()
	}()

	if sessionB == "" || sessionB == sessionA {
		t.Fatalf("sessions must be distinct: %q vs %q", sessionA, sessionB)
	}

	// A message without a session cannot be delivered anywhere.
	resp, err := client.Post(base+"/mcp/message", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		t.Fatalf("post without session: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("post without session = %d, want 409", resp.StatusCode)
	}

	// A posts a message; the server answers it.
	post(t, client, base, sessionA, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, http.StatusAccepted)

	msg, err := tr.Read()
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	if !strings.Contains(string(msg), `"method":"ping"`) {
		t.Fatalf("read message = %q", msg)
	}

	if err := tr.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`)); err != nil {
		t.Fatalf("write: %v", err)
	}

	// Only A's stream carries the response.
	if line := readLine(t, ctx, sseA); !strings.Contains(line, `"id":1`) {
		t.Fatalf("stream A got %q, want the response", line)
	}

	if line := peekLine(t, sseB); strings.Contains(line, `"id":1`) {
		t.Fatalf("stream B received another client's response: %q", line)
	}
}

func TestHTTPTransportRejectsOversizedMessage(t *testing.T) {
	tr := NewHTTPTransport("127.0.0.1:0")
	tr.messages = make(chan inbound, 1)
	tr.done = make(chan struct{})
	tr.sessions["s"] = &sseSession{out: make(chan []byte, 1)}

	body := strings.Repeat("a", maxMessageBytes+1024)
	req := httptest.NewRequest(http.MethodPost, "http://localhost/mcp/message?session=s", strings.NewReader(body))
	w := httptest.NewRecorder()

	tr.handleMessage(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("oversized message = %d, want 400", w.Code)
	}

	if len(tr.messages) != 0 {
		t.Fatal("oversized message reached the server loop")
	}
}

func TestHTTPTransportStopWakesReader(t *testing.T) {
	tr := NewHTTPTransport("127.0.0.1:0")

	read := make(chan error, 1)
	go func() {
		_, err := tr.Read()
		read <- err
	}()

	if err := tr.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}

	select {
	case err := <-read:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("Read after Stop = %v, want io.EOF", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read did not wake up on Stop")
	}
}

// openSSE opens a stream and returns its body plus the announced session.
func openSSE(t *testing.T, client *http.Client, ctx context.Context, base string) (body io.ReadCloser, session string) {
	t.Helper()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/mcp", http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("sse connect: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		t.Fatalf("sse status = %d", resp.StatusCode)
	}

	reader := bufio.NewReader(resp.Body)
	event := readLine(t, ctx, reader)
	data := readLine(t, ctx, reader)
	if !strings.Contains(event, "event: endpoint") {
		_ = resp.Body.Close()
		t.Fatalf("first event = %q, want the endpoint event", event)
	}

	sid := strings.TrimPrefix(strings.TrimSpace(data), "data: ")
	if idx := strings.Index(sid, "session="); idx >= 0 {
		sid = sid[idx+len("session="):]
	}

	return resp.Body, sid
}

func post(t *testing.T, client *http.Client, base, session, payload string, want int) {
	t.Helper()

	url := base + "/mcp/message?session=" + session
	resp, err := client.Post(url, "application/json", strings.NewReader(payload))
	if err != nil {
		t.Fatalf("post: %v", err)
	}

	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != want {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("post = %d (want %d): %s", resp.StatusCode, want, body)
	}
}

// readLine reads one line, honoring the context deadline.
func readLine(t *testing.T, ctx context.Context, r io.Reader) string {
	t.Helper()

	type result struct {
		line string
		err  error
	}

	ch := make(chan result, 1)
	reader := bufio.NewReader(r)
	go func() {
		line, err := reader.ReadString('\n')
		ch <- result{line: line, err: err}
	}()

	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("read line: %v", res.err)
		}

		return res.line
	case <-ctx.Done():
		t.Fatalf("read line: %v", ctx.Err())
	}

	return ""
}

// peekLine reports the next line without blocking on a slow stream.
func peekLine(t *testing.T, r io.Reader) string {
	t.Helper()

	type result struct {
		line string
		err  error
	}

	ch := make(chan result, 1)
	reader := bufio.NewReader(r)
	go func() {
		line, err := reader.ReadString('\n')
		ch <- result{line: line, err: err}
	}()

	select {
	case res := <-ch:
		return res.line
	case <-time.After(500 * time.Millisecond):
		return ""
	}
}

// TestHTTPTransportQueuedMessagesKeepTheirSession: the response target
// must travel with the message. A transport-level "current session"
// field is overwritten by the second client as soon as both have posted,
// so the server loop answers A's request on B's stream - a cross-client
// leak of whatever the tool returned, carrying B's JSON-RPC id.
func TestHTTPTransportQueuedMessagesKeepTheirSession(t *testing.T) {
	tr := NewHTTPTransport("127.0.0.1:0")
	if err := tr.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	defer func() {
		if err := tr.Stop(); err != nil {
			t.Errorf("stop: %v", err)
		}
	}()

	base := "http://" + tr.ln.Addr().String()
	// A dedicated transport, not http.DefaultTransport: the default one's
	// idle-connection pool is process-global, so every pooled connection
	// outlives this test with its readLoop and writeLoop still parked. Under
	// load that is the difference between a clean run and a goleak report
	// naming net/http internals, and it depends on how long Shutdown happens
	// to take.
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}

	defer client.CloseIdleConnections()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sseA, sessionA := openSSE(t, client, ctx, base)
	defer func() {
		_ = sseA.Close()
	}()

	sseB, sessionB := openSSE(t, client, ctx, base)
	defer func() {
		_ = sseB.Close()
	}()

	if sessionA == "" || sessionB == "" || sessionA == sessionB {
		t.Fatalf("distinct sessions required: %q vs %q", sessionA, sessionB)
	}

	// Both clients post BEFORE the server loop reads anything. The
	// second post is the one that used to clobber the target.
	post(t, client, base, sessionA, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, http.StatusAccepted)
	post(t, client, base, sessionB, `{"jsonrpc":"2.0","id":2,"method":"ping"}`, http.StatusAccepted)

	// A's message is dequeued first; its answer belongs on A's stream.
	msg, err := tr.Read()
	if err != nil {
		t.Fatalf("read A: %v", err)
	}

	if !strings.Contains(string(msg), `"id":1`) {
		t.Fatalf("first dequeued message = %q, want A's (id 1)", msg)
	}

	if err := tr.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"secret":"A-only"}}`)); err != nil {
		t.Fatalf("write A: %v", err)
	}

	// A must get its own answer. peekLine (not readLine) so a failure
	// reports "A received nothing" instead of blocking on the deadline.
	// Note peekLine abandons its reader goroutine, so a stream that is
	// peeked must never be read again - that is why B is read below
	// only once, at the end.
	if line := peekLine(t, sseA); !strings.Contains(line, `"secret":"A-only"`) {
		t.Fatalf("A's stream got %q, want A's own response", line)
	}

	// B's message still routes to B.
	msg, err = tr.Read()
	if err != nil {
		t.Fatalf("read B: %v", err)
	}

	if !strings.Contains(string(msg), `"id":2`) {
		t.Fatalf("second dequeued message = %q, want B's (id 2)", msg)
	}

	if err := tr.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"secret":"B-only"}}`)); err != nil {
		t.Fatalf("write B: %v", err)
	}

	// The leak check: with a shared "current session" the first line
	// here is A's secret, delivered to B.
	line := readLine(t, ctx, sseB)
	if strings.Contains(line, "A-only") {
		t.Fatalf("B's stream received A's response: %q", line)
	}

	if !strings.Contains(line, `"secret":"B-only"`) {
		t.Fatalf("B's stream got %q, want B's own response", line)
	}
}

// TestAuthorizeAcceptsListedHost: a deployment that fronts the transport
// with a reverse proxy lists its name; loopback alone is not enough when
// the Host does not look local.
func TestAuthorizeAcceptsListedHost(t *testing.T) {
	tr := NewHTTPTransport("127.0.0.1:3000")
	tr.AllowedHosts = []string{"api.example.com"}

	newReq := func(host string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp/message", http.NoBody)
		r.RemoteAddr = "127.0.0.1:40000"
		r.Host = host

		return r
	}

	if code, _ := tr.authorizeRequest(newReq("api.example.com:3000")); code != http.StatusOK {
		t.Fatalf("listed host = %d, want 200", code)
	}

	if code, _ := tr.authorizeRequest(newReq("evil.example:3000")); code != http.StatusForbidden {
		t.Fatalf("unlisted host = %d, want 403", code)
	}
}

// deadlineWriter records SetWriteDeadline so a test can prove the SSE
// handler clears the server-wide WriteTimeout.
type deadlineWriter struct {
	http.ResponseWriter
	set chan time.Time
}

func (w *deadlineWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *deadlineWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *deadlineWriter) SetWriteDeadline(t time.Time) error {
	select {
	case w.set <- t:
	default:
	}

	return nil
}

// TestSSEStreamClearsWriteTimeout: http.Server.WriteTimeout is armed once,
// after the response headers. An SSE stream is one long-lived response, so
// leaving the 30s deadline in place tears down every stream mid-session
// while POST /mcp/message keeps answering 202.
func TestSSEStreamClearsWriteTimeout(t *testing.T) {
	tr := NewHTTPTransport("127.0.0.1:0")

	rec := httptest.NewRecorder()
	w := &deadlineWriter{ResponseWriter: rec, set: make(chan time.Time, 1)}
	req := httptest.NewRequest(http.MethodGet, "http://localhost/mcp", http.NoBody)
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)

		tr.handleSSE(w, req.WithContext(ctx))
	}()

	// The handler announces the endpoint, then blocks on the session
	// channel until the request context ends.
	var deadline time.Time

	select {
	case deadline = <-w.set:
	case <-time.After(2 * time.Second):
		t.Fatal("handleSSE never set a write deadline")
	}

	if !deadline.IsZero() {
		t.Fatalf("SSE write deadline = %v, want zero (disabled)", deadline)
	}

	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handleSSE did not return after cancellation")
	}

	if !strings.Contains(rec.Body.String(), "event: endpoint") {
		t.Fatalf("stream preamble missing: %q", rec.Body.String())
	}
}
