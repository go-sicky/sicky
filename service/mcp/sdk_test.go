package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"go.uber.org/goleak"

	"github.com/go-sicky/sicky/internal/leakcheck"
	"github.com/go-sicky/sicky/metrics"
)

// TestMain installs a goroutine-leak check for the package. It arrived with the
// SDK adapter: a Streamable HTTP session and an SDK client both keep background
// goroutines, and a test that forgets to close one is invisible otherwise.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, leakcheck.Options()...)
}

const (
	sdkTestServerName = "sdk-test-server"
	sdkTestServerVer  = "1.2.3"
	sdkTestSecret     = "postgres://app:s3cr3t@db:5432/app"
	sdkTestImage      = "\x89PNG"
)

// sdkTestHandler exercises every feature the adapter maps: typed tool input,
// text and image tool content, a failing tool, a resource with text and blob
// contents, and a two-message prompt.
type sdkTestHandler struct{}

func (sdkTestHandler) Name() string        { return "sdk-test" }
func (sdkTestHandler) Description() string { return "adapter test handler" }

func (sdkTestHandler) Tools() []Tool {
	return []Tool{
		{
			Name:           "echo",
			Description:    "echo the input back",
			ReadOnlyHint:   true,
			IdempotentHint: true,
			OpenWorldHint:  true,
			InputSchema: InputSchema{
				Type: "object",
				Properties: map[string]Property{
					"text": {Type: "string", Description: "text to echo"},
				},
				Required: []string{"text"},
			},
		},
		{Name: "fail", Description: "always fails"},
		{Name: "link", Description: "returns a resource reference"},
	}
}

func (sdkTestHandler) CallTool(name string, args map[string]any) (*ToolsCallResult, error) {
	switch name {
	case "echo":
		text, _ := args["text"].(string)

		return &ToolsCallResult{Content: []ContentBlock{
			{Type: ContentTypeText, Text: text},
			{
				Type:     ContentTypeImage,
				MimeType: "image/png",
				Data:     base64.StdEncoding.EncodeToString([]byte(sdkTestImage)),
			},
		}}, nil

	case "fail":
		// Carries backend detail, the way a real tool error does.
		return nil, errors.New("query failed: dsn=" + sdkTestSecret)

	case "link":
		return &ToolsCallResult{Content: []ContentBlock{
			{Type: ContentTypeResource, URI: "mem://greeting", MimeType: "text/plain"},
		}}, nil
	}

	return nil, errors.New("unknown tool " + name)
}

func (sdkTestHandler) Resources() []Resource {
	return []Resource{{
		URI:         "mem://greeting",
		Name:        "greeting",
		Description: "a greeting",
		MimeType:    "text/plain",
	}}
}

func (sdkTestHandler) ReadResource(uri string) (*ResourcesReadResult, error) {
	return &ResourcesReadResult{Contents: []ResourceContent{
		{URI: uri, MimeType: "text/plain", Text: "hello"},
		{
			URI:      uri,
			MimeType: "application/octet-stream",
			Blob:     base64.StdEncoding.EncodeToString([]byte{0x00, 0x01, 0xff}),
		},
	}}, nil
}

func (sdkTestHandler) Prompts() []Prompt {
	return []Prompt{{
		Name:        "greet",
		Description: "greeting prompt",
		Arguments:   []PromptArgument{{Name: "name", Description: "who to greet", Required: true}},
	}}
}

func (sdkTestHandler) GetPrompt(name string, args map[string]string) (*PromptsGetResult, error) {
	return &PromptsGetResult{
		Description: "greeting",
		Messages: []PromptMessage{
			{Role: RoleUser, Content: PromptContent{Type: ContentTypeText, Text: "hi " + args["name"]}},
			{Role: RoleAssistant, Content: PromptContent{Type: ContentTypeText, Text: "hello"}},
		},
	}, nil
}

// newSDKTestServer builds the server under test.
func newSDKTestServer(t *testing.T) *SDKServer {
	t.Helper()

	srv := NewSDKServer(ImplementationInfo{Name: sdkTestServerName, Version: sdkTestServerVer})
	srv.Handle(sdkTestHandler{})

	return srv
}

