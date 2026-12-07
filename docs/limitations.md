# Known limitations

These are deliberate boundaries or documented gaps, not open bugs. They are
listed so an application does not discover them in production.

## Framework boundary

- **No WebSocket client.** `server/websocket` is provided; a WebSocket client
  belongs to the application (dialer, reconnect, message protocol).
- **No orchestrator-native discovery backend and no external log broker.**
  Discovery is Consul/Redis/Local; messaging is NATS/JetStream/NSQ.
- **No distributed lock, idempotency store, outbox or saga.** These are
  application-level patterns. The framework provides the storage/broker
  primitives; the policy belongs to the service.
- **No OIDC discovery/JWKS refresh, authorization server, GraphQL,
  gRPC-Gateway, DI container, multi-tenant or feature flags.** Use the
  application layer or a dedicated library.

## Runtime behavior

- **`service/interactive.Stop` cannot cancel an already-blocked stdin read.**
  A read that is already waiting on the terminal returns when the user presses
  Enter or the process exits; `Stop` marks the service stopped and returns.
- **TCP `read_timeout` bounds the gap between reads, not connection lifetime.**
  A client that drips one byte per interval can hold a connection open; set a
  total deadline in the handler or a gateway when that matters.
- **`client/tcp` and `client/udp` are raw sockets.** `Conn()` hands out the
  connected socket; framing, codecs, heartbeats, retries and reconnection are
  the application's responsibility.
- **`job`/`runner` metrics use a UUID `task` label.** The label cardinality is
  bounded by the number of registered tasks, but the values are opaque. Do not
  use them as a stable dashboard key.
- **`--initdb` is a development bootstrap.** It creates tables from the model
  schema and exits; it has no history, rollback or production safety. Use
  versioned SQL or Go migrations.

## MCP

- **Streamable HTTP sessions are pinned to the initialize request's identity.**
  The SDK builds the session from that request's context, so tool handlers see
  the principal of the session opener. The guard verifies the bearer token on
  every request, but scopes cannot change mid-session.
- **stdio has no credential.** Scoped tools answer `unauthorized` unless the
  application supplies `jwt.WithPrincipal` or a custom `SetToolAuthorizer`.
- **Sampling, elicitation, roots and resource subscriptions are not mapped.**
  The SDK server is reachable through `SDKServer.Server()` for applications
  that need them; the adapter will not overwrite those registrations.
- **A panicking tool handler is re-raised.** The metric is recorded first; on
  stdio an unrecovered panic terminates the process (the SDK server has no
  recover). HTTP paths get the stack's recover.

## Operations

- **No CI.** The gate is local: `make hook-install` once, then `make verify`
  per commit and `make full` before release.
- **The Manager binds loopback by default.** A container needs an explicit
  `manager.address`/business `server.*.address` override; publishing a port
  does not reach a loopback listener.
- **`--jwt-secret` on a command line is visible to `ps`.** Prefer an
  environment variable or a secret manager in production; the CLI accepts the
  flag for local use.
