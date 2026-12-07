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
 * @file sdk.go
 * @package mcp
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/go-sicky/sicky/auth/jwt"
	"github.com/go-sicky/sicky/logger"
	"github.com/go-sicky/sicky/metrics"
)

const (
	// sdkShutdownTimeout bounds ServeStreamableHTTP's graceful shutdown. An SSE
	// stream lives as long as its session, so a client that never disconnects
	// would otherwise hold Shutdown open indefinitely; after this the server is
	// closed forcibly.
	sdkShutdownTimeout = 10 * time.Second

	// sdkReadHeaderTimeout bounds the request-header phase of the Streamable
	// HTTP server. ReadTimeout and WriteTimeout stay zero on purpose: they bound
	// the whole request, and an SSE stream is one request that lasts as long as
	// the session.
	sdkReadHeaderTimeout = 10 * time.Second

	// sdkIdleTimeout bounds idle keep-alive connections of the Streamable HTTP
	// server.
	sdkIdleTimeout = 60 * time.Second

	// sdkObjectType is the only JSON schema root the SDK accepts for tool
	// input.
	sdkObjectType = "object"

	// JSON-RPC method names used in the adapter's own log records.
	methodToolsCall     = "tools/call"
	methodResourcesRead = "resources/read"
	methodPromptsGet    = "prompts/get"
)

// Tool call outcomes, matching the metrics label set.
const (
	mcpToolResultOK    = "ok"
	mcpToolResultError = "error"
	mcpToolResultPanic = "panic"
)

var (
	// errSDKInternal is the client-visible answer for a failing handler. The
	// cause stays in the server log: handler errors carry backend detail (SQL,
	// paths, credentials).
	errSDKInternal = &jsonrpc.Error{
		Code:    jsonrpc.CodeInternalError,
		Message: "internal error",
	}

	// errSDKInvalidParams answers tool arguments that are not a JSON object.
	errSDKInvalidParams = &jsonrpc.Error{
		Code:    jsonrpc.CodeInvalidParams,
		Message: "invalid params",
	}
)

// Tool access failures. Both answer a tool error result rather than a JSON-RPC
// error: the call itself was well formed, the caller is just not allowed to make
// it, and an MCP client renders the model-facing text either way.
var (
	// ErrToolUnauthorized reports that the tool needs an authenticated caller
	// and the context carries no principal. The client sees "unauthorized".
	ErrToolUnauthorized = errors.New("mcp: unauthorized")

	// ErrToolForbidden reports that the caller is authenticated but lacks a
	// scope the tool requires. The client sees "forbidden".
	ErrToolForbidden = errors.New("mcp: forbidden")
)

// ToolAuthorizer authorizes one tool call. A nil return allows the call; any
// other error denies it without invoking the handler. Denials answer the tool
// error result "forbidden" when the error wraps ErrToolForbidden and
// "unauthorized" otherwise, so a custom authorizer can pick the body by
// returning (or wrapping) the matching sentinel.
type ToolAuthorizer func(ctx context.Context, tool string) error

// SDKServer is an MCP server backed by the official Go SDK
// (github.com/modelcontextprotocol/go-sdk).
//
// The SDK supplies the protocol, the JSON-RPC framing and the transports;
// this type maps Handler features onto the SDK's content model. There is no
// hand-written protocol implementation behind it.
type SDKServer struct {
	server *sdkmcp.Server
	log    logger.GeneralLogger

	// mu guards log and the registration bookkeeping below. The SDK server
	// serializes its own registries; these maps exist to report a name claimed
	// by two handlers, which the SDK would otherwise resolve by silently
	// replacing the first.
	mu         sync.Mutex
	handlers   []Handler
	tools      map[string]string
	resources  map[string]string
	prompts    map[string]string
	authorizer ToolAuthorizer
}

// NewSDKServer creates an SDK-backed MCP server.
//
// The optional capabilities select what the server advertises (only the first
// value is used). With none, it advertises tools, resources and prompts with
// listChanged disabled, which is the historical handshake shape, so a client
// sees the same handshake it always did. In an explicit argument, a nil block
// is not advertised up front: the SDK adds it once a feature of that kind is
// registered, and then with listChanged enabled.
func NewSDKServer(info ImplementationInfo, caps ...ServerCapabilities) *SDKServer {
	return &SDKServer{
		server: sdkmcp.NewServer(
			&sdkmcp.Implementation{
				Name:    info.Name,
				Version: info.Version,
			},
			&sdkmcp.ServerOptions{
				Capabilities: sdkCapabilities(caps...),
			},
		),
		log:       logger.DefaultGeneralLogger,
		tools:     make(map[string]string),
		resources: make(map[string]string),
		prompts:   make(map[string]string),
	}
}

