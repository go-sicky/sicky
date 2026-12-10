# Go-Sicky

> 中文文档：[README-cn.md](./README-cn.md)

A modular, extensible Go framework for building robust microservices and networked applications.

[![Go Version](https://img.shields.io/badge/Go-1.27.0-00ADD8?style=flat&logo=go)](https://go.dev/)
[![License](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Go-Sicky gives you one lifecycle, one configuration source and one set of conventions
for the parts every service needs — HTTP/gRPC/TCP/UDP/WebSocket servers, outbound
clients, brokers, service discovery, databases and caches, tracing, metrics, health
checks, JWT auth, resilience primitives, OpenAPI and a generated project skeleton —
so the application only contains business logic.

---

## Table of Contents

- [Why Go-Sicky](#why-go-sicky)
- [Features](#features)
- [Installation](#installation)
- [Quick Start](#quick-start)
- [Architecture & Lifecycle](#architecture--lifecycle)
- [Configuration](#configuration)
- [API Examples](#api-examples)
- [CLI](#cli)
- [Package Reference](#package-reference)
- [Observability & Operations](#observability--operations)
- [Known Limitations](#known-limitations)
- [Development](#development)
- [License](#license)

---

## Why Go-Sicky

- **One orchestrator.** `sicky.Init` + `sicky.Run` load configuration, build every
  component, expose a loopback Manager, start services, wait for a signal and tear
  everything down in reverse order. Any startup failure is returned as a joined
  error after a complete shutdown — the orchestrator never calls `os.Exit`.
- **Self-registration.** Constructors register themselves into package-level
  registries (`server.Set`, `broker.Set`, `registry.Set`, ...). Building a component
  is enough; the orchestrator discovers it.
- **Presence-means-enabled configuration.** A `infra.redis` / `registry.consul` /
  `broker.nats` block turns that component on, so "configured but silently skipped"
  cannot happen. Required components are enforced with `Options.MustInfra`,
  `MustBroker` and `MustRegistry`.
- **Safe defaults, explicit risk.** The Manager binds loopback, CORS is
  deny-by-default, uploads have no implicit auth, wildcard binds and disabled
  production guards produce warnings, and TLS is 1.2+ only.
- **Everything observable.** Every server, client, broker, job, runner, registry,
  infra driver, resilience adapter and MCP tool is instrumented with `sicky_*`
  Prometheus metrics; OTLP/gRPC, OTLP/HTTP, Stdout and Uptrace tracing; structured
  slog logging.

---

## Features

### Multi-Protocol Servers (6)

| Protocol | Implementation | Network | Default Address | Notes |
|---|---|---|---|---|
| HTTP (Fiber) | `gofiber/fiber/v3` | `tcp` | `:9990` | CORS, security headers, static/upload, Swagger, access logs |
| net/http | standard library + `uptrace/bunrouter` | `tcp` | `:9980` | `Handle`/`Handler` registration, static/upload, CORS, security headers |
| gRPC | `google.golang.org/grpc` | `tcp` | `:0` | OS-assigned port; reflection opt-in; `Use`/`UseStream` runtime middleware |
| TCP | raw socket | `tcp` | `:9981` | Sessions, per-connection read limits, production guards |
| UDP | raw socket | `udp` | `:9982` | Session tracking, per-source rate limit, spoofing guards |
| WebSocket | Fiber + `gofiber/contrib/v3/websocket` | `tcp` | `:9991` | Path `/conn`, origin policy, 4 MiB message cap, ping/idle reaper |

> These are compatibility defaults. Every constructor logs a warning when it binds
> all interfaces (`:port`, `0.0.0.0`, `::`); use an explicit loopback address for
> local-only services, or `0.0.0.0:<port>` deliberately in a container. See
> [`docs/security.md`](docs/security.md).
>
> `sicky new` binds generated business servers to loopback
> (`127.0.0.1:3000`, `127.0.0.1:9980`, `127.0.0.1:44945`); the framework defaults
> above are unchanged. Set `server.<protocol>.address` explicitly when the process
> must accept traffic from another host or container.

All six constructors have two forms: `New(opts, cfg)` is fatal on an unresolvable
address (the default logger exits), while `NewWithError(opts, cfg)` returns
`server.ErrInvalidAddress` so a caller can decide. `Stop` is bounded by
`shutdown_timeout` (default 10s) and a second `Start` is allowed after a clean stop,
except for gRPC, whose `*grpc.Server` is single-use and refuses with
`grpc.ErrServerStopped` (register services before `Start`).

### Clients (4)

| Client | Capabilities |
|---|---|
| gRPC | Direct `addr` or registry-based `service` discovery (live pool watcher, 30s resync), TLS/mTLS (both PEM fields required), `dial_timeout`/`call_timeout`, balancer, stream instrumentation |
| HTTP | Per-instance `http.Client`/`http.Transport`, timeouts, pool sizes, keep-alive toggle, custom CA/client certificate; `http.DefaultClient` is never used |
| TCP | Dial + `Conn()` (`*net.TCPConn`); framing/codecs/reconnect stay in the application |
| UDP | Dial + `Conn()` (`*net.UDPConn`); same raw-socket contract |

`Call()` on every client returns `client.ErrClientNotImplemented`; real RPCs are
instrumented (`Invoke`/`NewStream` for gRPC, `Do` for HTTP).

### Pluggable Infrastructure (10)

| Component | Library | Purpose |
|---|---|---|
| Redis | `redis/go-redis/v9` | Cache / KV / distributed state |
| Bun | `uptrace/bun` | SQL ORM — PostgreSQL, MySQL, SQLite, MSSQL, DaMeng (`oracledialect`) |
| Ristretto | `dgraph-io/ristretto/v2` | In-process high-performance cache |
| Badger | `dgraph-io/badger/v4` | Embedded KV store |
| Elasticsearch | `elastic/go-elasticsearch/v9` | Full-text search |
| ClickHouse | `uptrace/go-clickhouse` | Analytics database |
| MongoDB | `go.mongodb.org/mongo-driver/v2` | Document database |
| MQTT | `eclipse/paho.mqtt.golang` | IoT messaging |
| NATS | `nats-io/nats.go` | Lightweight messaging connection |
| S3 | `aws-sdk-go-v2` | Object storage |

Rules, all enforced by code: a present block means enabled; `Init*` aborts on a
missing required field; every config has a nil-safe `Ensure()` and a `Validate()`
(timing fields: zero fills the default, negative aborts — NATS `max_reconnects: -1`
is the deliberate exception, meaning "retry forever"); the first `Init*` wins and a
duplicate is closed, not leaked; business code reads the singleton through
`Get*()` so it never races `Init*`/`Clear*`/`Shutdown*`.

Every component supports named instances (`instances`, `default_instance`,
`no_default`) and every instance is a complete config — it does not inherit the
top-level block. Named instances fail-fast, are visible in `/health` as
`component:name`, and use the same label in metrics. See
[Multi-instance infrastructure](#multi-instance-infrastructure).

### Messaging & Brokers (3)

- **NATS Core** — lightweight fire-and-forget pub/sub (at-most-once delivery),
  reconnect controls, TLS, token/user/password, creds and NKey files.
- **NATS JetStream** — a persistent stream created on connect, one JetStream
  consumer per subscription, and `max_consumers` defaulting to 256.
- **NSQ** — distributed at-least-once messaging with `max_in_flight`, `msg_timeout`,
  `max_attempts` and compression settings.

`Message.Format` and `Message.Scan` return codec errors that must be checked. A
failed `Format` leaves the message exactly as it was (same `Body`, same `Mime`), so
a caller that ignores the error publishes what the message already carried rather
than an empty payload. A panicking NSQ or JetStream handler NAKs the message
instead of losing it.

### Service Discovery (3 + 1 deprecated)

- **Consul** — Agent API, tags/meta encoded losslessly, watch-based refresh.
- **Redis** — Hash + Pub/Sub notifications.
- **Local** — filesystem JSON (`registry/local`); absolute `registry_file_path`
  required, directories created `0700`, `cleanup_on_start` removes only
  `<uuid>.json`, `stale_after` optionally expires entries.
- ~~mDNS~~ — **deprecated**: `registry/mdns/` is fully commented out, kept for
  reference, and no `zeroconf` dependency will be added.

`registry.Pool` holds the current view, `NotifyChan()` is stable across
`PurgePool`, and `PurgePool` deep-copies so readers never share mutable state.

### Observability

- **Tracing** — OTLP/gRPC, OTLP/HTTP and Stdout exporters built on the OpenTelemetry
  SDK, plus Uptrace through `uptrace-go`. W3C TraceContext + Baggage + B3 are
  installed together; servers extract and re-inject, clients inject on `Invoke`,
  stream open and `Do`. `tracer.type: none` disables it.
- **Metrics** — `sicky_`-prefixed Prometheus families for server, client, broker,
  job, runner, registry, infra, manager, resilience and MCP, plus the standard
  `build_info`, `go_*` and `process_*` collectors, all served by Manager
  `/metrics`. See [`docs/metrics.md`](docs/metrics.md).
- **Logging** — an slog-based structured logger with a gRPC adapter. `Level()` is
  only effective on a logger this package built (`NewGeneral(nil)` / `NewGRPC(nil)`);
  `NewGeneral()` adopts `slog.Default()` and `NewGeneral(l)` adopts `l`, both of
  which own their threshold, so `Level()` on those forms is a silent no-op. Configure
  the level on the logger you supply and use `Enabled()` to ask what is active.
- **Manager** — one HTTP server with 8 built-in endpoints plus optional pprof and
  OpenAPI. See the table below.

#### Manager endpoints

| Path | Default | Access | Purpose |
|---|---|---|---|
| `/metrics` | `/metrics` | Public (Bearer-or-loopback with `protect_metrics`) | Prometheus exposition |
| `/health` | `/health` | Public | Deep health: 10 infra components, every named instance, custom infra probes and business checkers |
| `/ready` | `/ready` | Public | Readiness; same aggregation as `/health` |
| `/live` | `/live` | Public | Static 200; liveness only, no probes |
| `/version` | `/version` | Public | Application version |
| `/info` | `/info` | Public | Application name and version |
| `/config` | `/config` | Bearer-or-loopback (guard first); 403 when `expose_config=false` | Redacted active configuration |
| `/services` | `/services` | Bearer-or-loopback | Registry pool snapshot |
| `/debug/pprof/` | opt-in | Bearer-or-loopback | `enable_pprof: true` |
| OpenAPI document | opt-in | Public | `enable_openapi: true`, path from `openapi_path` |

Health semantics: only `unhealthy` degrades the overall status; `not_configured` is
reported but healthy; backend error text is never returned (detail goes to the
server log); NATS/MQTT report `disconnected` when the local client is not connected.
Infra probes run concurrently under a 2s deadline and recover panics; business
checkers run sequentially under their own 2s budget. Concurrent `/health` and
`/ready` calls collapse through a `singleflight`; `health_cache_ttl` optionally adds
a TTL cache on top.

Access control: `auth_token` enables `Authorization: Bearer <token>` on `/config` and
`/services`; without a token those two accept loopback only *and* restrict the `Host`
header to loopback names, the listen address, or `allowed_hosts` (this defeats DNS
rebinding). Failed tokens are throttled per source IP. The Manager binds
`127.0.0.1:8888` by default; a public bind must be configured explicitly. Optional
`tls_cert_pem`/`tls_key_pem` serve HTTPS (TLS 1.2+; a half-configured pair fails
`Start`).

### Background Jobs & Concurrency

- **Cron** — `gocron/v2` scheduler with per-task `Timeout` watchdog and panic
  recovery.
- **Ticker** — fixed-interval jobs; `Stop` waits for the loop and Start-Stop-Start
  is supported.
- **Static Runner** — goroutine-pool task dispatcher. `Task()` blocks when full and
  must never be called from inside a handler (deadlock); `TryTask(task, timeout)`
  is the bounded alternative (`timeout <= 0` is non-blocking) and `Len()` reports
  queue depth.

A task `Timeout` is a watchdog: on expiry the run is reported as failed with
`job.ErrTaskTimeout`, but the leaked run cannot be killed. A panic is recovered and
reported as `job.ErrTaskPanic`. `job.Classify(err)` maps any error to the
`sicky_job_runs_total` result label (`ok`/`error`/`timeout`/`panic`) by identity,
not by message text, so a handler error that merely says "timed out" is counted as
an error.

### Security & API Plumbing

- **JWT** (`auth/jwt`) — HS256/384/512, RS256/384/512 and ES256/384/512 signers and
  verifiers; `exp` required by default; valid-method pinning; OIDC/JWKS through
  `NewVerifierWithKeyFunc`; HTTP, Fiber and gRPC middleware plus scope/role helpers.
- **Resilience** (`resilience`) — process-local token-bucket limiter, circuit
  breaker with a half-open probe, retry with backoff/jitter/retryability predicate,
  and a bulkhead semaphore, with HTTP/Fiber/gRPC adapters and metrics. Opt-in only.
- **OpenAPI** (`openapi`) — code-first OpenAPI 3.1 registry, reflection-based
  schemas, request-body validation middleware for both HTTP stacks, JSON/YAML/file
  export, optional Manager endpoint. No Swagger UI.
- **Static files & uploads** (`server/fileserve`) — one implementation shared by
  `server/http` and `server/fiber`: index files, optional browsing, SPA fallback,
  ETag/Last-Modified/Range, dotfile and symlink policy, UUIDv7 uploads with
  extension + sniffed-MIME allow lists, atomic writes and an optional read-only
  serve mount. Uploads have **no built-in authentication**.
- **CORS** — deny-by-default on both HTTP stacks, explicit wildcard rules,
  request-header echo, exposed headers, `Vary` correctness.
- **Security headers** — opt-in `security_headers` block: nosniff, frame options,
  CSP, Referrer-Policy, Permissions-Policy, TLS-only HSTS.
- **Migrations** — `sicky migrate` for SQL, Bun-backed Go migrations through the
  generated `cmd/migrate`, and a dialect matrix for PostgreSQL/MySQL/SQLite/MSSQL/
  DaMeng.

### MCP (Model Context Protocol)

- Built on the official Go SDK (`github.com/modelcontextprotocol/go-sdk`); there is
  no hand-written protocol or legacy SSE endpoint.
- Tools, Resources and Prompts, with tool hints (`readOnlyHint`, `destructiveHint`,
  `idempotentHint`, `openWorldHint`) forwarded to clients.
- Transports: stdio and Streamable HTTP (`sicky serve --transport http`). The HTTP
  transport is guarded by a bearer token and/or loopback + Host/Origin rules.
- JWT auth (`--jwt-secret` / `--jwt-public-key-file`) with per-tool
  `requiredScopes`; the verified principal is available to tool handlers and the
  HTTP guard checks the token on every request.
- `sicky mcp` exposes read-only framework tools (`sicky_version`, `sicky_info`,
  `sicky_doctor`, `sicky_config_validate`); `.mcp.json.example` shows the stdio
  client configuration.
- Tool calls are instrumented with `sicky_mcp_tool_calls_total{tool,result}` and
  `sicky_mcp_tool_duration_seconds{tool}`. See [`docs/mcp.md`](docs/mcp.md).

### CLI

All 12 commands are registered and implemented:

`serve|s`, `mcp`, `run|r`, `doctor`, `info|i`, `config|c`, `migrate`, `proto|p`,
`new|n`, `generate|g`, `version|v`, `help` — see [CLI](#cli).

---

## Installation

Requires Go 1.27.0 or later. Generated projects pin `go 1.27.0` as well.

```bash
go install github.com/go-sicky/sicky/cmd/sicky@latest
```

Or add it as a dependency:

```bash
go get github.com/go-sicky/sicky
```

---

## Quick Start

### 1. Create a configuration file

`config.json`:

```json
{
  "log_level": "info",
  "manager": {
    "address": "127.0.0.1:8888"
  }
}
```

`manager.enable` is tri-state: omit it and the manager runs because the block is
present; `false` turns it off; `true` is identical to omitting it. `"manager": {}`
is enough. In Go, `ManagerConfig.Enabled()` is the nil-safe accessor, and
`&sicky.Config{}` (Manager field nil) intentionally runs **without** a manager —
which also means no `/metrics` and no `/health`. `Run` warns when the block is
absent. `Options.DisableManager` is the programmatic override.

### 2. Write your service

`main.go`:

```go
package main

import (
    "errors"
    "log"

    "github.com/go-sicky/sicky"
    "github.com/go-sicky/sicky/server"
    "github.com/go-sicky/sicky/service"
    svcStandard "github.com/go-sicky/sicky/service/standard"
    srvFiber "github.com/go-sicky/sicky/server/fiber"
    "github.com/gofiber/fiber/v3"
)

func main() {
    if err := sicky.Init(&sicky.Options{
        AppName: "myapp",
        Version: "1.0.0",
    }); err != nil {
        if errors.Is(err, sicky.ErrVersionShown) || errors.Is(err, sicky.ErrHelpShown) {
            return // --version / --help: clean exit
        }
        log.Fatalf("init failed: %v", err)
    }

    // New() auto-registers via service.Set().
    svc := svcStandard.New(&service.Options{Name: "myapp"}, nil)

    // New() auto-registers via server.Set().
    srv := srvFiber.New(&server.Options{Name: "http-server"}, &srvFiber.Config{
        Address: ":8080",
    })

    srv.App().Get("/", func(c fiber.Ctx) error {
        return c.JSON(fiber.Map{"message": "Hello from Go-Sicky!"})
    })

    svc.Servers(srv)

    // Viper → struct, then run and block until a signal arrives.
    cfg := &sicky.Config{}
    if err := sicky.ConfigUnmarshal(cfg); err != nil {
        log.Fatalf("config unmarshal failed: %v", err)
    }
    if err := sicky.Run(cfg); err != nil {
        log.Fatalf("run failed: %v", err)
    }
}
```

`Init` returns `ErrVersionShown` / `ErrHelpShown` / `ErrAlreadyInitialized`; an
unknown flag is an error, not a process exit. `Run` returns a joined error after a
full shutdown. Generated projects add `-C/--config` handling, a migrate command,
auth and HTTP layering — see [`docs/cli.md`](docs/cli.md).

### 3. Run

```bash
go run .
```

Your API is at `http://localhost:8080/`, and the Manager serves health at
`http://localhost:8888/health` (plus `/metrics`, `/ready`, `/live`, `/version`,
`/info`).

---

## Architecture & Lifecycle

```
┌────────────────────────────────────────────────────────────────────┐
│                        sicky (orchestrator)                        │
│  Init():  flags (-C/--config, --config-type, -V/--version, -h)      │
│           + FlagSwitch bool extensions                             │
│           → Viper: local file (/etc, /etc/<app>, ~/.<app>, CWD)     │
│             or remote (consul://…), SICKY_ env, sensitive binds     │
│           → error (ContinueOnError; sentinels; never os.Exit)       │
│  Run():   validateConfig (clamp + Warn)                            │
│           → beforeStart hooks                                      │
│           → Infra (10) → Tracer → Registry (pool + watch + purge)   │
│           → Broker (3) → flag callbacks → Manager → Services.Start  │
│           → Registry.Register → afterStart hooks                    │
│           → wait (TERM/INT/QUIT/ABRT, HUP→reload, ctx cancel)       │
│           → beforeStop hooks → Deregister + Services.Stop (reverse) │
│           → Broker.Disconnect → Client.Disconnect + Clear           │
│           → Registry.Stop + Clear → Tracer.Stop → Manager.Stop      │
│           → Infra.Shutdown → afterStop hooks                        │
├────────────────────────────────────────────────────────────────────┤
│                          service.Service                           │
│   ┌──────────┐   ┌─────────────┐   ┌─────┐ (official SDK)          │
│   │ Standard │   │ Interactive │   │ MCP │                          │
│   └──────────┘   └─────────────┘   └─────┘                          │
├────────────────────────────────────────────────────────────────────┤
│  server.Server  ←→  broker.Broker  ←→  client.Client               │
│  job.Job        ←→  runner.Runner                                  │
├────────────────────────────────────────────────────────────────────┤
│  registry.Registry   tracer.Tracer (OTLP/gRPC | OTLP/HTTP |        │
│                                      Stdout | Uptrace + B3)        │
├────────────────────────────────────────────────────────────────────┤
│                           infra (10)                               │
│  Redis Bun Ristretto Badger Elastic ClickHouse Mongo MQTT NATS S3  │
└────────────────────────────────────────────────────────────────────┘
```

### Startup order

| Phase | Order |
|---|---|
| Hooks | `beforeStart` |
| Infra | Badger → Bun → ClickHouse → Elastic → MQTT → Mongo → NATS → Redis → Ristretto → S3 (each aborts the run on failure) |
| Tracer | OTLP/gRPC, OTLP/HTTP, Stdout or Uptrace; an invalid config is a Warn and tracing stays off |
| Registry | Consul / Redis / Local → `InitPool` → `Watch` → pool purge ticker |
| Broker | NATS → NSQ → JetStream |
| Flags | `FlagSwitch` callbacks |
| Manager | Enabled block starts the HTTP server (bind failures abort) |
| Services | Registration order via `service.Ordered()`; each service starts servers, brokers, jobs, registries, tracers, then registers its instance |

### Shutdown order

Service shutdown is the reverse of startup: `beforeStop` hooks, deregister and stop
services in reverse registration order (only services that actually started), then
disconnect brokers, disconnect and clear clients, stop and clear registries, stop
and clear the tracer, stop the manager, and shut down infra
(Ristretto → Badger → Elastic → NATS → Redis → Bun → ClickHouse → S3 → Mongo →
MQTT). Every error is joined into `Run`'s return value; nothing aborts the sequence.

A second signal cancels the context. The force-shutdown timeout is
`max(30s, manager.shutdown_timeout)`; on expiry it only cancels and logs — the
caller decides the process exit status.

### Hooks

| Hook | Signature | When |
|---|---|---|
| `sicky.BeforeStart` | `func(context.Context) error` | Before infra is built |
| `sicky.AfterStart` | `func(context.Context) error` | After services start and register |
| `sicky.BeforeStop` | `func(context.Context) error` | Before teardown begins |
| `sicky.AfterStop` | `func(context.Context) error` | After the full shutdown sequence |
| `sicky.OnReload` | `func(context.Context) error` | SIGHUP, in its own goroutine; the process keeps serving |
| `sicky.RegisterHealthChecker` | `func(context.Context) error` | Merged into `/health` and `/ready` |
| `sicky.RegisterInfraProbe` | `func(context.Context) error` | Extra infra probe in `/health` |
| `sicky.RegisterReloadable` | `func(*sicky.Config) error` | Framework reload pass, after settings are applied |

Server-level hooks (`server.Options.BeforeStart` etc.) take `func() error` — no
context — and run inside that server's `Start`/`Stop`. Hook failures are logged and
joined into the return value; they never abort a healthy process.

### Self-registration

Every component registers itself on construction:

```go
svc := svcStandard.New(...)   // → service.Set(svc)
srv := srvFiber.New(...)      // → server.Set(srv)
brk := brkNats.New(...)       // → broker.Set(brk)
```

The first registered instance becomes that package's default
(`package.Default()`), so the default depends on which constructor ran first — in
`Run` that is configuration order, not an explicit choice. `service.Ordered()` is
the deterministic start/stop order.

---

## Configuration

Go-Sicky uses [Viper](https://github.com/spf13/viper) for configuration: local
files, remote providers, environment variables and command-line flags.

### Command-line flags

- `--config` / `-C` — config name or path, default `config`. The short form is
  **uppercase `C`**. Accepts a local filename or `REMOTE://ADDR/PATH` (for example
  `consul://localhost:8500/app/config`).
- `--config-type` — format, default `json`. No short form.
- `--version` / `-V` — prints `AppName Version (Branch) Build Commit BuildTime` and
  returns `sicky.ErrVersionShown`.
- `-h` / `--help` — returns `sicky.ErrHelpShown`; the caller chooses the exit code.
- `sicky.Init(opts, switches...)` also registers extra boolean `FlagSwitch` flags
  with callbacks. A second `Init` returns `sicky.ErrAlreadyInitialized`.

⚠️ There is no lowercase `-c` flag. There is no `--config` default file creation.

### Startup options (`sicky.Options`)

| Field | Default | Meaning |
|---|---|---|
| `AppName` | `sicky` | Application name used in config search paths and the Manager `/info` response |
| `Version` / `Branch` / `Commit` / `BuildTime` | `latest` / `main` / empty | Printed by `-V`; `Version` is served by the Manager |
| `EnvPrefix` | `SICKY` | Environment-variable prefix |
| `DisableConfig` | false | Skip config-file loading entirely (code-driven configuration) |
| `DisableManager` | false | Never start the Manager even if a block is present |
| `WatchConfig` | false | Watch a local config file and `Reload` on change |
| `Silence` | false | Set the logger to `silence` |
| `MustInfra` | empty | Required infra (`component` or `component:instance`); missing ones fail `Run` |
| `MustBroker` / `MustRegistry` | false | Fail `Run` when no broker/registry is configured |
| `Context` | background | Cancelling it ends the signal wait and starts shutdown |

### Config file locations

Searched in order, with `<config>` defaulting to `config` and the extension
defaulting to `json`:

1. `/etc/<config>.<type>`
2. `/etc/<app-name>/<config>.<type>`
3. `$HOME/.<app-name>/<config>.<type>` (resolved through `os.UserHomeDir()`)
4. `./<config>.<type>`

A file loaded from the current working directory logs a Warn — make sure the CWD is
trusted. `Options.DisableConfig` skips loading entirely for code-driven setups, and
`Options.WatchConfig` watches a local file and reloads on change (viper owns the
watcher goroutine for the process lifetime; remote sources reload on SIGHUP only).

### Remote config

Prefix the path with a scheme:

```bash
-C consul://localhost:8500/myapp/config
```

Credentials embedded in the URL (`consul://user:pass@host/path`) are redacted with
`url.Redacted()` in logs.

### Environment variables

`SICKY_` is the default prefix (`Options.EnvPrefix` changes it); dots map to
underscores. Viper only resolves keys it already knows: keys present in the config
file and the explicitly bound sensitive keys (manager auth/TLS, tracer DSN/headers,
infra credentials, `log_level`, and similar — see `sensitiveEnvKeys` in `env.go`).
An ignored `SICKY_*` variable produces a Warn instead of disappearing.

```bash
SICKY_LOG_LEVEL=debug          # bound explicitly: works even if the file omits log_level
SICKY_INFRA_REDIS_PASSWORD=***   # bound explicitly (credential keys are pre-bound)
SICKY_MANAGER_ADDRESS=:9999    # only if manager.address exists in the file
SICKY_INFRA_REDIS_ADDR=localhost:6379   # only if infra.redis.addr exists in the file
```

The binding also works for scaffolded projects that nest the framework config under
`sicky`, and for named instances: `SICKY_INFRA_S3_INSTANCES_GALLERY_SECRET_KEY`
applies when the instance name is present in the file. A `-` in an instance name
appears in the environment variable name; prefer `_` for shell overrides.

### Core configuration

> The comments below are annotations, not JSON. Viper's JSON decoder rejects `//`,
> so delete them before use. Every `infra`, `registry` and `broker` block is
> **presence-means-enabled**: copying the whole example starts everything and then
> aborts on the placeholder DSNs. Keep one block per component you actually run.
>
> `server`, `service` and application blocks are **not** part of `sicky.Config`;
> the application reads them and passes its own typed config. `ConfigUnmarshal`
> supports either this flat layout or a `{"sicky": { ... }}` envelope.

```json
{
  "log_level": "info",

  "manager": {
    "address": "127.0.0.1:8888",
    "advertise_address": "",
    "expose_config": false,
    "auth_token": "",
    "allowed_hosts": [],
    "protect_metrics": false,
    "enable_pprof": false,
    "health_cache_ttl": 0,
    "enable_openapi": false,
    "tls_cert_pem": "",
    "tls_key_pem": "",
    "read_timeout": 10,
    "write_timeout": 10,
    "idle_timeout": 60,
    "shutdown_timeout": 5,
    "metrics_path": "/metrics",
    "health_path": "/health",
    "live_path": "/live",
    "ready_path": "/ready",
    "version_path": "/version",
    "info_path": "/info",
    "config_path": "/config",
    "service_pool_path": "/services",
    "openapi_path": "/openapi.json"
  },

  "infra": {
    "redis": {
      "addr": "localhost:6379",
      "username": "",
      "password": "",
      "db": 0,
      "enable_tls": false,
      "tls_skip_verify": false,
      "dial_timeout_sec": 5,
      "read_timeout_sec": 3,
      "write_timeout_sec": 3,
      "pool_size": 0,
      "min_idle_conns": 0
    },
    "bun": {
      "driver": "pg",
      "dsn": "postgres://postgres:postgres@localhost:5432/app?sslmode=disable",
      "debug": false,
      "verbose": false,
      "slow_duration": 0,
      "max_open_conns": 0,
      "max_idle_conns": 0,
      "conn_max_lifetime_sec": 0,
      "conn_max_idle_time_sec": 0
    },
    "badger":    { "path": "/tmp/badger" },
    "ristretto": { "num_counters": 10000000, "max_cost": 100000000, "buffer_items": 64 },
    "nats": {
      "url": "nats://localhost:4222",
      "token": "",
      "username": "",
      "password": "",
      "creds_file": "",
      "nkey_file": "",
      "enable_tls": false,
      "root_ca_file": "",
      "timeout_sec": 5,
      "reconnect_wait_sec": 2,
      "max_reconnects": 60
    },
    "mqtt": {
      "broker": "tcp://localhost:1883",
      "client_id": "",
      "username": "",
      "password": "",
      "enable_tls": false,
      "ca_file": "",
      "keep_alive_sec": 30,
      "connect_timeout_sec": 5,
      "clean_session": true
    },
    "elastic": {
      "addresses": ["http://localhost:9200"],
      "username": "",
      "password": "",
      "cloud_id": "",
      "api_key": "",
      "service_token": "",
      "certificate_fingerprint": "",
      "ca_cert_file": "",
      "timeout_sec": 5
    },
    "clickhouse": { "dsn": "clickhouse://localhost:9000/default" },
    "mongo": { "uri": "mongodb://localhost:27017", "db": "mydb", "max_pool_size": 0, "connect_timeout_sec": 0 },
    "s3": {
      "region": "us-east-1",
      "endpoint": "",
      "access_key": "",
      "secret_key": "",
      "session_token": "",
      "bucket": "",
      "use_path_style": false,
      "timeout": 5,
      "request_timeout_sec": 0
    }
  },

  "tracer": {
    "type": "grpc",
    "service_name": "",
    "service_version": "",
    "endpoint": "localhost:4317",
    "insecure": true,
    "headers": {},
    "sample_rate": 1.0,
    "trust_remote_sampled": false,
    "compress": false,
    "timeout": 30,
    "dsn": "",
    "pretty_print": false,
    "timestamps": false
  },

  "registry": {
    "pool_purge_interval": 60,
    "consul": { "endpoint": "http://localhost:8500" },
    "redis":  { "addr": "localhost:6379", "password": "", "db": 0, "pool_size": 0, "notify_key": "sicky:registry:notify", "instance_key": "sicky:registry:instances" },
    "local":  { "registry_file_path": "/tmp/sicky/registry", "cleanup_on_start": false, "stale_after": "0s" }
  },

  "broker": {
    "nats": { "url": "nats://localhost:4222" },
    "nsq": {
      "endpoint": "127.0.0.1:4150",
      "channel": "sicky",
      "max_in_flight": 10,
      "msg_timeout": 60,
      "max_attempts": 10,
      "compression": "none"
    },
    "jetstream": {
      "url": "nats://localhost:4222",
      "stream": { "name": "sicky", "subjects": ["*"], "max_consumers": 256 }
    }
  }
}
```

### Field notes

**Manager**

- `enable` is tri-state (`*bool`): omit = enabled because the block exists,
  `false` = disabled. `advertise_address` falls back to `address`.
- `enable_swagger` / `swagger_path` are **reserved, not implemented**: the fields
  exist and default, but the Manager does not serve Swagger. The Fiber server has
  its own working `enable_swagger`/`swagger_page_title`/`swagger_validator_url`.
- `allowed_hosts` adds Host header values accepted without a token (host or
  host:port); loopback names and the listen address are always accepted.
- `ReadHeaderTimeout` (5s) and `MaxHeaderBytes` (1 MiB) are hard-coded.
- Endpoint paths must be exact `http.ServeMux` paths: no trailing slash and no
  `{...}` wildcard. Invalid or colliding paths fail `Start`, and a collision with
  the pprof subtree is rejected.

**Infra**

- Redis: `tls_skip_verify` opts out of certificate verification and is for local
  testing; `dial/read/write_timeout_sec` and `pool_size`/`min_idle_conns` are
  go-redis settings.
- Bun: `driver` may be omitted when the DSN is unambiguous — `postgres://`,
  `postgresql://`, `unix://`, `dm://`, `sqlserver://`, or MySQL's
  `user:pass@tcp(...)`/`user:pass@unix(...)`; a bare path or key/value string still
  needs `driver` (`ErrBunDriverMissing`). An unknown driver aborts instead of
  falling back to PostgreSQL. `slow_duration` is a hook switch: `> 0` enables the
  query hook, `<= 0` leaves it off, negative aborts (`ErrBunSlowInvalid`). `debug`
  no longer implies `verbose`.
- NATS: exactly one auth method (token / user+password / creds file / NKey file);
  `root_ca_file` without `enable_tls` aborts; `max_reconnects: -1` retries forever;
  file paths are `os.Stat`-checked.
- MQTT: a password without a username aborts (`ErrMQTTPasswordOrphan`);
  `clean_session` is `*bool` (nil = paho default); a pinned CA with `enable_tls:
  false` aborts.
- Elastic: `addresses` or `cloud_id` is required; `timeout_sec` only bounds startup
  checks — per-request timeouts come from the caller's context.
- ClickHouse: `dsn` must use a `ch://` or `clickhouse://` scheme
  (`ErrClickHouseDSNInvalid`); an unparsable DSN is rejected instead of panicking.
- Mongo: database name precedence is explicit argument > `cfg.db` > URI path;
  health uses a `primary`-readpref ping.
- S3: `region` required; `bucket` optional; an `access_key` without `secret_key`
  (or a lone `session_token`) aborts; `endpoint` is for MinIO/LocalStack;
  `request_timeout_sec` is an HTTP-client bound, `timeout` bounds startup checks.
- Ristretto: `num_counters`, `max_cost` and `buffer_items` map directly to the
  Ristretto config.

**Tracer**

- `type`: `none` (default) | `grpc` | `http` | `stdout` | `uptrace`.
- `service_name` / `service_version` fall back to `AppName` / `Version`.
- `endpoint` is required for `grpc` and `http` (`ErrTracerNoEndpoint`); `stdout`
  does not use it; `uptrace` requires `dsn` (`ErrTracerNoDSN`).
- `insecure` is a plain bool: omitted or `false` means TLS. A plaintext collector
  (for example a local `localhost:4317`) needs `insecure: true`.
- `sample_rate` outside `(0, 1]` is refilled with `1.0`; Uptrace ignores it (the
  server samples). `trust_remote_sampled` follows a remote parent's sampling
  decision instead of re-sampling.
- `headers` become OTLP exporter headers (auth tokens belong here, never in logs);
  `pretty_print`/`timestamps` are Stdout-only.

**Registry**

- `pool_purge_interval` is seconds; `0`/absent fills 60, a **negative** value
  disables the refresh ticker.
- Consul tags are encoded losslessly (order preserved); Redis uses hash + Pub/Sub;
  Local requires an absolute path and optionally expires entries with
  `stale_after`.

**Broker**

- NATS and NSQ use their documented `url`/`endpoint`; JetStream adds a stream block
  whose `max_consumers` defaults to 256 and whose subjects are the stream's
  subject filters.
- A panicking NSQ or JetStream handler NAKs the message.

### Server configuration

`server` is application-owned. A typical block for all six implementations:

```json
{
  "server": {
    "fiber": {
      "address": "127.0.0.1:3000",
      "body_limit": 4194304,
      "read_timeout": "10s",
      "write_timeout": "10s",
      "idle_timeout": "60s",
      "shutdown_timeout": "10s",
      "trust_proxy": true,
      "cors": {
        "allowed_origins": [],
        "allowed_methods": [],
        "allowed_headers": [],
        "exposed_headers": [],
        "allow_credentials": false,
        "max_age": 86400
      },
      "security_headers": {
        "frame_options": "DENY",
        "referrer_policy": "no-referrer",
        "content_security_policy": "default-src 'self'",
        "permissions_policy": "camera=(), microphone=()",
        "hsts_max_age": 31536000,
        "hsts_include_subdomains": true
      }
    },
    "http": {
      "address": "127.0.0.1:9980",
      "body_limit": 4194304,
      "read_timeout": "10s",
      "read_header_timeout": "10s",
      "write_timeout": "10s",
      "idle_timeout": "60s",
      "max_header_bytes": 1048576,
      "shutdown_timeout": "10s"
    },
    "grpc": {
      "address": "127.0.0.1:44945",
      "connection_timeout": "300s",
      "keepalive_time": "2h",
      "keepalive_timeout": "20s",
      "enable_reflection": false,
      "shutdown_timeout": "10s"
    },
    "tcp": {
      "address": "127.0.0.1:9981",
      "read_timeout": 30,
      "max_sessions": 1024,
      "max_message_bytes": 1048576,
      "require_production_guards": true
    },
    "udp": {
      "address": "127.0.0.1:9982",
      "max_sessions": 1024,
      "max_packets_per_second": 100,
      "require_production_guards": true
    },
    "websocket": {
      "address": "127.0.0.1:9991",
      "path": "/conn",
      "origins": ["https://app.example.com"],
      "max_message_bytes": 4194304,
      "max_sessions": 1024,
      "trust_proxy": true
    }
  }
}
```

- HTTP/Fiber durations are `time.Duration` strings (`"10s"`); TCP/UDP/Manager
  durations are integer **seconds**. This historical split is deliberate — changing
  it would break existing configurations.
- `body_limit` defaults to 4 MiB and a non-positive value is refilled, so there is
  no opt-out in this version.
- TCP `max_message_bytes` is a per-connection cumulative receive cap (`0` =
  unlimited). UDP has no message cap but has `max_packets_per_second` and
  `max_sessions`. TCP/UDP defaults of `0` mean disabled/unlimited; set
  `require_production_guards: true` to turn the startup warning into an error.
- WebSocket `max_message_bytes` always has a limit (default 4 MiB) — raising it is
  the only way to allow larger messages. Empty `origins` means same-origin for
  browsers; `*` accepts every origin.
- `trust_proxy` trusts **loopback** proxies only; private/link-local ranges are
  never trusted. List a proxy elsewhere in `trust_proxy_proxies`.

### Reload

SIGHUP re-reads the configured source and applies only the reloadable subset:
`log_level`, `manager.auth_token`, `manager.protect_metrics`,
`manager.expose_config`, `manager.allowed_hosts` and `manager.health_cache_ttl`.
A read or parse failure changes nothing and keeps the previous configuration.
Infra, tracer, registry, broker, listeners, TLS, timeouts and endpoint paths need a
restart; a change is reported and ignored. `sicky.Reload()` performs the same pass
on demand, and `sicky.RegisterReloadable(name, fn)` adds application callbacks that
receive the freshly parsed `*sicky.Config`. See [`docs/reload.md`](docs/reload.md).

---

## API Examples

### Creating a service

```go
import (
    svcStandard "github.com/go-sicky/sicky/service/standard"
    "github.com/go-sicky/sicky/service"
)

svc := svcStandard.New(&service.Options{
    Name:    "user-service",
    Version: "1.0.0",
}, nil) // second arg *service.Config may be nil
```

`Standard`, `Interactive` and `MCP` share the same `service.Service` interface.
`Standard` and `MCP` configs support `disable_jobs`, `disable_server_register` and
`disable_tracing`; `Interactive` additionally has `startup_info`, `prompt`,
`prompt_color` and `stop_command`.

### Fiber HTTP server

```go
srv := srvFiber.New(&server.Options{Name: "api"}, &srvFiber.Config{
    Address:          ":8080",
    EnableSwagger:    true,
    SwaggerPageTitle: "My API",
})

srv.App().Get("/users", listUsers)
srv.App().Post("/users", createUser)
// Function middleware and route groups also work:
srv.App().Use(requestLogger)
```

### net/http (bunrouter) server

`server/http` exposes routes through the `Handler` interface; `App()` returns the
underlying `*http.Server` for lifecycle access:

```go
type usersHandler struct{}

func (h *usersHandler) Name() string { return "users.http" }
func (h *usersHandler) Type() string { return "http" }

func (h *usersHandler) Register(router *bunrouter.Router) {
    g := router.NewGroup("/users")
    g.GET("/", h.list)
    g.POST("/", h.create)
    g.GET("/:id", h.get)
}

srv := srvHTTP.New(&server.Options{Name: "http"}, &srvHTTP.Config{Address: ":9980"})
srv.Handle(&usersHandler{})
_ = srv.Use(resilience.HTTPLimit(limiter)) // must run before Start
```

`Use` rebuilds the router and re-attaches every already-registered handler, and it
returns `server.ErrServerRunning` after `Start`.

### CORS and security headers

Both HTTP stacks are deny-by-default: with empty `cors.allowed_origins` no
`Access-Control-Allow-Origin` header is emitted. `"*"` combined with
`allow_credentials: true` is rejected by `CORSConfig.Validate()` and the server
fails closed to deny-all.

```go
srv := srvFiber.New(&server.Options{Name: "api"}, &srvFiber.Config{
    Address: ":8080",
    CORS: &srvFiber.CORSConfig{
        AllowedOrigins:   []string{"https://app.example.com"},
        AllowedMethods:   []string{"GET", "POST", "PATCH"},
        AllowedHeaders:   []string{"Content-Type", "Authorization", "X-Api-Key"},
        ExposedHeaders:   []string{"X-Request-ID"},
        AllowCredentials: true,
        MaxAge:           86400,
    },
})
```

- Empty `allowed_methods` advertises `GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS,
  QUERY`.
- Empty `allowed_headers` echoes the browser's `Access-Control-Request-Headers`
  (falling back to `Content-Type, Authorization, X-Request-ID, B3` when the request
  names none), so a header the framework has never heard of cannot break preflight.
- Empty `exposed_headers` grants browser scripts no extra response headers.
- Preflight responses carry the correct `Vary` headers so a shared cache cannot
  replay one client's preflight to another.
- The deprecated `server/http.CORSMiddleware` is a deny-all alias; use
  `NewCORSMiddleware` with an explicit whitelist.

Security headers are opt-in and identical on both stacks; omitting the block leaves
response headers unchanged:

```go
SecurityHeaders: &server.SecurityHeadersConfig{
    FrameOptions:          "DENY",
    ContentSecurityPolicy: "default-src 'self'",
    ReferrerPolicy:        "no-referrer",
    PermissionsPolicy:     "camera=(), microphone=()",
    HSTSMaxAge:            31536000,
    HSTSIncludeSubDomains: true, // only sent over TLS
},
```

### Static files & uploads (HTTP + Fiber)

`server/http` and `server/fiber` share one implementation (`server/fileserve`), so
both stacks answer the same static/upload requests with the same status codes and
key headers (framework-native details such as a 405 body or a redirect body may
differ). Mounts are configuration-driven and registered on the first `Start()`,
after the business handlers.

```json
{
  "server": {
    "http": {
      "body_limit": 33554432,
      "static": [
        { "prefix": "/assets", "dir": "./public/assets", "cache_control": "public, max-age=3600" },
        { "prefix": "/", "dir": "./public", "spa": true }
      ],
      "upload": {
        "prefix": "/upload",
        "dir": "./data/uploads",
        "field": "file",
        "max_files": 10,
        "max_file_bytes": 10485760,
        "max_total_bytes": 33554432,
        "allowed_extensions": [".png", ".jpg", ".pdf"],
        "allowed_mime_prefixes": ["image/", "application/pdf"],
        "date_layout": "2006/01/02",
        "create_dir": true,
        "serve_prefix": "/uploads",
        "serve_cache_control": "public, max-age=3600"
      }
    }
  }
}
```

- `GET`/`HEAD` only (405 otherwise); index files (`index`), optional directory
  browsing (`browse`), optional SPA fallback (`spa`, only for `Accept: text/html`,
  so API clients still get a real 404), ETag/Last-Modified/Range with 304/206/416.
- Dotfiles and symlinks that leave the mount are denied (`dotfiles`,
  `follow_symlinks`); every local path goes through `os.Root`.
- Upload is opt-in (presence of the `upload` block). Files are stored as
  `<uuidv7>.<ext>`, checked against the extension allow list and the sniffed MIME
  type, and written atomically. **There is no built-in authentication** — put the
  endpoint behind an auth middleware or gateway.
- `max_total_bytes` defaults to the effective `body_limit`; an explicit larger value
  fails `Start()` with an error naming both fields.
- `serve_prefix` is empty by default, so uploaded files stay private. A public
  `serve_prefix` requires an extension or MIME allow list (or explicit
  `allow_unsafe_serve`); untrusted files are served with a CSP sandbox and
  non-raster types as `Content-Disposition: attachment`.
- Go API: `NewStatic(cfg)` and `NewUpload(cfg, bodyLimit)` return each stack's
  `Handler`; `Config.Static`/`Config.Upload` simply call them.

Full reference: [`docs/static-files-and-uploads.md`](docs/static-files-and-uploads.md).

### gRPC server

```go
srv := srvGrpc.New(&server.Options{Name: "grpc"}, &srvGrpc.Config{
    Address: ":9090",
})

pb.RegisterUserServiceServer(srv.App(), &userServer{})

// Config.UnaryInterceptors / StreamInterceptors seed the chain;
// Use / UseStream append to it before or after Start.
srv.Use(authUnary)
srv.UseStream(authStream)
```

The built-in chain runs recovery → tracing → access logger, then the application
chain (config entries first, then `Use` registration order), so access logging still
observes a rejection. `Use`/`UseStream` swap an atomic chain; the next RPC sees the
new one, an in-flight RPC keeps the one it started with. Nil interceptors are
ignored with a Warn instead of panicking.

### TCP server

```go
type MyHandler struct{}

func (h *MyHandler) OnConnect(sess *srvTCP.Session) error { return nil }

func (h *MyHandler) OnData(sess *srvTCP.Session, data []byte) error {
    return sess.Send([]byte("Echo: " + string(data)))
}

// ... also OnClose and OnError

srv := srvTCP.New(&server.Options{Name: "tcp"}, &srvTCP.Config{
    Address:         ":9981",
    BufferSize:      4096,
    MaxMessageBytes: 1 << 20, // optional per-connection cap; 0 = unlimited
})
srv.Handle(&MyHandler{})
```

TCP/UDP use capped exponential backoff with jitter for accept/read errors,
panic-isolate every `On*` callback, serialize `Send` with a write deadline, and
remove sessions from the pool as soon as a connection ends.

### UDP server

```go
type DatagramHandler struct{}

func (h *DatagramHandler) OnData(sess *srvUDP.Session, data []byte) error {
    return sess.Send(append([]byte("ack:"), data...))
}

srv := srvUDP.New(&server.Options{Name: "udp"}, &srvUDP.Config{
    Address:             ":9982",
    MaxSessions:         4096,
    MaxPacketsPerSecond: 1000,
})
srv.Handle(&DatagramHandler{})
```

A datagram's source address identifies its session (`SetKey` is available if the
application needs a different key); per-source rate limiting is keyed on the same
address and bounded to prevent the guard itself from exhausting memory.

### WebSocket server

```go
srv := srvWS.New(&server.Options{Name: "ws"}, &srvWS.Config{
    Address: ":9991",
    Path:    "/ws",
    Origins: []string{"https://app.example.com"}, // empty = same-origin browsers
})
srv.Handle(&MyWSHandler{})
```

Session sends take a message type: `sess.Send(websocket.TextMessage, data)`. The
server always enforces `max_message_bytes` (default 4 MiB), and its error/panic
handlers keep panic values out of the client and the log detail on the server.

### gRPC client (TLS + service discovery)

```go
// Direct dial. dial_timeout bounds one connection attempt; call_timeout adds a
// default deadline to unary RPCs whose context has none.
clt := cltGrpc.New(&client.Options{Name: "user-client"}, &cltGrpc.Config{
    Addr:        "127.0.0.1:9090",
    DialTimeout: 10 * time.Second,
    CallTimeout: 30 * time.Second,
})

// Service discovery: endpoints resolve from the registry pool
// (Instance.Servers[type == "grpc"]) and follow live pool updates.
disc := cltGrpc.New(&client.Options{Name: "user-client"}, &cltGrpc.Config{
    Service:  "user-service",
    Balancer: "round_robin",
})

// mTLS: both fields required — a half-configured pair fails fast
// (nil client, ErrIncompleteTLSConfig), never silent plaintext.
secure := cltGrpc.New(&client.Options{Name: "user-client"}, &cltGrpc.Config{
    Addr:       "10.0.0.5:9090",
    TLSCAPEM:   caPEM,
    TLSCertPEM: certPEM,
    TLSKeyPEM:  keyPEM,
})
defer secure.Disconnect()
```

`Disconnect` is idempotent; `Connect` after it returns `ErrClientDisconnected`.
`connection_timeout` is deprecated and ignored — use `dial_timeout`.

### HTTP client

```go
clt := cltHTTP.New(&client.Options{Name: "upstream"}, &cltHTTP.Config{
    Timeout:         30 * time.Second,
    DialTimeout:     10 * time.Second,
    IdleConnTimeout: 90 * time.Second,
    MaxIdleConns:    100,
    TLSCAPEM:        caPEM,
})

resp, err := clt.Do(req)
```

Each client owns its `http.Client` and `http.Transport`; `http.DefaultClient` and
its process-global pool are never used. A per-request dial override uses
`DoWithTransport(req, dial)` and rides on the request context, so two overrides on
one client cannot silently collapse to the first.

### TCP/UDP client (raw socket)

`client/tcp` and `client/udp` dial the socket and hand it to you. There is no
framing, codec, heartbeat or reconnect: those are application concerns.

```go
clt := cltTCP.New(&client.Options{Name: "tcp"}, &cltTCP.Config{Addr: "127.0.0.1:9981"})
if err := clt.Connect(); err != nil { /* ... */ }
defer clt.Disconnect()

conn := clt.Conn() // *net.TCPConn, nil when not connected
if conn == nil { /* not connected */ }
// Set your own deadlines and read/write the raw socket.
```

`Conn()` returns nil after `Disconnect`. Close through `Disconnect`, not the raw
socket, so the client's state stays consistent.

### Messaging (NATS)

```go
brk := brkNats.New(&broker.Options{Name: "nats"}, &brkNats.Config{
    URL: "nats://localhost:4222",
})
if err := brk.Connect(); err != nil { /* ... */ }

msg := &broker.Message{Topic: "orders.created"}
if err := msg.Format(myOrder); err != nil {
    return err
}

if err := brk.Publish("orders.created", msg); err != nil { /* ... */ }

if err := brk.Subscribe("orders.created", func(m *broker.Message) error {
    var order Order
    if err := m.Scan(&order); err != nil {
        return err
    }
    // process order...
    return nil
}); err != nil { /* ... */ }
```

`Message.Format` / `Scan` return a codec error and must be checked. A failed
`Format` leaves the message exactly as it was — same `Body`, same `Mime` — so
publishing after ignoring it ships whatever the message already carried rather than
an empty payload. `Scan` on a `Raw` message is a documented passthrough and returns
nil without decoding. A panicking NSQ/JetStream handler NAKs so the message is
redelivered instead of being lost.

JetStream adds a stream block:

```go
brk := brkJetstream.New(&broker.Options{Name: "jetstream"}, &brkJetstream.Config{
    URL: "nats://localhost:4222",
    Stream: &brkJetstream.StreamConfig{
        Name:         "orders",
        Subjects:     []string{"orders.>"},
        MaxConsumers: 256,
    },
})
```

### Background jobs

```go
j := jobCron.New(&job.Options{Name: "cleanup"}, &jobCron.Config{})
j.Add(&jobCron.Task{
    Expression: "0 0 * * *",
    Timeout:    5 * time.Minute, // optional watchdog: expiry reports failure
    Handler: func() error {
        return nil
    },
})
if err := j.Start(); err != nil { /* ... */ }
```

See [Background Jobs & Concurrency](#background-jobs--concurrency) for the watchdog
and classification semantics.

### Task runner (back-pressure)

```go
if err := r.TryTask(&runner.Task{Data: work}, 100*time.Millisecond); errors.Is(err, runner.ErrPoolFull) {
    // shed load: retry later or drop
}

_ = r.Len() // queued depth for observability
```

### Infrastructure

```go
import "github.com/go-sicky/sicky/infra"

// Always read singletons through the getters: they return nil when the
// component is not configured, and reading the exported globals directly
// races with Init*/Clear*/Shutdown*.
rdb := infra.GetRedis()
_ = rdb.Set(ctx, "key", "value", 0)
val, _ := rdb.Get(ctx, "key").Result()

// Bun (SQL)
_ = infra.GetBun().NewSelect().Model(&users).Scan(ctx)

// Ristretto (cache)
cache := infra.GetRistretto()
cache.Set("token:123", userData, 1)
cached, ok := cache.Get("token:123")

// Badger (KV)
_ = infra.GetBadger().Update(func(txn *badger.Txn) error {
    return txn.Set([]byte("key"), []byte("value"))
})

// Others: infra.GetMongoDB("mydb"), infra.GetS3(), infra.GetNATS(),
// infra.GetElastic(), infra.GetClickHouse(), infra.GetMQTT(), infra.GetBadger().
```

### Multi-instance infrastructure

Every infra component accepts optional named instances. They are complete configs
under `instances`; they do **not** inherit the top-level block.

```json
{
  "infra": {
    "s3": {
      "default_instance": "gallery",
      "instances": {
        "gallery": { "region": "us-east-1", "bucket": "gallery" },
        "avatars": { "region": "eu-west-1", "bucket": "avatars" }
      }
    }
  }
}
```

```go
// Configured with infra.redis.instances.cache / .session.
cache := infra.GetRedis("cache")
session := infra.GetRedis("session")

// S3 keeps the client and bucket together.
s3Client := infra.GetS3("gallery")
s3Bucket := infra.GetS3Bucket("gallery")

// No name still returns the shared singleton.
defaultRedis := infra.GetRedis()

// Clear one named reference, several, or all. None closes a connection;
// Shutdown* / sicky.Run owns closing.
infra.ClearRedis("cache")
infra.ClearRedis("session")
infra.ClearRedisAll()
```

- `InitX` builds the default and every declared instance at startup. Any named
  instance that fails to build aborts startup (fail-fast).
- `/health` reports `redis:cache`, `s3:gallery`, ... next to the base component;
  metrics use the same `component:name` label value. A named instance selected as
  the default keeps the component label for its operation hook, so per-component
  dashboards still see its operations.
- `default_instance` is ignored when the top-level config is complete.
  `no_default: true` creates only named instances on a fresh init; an
  already-registered singleton is kept first-wins.
- `GetS3Bucket(name)` returns the bucket for the shared singleton or a named
  instance. `GetS3("default")` is not a reserved alias: use `GetS3()` or
  `GetS3("")` for the singleton, or name an instance literally `default`.
- `sicky.Options.MustInfra` accepts `component` or `component:instance`
  (`s3:public`); the latter requires that exact instance to be registered.
- Ristretto is the exception: its top-level config is always the default, so
  `default_instance` is ignored there; `no_default` + `default_instance` is still a
  validation error.
- Named instances are initialized in sorted name order. Names that normalize to the
  same key inside one block are rejected (`ErrInstanceNameDuplicate`); a repeated
  `Init` keeps the first registration. Secrets can come from the environment, e.g.
  `SICKY_INFRA_S3_INSTANCES_GALLERY_SECRET_KEY`, when the instance name is present
  in the config file.

### Registry

```go
import "github.com/go-sicky/sicky/registry"

// Read the current discovery view (a deep copy).
instances, err := registry.Load()
if err != nil { /* ... */ }
for _, ins := range instances {
    for _, srv := range ins.Servers {
        // pick an endpoint
    }
}

// Register your own instance and follow live changes.
if err := registry.Register(&registry.Instance{
    ServiceName:      "user-service",
    AdvertiseAddress: "10.0.0.5",
    Servers: map[string]*registry.Server{
        "grpc": {Type: "grpc", AdvertiseAddress: "10.0.0.5", Port: 9090},
    },
}); err != nil { /* ... */ }

for range registry.NotifyChan() {
    // reload endpoints; the pool snapshot is a deep copy
}
```

`Deregister` of an absent instance is a no-op for every backend, so a double
shutdown does not turn a clean stop into a failed one. `Watch` after `Stop` returns
the backend's `ErrWatchStopped`.

### Lifecycle hooks and health

```go
sicky.BeforeStart(func(ctx context.Context) error {
    logger.Info("About to start services")
    return nil
})

sicky.AfterStop(func(ctx context.Context) error {
    logger.Info("All services stopped, cleaning up")
    return nil
})

// SIGHUP reload (process keeps serving; errors are logged, never fatal).
// The framework re-reads log_level and reloadable manager settings first.
sicky.OnReload(func(ctx context.Context) error {
    logger.Info("Reloading on SIGHUP")
    return nil
})

// Business health check, merged into /health and /ready.
sicky.RegisterHealthChecker("order-db", func(ctx context.Context) error {
    return orderStore.Ping(ctx)
})

// Application settings that can change without a restart.
sicky.RegisterReloadable("notify", func(cfg *sicky.Config) error {
    return notifier.Apply(cfg)
})
```

### Tracing

```json
{
  "tracer": {
    "type": "grpc",
    "endpoint": "localhost:4317",
    "insecure": true,
    "sample_rate": 0.1
  }
}
```

Fiber/HTTP/gRPC servers extract W3C TraceContext, Baggage and B3 through the unified
propagator and re-inject them downstream; the gRPC and HTTP clients inject on
outbound calls. `SkipPaths` defaults to `/health`, `/metrics` and `/docs` (an
explicitly empty list traces everything). `tracestate` is passed through only and is
never stored or sanitized.

### JWT authentication

```go
verifier, err := jwt.NewVerifier(&jwt.Config{
    Algorithm:    "RS256",
    PublicKeyPEM: publicKeyPEM,
    Issuer:       "https://issuer.example",
    Audience:     []string{"my-api"},
    Leeway:       30 * time.Second,
})

auth := jwt.NewAuthenticator(verifier)

// net/http (bunrouter)
_ = srvHTTP.Use(auth.HTTP, jwt.RequireScopeHTTP("read"))

// Fiber
srvFiber.App().Use(auth.Fiber, jwt.RequireScopeFiber("read"))

// gRPC (interceptors seed the chain before Start)
srvGRPC := srvGrpc.New(&server.Options{Name: "grpc"}, &srvGrpc.Config{
    UnaryInterceptors:  []grpc.UnaryServerInterceptor{auth.Unary(), jwt.RequireScopeUnary("read")},
    StreamInterceptors: []grpc.StreamServerInterceptor{auth.Stream(), jwt.RequireScopeStream("read")},
})
```

Inside a handler, `jwt.PrincipalFromContext(ctx)` returns the identity;
`Principal.HasScope`/`HasRole` are the common checks. Failures answer a generic
401/403 (`Unauthenticated`/`PermissionDenied` for gRPC) and never echo token detail.
See [`docs/auth.md`](docs/auth.md).

### Resilience

```go
limiter := resilience.NewLimiter(100, 200)       // 100/s, burst 200
breaker := resilience.NewBreaker(5, 10*time.Second)
bulkhead := resilience.NewBulkhead(32)

_ = srvHTTP.Use(
    resilience.HTTPLimit(limiter),
    resilience.HTTPBreaker(breaker),
    resilience.HTTPBulkhead(bulkhead),
)

err := resilience.Do(ctx, resilience.RetryPolicy{
    MaxAttempts: 3,
    BaseDelay:   50 * time.Millisecond,
    MaxDelay:    time.Second,
    Jitter:      true,
    Retryable:   func(err error) bool { return !errors.Is(err, ErrPermanent) },
}, callUpstream)
```

Adapters are opt-in and mounted by the application. Mount order is limiter →
breaker → bulkhead (cheapest rejection first, bulkhead closest to the work). HTTP
rejections are 429 (limit) and 503 (breaker/bulkhead); gRPC maps to
`ResourceExhausted` and `Unavailable`. HTTP retry only replays `GET`/`HEAD`. Metrics:
`sicky_resilience_decisions_total{primitive,result}` and
`sicky_resilience_duration_seconds{primitive}`. See
[`docs/resilience.md`](docs/resilience.md).

### OpenAPI (code-first)

```go
_ = openapi.Register(openapi.Operation{
    Method:      http.MethodGet,
    Path:        "/widgets",
    OperationID: "listWidgets",
    Summary:     "List widgets",
    Tags:        []string{"widgets"},
    Responses: map[string]openapi.Response{
        "200": {Description: "widget list"},
    },
})

_ = openapi.Register(openapi.Operation{
    Method:      http.MethodPost,
    Path:        "/widgets",
    OperationID: "createWidget",
    RequestType: Widget{}, // schema derived from the Go type
    Responses:   map[string]openapi.Response{"201": {Description: "created"}},
})

openapi.AddSecurityScheme("bearer", openapi.BearerAuth("access token"))

// Validate request bodies before the handler runs.
_ = srvHTTP.Use(srvHTTP.NewOpenAPIValidator(openapi.Default()))
```

Set `manager.enable_openapi: true` to serve the document at `openapi_path`. There is
no Swagger UI and no runtime route discovery; `Registry.ExportFile` writes JSON or
YAML for a build step. See [`docs/openapi.md`](docs/openapi.md).

### Migrations

```bash
sicky migrate up
sicky migrate down
sicky migrate status
sicky migrate status --json
sicky migrate create add_users        # SQL up/down pair
sicky migrate create --go add_owner   # Go migration in migrations/<stamp>_add_owner.go
```

SQL migrations live in `migrations/` and are applied by `sicky migrate`. Go
migrations must run through the project's generated `cmd/migrate` (the CLI cannot
import the project package):

```go
migrations := &bunmigrate.Migrations{}
runner, err := migrate.New(db, "migrations", migrate.WithMigrations(migrations))
```

Dialects: `postgres`, `mysql`, `sqlite`, `mssql`, `dameng`, selected with
`sicky generate model --dialect` and `sicky new --dialect`. See
[`docs/migrations.md`](docs/migrations.md).

### Errors (codes + generic envelope)

```go
import "github.com/go-sicky/sicky/utils"

_ = utils.RegisterErrorCode(40010, "order already paid", utils.StatusConflict)
err := utils.NewCodedError(40010, "", dbErr) // Unwrap-compatible
code := utils.CodeOf(err)                    // walks the chain, default 5000
_ = utils.StatusOf(code)                     // registered HTTP status

ok := utils.OkT(order)                       // success envelope
fail := utils.FailT[any](utils.CodeNotFound, "").
    WithRequestID(reqID)                     // message/status from the registry
```

---

## CLI

All 12 commands are registered and implemented (`cli/sicky.go` `Run()`). A bare
`sicky`, or a first argument starting with `-`, runs `serve`; an unknown command
exits 1.

| Command | Purpose |
|---|---|
| `serve` (alias `s`) | Run as MCP server (`--transport stdio\|http`, `--listen`, `--token`, `--allowed-hosts`, `--jwt-secret`, `--jwt-public-key-file`, `--jwt-algorithm`, `--jwt-issuer`, `--jwt-audience`, `--name`, `--version`) |
| `mcp` | Synonym of `serve` (same implementation, different usage label) |
| `run` (alias `r`) | Run the business project via `go run .` (`-C/--config`, `--config-type`, `-w/--watch`) |
| `doctor` | Check toolchain (go/protoc/docker), go.mod, config and ports (`--json`) |
| `info` (alias `i`) | Print version + runtime + module info (`--json`) |
| `config` (alias `c`) | `validate [--json]` / `init` / `show [--show-secrets]` / `hash-password` |
| `migrate` | `up` / `down` / `status [--json]` / `create <name> [--go]` |
| `proto` (alias `p`) | `build [--dir proto] [--dry-run]` / `new <name>` |
| `new` (alias `n`) | Scaffold a project (`--type standard\|mcp\|interactive`, `--module`, `--output/-o`, `--no-grpc`, `--fiber`, `--http`, `--no-auth`, `--model`, `--dialect`, `--license`, `--author`, `--copyright`, `--force`) |
| `generate` (alias `g`) | Generate code in an existing project (15 schematics) |
| `version` (alias `v`) | Print version information |
| `help` | Show usage |

### Scaffolding

```bash
# Standard microservice (project name is required positional arg)
sicky new myapp --type standard --module github.com/myorg/myapp

# Optional flags:
#   --output/-o <dir>        output directory (default ".")
#   --no-grpc                skip the gRPC server
#   --fiber / --fiber=false  add/skip Fiber (default true)
#   --http                   add net/http (bunrouter)
#   --no-auth                skip the auth/session example
#   --model User,Order       generate bun models and wire them in
#                            (requires --type standard and --http)
#   --dialect mysql          SQL dialect for --model migrations
#   --license / --author / --copyright
#   --force                  overwrite a non-empty target directory

# MCP server
sicky new my-mcp --type mcp --module github.com/myorg/my-mcp

# Interactive CLI service
sicky new my-cli --type interactive --module github.com/myorg/my-cli
```

The HTTP auth layering (`handler/auth.http.go`, `service/auth.go`) is generated
only when both `--type standard` and `--http` are selected; the session/JWT layer
(`app/session.go`) follows `--no-auth`. `sicky new` runs `git init` only when the
target is not already inside a git working tree, so scaffolding into a monorepo
never nests a second repository.

### `sicky generate`

Fifteen schematics:

| Schematic | Arguments / flags |
|---|---|
| `handler` | `<name> [--type fiber\|http]` |
| `model` | `<name>... [--output <dir>] [--force] [--no-wire] [--dialect ...]` — model, service, handler, DTOs, migration pair |
| `tool` | `<name>` |
| `resource` | `<name>` |
| `prompt` | `<name>` |
| `doc` | — |
| `server` | `<fiber\|http\|grpc\|tcp\|udp\|websocket> [name]` |
| `client` | `<http\|grpc\|tcp\|udp> [name]` |
| `service` | `<standard\|mcp\|interactive>` |
| `broker` | `<nats\|jetstream\|nsq>` |
| `job` | `<cron\|ticker> [name]` |
| `middleware` | `<name>` |
| `proto` | `<name>` |
| `config` | — |
| `docker` | — |

```bash
sicky generate handler User --type fiber
sicky generate model User --dialect postgres
sicky generate tool Search
sicky generate doc
sicky generate docker
```

### Running MCP and migrations

```bash
# stdio transport (stdout is the JSON-RPC channel; logs go to stderr)
sicky serve --transport stdio --name my-mcp

# Streamable HTTP: without --token only loopback peers are accepted.
sicky serve --transport http --listen 127.0.0.1:3000

# Remote HTTP clients need a bearer token (TLS is best terminated by a proxy).
sicky serve --transport http --listen 0.0.0.0:3000 --token "$SICKY_MCP_TOKEN"

# JWT-authenticated MCP with per-tool scopes
sicky serve --transport http --listen 127.0.0.1:3000 \
  --jwt-secret "$SICKY_JWT_SECRET" --jwt-issuer https://issuer.example --jwt-audience my-api

# Migrations
sicky migrate up
sicky migrate status
sicky migrate create add_users
go run ./cmd/migrate up   # Go migrations live in the project
```

### JSON output and exit codes

`doctor --json`, `info --json`, `config validate --json` and
`migrate status --json` print machine-readable objects on stdout and keep the exit
status meaningful. Errors go to stderr; an unreadable config has no JSON error
envelope (key off the exit code). `0` is success, `1` is failure, and `-h`/`--help`
/ `--version` return `0`. See [`docs/cli.md`](docs/cli.md).

---

## Package Reference

| Package | Description |
|---|---|
| `sicky` | Core orchestrator — `Init`, `Run`, `Reload`, `Viper`, `ConfigUnmarshal`, lifecycle hooks, `FlagSwitch`, `RegisterHealthChecker`, `RegisterInfraProbe`, `RegisterReloadable`, Manager, `Must*` requirements |
| `server` | Server interface + `server.Options`/hooks + `ErrInvalidAddress`/`ErrIncompleteTLSConfig`/`ErrServerRunning` |
| `server/fiber` | Fiber v3 implementation: CORS, security headers, static/upload, Swagger, access logs |
| `server/http` | net/http + bunrouter implementation: `Handler` registration, middleware `Use`, static/upload |
| `server/grpc` | gRPC implementation: TLS, recovery, tracing, access logs, `Use`/`UseStream`, reflection |
| `server/tcp` | Raw TCP server: sessions, message cap, production guards |
| `server/udp` | Raw UDP server: sessions, per-source rate limit |
| `server/websocket` | WebSocket server: origin policy, message cap, ping/idle reaper |
| `server/fileserve` | Stack-neutral static mount and upload policy shared by both HTTP implementations |
| `broker` | Broker interface + `Message`, `Format`/`Scan` contracts |
| `broker/nats`, `broker/jetstream`, `broker/nsq` | Broker implementations |
| `client` | Client interface + `ErrClientNotImplemented` |
| `client/grpc`, `client/http`, `client/tcp`, `client/udp` | Client implementations (gRPC TLS + registry discovery, `ErrClientDisconnected`; raw TCP/UDP `Conn()`) |
| `service` | Service interface + options/registry/ordering |
| `service/standard` | Background microservice |
| `service/interactive` | Interactive CLI service |
| `service/mcp` | Official-SDK MCP server (`SDKServer`), HTTP guard, JWT tool scopes |
| `registry` | Registry interface, `Pool`, `NotifyChan`, deep-copy snapshots |
| `registry/consul`, `registry/redis`, `registry/local` | Discovery backends (`registry/mdns` deprecated) |
| `tracer` | Tracer interface + unified W3C/B3 propagator |
| `tracer/grpc`, `tracer/http`, `tracer/stdout`, `tracer/uptrace` | Exporters |
| `infra` | 10 drivers + `instances.go` (named instances) + `infra.go` (shared `mu`, `Get*`/`Clear*`/`Shutdown*`) |
| `job` | Job interface + sentinels + `Classify` |
| `job/cron`, `job/ticker` | Job implementations |
| `runner` | Runner interface + `ErrPoolFull` |
| `runner/static` | Goroutine-pool runner |
| `logger` | slog-based structured logger + gRPC adapter |
| `metrics` | Prometheus `sicky_*` families, label guards and `Observe*` helpers |
| `migrate` | Bun migration runner: SQL files + `WithMigrations` for Go migrations |
| `resilience` | Limiter, breaker, retry, bulkhead + HTTP/Fiber/gRPC adapters |
| `openapi` | Code-first OpenAPI 3.1 registry, reflection schemas, validation, export |
| `auth/jwt` | JWT signer/verifier, `Principal`, HTTP/Fiber/gRPC middleware and scope helpers |
| `utils` | Metadata, networking, HTTP envelopes, error codes + `EnvelopeT[T]`, DSN redaction, backoff/log sampling, durations, closed-conn detection, debug helpers |
| `internal` | Request `Context` carriers; `internal/leakcheck` shared goleak policy |
| `cli` | All 12 `sicky` commands and the scaffold generator |
| `cmd/sicky` | Binary entry point (`os.Exit(cli.Run())`) |

---

## Observability & Operations

- **Metrics insertion points**: add a family in `metrics/metrics.go` and observe it
  where the outcome is known — servers after the handler returns (TCP/UDP/WebSocket
  per message around `OnData`), clients around the real RPC (`Invoke`/`NewStream`,
  `Do`), infra through `ObserveInfraOp`. `Call()` is a stub and must stay
  metric-free.
- **Cardinality**: `method` is normalized (`OTHER` for unknown), unmatched routes
  collapse to `unmatched`, and outbound hosts collapse to `other`; `uri`/`url`/`dsn`
  never enter labels. Topic labels are deliberately full-fidelity — watch the
  `/metrics` line count when adding high-cardinality topics.
- **Health**: business checks go through `RegisterHealthChecker`; custom infra probes
  through `RegisterInfraProbe`. Never start a separate metrics/health port —
  everything goes through the Manager.
- **Tracing**: `tracer.type` selects the exporter. Server interceptors extract and
  re-inject; `SkipPaths` avoids tracing probes. TCP/UDP/WebSocket have no tracing
  carrier by design.
- **Logs and secrets**: infra logs Info on success and Error on failure. DSN/URI
  userinfo, passwords, tokens, API keys and secrets never enter logs; DSNs go
  through `redactDSN()`, remote URLs through `url.Redacted()`, and `/config`
  redacts secret-shaped fields.
- **Goroutines**: every server/manager background goroutine uses `defer wg.Done()`;
  `go func()` carries no error return and logs internally. TCP uses two WaitGroups
  (accept vs connections) for a two-phase stop; Fiber uses `ShutdownWithTimeout`
  because a bare fasthttp `Shutdown` hangs on a custom listener.
- **gRPC interceptors**: built-ins are assembled in a single
  `ChainUnaryInterceptor`/`ChainStreamInterceptor` call; `Config.UnaryInterceptors`
  and `Use` append application middleware at runtime. `server/grpc/metadata.go`
  `NewMetadataInterceptor` is a deliberate no-op placeholder — do not wire it.

---

## Known Limitations

Kept as-is per the actual code — not deleted, not hidden:

- `registry/mdns/`: 100% commented out, kept as a memorial, unsupported, and no
  `zeroconf` dependency will be added.
- `server/grpc/metadata.go` `NewMetadataInterceptor`: a no-op placeholder,
  deliberately unwired.
- `logger/fiber.go`, `tracer/fiber.go`: deleted in the v3 migration (zero
  references); the Fiber side uses `server/fiber`'s built-in chain.
- Scaffold `tool.go.gotmpl` (`ReadResource`/`GetPrompt`) and
  `resource.go.gotmpl` (`CallTool`/`GetPrompt`) return an explicit
  `not implemented` error, not a silent `nil, nil`.
- `manager.enable_swagger` / `manager.swagger_path`: reserved, not implemented
  (Fiber's own Swagger fields work).
- No WebSocket client; `client/tcp` and `client/udp` are raw sockets with no
  framing/reconnect.
- No distributed lock, idempotency store, outbox/saga, OIDC discovery/JWKS refresh,
  GraphQL, gRPC-Gateway, DI container or feature flags — these belong to the
  application or a dedicated library.
- `service/interactive.Stop` cannot cancel an already-blocked stdin read.
- TCP `read_timeout` bounds the gap between reads, not connection lifetime.
- `job`/`runner` metrics use an opaque UUID `task` label.
- By-design defaults: the Manager binds `127.0.0.1:8888`; TLS is 1.2+ only; `0`
  means disabled/unlimited; gRPC keepalive and NATS reconnect limits stay
  opt-in/configured; a non-positive `BodyLimit` fills the default (no opt-out in
  this version); negative TCP/UDP timeouts, session counts and rate limits are
  clamped with a loud log rather than aborting startup; `--initdb` is a
  development bootstrap, not a production migration path.

More: [`docs/limitations.md`](docs/limitations.md).

---

## Development

There is **no CI** in this repository, so the verification gate is local.

```sh
make hook-install   # once per clone: sets git config core.hooksPath .githooks
make verify         # per-commit gate: fmt-check, vet, lint, build, race (~19s warm)
make full           # additionally tidy-check, vuln, cover — run before releasing
make help           # list every target
```

The pre-commit hook runs `make verify`, so a commit cannot land without it. Use
`git commit --no-verify` only when a failure is provably unrelated to the staged
change.

`golangci-lint` is the authoritative linter and formatter (`gofumpt` + `goimports`
on top of `gofmt`); the formatter gate is `golangci-lint fmt --diff`, not
`gofmt -l`. Blank-line, lowercase-log and modeline rules are documented in
[`AGENTS.md`](AGENTS.md) §3.8.

`make vuln` wraps `govulncheck`, which has no allowlist flag —
`scripts/vuln-allow.sh` diffs its findings against `.vuln-allow`, where each entry
carries the reason it is unreachable. A **new** advisory fails the check.

`AGENTS.md` holds the full agent-facing development guide (architecture, invariants,
conventions, decision log). Human documentation is indexed in
[`docs/README.md`](docs/README.md); the machine-readable index is
[`llms.txt`](llms.txt).

### Documentation map

| Document | Contents |
|---|---|
| [`docs/config.md`](docs/config.md) | Configuration keys, environment variables, Manager, reload |
| [`docs/cli.md`](docs/cli.md) | Commands, flags, JSON output and exit codes |
| [`docs/metrics.md`](docs/metrics.md) | Every `sicky_*` metric with its labels |
| [`docs/security.md`](docs/security.md) | Network exposure, security headers, uploads, auth boundaries |
| [`docs/auth.md`](docs/auth.md) | JWT signer/verifier and HTTP/Fiber/gRPC middleware |
| [`docs/resilience.md`](docs/resilience.md) | Limiter, breaker, retry, bulkhead and adapters |
| [`docs/openapi.md`](docs/openapi.md) | Code-first OpenAPI, schemas and validation |
| [`docs/reload.md`](docs/reload.md) | SIGHUP/file-watch reload and the reloadable subset |
| [`docs/migrations.md`](docs/migrations.md) | SQL/Go migrations and the dialect matrix |
| [`docs/mcp.md`](docs/mcp.md) | MCP transports, HTTP guard, tool scopes, annotations |
| [`docs/static-files-and-uploads.md`](docs/static-files-and-uploads.md) | Static mounts, upload endpoint and security model |
| [`docs/limitations.md`](docs/limitations.md) | Deliberate boundaries and known gaps |

---

## License

MIT © 2024 HereweTech Co.LTD