// connectSDKInMemory connects an official SDK client to srv over the SDK's
// in-memory transport pair. The server side is connected first: the client
// initializes the session during Connect, so the peer must already listen.
func connectSDKInMemory(t *testing.T, ctx context.Context, srv *SDKServer) *sdkmcp.ClientSession {
	t.Helper()

	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()

	ss, err := srv.Server().Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("connect server: %v", err)
	}

	t.Cleanup(func() { _ = ss.Close() })

	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "sdk-test-client", Version: "0.0.1"}, nil)

	cs, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect client: %v", err)
	}

	t.Cleanup(func() { _ = cs.Close() })

	return cs
}

// TestSDKServerInMemory drives the full request surface through an official
// SDK client: initialize, tools/list, tools/call, resources/read and
// prompts/get.
func TestSDKServerInMemory(t *testing.T) {
	ctx := context.Background()
	srv := newSDKTestServer(t)
	cs := connectSDKInMemory(t, ctx, srv)

	init := cs.InitializeResult()
	if init == nil {
		t.Fatal("initialize result is nil")
	}

	if got := init.ServerInfo.Name; got != sdkTestServerName {
		t.Fatalf("server name = %q, want %q", got, sdkTestServerName)
	}

	if got := init.ServerInfo.Version; got != sdkTestServerVer {
		t.Fatalf("server version = %q, want %q", got, sdkTestServerVer)
	}

	caps := init.Capabilities
	if caps == nil || caps.Tools == nil || caps.Resources == nil || caps.Prompts == nil {
		t.Fatalf("capabilities = %+v, want tools, resources and prompts", caps)
	}

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}

	names := make([]string, 0, len(tools.Tools))
	var echo *sdkmcp.Tool
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)

		if tool.Name == "echo" {
			echo = tool
		}
	}

	if !slices.Equal(names, []string{"echo", "fail", "link"}) {
		t.Fatalf("tools = %v, want [echo fail link]", names)
	}

	if echo.Description != "echo the input back" {
		t.Fatalf("echo description = %q", echo.Description)
	}

	schema, ok := echo.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("input schema type = %T, want map[string]any", echo.InputSchema)
	}

	if schema["type"] != "object" {
		t.Fatalf("input schema type = %v, want object", schema["type"])
	}

	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("input schema properties = %T, want map[string]any", schema["properties"])
	}

	textProperty, ok := properties["text"].(map[string]any)
	if !ok || textProperty["type"] != "string" || textProperty["description"] != "text to echo" {
		t.Fatalf("input schema property text = %+v", properties["text"])
	}

	required, ok := schema["required"].([]any)
	if !ok || len(required) != 1 || required[0] != "text" {
		t.Fatalf("input schema required = %+v, want [text]", schema["required"])
	}

	// Hint mapping: a true hint is forwarded, an absent one stays absent so the
	// client keeps the protocol default.
	if echo.Annotations == nil {
		t.Fatal("echo annotations = nil, want the tool hints")
	}

	if !echo.Annotations.ReadOnlyHint || !echo.Annotations.IdempotentHint {
		t.Fatalf("echo annotations = %+v, want readOnly and idempotent", echo.Annotations)
	}

	if echo.Annotations.DestructiveHint != nil {
		t.Fatalf("destructive hint = %v, want it unset (false means not specified)", *echo.Annotations.DestructiveHint)
	}

	if echo.Annotations.OpenWorldHint == nil || !*echo.Annotations.OpenWorldHint {
		t.Fatalf("openWorld hint = %v, want true", echo.Annotations.OpenWorldHint)
	}

	result, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "ping"}})
	if err != nil {
		t.Fatalf("tools/call echo: %v", err)
	}

	if result.IsError {
		t.Fatal("echo result is an error")
	}

	if len(result.Content) != 2 {
		t.Fatalf("echo content blocks = %d, want 2", len(result.Content))
	}

	text, ok := result.Content[0].(*sdkmcp.TextContent)
	if !ok || text.Text != "ping" {
		t.Fatalf("echo content[0] = %#v, want text ping", result.Content[0])
	}

	image, ok := result.Content[1].(*sdkmcp.ImageContent)
	if !ok {
		t.Fatalf("echo content[1] = %T, want *ImageContent", result.Content[1])
	}

	if image.MIMEType != "image/png" || !bytes.Equal(image.Data, []byte(sdkTestImage)) {
		t.Fatalf("echo image = mime %q data %v", image.MIMEType, image.Data)
	}

	link, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "link"})
	if err != nil {
		t.Fatalf("tools/call link: %v", err)
	}

	resourceLink, ok := link.Content[0].(*sdkmcp.ResourceLink)
	if !ok {
		t.Fatalf("link content[0] = %T, want *ResourceLink", link.Content[0])
	}

	if resourceLink.URI != "mem://greeting" || resourceLink.MIMEType != "text/plain" {
		t.Fatalf("link = %+v", resourceLink)
	}

	// A handler error must not leak its text: the client sees a protocol error
	// carrying the generic message.
	_, err = cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "fail"})
	if err == nil {
		t.Fatal("tools/call fail returned no error")
	}

	if strings.Contains(err.Error(), sdkTestSecret) {
		t.Fatalf("handler detail leaked to the client: %v", err)
	}

	if !strings.Contains(err.Error(), "internal error") {
		t.Fatalf("error = %v, want the generic %q message", err, "internal error")
	}

	// Arguments that are not a JSON object are rejected before the handler.
	_, err = cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "echo", Arguments: []any{"not", "an", "object"}})
	if err == nil || !strings.Contains(err.Error(), "invalid params") {
		t.Fatalf("non-object arguments error = %v, want invalid params", err)
	}

	resources, err := cs.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("resources/list: %v", err)
	}

	if len(resources.Resources) != 1 {
		t.Fatalf("resources = %d, want 1", len(resources.Resources))
	}

	if got := resources.Resources[0]; got.URI != "mem://greeting" || got.Name != "greeting" || got.MIMEType != "text/plain" {
		t.Fatalf("resource = %+v", got)
	}

	read, err := cs.ReadResource(ctx, &sdkmcp.ReadResourceParams{URI: "mem://greeting"})
	if err != nil {
		t.Fatalf("resources/read: %v", err)
	}

	if len(read.Contents) != 2 {
		t.Fatalf("resource contents = %d, want 2", len(read.Contents))
	}

	if read.Contents[0].Text != "hello" || read.Contents[0].MIMEType != "text/plain" {
		t.Fatalf("resource text content = %+v", read.Contents[0])
	}

	if !bytes.Equal(read.Contents[1].Blob, []byte{0x00, 0x01, 0xff}) {
		t.Fatalf("resource blob = %v, want the decoded bytes", read.Contents[1].Blob)
	}

	prompts, err := cs.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatalf("prompts/list: %v", err)
	}

	if len(prompts.Prompts) != 1 || prompts.Prompts[0].Name != "greet" {
		t.Fatalf("prompts = %+v", prompts.Prompts)
	}

	if len(prompts.Prompts[0].Arguments) != 1 || !prompts.Prompts[0].Arguments[0].Required {
		t.Fatalf("prompt arguments = %+v", prompts.Prompts[0].Arguments)
	}

	prompt, err := cs.GetPrompt(ctx, &sdkmcp.GetPromptParams{
		Name:      "greet",
		Arguments: map[string]string{"name": "ada"},
	})
	if err != nil {
		t.Fatalf("prompts/get: %v", err)
	}

	if prompt.Description != "greeting" || len(prompt.Messages) != 2 {
		t.Fatalf("prompt = %+v", prompt)
	}

	if prompt.Messages[0].Role != sdkmcp.Role(RoleUser) || prompt.Messages[1].Role != sdkmcp.Role(RoleAssistant) {
		t.Fatalf("prompt roles = %q, %q", prompt.Messages[0].Role, prompt.Messages[1].Role)
	}

	message, ok := prompt.Messages[0].Content.(*sdkmcp.TextContent)
	if !ok || message.Text != "hi ada" {
		t.Fatalf("prompt message = %#v, want text hi ada", prompt.Messages[0].Content)
	}
}