// sdkCapabilities maps the public capability set onto the SDK's.
func sdkCapabilities(caps ...ServerCapabilities) *sdkmcp.ServerCapabilities {
	if len(caps) == 0 {
		return &sdkmcp.ServerCapabilities{
			Tools:     &sdkmcp.ToolCapabilities{},
			Resources: &sdkmcp.ResourceCapabilities{},
			Prompts:   &sdkmcp.PromptCapabilities{},
		}
	}

	out := &sdkmcp.ServerCapabilities{}
	if caps[0].Tools != nil {
		out.Tools = &sdkmcp.ToolCapabilities{ListChanged: caps[0].Tools.ListChanged}
	}

	if caps[0].Resources != nil {
		out.Resources = &sdkmcp.ResourceCapabilities{
			ListChanged: caps[0].Resources.ListChanged,
			Subscribe:   caps[0].Resources.Subscribe,
		}
	}

	if caps[0].Prompts != nil {
		out.Prompts = &sdkmcp.PromptCapabilities{ListChanged: caps[0].Prompts.ListChanged}
	}

	return out
}

// SetLogger sets the logger used for the adapter's own records (handler
// failures, duplicate or skipped registrations). Set it before Handle or
// serving.
//
// The SDK's internal session logging is separate and stays silent: it is fixed
// when the server is constructed and cannot write to stdout, which would corrupt
// a stdio JSON-RPC stream.
func (s *SDKServer) SetLogger(l logger.GeneralLogger) {
	if l == nil {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.log = l
}

// logger returns the current logger under the registration lock.
func (s *SDKServer) logger() logger.GeneralLogger {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.log
}

// SetToolAuthorizer replaces the default scope check. When fn is non-nil it is
// called for every tool call — including tools whose RequiredScopes is empty —
// and the Tool.RequiredScopes check is skipped entirely, so fn owns the whole
// policy. A nil fn restores the default check.
//
// The authorizer sees the request context, not the transport's HTTP request.
// Over stdio there is no principal unless the application supplies one: the
// context passed to ServeStdio is the parent of every tool handler context, so
// jwt.WithPrincipal(ctx, p) there is the seam. Over Streamable HTTP the
// principal HTTPGuardConfig.Guard injects is the one the session was opened
// with.
//
// Set it before serving; a call already in flight keeps the authorizer it
// started with.
func (s *SDKServer) SetToolAuthorizer(fn ToolAuthorizer) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.authorizer = fn
}

// authorizerSnapshot returns the current authorizer under the registration
// lock. The callback runs outside the lock: an authorizer that calls back into
// the server must not deadlock.
func (s *SDKServer) authorizerSnapshot() ToolAuthorizer {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.authorizer
}

// authorizeTool applies the tool access policy. The default rule lets a tool
// with no required scopes through and otherwise requires every scope entry to be
// present on the caller's principal; a missing principal is an authentication
// failure, a missing scope an authorization one.
func (s *SDKServer) authorizeTool(ctx context.Context, tool string, scopes []string) error {
	if fn := s.authorizerSnapshot(); fn != nil {
		return fn(ctx, tool)
	}

	if len(scopes) == 0 {
		return nil
	}

	principal, ok := jwt.PrincipalFromContext(ctx)
	if !ok || principal == nil {
		return ErrToolUnauthorized
	}

	for _, scope := range scopes {
		if !principal.HasScope(scope) {
			// The scope name stays in the log; the client sees "forbidden".
			return fmt.Errorf("%w: %s", ErrToolForbidden, scope)
		}
	}

	return nil
}

// denyTool answers a rejected call with a tool error result. The client learns
// only whether authentication or authorization failed, never which scope was
// missing; the call is counted as an error, never as a success.
func (s *SDKServer) denyTool(ctx context.Context, tool string, start time.Time, err error) *sdkmcp.CallToolResult {
	metrics.ObserveMCPTool(tool, mcpToolResultError, time.Since(start))

	msg := guardMsgUnauthorized
	if errors.Is(err, ErrToolForbidden) {
		msg = guardMsgForbidden
	}

	s.logger().WarnContext(ctx, "mcp sdk tool call denied", "tool", tool, "error", err.Error())

	return &sdkmcp.CallToolResult{
		IsError: true,
		Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: msg}},
	}
}

