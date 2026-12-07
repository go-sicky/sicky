# MCP

Sicky's MCP support is a thin adapter over the official Go SDK,
[`github.com/modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk).
There is no hand-written protocol implementation: the SDK owns JSON-RPC framing,
capability negotiation, session state and both transports. `service/mcp` only
maps the framework's `Handler` interface onto the SDK's content model.

```
Handler (your tools/resources/prompts)
        │
        ▼
mcp.MCP  ──  mcp.SDKServer  ──  go-sdk Server  ──  stdio | Streamable HTTP
```

## Handler

The public interface is unchanged from earlier releases, so generated projects
keep compiling. The supporting types now live in `service/mcp/types.go`.

```go
type Handler interface {
    Name() string
    Description() string

    Tools() []Tool
    CallTool(name string, args map[string]any) (*ToolsCallResult, error)

    Resources() []Resource
    ReadResource(uri string) (*ResourcesReadResult, error)

    Prompts() []Prompt
    GetPrompt(name string, args map[string]string) (*PromptsGetResult, error)
}
```

A minimal read-only handler:

```go
type statusHandler struct{}

func (h *statusHandler) Name() string        { return "status" }
func (h *statusHandler) Description() string { return "service status" }

func (h *statusHandler) Tools() []mcp.Tool {
    return []mcp.Tool{{
        Name:           "status_get",
        Description:    "Return the current service status.",
        ReadOnlyHint:   true,
        IdempotentHint: true,
        InputSchema:    mcp.InputSchema{Type: "object", Properties: map[string]mcp.Property{}},
    }}
}

func (h *statusHandler) CallTool(name string, _ map[string]any) (*mcp.ToolsCallResult, error) {
    return &mcp.ToolsCallResult{
        Content: []mcp.ContentBlock{{Type: mcp.ContentTypeText, Text: "ok"}},
    }, nil
}

func (h *statusHandler) Resources() []mcp.Resource { return nil }
func (h *statusHandler) ReadResource(string) (*mcp.ResourcesReadResult, error) {
    return nil, errors.New("not implemented")
}

func (h *statusHandler) Prompts() []mcp.Prompt { return nil }
func (h *statusHandler) GetPrompt(string, map[string]string) (*mcp.PromptsGetResult, error) {
    return nil, errors.New("not implemented")
}
```

Register it on the service:

```go
svc := mcp.New(
    &service.Options{Name: "my-service", Version: "1.0.0", Context: ctx},
    &mcp.Config{},
)
svc.Handle(&statusHandler{})
```

A failing handler's error text stays in the server log; the client receives the
generic `internal error`. Arguments that are not a JSON object are rejected as
`invalid params` before the handler runs. A handler panic is counted and then
re-raised.

## Transports

The caller owns the blocking serve, as before. `Start`/`Stop` only manage the
subordinate servers, brokers, jobs, registries and tracers.

```go
// stdio: stdin/stdout are the JSON-RPC channel
err := svc.ServeStdio(ctx)

// Streamable HTTP
err := svc.ServeStreamableHTTP(ctx, "127.0.0.1:3000",
    mcp.WithHTTPGuard(guard.Guard))
```

`ServeStdio` returns when the peer closes stdin or the context is canceled.
The SDK's stdio transport reads `os.Stdin`, and closing it does not reliably
unblock a read already in progress, so a host that must guarantee a bounded
shutdown should cancel the context and then bound its wait (the generated
scaffold and `sicky serve` use 2 seconds). `ServeStreamableHTTP` binds before
serving (an unusable address fails immediately), and on cancellation drains
gracefully with a 10s bound.

`SDKServer.StreamableHTTPHandler()` remains available for mounting on an
existing `http.Server` or router. The handler accepts any path, so mount it at
the endpoint you want; `ServeStreamableHTTP` serves the root.

### `sicky serve` / `sicky mcp`

| Flag | Default | Meaning |
|---|---|---|
| `--transport` | `stdio` | `stdio` or `http` (Streamable HTTP) |
| `--listen` | `127.0.0.1:3000` | Streamable HTTP listen address |
| `--token` | `$SICKY_MCP_TOKEN` | Static bearer token; ignored when a `--jwt-*` credential is set |
| `--allowed-hosts` | empty | Extra Host values accepted without a token (comma separated) |
| `--jwt-secret` | empty | `HS256/384/512` secret used to verify bearer JWTs (enables JWT auth) |
| `--jwt-public-key-file` | empty | PEM public key for `RS*`/`ES*` verification |
| `--jwt-algorithm` | `HS256` with `--jwt-secret` | `HS*`, `RS*` or `ES*`; required with `--jwt-public-key-file` |
| `--jwt-issuer` | empty | Required `iss` claim |
| `--jwt-audience` | empty | Required `aud` values (comma separated) |
| `--name` | `sicky-mcp-server` | Server name in the initialize result |
| `--version` | CLI version | Server version |

The CLI always logs to stderr, because stdio is the JSON-RPC channel. There is
no `--sdk` switch: the SDK is the only implementation.

An unusable JWT configuration (no credential, secret *and* key file, a key file
without an algorithm, an unreadable or unparsable key) fails the command before
the listener binds. With a JWT credential configured the guard is JWT-only, so
`--token` is ignored and the CLI says so on stderr.

## HTTP access rules

`mcp.HTTPGuardConfig` reproduces the rules the hand-written transport used to
enforce. Wrap the handler with `Guard` (or pass `WithHTTPGuard` so
`ServeStreamableHTTP` does it):

```go
guard := mcp.HTTPGuardConfig{
    Token:        os.Getenv("SICKY_MCP_TOKEN"),
    AllowedHosts: []string{"mcp.example.com"},
    ListenAddr:   "127.0.0.1:3000",
}
```

Set `Authenticator` instead of `Token` to require a JWT; see
[JWT authentication and tool scopes](#jwt-authentication-and-tool-scopes).

Evaluation order:

1. **With an `Authenticator`**, only a valid `Authorization: Bearer <JWT>` is
   accepted, regardless of peer address or Host. The verified `jwt.Principal`
   is injected into the request context (`jwt.WithPrincipal`) so the tool
   handler can read it. **JWT-only:** a static `Token` on the same config is
   ignored, so leaving a stale shared secret behind cannot be a second way in.
2. **With a token and no authenticator**, only `Authorization: Bearer <token>`
   is accepted. A valid token wins regardless of peer address or Host. The
   comparison is constant-time over SHA-256 digests, so the token length is not
   observable.
3. **With neither**, all of the following must hold:
   - the peer address is loopback;
   - the Host header is `localhost`/loopback, the configured listen address, or
     one of `AllowedHosts` (this defeats DNS rebinding, which lands on
     loopback);
   - if the request carries a browser `Origin`, it matches the request's own
     scheme and Host (this defeats cross-site POSTs).

Denials are `401 unauthorized` or `403 forbidden` with a constant generic body;
the response never says which rule failed. An external bind without a token or
a JWT still rejects every remote client, and the CLI warns about that
combination.

The SDK adds its own localhost anti-rebinding check on top: a request that
arrives on a loopback listener with a non-loopback Host is refused. The guard
never loosens that check.

## JWT authentication and tool scopes

JWT verification is `auth/jwt`; the guard only has to be given an
authenticator. `sicky serve`/`sicky mcp` build one from flags:

```sh
# HS256: one shared secret
sicky serve --transport http --listen 127.0.0.1:3000 \
    --jwt-secret "$SICKY_MCP_JWT_SECRET" \
    --jwt-issuer https://issuer.example \
    --jwt-audience sicky-mcp

# RS256/ES256: a PEM public key
sicky serve --transport http --listen 0.0.0.0:3000 \
    --jwt-public-key-file /etc/sicky/mcp.pub.pem --jwt-algorithm RS256 \
    --jwt-issuer https://issuer.example --jwt-audience sicky-mcp
```

In Go:

```go
verifier, err := jwt.NewVerifier(&jwt.Config{
    Algorithm: "HS256",
    Secret:    secret,
    Issuer:    "https://issuer.example",
    Audience:  []string{"sicky-mcp"},
})
guard := mcp.HTTPGuardConfig{
    Authenticator: jwt.NewAuthenticator(verifier),
    ListenAddr:    "127.0.0.1:3000",
}

err = svc.ServeStreamableHTTP(ctx, "127.0.0.1:3000", mcp.WithHTTPGuard(guard.Guard))
```

### Scope mapping

A tool declares what its caller must carry:

```go
func (h *myHandler) Tools() []mcp.Tool {
    return []mcp.Tool{{
        Name:           "order_refund",
        Description:    "Refund an order.",
        RequiredScopes: []string{"orders:read", "orders:refund"},
        InputSchema:    mcp.InputSchema{Type: "object"},
    }}
}
```

The rule is: **every** entry of `RequiredScopes` must be present on the
caller's principal. The principal's scopes come from the `scp` claim (array or
string) and the space-delimited `scope` claim, merged and deduplicated by
`auth/jwt` — the same extraction the HTTP, Fiber and gRPC middlewares use.

Before the handler runs, and before the arguments are even parsed, the adapter
checks `jwt.PrincipalFromContext(ctx)`:

| Situation | Result |
|---|---|
| `RequiredScopes` empty | The call proceeds; no principal is required. |
| No principal in the context | Tool error result, `isError: true`, text `unauthorized`. |
| Principal missing a scope | Tool error result, `isError: true`, text `forbidden`. |
| All scopes present | The handler runs. |

A denial is a **tool error result**, not a JSON-RPC protocol error: the call was
well formed, the caller is just not allowed to make it, and MCP clients render
the text for the model. The handler is never invoked, the scope name is not
echoed to the client, and the call is counted as `result="error"` (never `ok`).

`RequiredScopes` is server-side policy and is never advertised in `tools/list`.
A tool that declares no scopes stays open, so a mixed server still answers an
unauthenticated loopback client for its public tools.

### Where the principal comes from

- **Streamable HTTP**: `HTTPGuardConfig.Guard` verifies the JWT on every
  request and injects the principal. The SDK binds a stateful session to the
  request that opened it, so the identity a tool sees is the one the session was
  opened with; the guard still validates the `Authorization` header on each
  follow-up request, so a session cannot outlive its credential. Restart the
  session (a new initialize) to change identity. The session itself is not bound
  to one credential — any caller that passes the guard and presents an
  unguessable session id can continue it — so treat the guard as authentication
  of the *transport*, not as per-session isolation.
- **stdio**: there is no HTTP layer, so there is no principal unless the
  application supplies one. The context passed to `ServeStdio` is the parent of
  every tool handler context:

  ```go
  ctx = jwt.WithPrincipal(ctx, &jwt.Principal{Subject: "local", Scopes: []string{"orders:read"}})
  err := svc.ServeStdio(ctx)
  ```

  Without that, a scoped tool answers `unauthorized` over stdio — the safe
  default, since a stdio peer is the process that spawned it but is not
  authenticated.

### Custom policy

`SetToolAuthorizer` replaces the scope check entirely (a non-nil authorizer is
consulted for every tool, including unscoped ones):

```go
svc.SDKServer().SetToolAuthorizer(func(ctx context.Context, tool string) error {
    principal, ok := jwt.PrincipalFromContext(ctx)
    if !ok {
        return mcp.ErrToolUnauthorized // client sees "unauthorized"
    }

    if !policy.Allows(principal, tool) {
        return mcp.ErrToolForbidden // client sees "forbidden"
    }

    return nil // allowed
})
```

A nil `SetToolAuthorizer(nil)` restores the default `RequiredScopes` check. Any
returned error denies the call; wrapping `ErrToolForbidden` selects the
`forbidden` body, anything else answers `unauthorized`. The callback runs
outside the server's registration lock, so it may call back into the server.

## Tool annotations

`Tool` carries the four MCP hints:

| Field | Wire key | Default when unset |
|---|---|---|
| `ReadOnlyHint` | `readOnlyHint` | `false` |
| `DestructiveHint` | `destructiveHint` | `true` |
| `IdempotentHint` | `idempotentHint` | `false` |
| `OpenWorldHint` | `openWorldHint` | `true` |

The fields are plain bools with `omitempty`, so `false` means "not specified"
and the protocol default applies. The adapter therefore forwards a hint only
when it is true; it never sends an explicit false the caller did not ask for.
Clients must treat annotations as hints, not guarantees.

The CLI's meta-tools (`sicky_version`, `sicky_info`, `sicky_doctor`,
`sicky_config_validate`) are all marked `ReadOnlyHint` and `IdempotentHint`.

## Metrics

| Metric | Labels | Meaning |
|---|---|---|
| `sicky_mcp_tool_calls_total` | `tool`, `result` | Tool call outcomes; `result` is `ok`, `error` or `panic` |
| `sicky_mcp_tool_duration_seconds` | `tool` | Handler latency (successful and failed calls) |

Tool names come from the registered handler set, never from a request, so the
label cardinality is bounded by the number of tools the process exposes. A call
denied by the scope check is counted as `error`, never `ok`, and never reaches
the handler. There is no session gauge: the SDK exposes no session hook on the
server or the Streamable HTTP handler, and inventing one from request counts
would be wrong for a stateful transport with resumable streams.

## Not mapped yet

The adapter covers tools, resources and prompts. Sampling, elicitation, roots
and resource subscriptions are not part of the `Handler` interface yet. The
underlying SDK server is reachable through `SDKServer.Server()` for callers
that need those features directly; the adapter will not overwrite registrations
made there.

Two clarifications about "SSE":

- The old standalone SSE transport (`GET /mcp` + `POST /mcp/message`) is gone.
- Streamable HTTP may still answer a POST with `Content-Type:
  text/event-stream`. That is the current MCP transport, not the removed
  two-endpoint protocol.

## Generated projects

`sicky new --type mcp` renders one of two entry points:

- **stdio-only** (`--fiber=false --http=false`): `sicky.Run` handles signals in
  a goroutine and cancels the serve context when it returns, so a signal stops
  the blocking stdin read; `ServeStdio` returning on stdin EOF ends the
  process.
- **with Fiber/net/http**: `ServeStdio` runs in a goroutine beside
  `sicky.Run`, logging failures to stderr. Stdout stays the JSON-RPC channel;
  the framework logger writes to stderr.

An `.mcp.json` client entry for the CLI itself:

```json
{
    "mcpServers": {
        "sicky": {
            "command": "sicky",
            "args": ["mcp", "--transport", "stdio"]
        }
    }
}
```