// TestSDKServerExplicitCapabilities: an explicit capability set is advertised
// verbatim, including the absence of the SDK's default logging capability.
func TestSDKServerExplicitCapabilities(t *testing.T) {
	ctx := context.Background()
	srv := NewSDKServer(
		ImplementationInfo{Name: "caps"},
		ServerCapabilities{Tools: &ToolsCapability{ListChanged: true}},
	)

	cs := connectSDKInMemory(t, ctx, srv)
	caps := cs.InitializeResult().Capabilities
	if caps == nil || caps.Tools == nil || !caps.Tools.ListChanged {
		t.Fatalf("tools capability = %+v, want listChanged", caps)
	}

	if caps.Resources != nil || caps.Prompts != nil {
		t.Fatalf("capabilities = %+v, want tools only", caps)
	}

	if caps.Logging != nil {
		t.Fatalf("logging capability = %+v, want none: explicit capabilities override the SDK default", caps.Logging)
	}
}

// TestSDKServerHandlers: registration is nil-safe and Handlers returns a copy.
func TestSDKServerHandlers(t *testing.T) {
	srv := NewSDKServer(ImplementationInfo{Name: "handlers"})
	srv.Handle(nil, sdkTestHandler{})

	handlers := srv.Handlers()
	if len(handlers) != 1 {
		t.Fatalf("handlers = %d, want 1 (nil skipped)", len(handlers))
	}

	handlers[0] = nil
	if srv.Handlers()[0] == nil {
		t.Fatal("Handlers returned the live slice")
	}
}