// Handle registers every tool, resource and prompt exposed by the handlers.
// A later handler replaces an earlier one with the same tool name, resource URI
// or prompt name, and the replacement is logged.
//
// Registration may happen after clients connect; the SDK then notifies them,
// unless the advertised capability disabled listChanged.
func (s *SDKServer) Handle(hdls ...Handler) {
	log := s.logger()

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, h := range hdls {
		if h == nil {
			log.Warn("mcp sdk handler skipped", "reason", "nil handler")

			continue
		}

		s.handlers = append(s.handlers, h)

		for _, tool := range h.Tools() {
			if owner, ok := s.tools[tool.Name]; ok {
				log.Warn("mcp sdk tool replaced", "tool", tool.Name, "previous_handler", owner, "handler", h.Name())
			}

			if tool.InputSchema.Type != "" && tool.InputSchema.Type != sdkObjectType {
				// AddTool panics on a non-object root, and CallTool takes a map,
				// so the schema is coerced rather than taking the process down.
				log.Warn("mcp sdk tool schema coerced", "tool", tool.Name, "type", tool.InputSchema.Type)
			}

			s.tools[tool.Name] = h.Name()
			s.registerTool(h, &tool)
		}

		for _, resource := range h.Resources() {
			// AddResource panics on an unparsable URI, so a handler bug is
			// skipped instead of killing the server.
			if _, err := url.Parse(resource.URI); err != nil {
				log.Warn("mcp sdk resource skipped", "resource", resource.URI, "error", err.Error())

				continue
			}

			if owner, ok := s.resources[resource.URI]; ok {
				log.Warn("mcp sdk resource replaced", "resource", resource.URI, "previous_handler", owner, "handler", h.Name())
			}

			s.resources[resource.URI] = h.Name()
			s.registerResource(h, resource)
		}

		for _, prompt := range h.Prompts() {
			if owner, ok := s.prompts[prompt.Name]; ok {
				log.Warn("mcp sdk prompt replaced", "prompt", prompt.Name, "previous_handler", owner, "handler", h.Name())
			}

			s.prompts[prompt.Name] = h.Name()
			s.registerPrompt(h, prompt)
		}
	}
}

// registerTool binds one tool to its handler. Called with s.mu held; the
// closure runs later, so s.logger() is safe inside it.
func (s *SDKServer) registerTool(h Handler, tool *Tool) {
	name := tool.Name
	// Clone the policy: the caller may reuse its Tool after registration.
	scopes := slices.Clone(tool.RequiredScopes)

	s.server.AddTool(&sdkmcp.Tool{
		Name:        name,
		Description: tool.Description,
		InputSchema: sdkInputSchema(tool.InputSchema),
		Annotations: sdkAnnotations(tool),
	}, func(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		start := time.Now()

		// Authorize before anything else: an unauthenticated caller must not
		// learn whether its arguments were well formed, and the handler must
		// not run.
		if err := s.authorizeTool(ctx, name, scopes); err != nil {
			return s.denyTool(ctx, name, start, err), nil
		}

		args, err := sdkArguments(req)
		if err != nil {
			s.logger().WarnContext(ctx, "mcp sdk tool arguments rejected", "tool", name, "error", err.Error())

			return nil, errSDKInvalidParams
		}

		result, err := s.callTool(ctx, h, name, args)
		if err != nil {
			return nil, err
		}

		return sdkToolResult(result), nil
	})
}

// callTool invokes one tool handler and records its outcome. A handler error
// is masked before it reaches the client; a panic is recorded and re-raised so
// the SDK's own failure handling is unchanged.
func (s *SDKServer) callTool(ctx context.Context, h Handler, name string, args map[string]any) (result *ToolsCallResult, err error) {
	start := time.Now()

	defer func() {
		if rec := recover(); rec != nil {
			metrics.ObserveMCPTool(name, mcpToolResultPanic, time.Since(start))

			panic(rec)
		}
	}()

	result, err = h.CallTool(name, args)
	if err != nil {
		metrics.ObserveMCPTool(name, mcpToolResultError, time.Since(start))
		s.logger().ErrorContext(ctx, "mcp sdk handler failed", "method", methodToolsCall, "tool", name, "error", err.Error())

		return nil, errSDKInternal
	}

	metrics.ObserveMCPTool(name, mcpToolResultOK, time.Since(start))

	return result, nil
}

