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
 * @file types.go
 * @package mcp
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package mcp

// Content block and prompt role values. They are the strings the MCP wire
// format uses, exported so a Handler does not have to spell them itself.
const (
	// ContentTypeText is the text content block type.
	ContentTypeText = "text"
	// ContentTypeImage is the image content block type.
	ContentTypeImage = "image"
	// ContentTypeResource is the embedded-resource content block type.
	ContentTypeResource = "resource"

	// RoleUser is the user prompt role.
	RoleUser = "user"
	// RoleAssistant is the assistant prompt role.
	RoleAssistant = "assistant"
)

// ServerCapabilities is the server feature set advertised during the MCP
// handshake. A nil block is not advertised.
type ServerCapabilities struct {
	Tools     *ToolsCapability     `json:"tools,omitempty"`
	Resources *ResourcesCapability `json:"resources,omitempty"`
	Prompts   *PromptsCapability   `json:"prompts,omitempty"`
}

// ToolsCapability is the tools capability block.
type ToolsCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

// ResourcesCapability is the resources capability block.
type ResourcesCapability struct {
	Subscribe   bool `json:"subscribe,omitempty"`
	ListChanged bool `json:"listChanged,omitempty"`
}

// PromptsCapability is the prompts capability block.
type PromptsCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

// ImplementationInfo identifies a client or server implementation.
type ImplementationInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Tool is an MCP tool definition.
//
// The hint fields follow the MCP ToolAnnotations object. They are plain bools
// with omitempty, so false means "not specified" and the client applies the
// protocol default (destructiveHint and openWorldHint both default to true).
// The SDK adapter therefore only forwards a hint when it is true; it never
// sends an explicit false the caller did not ask for.
type Tool struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	InputSchema InputSchema `json:"inputSchema"`

	// ReadOnlyHint reports that the tool does not modify its environment.
	ReadOnlyHint bool `json:"readOnlyHint,omitempty"`
	// DestructiveHint reports that the tool may perform destructive updates.
	DestructiveHint bool `json:"destructiveHint,omitempty"`
	// IdempotentHint reports that repeated calls with the same arguments have
	// no additional effect.
	IdempotentHint bool `json:"idempotentHint,omitempty"`
	// OpenWorldHint reports that the tool may interact with an open world of
	// external entities.
	OpenWorldHint bool `json:"openWorldHint,omitempty"`

	// RequiredScopes lists the scopes the caller's JWT must carry. All of them
	// are required; an empty list means the tool enforces no scope.
	//
	// The adapter checks jwt.PrincipalFromContext before the handler runs and
	// answers a tool error ("unauthorized" without a principal, "forbidden"
	// when a scope is missing) instead of invoking it. The list is server-side
	// policy: it is never advertised to the client. Set SDKServer.SetToolAuthorizer
	// to replace this check with the application's own policy.
	RequiredScopes []string `json:"requiredScopes,omitempty"`
}

// InputSchema is a tool's JSON schema for its arguments.
type InputSchema struct {
	Type       string              `json:"type"`
	Properties map[string]Property `json:"properties,omitempty"`
	Required   []string            `json:"required,omitempty"`
}

// Property is one input schema property.
type Property struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
}

// ContentBlock is one piece of tool result content.
type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
	URI      string `json:"uri,omitempty"`
}

// Resource is an MCP resource definition.
type Resource struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
}

// ResourceContent is one piece of resource content returned by a read.
type ResourceContent struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

// Prompt is an MCP prompt definition.
type Prompt struct {
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Arguments   []PromptArgument `json:"arguments,omitempty"`
}

// PromptArgument is one prompt argument definition.
type PromptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// PromptMessage is one message in a rendered prompt.
type PromptMessage struct {
	Role    string        `json:"role"`
	Content PromptContent `json:"content"`
}

// PromptContent is the content of a rendered prompt message.
type PromptContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// ToolsCallResult is the result of a tool call.
type ToolsCallResult struct {
	Content []ContentBlock `json:"content"`
	IsError bool           `json:"isError,omitempty"`
}

// ResourcesReadResult is the result of a resource read.
type ResourcesReadResult struct {
	Contents []ResourceContent `json:"contents"`
}

// PromptsGetResult is the result of a prompt render.
type PromptsGetResult struct {
	Description string          `json:"description,omitempty"`
	Messages    []PromptMessage `json:"messages"`
}

// ToolsListResult is the wire shape of a tools/list response. The SDK owns
// listing now; the type is kept for callers that build responses themselves.
type ToolsListResult struct {
	Tools      []Tool  `json:"tools"`
	NextCursor *string `json:"nextCursor,omitempty"`
}

// ToolsCallParams is the wire shape of a tools/call request.
type ToolsCallParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// ResourcesListResult is the wire shape of a resources/list response.
type ResourcesListResult struct {
	Resources  []Resource `json:"resources"`
	NextCursor *string    `json:"nextCursor,omitempty"`
}

// PromptsListResult is the wire shape of a prompts/list response.
type PromptsListResult struct {
	Prompts    []Prompt `json:"prompts"`
	NextCursor *string  `json:"nextCursor,omitempty"`
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