// TestSDKServerStreamableHTTP mounts the SDK handler on an httptest server and
// drives it with the official streamable client.
func TestSDKServerStreamableHTTP(t *testing.T) {
	ctx := context.Background()
	srv := newSDKTestServer(t)

	httpServer := httptest.NewServer(srv.StreamableHTTPHandler())
	// Cleanups run last-registered-first: the client session below closes the
	// standalone SSE stream, so httptest's Close does not wait on it.
	t.Cleanup(httpServer.Close)

	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "sdk-http-client", Version: "0.0.1"}, nil)

	cs, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{Endpoint: httpServer.URL}, nil)
	if err != nil {
		t.Fatalf("connect streamable http: %v", err)
	}

	t.Cleanup(func() { _ = cs.Close() })

	if got := cs.InitializeResult().ServerInfo.Name; got != sdkTestServerName {
		t.Fatalf("server name = %q, want %q", got, sdkTestServerName)
	}

	result, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "over http"}})
	if err != nil {
		t.Fatalf("tools/call over streamable http: %v", err)
	}

	text, ok := result.Content[0].(*sdkmcp.TextContent)
	if !ok || text.Text != "over http" {
		t.Fatalf("content[0] = %#v, want text over http", result.Content[0])
	}

	read, err := cs.ReadResource(ctx, &sdkmcp.ReadResourceParams{URI: "mem://greeting"})
	if err != nil {
		t.Fatalf("resources/read over streamable http: %v", err)
	}

	if len(read.Contents) != 2 || read.Contents[0].Text != "hello" {
		t.Fatalf("resource contents = %+v", read.Contents)
	}
}

// TestSDKServerServeHTTPShutdown: ServeStreamableHTTP binds first (an unusable
// address fails immediately) and a canceled context drains the server and is
// returned to the caller. Port 0 is bound here so the test learns the address
// without racing another process for a fixed port.
func TestSDKServerServeHTTPShutdown(t *testing.T) {
	srv := newSDKTestServer(t)

	if err := srv.ServeStreamableHTTP(context.Background(), "127.0.0.1:-1"); err == nil {
		t.Fatal("ServeStreamableHTTP accepted an unusable address")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)

	go func() {
		errc <- srv.serveHTTP(ctx, ln)
	}()

	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "sdk-http-client", Version: "0.0.1"}, nil)

	cs, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{Endpoint: "http://" + ln.Addr().String()}, nil)
	if err != nil {
		cancel()

		t.Fatalf("connect: %v", err)
	}

	result, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "shutdown"}})
	if err != nil {
		cancel()

		t.Fatalf("tools/call: %v", err)
	}

	if text, ok := result.Content[0].(*sdkmcp.TextContent); !ok || text.Text != "shutdown" {
		t.Fatalf("content[0] = %#v", result.Content[0])
	}

	// Close the client before canceling: the server drains active requests,
	// and the standalone SSE stream is one of them.
	_ = cs.Close()
	cancel()

	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("serveHTTP = %v, want context.Canceled", err)
		}

	case <-time.After(15 * time.Second):
		t.Fatal("serveHTTP did not return after cancellation")
	}
}

// sdkUnsafeHandler exposes a tool schema and a resource URI that the SDK's
// registration helpers would panic on if the adapter passed them through.
type sdkUnsafeHandler struct{}

func (sdkUnsafeHandler) Name() string        { return "unsafe" }
func (sdkUnsafeHandler) Description() string { return "invalid registrations" }

