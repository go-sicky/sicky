# Changelog

All notable, user-visible changes. The project is pre-1.0; entries under
"Unreleased" describe the current `main` branch.

## Unreleased

### Added

- **Configuration reload**: `sicky.Reload()` re-reads the local or remote
  source, parses a complete new tree and applies the reloadable subset
  (`log_level`, manager auth/expose/allowed-hosts/health-cache). `SIGHUP`
  triggers it before `OnReload` callbacks; `Options.WatchConfig` watches a
  local file. Non-reloadable changes are reported and ignored.
- **OpenAPI code-first**: new `openapi` package (registry, reflection schemas,
  request validation, JSON/YAML/`ExportFile`), `server/http` and
  `server/fiber` validators, and `manager.enable_openapi` serving the document
  at `openapi_path`. No Swagger UI.
- **MCP official SDK**: `service/mcp.SDKServer` backed by
  `github.com/modelcontextprotocol/go-sdk`, with stdio and Streamable HTTP,
  tool annotations, request validation and metrics. JWT authentication
  (`--jwt-*`) and per-tool `requiredScopes` are enforced against the verified
  principal. The hand-written protocol implementation is removed (see
  Breaking changes).
- **Migrations**: `migrate.WithMigrations` and `migrate.CreateGo` for Go
  migrations, `sicky migrate create --go`, generated `migrations/migrations.go`
  and `cmd/migrate` for standard projects. `sicky generate model --dialect`
  renders PostgreSQL, MySQL, SQLite, SQL Server and DaMeng SQL.
- **Resilience adapters**: HTTP, Fiber and gRPC limiters, circuit breakers,
  bulkheads and retries, plus `sicky_resilience_*` metrics. Opt-in only.
- **gRPC dynamic interceptors**: `Use`/`UseStream` append to an atomic chain
  before or after `Start`.
- **JWT authentication**: `auth/jwt` signer/verifier (HS/RS/ES), HTTP/Fiber/gRPC
  middleware, scope/role helpers, and JWT in the generated standard scaffold.
- **CLI**: `doctor --json`, `info --json`, `config validate --json`,
  `config hash-password`, `migrate up|down|status [--json]|create [--go]`,
  and `sicky new --model --dialect`.
- **Manager**: optional `enable_pprof`, `health_cache_ttl`, `protect_metrics`,
  `RegisterInfraProbe`.
- **Scaffold**: generated projects bind business servers to loopback by
  default; `--initdb` no longer needs the PostgreSQL `uuid-ossp` extension.
- **TCP/UDP clients**: `Conn()` exposes the raw `*net.TCPConn` / `*net.UDPConn`;
  the framework does not frame, encode, heartbeat or reconnect.

### Changed

- Generated models assign primary keys in Go (`EnsureID`); no dialect-specific
  UUID default. `bun` tags, identifier quoting and `InitDB` capabilities are
  dialect-aware.
- `sicky generate` dispatches 15 schematics (the deployment-manifest generator
  was removed).
- Manager endpoint paths are validated before `Start`; pprof and OpenAPI paths
  participate in the conflict check.

### Fixed

- Configuration: sensitive environment overrides now resolve in nested
  (`{"sicky": {...}}`) configs; unknown framework keys warn instead of being
  dropped silently.
- Concurrency and lifecycle fixes across brokers, registries, servers, jobs,
  runner and manager (bounded shutdowns, idempotent stop, race-free state).
- Error responses no longer echo internal error text; panics are logged and
  counted.
- `broker.Message.Format` no longer wipes the payload on an encode failure.
- Health probes are panic-safe and bounded; concurrent scrapes collapse
  through singleflight.

### Removed

- The deployment-manifest generator and its `--port` flag.
- The hand-written MCP protocol (`service/mcp/protocol`, `MCPServer`) and the
  legacy HTTP+SSE transport. The official SDK is the only implementation.
- The WebSocket client stub; WebSocket clients belong to applications.
- `registry/mdns` is deprecated (commented out, no `zeroconf` dependency).
- Orchestrator-native service discovery and an external log broker are explicitly not supported.

### Breaking changes

- **MCP**: code importing `service/mcp/protocol` or `MCPServer` must switch to
  `mcp.SDKServer` / `mcp.New`; `--transport http` now means Streamable HTTP.
- **WebSocket client removed**: use a business-layer WebSocket client.
- **Deployment-manifest generator removed**: generate deployment manifests in
  your own pipeline.
- **Manager defaults**: the Manager binds `127.0.0.1:8888`; an external bind is
  explicit. `ManagerConfig.Enable` is tri-state (`*bool`).
- **Server constructors**: `New` remains the primary constructor and is fatal on
  an unresolvable address; `NewWithError` is the optional error-returning form.
- **Logger**: `NewGeneral` no longer calls `slog.SetDefault`; call it yourself
  if you relied on the side effect.