// sdkAnnotations converts the public hint fields to the SDK's annotation
// object. False means "not specified", so only a true hint is forwarded; the
// SDK's destructiveHint and openWorldHint default to true on the client side,
// which is the conservative reading of an absent hint.
func sdkAnnotations(tool *Tool) *sdkmcp.ToolAnnotations {
	if tool == nil {
		return nil
	}

	if !tool.ReadOnlyHint && !tool.DestructiveHint && !tool.IdempotentHint && !tool.OpenWorldHint {
		return nil
	}

	out := &sdkmcp.ToolAnnotations{
		ReadOnlyHint:   tool.ReadOnlyHint,
		IdempotentHint: tool.IdempotentHint,
	}

	if tool.DestructiveHint {
		out.DestructiveHint = new(true)
	}

	if tool.OpenWorldHint {
		out.OpenWorldHint = new(true)
	}

	return out
}

// sdkInputSchema converts the public input schema to the SDK's schema type. A
// plain map is used rather than *jsonschema.Schema because the adapter
// performs no SDK-side validation: the handler receives the raw arguments.
func sdkInputSchema(schema InputSchema) map[string]any {
	// Handle warns when a handler asked for a different root type; the schema
	// is advertised as an object either way, because AddTool refuses anything
	// else.
	out := map[string]any{"type": sdkObjectType}
	if len(schema.Properties) > 0 {
		properties := make(map[string]any, len(schema.Properties))
		for name, property := range schema.Properties {
			value := make(map[string]any, 2)
			if property.Type != "" {
				value["type"] = property.Type
			}

			if property.Description != "" {
				value["description"] = property.Description
			}

			properties[name] = value
		}

		out["properties"] = properties
	}

	if len(schema.Required) > 0 {
		// Clone: the caller may reuse its Tool after registration.
		out["required"] = slices.Clone(schema.Required)
	}

	return out
}

// sdkArguments unwraps the raw tool arguments. A missing or null arguments
// object yields nil, the same value CallTool receives.
func sdkArguments(req *sdkmcp.CallToolRequest) (map[string]any, error) {
	if req == nil || req.Params == nil || len(req.Params.Arguments) == 0 {
		return nil, nil //nolint:nilnil // absent arguments stay nil
	}

	var args map[string]any
	if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
		return nil, err
	}

	return args, nil
}

// sdkToolResult maps a handler result onto the SDK's content model.
func sdkToolResult(result *ToolsCallResult) *sdkmcp.CallToolResult {
	out := &sdkmcp.CallToolResult{}
	if result == nil {
		return out
	}

	out.IsError = result.IsError
	out.Content = make([]sdkmcp.Content, 0, len(result.Content))

	for _, block := range result.Content {
		out.Content = append(out.Content, sdkContent(&block))
	}

	return out
}

// sdkContent converts one content block.
func sdkContent(block *ContentBlock) sdkmcp.Content {
	switch block.Type {
	case ContentTypeImage:
		return &sdkmcp.ImageContent{MIMEType: block.MimeType, Data: sdkBase64(block.Data)}

	case "audio":
		// No public constant exists for audio, but a handler may still emit
		// the MCP block type; mapping it keeps the payload instead of
		// flattening it to text.
		return &sdkmcp.AudioContent{MIMEType: block.MimeType, Data: sdkBase64(block.Data)}

	case ContentTypeResource:
		// ContentBlock has no nested resource payload: it carries a URI, a MIME
		// type and (optionally) flat text. Text maps to an embedded resource;
		// without it the block is a link, which keeps either shape valid on the
		// wire instead of embedding an empty resource.
		if block.Text != "" {
			return &sdkmcp.EmbeddedResource{Resource: &sdkmcp.ResourceContents{
				URI:      block.URI,
				MIMEType: block.MimeType,
				Text:     block.Text,
			}}
		}

		return &sdkmcp.ResourceLink{URI: block.URI, Name: block.URI, MIMEType: block.MimeType}

	default:
		// Text, and any block type this adapter cannot represent, keep their
		// text so the payload is not silently dropped.
		return &sdkmcp.TextContent{Text: block.Text}
	}
}