func (sdkUnsafeHandler) Tools() []Tool {
	return []Tool{{Name: "array-tool", InputSchema: InputSchema{Type: "array"}}}
}

func (sdkUnsafeHandler) CallTool(string, map[string]any) (*ToolsCallResult, error) {
	return &ToolsCallResult{Content: []ContentBlock{{Type: ContentTypeText, Text: "array"}}}, nil
}

func (sdkUnsafeHandler) Resources() []Resource {
	return []Resource{
		{URI: "mem://bad\x7f", Name: "bad"},
		{URI: "mem://good", Name: "good"},
	}
}

func (sdkUnsafeHandler) ReadResource(uri string) (*ResourcesReadResult, error) {
	return &ResourcesReadResult{Contents: []ResourceContent{{URI: uri, Text: "ok"}}}, nil
}

func (sdkUnsafeHandler) Prompts() []Prompt { return nil }

func (sdkUnsafeHandler) GetPrompt(string, map[string]string) (*PromptsGetResult, error) {
	return nil, errors.New("no prompts")
}

// TestSDKServerRegistrationSafety: AddTool panics on a non-object schema and
// AddResource panics on an unparsable URI, so a handler bug must be contained
// by the adapter rather than taking the process down.
func TestSDKServerRegistrationSafety(t *testing.T) {
	ctx := context.Background()
	srv := NewSDKServer(ImplementationInfo{Name: "unsafe"})
	srv.Handle(sdkUnsafeHandler{})

	cs := connectSDKInMemory(t, ctx, srv)

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}

	if len(tools.Tools) != 1 || tools.Tools[0].Name != "array-tool" {
		t.Fatalf("tools = %+v, want the array-tool", tools.Tools)
	}

	schema, ok := tools.Tools[0].InputSchema.(map[string]any)
	if !ok || schema["type"] != "object" {
		t.Fatalf("coerced schema = %#v, want an object root", tools.Tools[0].InputSchema)
	}

	resources, err := cs.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("resources/list: %v", err)
	}

	if len(resources.Resources) != 1 || resources.Resources[0].URI != "mem://good" {
		t.Fatalf("resources = %+v, want only mem://good", resources.Resources)
	}
}

// sdkPanicHandler panics from CallTool, for the panic outcome of the metric.
type sdkPanicHandler struct{ sdkTestHandler }

func (sdkPanicHandler) CallTool(string, map[string]any) (*ToolsCallResult, error) {
	panic("tool exploded")
}

// TestSDKServerToolMetrics pins the outcome labels and the re-raise contract:
// success and handler error are counted, and a panic is counted before it is
// allowed to propagate.
func TestSDKServerToolMetrics(t *testing.T) {
	srv := NewSDKServer(ImplementationInfo{Name: "metrics"})
	h := sdkTestHandler{}
	ctx := context.Background()

	okCalls := func() float64 {
		return testutil.ToFloat64(metrics.MCPToolCallsTotal.WithLabelValues("echo", "ok"))
	}

	before := okCalls()
	if _, err := srv.callTool(ctx, h, "echo", map[string]any{"text": "hi"}); err != nil {
		t.Fatalf("callTool echo: %v", err)
	}

	if got := okCalls(); got != before+1 {
		t.Fatalf("echo ok counter = %v, want %v (observation missing)", got, before+1)
	}

	errCalls := func() float64 {
		return testutil.ToFloat64(metrics.MCPToolCallsTotal.WithLabelValues("fail", "error"))
	}

	before = errCalls()
	if _, err := srv.callTool(ctx, h, "fail", nil); err == nil {
		t.Fatal("callTool fail returned no error")
	}

	if got := errCalls(); got != before+1 {
		t.Fatalf("fail error counter = %v, want %v (observation missing)", got, before+1)
	}

	panicCalls := func() float64 {
		return testutil.ToFloat64(metrics.MCPToolCallsTotal.WithLabelValues("boom", "panic"))
	}

	before = panicCalls()

	func() {
		defer func() {
			if rec := recover(); rec == nil {
				t.Fatal("callTool swallowed a handler panic")
			}
		}()

		_, _ = srv.callTool(ctx, sdkPanicHandler{}, "boom", nil)
	}()

	if got := panicCalls(); got != before+1 {
		t.Fatalf("boom panic counter = %v, want %v (observation missing)", got, before+1)
	}
}