// sdkBase64 converts a base64 string as carried by content blocks into the
// raw bytes the SDK encodes itself.
func sdkBase64(value string) []byte {
	if value == "" {
		return nil
	}

	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		// Forwarding the bytes (which the SDK re-encodes) loses less than
		// dropping the payload or failing the call.
		return []byte(value)
	}

	return data
}

// registerResource binds one resource to its handler.
func (s *SDKServer) registerResource(h Handler, resource Resource) {
	uri := resource.URI

	s.server.AddResource(&sdkmcp.Resource{
		URI:         uri,
		Name:        resource.Name,
		Description: resource.Description,
		MIMEType:    resource.MimeType,
	}, func(ctx context.Context, _ *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
		result, err := h.ReadResource(uri)
		if err != nil {
			s.logger().ErrorContext(ctx, "mcp sdk handler failed", "method", methodResourcesRead, "resource", uri, "error", err.Error())

			return nil, errSDKInternal
		}

		// The SDK rejects a nil contents list and the wire requires one, so a
		// handler that returns nothing is answered as a failure.
		if result == nil {
			s.logger().ErrorContext(ctx, "mcp sdk handler returned no contents", "method", methodResourcesRead, "resource", uri)

			return nil, errSDKInternal
		}

		contents := make([]*sdkmcp.ResourceContents, 0, len(result.Contents))
		for _, content := range result.Contents {
			contents = append(contents, &sdkmcp.ResourceContents{
				URI:      content.URI,
				MIMEType: content.MimeType,
				Text:     content.Text,
				Blob:     sdkBase64(content.Blob),
			})
		}

		return &sdkmcp.ReadResourceResult{Contents: contents}, nil
	})
}

// registerPrompt binds one prompt to its handler.
func (s *SDKServer) registerPrompt(h Handler, prompt Prompt) {
	promptArgs := make([]*sdkmcp.PromptArgument, 0, len(prompt.Arguments))
	for _, argument := range prompt.Arguments {
		promptArgs = append(promptArgs, &sdkmcp.PromptArgument{
			Name:        argument.Name,
			Description: argument.Description,
			Required:    argument.Required,
		})
	}

	name := prompt.Name

	s.server.AddPrompt(&sdkmcp.Prompt{
		Name:        name,
		Description: prompt.Description,
		Arguments:   promptArgs,
	}, func(ctx context.Context, req *sdkmcp.GetPromptRequest) (*sdkmcp.GetPromptResult, error) {
		var values map[string]string
		if req != nil && req.Params != nil {
			values = req.Params.Arguments
		}

		result, err := h.GetPrompt(name, values)
		if err != nil {
			s.logger().ErrorContext(ctx, "mcp sdk handler failed", "method", methodPromptsGet, "prompt", name, "error", err.Error())

			return nil, errSDKInternal
		}

		return sdkPromptResult(result), nil
	})
}

// sdkPromptResult maps a handler result onto the SDK's prompt model.
// PromptContent carries no payload beyond text (an image prompt would have no
// data here), so every message is a text content block.
func sdkPromptResult(result *PromptsGetResult) *sdkmcp.GetPromptResult {
	out := &sdkmcp.GetPromptResult{Messages: []*sdkmcp.PromptMessage{}}
	if result == nil {
		return out
	}

	out.Description = result.Description
	out.Messages = make([]*sdkmcp.PromptMessage, 0, len(result.Messages))

	for _, message := range result.Messages {
		out.Messages = append(out.Messages, &sdkmcp.PromptMessage{
			Role:    sdkRole(message.Role),
			Content: &sdkmcp.TextContent{Text: message.Content.Text},
		})
	}

	return out
}

// sdkRole maps a prompt role string onto the SDK's role type. Anything but an
// explicit assistant is a user message, which is the protocol default.
func sdkRole(role string) sdkmcp.Role {
	if role == RoleAssistant {
		return sdkmcp.Role(RoleAssistant)
	}

	return sdkmcp.Role(RoleUser)
}

// Server returns the underlying SDK server, for features this adapter does not
// map (sampling, elicitation, custom methods, middleware) or for connecting a
// transport of your own.
func (s *SDKServer) Server() *sdkmcp.Server {
	return s.server
}

// Handlers returns a copy of the handlers registered through Handle.
func (s *SDKServer) Handlers() []Handler {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.handlers)
}

// ServeStdio serves MCP over stdin/stdout with the SDK's StdioTransport.
//
// It blocks until the context is canceled or the peer disconnects, and returns
// ctx.Err() on cancellation. The SDK reads os.Stdin, and closing it does not
// reliably unblock a read already in progress; a host that needs a bounded
// shutdown should cancel and then bound its wait. Stdio owns stdout, so the
// SDK's own session logging stays silent: anything else writing there would
// corrupt the JSON-RPC stream.
func (s *SDKServer) ServeStdio(ctx context.Context) error {
	s.logger().InfoContext(ctx, "mcp sdk server started", "transport", MCPTransportStdio)

	err := s.server.Run(ctx, &sdkmcp.StdioTransport{})
	if err != nil && ctx.Err() == nil {
		s.logger().ErrorContext(ctx, "mcp sdk server stopped", "transport", MCPTransportStdio, "error", err.Error())
	}

	return err
}

// StreamableHTTPHandler returns the SDK handler that implements the Streamable
// HTTP transport, for mounting on an existing http.Server or router.
//
// The handler keeps its own session table, so call it once and reuse the
// result. It accepts any path, so mount it at the endpoint you want. Defaults
// are the SDK's: stateful sessions, SSE responses, localhost (DNS-rebinding)
// protection, a 4 MiB request-body cap and a 30s stream keep-alive.
func (s *SDKServer) StreamableHTTPHandler() http.Handler {
	return sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server {
		return s.server
	}, nil)
}

// HTTPOption configures ServeStreamableHTTP.
type HTTPOption func(*httpServerOptions)

// httpServerOptions is the resolved option set for one serve call.
type httpServerOptions struct {
	guard func(http.Handler) http.Handler
}

// WithHTTPGuard wraps the Streamable HTTP handler with an access guard, for
// example HTTPGuardConfig.Guard. Without it the transport has no guard of its
// own (the SDK's localhost anti-rebinding check stays active).
func WithHTTPGuard(guard func(http.Handler) http.Handler) HTTPOption {
	return func(o *httpServerOptions) {
		if guard != nil {
			o.guard = guard
		}
	}
}

// ServeStreamableHTTP serves MCP over the SDK's Streamable HTTP transport on
// addr (for example "127.0.0.1:3000").
//
// It binds before serving, so an unusable address is returned immediately. On
// cancellation it shuts down gracefully, bounded by sdkShutdownTimeout after
// which open SSE streams are closed, then returns ctx.Err().
func (s *SDKServer) ServeStreamableHTTP(ctx context.Context, addr string, opts ...HTTPOption) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("mcp sdk streamable http listen on %q: %w", addr, err)
	}

	return s.serveHTTP(ctx, ln, opts...)
}

// serveHTTP serves an already-bound listener. It is separate from
// ServeStreamableHTTP so a test can bind port 0 and learn the address.
func (s *SDKServer) serveHTTP(ctx context.Context, ln net.Listener, opts ...HTTPOption) error {
	var options httpServerOptions

	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}

	handler := s.StreamableHTTPHandler()
	if options.guard != nil {
		handler = options.guard(handler)
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: sdkReadHeaderTimeout,
		IdleTimeout:       sdkIdleTimeout,
	}

	s.logger().InfoContext(ctx, "mcp sdk server started", "transport", "streamable-http", "listen", ln.Addr().String())

	errc := make(chan error, 1)

	go func() {
		errc <- srv.Serve(ln)
	}()

	select {
	case err := <-errc:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}

		return nil

	case <-ctx.Done():
	}

	// Shutdown needs a live context: the caller's is already canceled, and
	// reusing it would abort the drain immediately.
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sdkShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		// A stream that ignored the drain holds Shutdown until its deadline;
		// closing the listener and the live connections is the backstop.
		_ = srv.Close()
	}

	// Serve returns as soon as its listener is closed; wait for the goroutine so
	// the caller does not proceed while it is still running. Its error was either
	// consumed above or is http.ErrServerClosed, which is not a failure here.
	<-errc //nolint:errcheck // only ErrServerClosed can arrive after Shutdown

	return ctx.Err()
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
