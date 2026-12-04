# Go-Sicky

> 中文文档：[README-cn.md](./README-cn.md)

A modular, extensible Go framework for building robust microservices and networked applications.

[![Go Version](https://img.shields.io/badge/Go-1.26.10-00ADD8?style=flat&logo=go)](https://go.dev/)
[![License](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Go-Sicky provides a unified, pluggable architecture that abstracts away infrastructure, communication protocols, and service management, letting you focus on business logic.

---

## Features

### Multi-Protocol Servers
| Protocol | Implementation | Network | Default Address | Notes |
|---|---|---|---|---|
| HTTP (Fiber) | Fiber (gofiber/v3) | `tcp` | `:9990` | |
| gRPC | google.golang.org/grpc | `tcp` | `:0` (random) | OS-assigned ephemeral port; actual port registered via `listener.Addr()` |
| TCP | Raw socket | `tcp` | `:9981` | |
| UDP | Raw socket | `udp` | `:9980` | Same numeric port as net/http but different network — can coexist |
| WebSocket | Fiber + `gofiber/contrib/v3/websocket` | `tcp` | `:9991` | Path `/conn` by default |
| net/http | Standard library (bunrouter) | `tcp` | `:9980` | Same numeric port as UDP but different network — can coexist |

### Pluggable Infrastructure
| Component | Library | Purpose |
|---|---|---|
| Redis | go-redis/v9 | Cache / KV store |
| Bun | uptrace/bun | SQL ORM (Pg, MySQL, SQLite, MSSQL, DaMeng) |
| Ristretto | dgraph-io/ristretto/v2 | In-memory cache |
| Badger | dgraph-io/badger/v4 | Embedded KV store |
| Elasticsearch | elastic/go-elasticsearch/v9 | Full-text search |
| Clickhouse | uptrace/go-clickhouse | Analytics database |
| MongoDB | go.mongodb.org/mongo-driver/v2 | Document database |
| MQTT | eclipse/paho.mqtt.golang | IoT messaging |
| NATS | nats-io/nats.go | Messaging |
| S3 | aws-sdk-go-v2 | Object storage |

### Messaging & Brokers
- **NATS Core** — At-least-once pub/sub
- **NATS JetStream** — Persistent streams with configurable retention
- **NSQ** — Distributed, at-least-once messaging

### Service Discovery
- **Consul** — HashiCorp Consul Agent API
- **Redis** — Redis Hash + Pub/Sub notifications
- **Local** — Filesystem-based (JSON files + fsnotify)
- ~~mDNS~~ — Deprecated (`registry/mdns/` commented out, kept for reference; no longer supported)

### Observability
- **OpenTelemetry tracing** — OTLP/gRPC, OTLP/HTTP, Stdout exporters; B3 propagation
- **Uptrace** — Managed tracing via Uptrace SaaS
- **Prometheus metrics** — `sicky_`-prefixed RED metrics (server/client/broker/job/runner/registry/infra/manager) + 3 collectors (`build_info`, `go_collector`, `process_collector`) via Manager `/metrics`
- **Structured logging** — slog-based structured logger with a gRPC adapter. `logger.Level()` is only effective on a logger this package built, which is `NewGeneral(nil)` / `NewGRPC(nil)`: `NewGeneral()` adopts `slog.Default()` and `NewGeneral(l)` adopts `l`, and both own their own threshold, so `Level()` on those forms is a silent no-op. Configure the level on the logger you supply, and use `Enabled()` to ask what is actually enabled.
- **Manager endpoints** — 8 built-in endpoints: `/metrics` (public, Prometheus scraping), `/health` + `/ready` (10 infra + every named infra instance + registered business checkers; only `unhealthy` degrades; backend error text redacted), `/live` (static 200, liveness only), `/version`, `/info`, `/config` (gated by `expose_config`, secrets redacted, Bearer-or-loopback), `/services` (Bearer-or-loopback). Set `manager.auth_token` to require `Authorization: Bearer` on `/config` and `/services`; without a token those two are loopback-only. Optional `manager.tls_cert_pem`/`tls_key_pem` serve the manager over HTTPS.

### Background Jobs & Concurrency
- **Cron** — gocron/v2-based cron job scheduler
- **Ticker** — Interval-based task runner
- **Static Runner** — Goroutine-pool-based concurrent task dispatcher

### MCP (Model Context Protocol)
- Built-in MCP server implementation (JSON-RPC 2.0)
- Supports Tools, Resources, Prompts
- Pluggable transport: stdio or HTTP (SSE at `/mcp` + POST at `/mcp/message`)

### CLI
- All 11 commands are registered and implemented: `serve` (MCP server), `mcp` (alias of serve), `run` (`go run .`, `--watch` restarts), `doctor` (toolchain/config/port checks), `info` (runtime info), `config` (validate/init/show), `proto` (build/new), `new` (scaffold Standard / MCP / Interactive; `--model` wires bun models into a new standard project), `generate` (16 schematics), `version`, `help`

---

## Installation

Requires Go 1.26.10 or later (scaffolded projects pin `go 1.27.0`).

```bash
go install github.com/go-sicky/sicky/cmd/sicky@latest
```

Or add as a dependency:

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
    "enable": true,
    "address": "127.0.0.1:8888"
  }
}
```

`manager.enable` is tri-state: omit it and the manager runs (the block is present),
`false` turns it off, `true` is the same as omitting it. The same rule applies to
`"manager": {}` — an empty block is enough. See `ManagerConfig.Enabled()` for the
Go-side equivalent.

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
        if errors.Is(err, sicky.ErrVersionShown) {
            return // --version: version already printed
        }
        log.Fatalf("init failed: %v", err)
    }

    // Create service — New() auto-registers via service.Set()
    svc := svcStandard.New(&service.Options{Name: "myapp"}, nil)

    // Create HTTP server
    srv := srvFiber.New(&server.Options{Name: "http-server"}, &srvFiber.Config{
        Address: ":8080",
    })

    // Register routes
    srv.App().Get("/", func(c fiber.Ctx) error {
        return c.JSON(fiber.Map{"message": "Hello from Go-Sicky!"})
    })

    // Attach server to service
    svc.Servers(srv)

    // Load config (Viper → struct) and run — Run() blocks until signal
    cfg := &sicky.Config{}
    if err := sicky.ConfigUnmarshal(cfg); err != nil {
        log.Fatalf("config unmarshal failed: %v", err)
    }
    if err := sicky.Run(cfg); err != nil {
        log.Fatalf("run failed: %v", err)
    }
}
```

### 3. Run

```bash
go run main.go
```

Access the health endpoint at `http://localhost:8888/health` and your API at `http://localhost:8080/`.

---

## Architecture

```
┌──────────────────────────────────────────────────────────────┐
│                    sicky (Orchestrator)                       │
│  Init(): flags(--config/-C, --config-type, --version)          │
│        → Viper load (local /etc, /etc/<app>, $HOME/.<app>, . │
│          or remote consul://) + env SICKY_ + Must* checks     │
│        → returns error (never os.Exit; ErrVersionShown for -V)│
│  Run(): beforeStart → Infra(10) → Tracer(4) → Registry(3)     │
│        → Broker(3) → Flag callbacks → Manager(8 endpoints)    │
│        → Services.Start + Registry.Register → afterStart       │
│        → wait (TERM/INT/QUIT/ABRT shutdown, HUP reloads,      │
│          or Context cancel) → beforeStop → Services.Stop      │
│        → Broker.Disconnect → Registry.Stop → Tracer.Stop       │
│        → Manager.Stop → Infra.Close → afterStop               │
├──────────────────────────────────────────────────────────────┤
│                  service.Service                              │
│  ┌──────────┐  ┌─────────────┐  ┌─────┐                       │
│  │ Standard │  │ Interactive │  │ MCP │ (+ protocol)          │
│  └──────────┘  └─────────────┘  └─────┘                       │
├──────────────────────────────────────────────────────────────┤
│   server.Server  ←→  broker.Broker  ←→  client.Client        │
│   job.Job        ←→  runner.Runner                            │
├──────────────────────────────────────────────────────────────┤
│   registry.Registry    tracer.Tracer (OTLP/gRPC|HTTP, Stdout, │
│                                      Uptrace + B3)            │
├──────────────────────────────────────────────────────────────┤
│                       infra (10)                              │
│  Redis Bun Ristretto Badger Elastic Clickhouse                │
│  Mongo MQTT NATS S3                                           │
└──────────────────────────────────────────────────────────────┘
```

> Full lifecycle order: `sicky.go:507` (`Run`). See `AGENTS.md §2.1` for detailed phase breakdown.

### Self-Registration Pattern

Every component registers itself into a global pool on construction:

```go
svc := svcStandard.New(...)   // → service.Set(svc)
srv := srvFiber.New(...)      // → server.Set(srv)
brk := brkNats.New(...)       // → broker.Set(brk)
```

The orchestrator iterates all registered instances during `Run()`.

---

## Configuration

Go-Sicky uses [Viper](https://github.com/spf13/viper) for configuration, supporting local files and remote providers.

### Command-Line Flags

- `--config`/`-C` — **the short form is uppercase `C`**: config name, default `config`. Accepts a local filename or a remote `REMOTE://ADDR/PATH` store (e.g. `consul://localhost:8500/app/config`).
- `--config-type` — config format, default `json`. No short form.
- `--version`/`-V` — prints `AppName Version (Branch) Build Commit BuildTime` and returns `ErrVersionShown`; the caller exits 0. The library never calls `os.Exit`.
- `Init(opts, switches...)` also registers extra boolean `FlagSwitch` values. A second `Init` call returns `ErrAlreadyInitialized` (pflag registration is not idempotent).

⚠️ There is no lowercase `-c` flag.

### Config File Locations

Config files are searched in order (`sicky.go:254-261`):
1. `/etc/<config>.json`
2. `/etc/<app_name>/<config>.json`
3. `$HOME/.<app_name>/<config>.json`
4. `./<config>.json`

`<config>` defaults to `config` (`--config/-C` flag, `sicky.go:101`) and extension defaults to `json` (`--config-type` flag, `sicky.go:102`).

### Remote Config

Prefix the config path with a scheme for remote providers:

```bash
-C consul://localhost:8500/myapp/config
```

### Environment Variables

Environment overrides use the `SICKY_` prefix with dots replaced by underscores, but **only keys viper already knows resolve**: keys present in the config file, flag values, and the explicitly bound sensitive keys (manager auth/TLS, tracer DSN, infra credentials, ... — see `env.go`). A `SICKY_*` variable that resolves to no known key is ignored with a Warn, so the `SICKY_MANAGER_ADDRESS` example below only takes effect when the config file already defines `manager.address`:

```bash
SICKY_LOG_LEVEL=debug
SICKY_MANAGER_ADDRESS=:9999
SICKY_INFRA_REDIS_ADDR=localhost:6379
```

### Core Configuration

> The comments below are annotations for this document, not JSON. viper's
> `json` decoder rejects `//`, so delete them before use. Each infra/registry/
> broker block is **presence-means-enabled**: copying the whole example starts
> every component and aborts on the placeholder DSNs. Keep one block per
> component you actually run.

```json
{
  "log_level": "info",

  "manager": {
    "enable": true,
    "address": "127.0.0.1:8888",
    "advertise_address": "",
    "enable_swagger": false,
    "expose_config": false,
    "auth_token": "",
    "tls_cert_pem": "",   // optional HTTPS (PEM); both cert+key required, half-config fails Start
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
    "swagger_path": "/swagger.json",
    "config_path": "/config",
    "service_pool_path": "/services"
  },

  "infra": {
    // A present section means "enable it": missing required fields abort
    // startup (e.g. empty dsn/url/addr/broker, unknown bun driver).
    "redis":     { "addr": "localhost:6379", "username": "", "password": "", "db": 0, "enable_tls": false, "dial_timeout_sec": 5, "read_timeout_sec": 3, "write_timeout_sec": 3, "pool_size": 0, "min_idle_conns": 0 },
    // slow_duration is a hook switch, not a millisecond threshold: >0 enables
    // the query hook, <=0 leaves it off, negative aborts startup (ErrBunSlowInvalid)
    // driver may be omitted when dsn is an unambiguous form: postgres:// postgresql://
    // unix:// dm:// sqlserver:// or mysql's user:pass@tcp(...); bare paths and
    // key/value strings still need driver set explicitly (ErrBunDriverMissing).
    "bun":       { "driver": "pg", "dsn": "postgres://...", "debug": false, "verbose": false, "slow_duration": 0, "max_open_conns": 0, "max_idle_conns": 0, "conn_max_lifetime_sec": 0, "conn_max_idle_time_sec": 0 },
    "badger":    { "path": "/tmp/badger" },
    "ristretto": { "num_counters": 10000000, "max_cost": 100000000, "buffer_items": 64 },
    "nats":      { "url": "nats://localhost:4222", "token": "", "username": "", "password": "", "creds_file": "", "nkey_file": "", "enable_tls": false, "root_ca_file": "", "timeout_sec": 5, "reconnect_wait_sec": 2, "max_reconnects": 60 }, // -1 = retry forever
    "mqtt":      { "broker": "tcp://localhost:1883", "client_id": "", "username": "", "password": "", "enable_tls": false, "ca_file": "", "keep_alive_sec": 30, "connect_timeout_sec": 5 },
    "elastic":   { "addresses": ["http://localhost:9200"], "username": "", "password": "", "cloud_id": "", "api_key": "", "service_token": "", "ca_cert_file": "", "timeout_sec": 5 }, // timeout_sec = startup check only; per-request via ctx
    "clickhouse":{ "dsn": "clickhouse://..." },
    "mongo":     { "uri": "mongodb://localhost:27017", "db": "mydb", "max_pool_size": 0, "connect_timeout_sec": 0 }, // 0 = driver defaults
    "s3":        { "region": "us-east-1", "endpoint": "", "bucket": "", "use_path_style": false, "timeout": 5, "request_timeout_sec": 0 }, // region required; bucket optional; endpoint for MinIO/LocalStack; 0 = SDK default
    // Multi-instance: any component block may add
    //   "default_instance": "gallery",
    //   "no_default": false,
    //   "instances": { "gallery": { ...complete config... } }
    // Instances are complete configs and do not inherit the block above.
    // default_instance is ignored when the top-level config is complete;
    // no_default: true builds only named instances. Ristretto is the
    // exception: its top-level config is always the default, so
    // default_instance is ignored there.
  },

  "tracer": {
    "type": "grpc",          // none | grpc | http | stdout | uptrace
    "endpoint": "localhost:4317",
    "insecure": true,        // false or omitted = TLS; a plaintext collector (localhost:4317) needs true
    "sample_rate": 1.0,
    "compress": false,
    "timeout": 30,
    "dsn": "",                // uptrace only
    "pretty_print": false,    // stdout only
    "timestamps": false       // stdout only
  },

  "registry": {
    "pool_purge_interval": 60,
    "consul": { "endpoint": "http://localhost:8500" },
    "redis":  { "addr": "localhost:6379", "password": "", "db": 0 },
    "local":  { "registry_file_path": "/tmp/sicky/registry", "cleanup_on_start": false } // path must be absolute; cleanup only removes <uuid>.json
  },

  "broker": {
    "nats":      { "url": "nats://localhost:4222" },
    "nsq":       { "endpoint": "127.0.0.1:4150", "channel": "sicky" },
    "jetstream": { "url": "nats://localhost:4222", "stream": { "name": "sicky", "subjects": ["*"], "max_consumers": 256 } }
  }
}
```

---

## API Examples

### Creating a Service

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

### Fiber HTTP Server

```go
import (
    srvFiber "github.com/go-sicky/sicky/server/fiber"
    "github.com/go-sicky/sicky/server"
    "github.com/gofiber/fiber/v3"
)

srv := srvFiber.New(&server.Options{Name: "api"}, &srvFiber.Config{
    Address:        ":8080",
    EnableSwagger:  true,
    SwaggerPageTitle: "My API",
})

srv.App().Get("/users", listUsers)
srv.App().Post("/users", createUser)
```

> CORS is deny-by-default on both HTTP stacks: with empty `cors.allowed_origins` no `Access-Control-Allow-Origin` headers are emitted. Combining `"*"` with `allow_credentials: true` is rejected (`CORSConfig.Validate()`) and fails closed to deny-all. `allowed_headers` left empty makes the preflight echo the browser's `Access-Control-Request-Headers` (falling back to the framework headers when none are named), so a client header the framework has never heard of cannot break the preflight; `allowed_methods` defaults to `GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS, QUERY`; `exposed_headers` grants browser scripts read access to response headers such as `X-Request-ID`. Example:
>
> ```go
> srv := srvFiber.New(&server.Options{Name: "api"}, &srvFiber.Config{
>     Address: ":8080",
>     CORS: &srvFiber.CORSConfig{
>         AllowedOrigins:   []string{"https://app.example.com"},
>         AllowedHeaders:   []string{"Content-Type", "Authorization", "X-Api-Key"},
>         AllowedMethods:   []string{"GET", "POST", "PATCH"},
>         ExposedHeaders:   []string{"X-Request-ID"},
>         AllowCredentials: true,
>     },
> })
> ```

### Static Files & Uploads (HTTP + Fiber)

`server/http` and `server/fiber` share one implementation (`server/fileserve`), so both stacks answer the same static/upload requests identically. Mounts are configuration-driven and registered on the first `Start()`, after the business handlers.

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
        "max_file_bytes": 10485760,
        "allowed_extensions": [".png", ".jpg", ".pdf"],
        "allowed_mime_prefixes": ["image/", "application/pdf"],
        "serve_prefix": "/uploads"
      }
    }
  }
}
```

- `GET`/`HEAD` only; index files, optional directory browsing, optional SPA fallback (only for `Accept: text/html`, so API clients still get a real 404), ETag/Last-Modified/Range with 304/206/416.
- Dotfiles and symlinks that leave the mount are denied; every local path goes through `os.Root`.
- Upload is opt-in (presence of the `upload` block). Files are stored as `<uuidv7>.<ext>`, checked against the extension allow list and the sniffed MIME type, and written atomically. **There is no built-in authentication** — put the endpoint behind an auth middleware or gateway.
- `max_total_bytes` defaults to the effective `body_limit`; an explicitly larger value fails `Start()` with a message naming both fields.
- `serve_prefix` is empty by default, so uploaded files stay private until you opt in to a read-only mount.
- Go API: `NewStatic(cfg)` and `NewUpload(cfg, bodyLimit)` return the stack's `Handler`; `Config.Static` / `Config.Upload` simply call them.

Full reference: [`docs/static-files-and-uploads.md`](docs/static-files-and-uploads.md).

### gRPC Server

```go
import (
    srvGrpc "github.com/go-sicky/sicky/server/grpc"
    "github.com/go-sicky/sicky/server"
)

srv := srvGrpc.New(&server.Options{Name: "grpc"}, &srvGrpc.Config{
    Address: ":9090",
})

// Register your protobuf service
pb.RegisterUserServiceServer(srv.App(), &userServer{})
```

### gRPC Client (TLS + Service Discovery)

```go
import (
    cltGrpc "github.com/go-sicky/sicky/client/grpc"
    "github.com/go-sicky/sicky/client"
)

// Direct-dial mode
clt := cltGrpc.New(&client.Options{Name: "user-client"}, &cltGrpc.Config{
    Addr: "127.0.0.1:9090",
})

// Service-discovery mode: endpoints resolve from the registry pool
// (Instance.Servers[type==grpc]) and follow live pool updates
disc := cltGrpc.New(&client.Options{Name: "user-client"}, &cltGrpc.Config{
    Service:  "user-service",
    Balancer: "round_robin",
})

// mTLS: both fields required — a half-configured pair fails fast
// (nil client, ErrIncompleteTLSConfig), never silent plaintext
secure := cltGrpc.New(&client.Options{Name: "user-client"}, &cltGrpc.Config{
    Addr:       "10.0.0.5:9090",
    TLSCertPEM: certPEM,
    TLSKeyPEM:  keyPEM,
})
defer secure.Disconnect()
```

### TCP/UDP Server

```go
import (
    srvTCP "github.com/go-sicky/sicky/server/tcp"
)

type MyHandler struct{}

func (h *MyHandler) OnConnect(sess *srvTCP.Session) error {
    logger.Info("Client connected")
    return nil
}

func (h *MyHandler) OnData(sess *srvTCP.Session, data []byte) error {
    sess.Send([]byte("Echo: " + string(data)))
    return nil
}

// ... implement OnClose, OnError

srv := srvTCP.New(&server.Options{Name: "tcp"}, &srvTCP.Config{
    Address:    ":9981",
    BufferSize: 4096,
    // MaxMessageBytes: 1 << 20, // optional per-connection receive cap (0 = unlimited)
})
srv.Handle(&MyHandler{})
```

### WebSocket Server

```go
import (
    srvWS "github.com/go-sicky/sicky/server/websocket"
)

srv := srvWS.New(&server.Options{Name: "ws"}, &srvWS.Config{
    Address: ":9991",
    Path:    "/ws",
})
srv.Handle(&MyWSHandler{})
```

### Messaging (NATS)

```go
import (
    brkNats "github.com/go-sicky/sicky/broker/nats"
    "github.com/go-sicky/sicky/broker"
)

// Publish
brk := brkNats.New(&broker.Options{Name: "nats"}, &brkNats.Config{
    URL: "nats://localhost:4222",
})
brk.Connect()

msg := &broker.Message{Topic: "orders.created"}
if err := msg.Format(myOrder); err != nil {
    return err
}

brk.Publish("orders.created", msg)

// Subscribe
brk.Subscribe("orders.created", func(m *broker.Message) error {
    var order Order
    if err := m.Scan(&order); err != nil {
        return err
    }

    // process order...
    return nil
})
```

`Message.Format` / `Scan` return a codec error and must be checked. A failed
`Format` leaves the message exactly as it was — same `Body`, same `Mime` — so
publishing after ignoring it ships whatever the message already carried rather
than an empty payload. `Scan` on a `Raw` message is a documented passthrough and
returns nil without decoding.

### Background Jobs

```go
import (
    jobCron "github.com/go-sicky/sicky/job/cron"
    "github.com/go-sicky/sicky/job"
)

j := jobCron.New(&job.Options{Name: "cleanup"}, &jobCron.Config{})
j.Add(&jobCron.Task{
    Expression: "0 0 * * *",
    Timeout:    5 * time.Minute, // optional watchdog: expiry reports failure (leaked run can't be killed)
    Handler: func() error {
        // daily cleanup
        return nil
    },
})
j.Start()
```

A task `Timeout` is a watchdog: on expiry the run is reported as failed and
`job.ErrTaskTimeout` is returned, but the run itself cannot be killed and keeps
going in the background. Handlers that panic are recovered and reported as
`job.ErrTaskPanic`. Both are sentinels, so `errors.Is` distinguishes a watchdog
verdict from a handler failure — and `job.Classify(err)` maps any error to the
`sicky_job_runs_total` label (`ok`/`error`/`timeout`/`panic`) by identity
rather than by message text. A handler whose own error merely mentions "timed
out" is counted as an error, which is what it is.

### Task Runner (back-pressure)

`Static.Task()` blocks when the queue is full — never call it from inside a Handler (deadlock). Use `TryTask` for bounded enqueue:

```go
if err := r.TryTask(&runner.Task{Data: work}, 100*time.Millisecond); errors.Is(err, runner.ErrPoolFull) {
    // shed load: retry later or drop
}
_ = r.Len() // queued depth for observability
```

### Infrastructure

```go
import "github.com/go-sicky/sicky/infra"

// Singletons are read through the getters: they return nil when the
// component is not configured, and reading the exported globals
// directly races with Init*/Clear* (a shutdown or a second Run()).
rdb := infra.GetRedis()
_ = rdb.Set(ctx, "key", "value", 0)
val, _ := rdb.Get(ctx, "key").Result()

// Bun (SQL)
_ = infra.GetBun().NewSelect().Model(&users).Scan(ctx)

// Ristretto (cache)
cache := infra.GetRistretto()
cache.Set("token:123", userData, 1)
cached, ok := cache.Get("token:123")

// Badger (KV store)
_ = infra.GetBadger().Update(func(txn *badger.Txn) error {
    return txn.Set([]byte("key"), []byte("value"))
})

// Others: infra.GetMongoDB("mydb"), infra.GetS3(), infra.GetNats(), ...
```

#### Multi-instance infrastructure

Every infra component accepts optional named instances. They are complete
configs under `instances`; they do **not** inherit the top-level block.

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
_ = cache
_ = session

// S3 keeps the client and bucket together; fetch both for a storage provider.
s3Client := infra.GetS3("gallery")
s3Bucket := infra.GetS3Bucket("gallery")
_ = s3Client
_ = s3Bucket

// No name still returns the shared singleton.
defaultRedis := infra.GetRedis()

// The shared singleton can be one of the instances:
//   "default_instance": "cache"
// is ignored when the top-level redis block is complete.
_ = defaultRedis

// Clear one named reference, or all references (neither closes a connection;
// ShutdownX / sicky.Run owns closing).
infra.ClearRedis("cache")
infra.ClearRedisAll()
```

- `initX` builds the default and every declared instance at startup. Any
  named instance that fails to build aborts startup (fail-fast).
- `/health` reports `redis:cache`, `s3:gallery`, ... next to the base
  component; metrics use the same `component:name` label value. A named
  instance selected as the default keeps the component label for its
  operation hook, so per-component dashboards still see its ops.
- `default_instance` is ignored when the top-level config is complete.
  `no_default: true` creates only named instances on a fresh init; an
  already-registered singleton is kept first-wins.
- `GetS3Bucket(name)` returns the bucket for the shared singleton or a named
  instance. `GetS3("default")` is not a reserved alias: use `GetS3()` or
  `GetS3("")` for the singleton, or name an instance literally `default`.
- `sicky.Options.MustInfra` accepts `component` or `component:instance`
  (`s3:public`); the latter requires that exact instance to be registered.
- Ristretto is the exception: its top-level config is always the default, so
  `default_instance` is ignored there; use `no_default` to omit the default
  cache. `no_default` + `default_instance` is still a validation error.
- Named instances are initialized in sorted name order. Names that normalize
  to the same key inside one block are rejected (`ErrInstanceNameDuplicate`);
  a repeated `Init` keeps the first registration (first-wins). Their secrets
  can be supplied by environment, e.g.
  `SICKY_INFRA_S3_INSTANCES_GALLERY_SECRET_KEY`, when the instance name is
  present in the config file. A name containing `-` also puts `-` in the
  environment variable name; prefer `_` if you plan to use env overrides from a
  shell.

### Lifecycle Hooks

```go
sicky.BeforeStart(func(ctx context.Context) error {
    logger.Info("About to start services")
    return nil
})

sicky.AfterStop(func(ctx context.Context) error {
    logger.Info("All services stopped, cleaning up")
    return nil
})

// SIGHUP reload (process keeps serving; errors are logged, never fatal)
sicky.OnReload(func(ctx context.Context) error {
    logger.Info("Reloading on SIGHUP")
    return nil
})

// Business health check, merged into /health and /ready
sicky.RegisterHealthChecker("order-db", func(ctx context.Context) error {
    return orderStore.Ping(ctx)
})
```

### Errors (codes + generic envelope)

```go
import "github.com/go-sicky/sicky/utils"

_ = utils.RegisterErrorCode(40010, "order already paid", utils.StatusConflict)
err := utils.NewCodedError(40010, "", dbErr) // Unwrap-compatible
code := utils.CodeOf(err)                    // walks the chain, default 5000

ok := utils.OkT(order)                       // success envelope
fail := utils.FailT[any](utils.CodeNotFound, "").
    WithRequestID(reqID)                     // message/status from registry
```

---

## CLI

All 11 commands are registered and implemented (`cli/sicky.go` `Run()`):

| Command | Purpose |
|---|---|
| `serve` (alias `s`) | Run as MCP server (`--transport stdio\|http`, `--listen`, `--token`, `--allowed-hosts`, `--name`, `--version`) |
| `mcp` | Synonym of `serve` (same implementation, different usage label) |
| `run` (alias `r`) | Run the business project via `go run .` (`-C/--config`, `--config-type`, `-w/--watch` restarts on `*.go` change) |
| `doctor` | Check toolchain (go/protoc/docker), go.mod, config, ports |
| `info` (alias `i`) | Print version + runtime + module info |
| `config` (alias `c`) | Config helpers: `validate` / `init` / `show` |
| `proto` (alias `p`) | Protobuf helpers: `build` / `new` |
| `new` (alias `n`) | Scaffold a project (`--type standard\|mcp\|interactive`, `--module`, `--output/-o`, `--no-grpc`, `--fiber`, `--http`, `--model`) |
| `generate` (alias `g`) | Generate code in an existing project (16 schematics, see below) |
| `version` (alias `v`) | Print version information |
| `help` | Show usage |

```bash
# Scaffold a new standard microservice (project name is required positional arg)
sicky new myapp --type standard --module github.com/myorg/myapp
# Optional: --output/-o <dir> (default "."), --no-grpc, --fiber/--fiber=false, --http
# --model User,Order: generate bun models and wire them into the new project
# (requires --type standard and --http; the app/auth/HTTP layering —
# handler/auth.http.go, service/auth.go, app/ — is generated only when both
# are selected, and --no-auth drops the auth example)

# Scaffold an MCP server
sicky new my-mcp --type mcp --module github.com/myorg/my-mcp

# Generate code (16 schematics: handler, model, tool, resource, prompt, doc,
# server, client, service, broker, job, middleware, proto, config, docker, k8s)
sicky generate handler User --type fiber   # or --type http
sicky generate model User                  # bun model; flags: --output <dir>, --force, --no-wire
sicky generate tool Search
sicky generate resource Article
sicky generate prompt Greet
sicky generate doc
sicky generate config
sicky generate docker
sicky generate k8s

# Run as MCP server (transport: stdio or http)
sicky serve --transport stdio --name my-mcp
sicky serve --transport http --listen :3000

# Run the business project (watch mode restarts on *.go changes)
sicky run --watch

# Print version / help
sicky version
sicky help        # also: sicky serve -h, sicky new -h
```

---

## Package Reference

| Package | Description |
|---|---|
| `sicky` | Core orchestrator — `Init()` (returns error; `ErrVersionShown`/`ErrAlreadyInitialized` sentinels), `Run()` (returns joined error, graceful shutdown), `Viper()`, `ConfigUnmarshal()`, lifecycle hooks (`Before/AfterStart/Stop`, `OnReload` on SIGHUP), `FlagSwitch`, Manager |
| `server` | Server interface + Fiber, gRPC, net/http (bunrouter), TCP, UDP, WebSocket implementations |
| `server/fileserve` | Stack-neutral static mount and upload policy shared by the two HTTP implementations |
| `broker` | Broker interface + NATS, JetStream, NSQ implementations |
| `client` | Client interface + gRPC, HTTP, TCP, UDP, WebSocket implementations (gRPC supports TLS 1.2+ mTLS fail-fast and registry-based service discovery) |
| `service` | Service interface + Standard (background), Interactive (CLI), MCP (+ `mcp/protocol`) |
| `registry` | Registry interface + Consul, Redis, Local (file JSON) — `mdns` deprecated (commented, kept) |
| `tracer` | Tracer interface + OTLP/gRPC, OTLP/HTTP, Stdout, Uptrace (Fiber side uses the built-in `server/fiber` tracer middleware) |
| `infra` | Infrastructure drivers (Redis, Bun, Ristretto, Badger, Elasticsearch, Clickhouse, MongoDB, MQTT, NATS, S3) — 12 files (10 drivers + `instances.go` + `infra.go` shared `mu`/`Get*`/`Clear*`), no interface |
| `job` | Job interface + Cron (gocron), Ticker implementations |
| `runner` | Runner interface + Static goroutine pool implementation |
| `logger` | Structured logger (slog-based) with a gRPC adapter |
| `metrics` | Prometheus `sicky_*` RED metrics (server/client/broker/job/runner/registry/infra/manager) + 3 collectors (`build_info`, `go_collector`, `process_collector`) |
| `utils` | Helpers — `metadata`, `net` (IP/`Net2fd`), `http` envelopes, `debug`, `misc` |
| `internal` | Internal request `Context` (ID, AppName, broker/registry/tracer/logger carriers) |
| `cli` | CLI entry point — all 11 `sicky` commands (`serve`/`s`, `mcp`, `run`/`r`, `doctor`, `info`/`i`, `config`/`c`, `proto`/`p`, `new`/`n`, `generate`/`g`, `version`/`v`, `help`; `cli/sicky.go`) |
| `cmd` | Binary entry point (`cmd/sicky/main.go`) |

---

## Development

There is **no CI** in this repository, so the verification gate is local.

```sh
make hook-install   # once per clone: sets git config core.hooksPath .githooks
make verify         # per-commit gate: fmt-check, vet, lint, build, race (~19s warm)
make full           # additionally tidy-check, vuln, cover — run before releasing
make help           # list every target
```

Reference and historical documents are indexed in [`docs/README.md`](docs/README.md).

The pre-commit hook runs `make verify`, so a commit cannot land without it. Use `git commit --no-verify` only when a failure is provably unrelated to the staged change.

`golangci-lint` is the authoritative linter and the only thing enforcing the code-format rules (blank line after block-then-code, blank line above `return`, lowercase log messages). Note that the formatter gate is `golangci-lint fmt --diff`, not `gofmt -l`: `.golangci.yml` additionally enables `gofumpt` and `goimports`.

`make vuln` wraps `govulncheck`, which has no allowlist flag — `scripts/vuln-allow.sh` diffs its findings against `.vuln-allow`, where each entry carries the reason it is considered unreachable. A **new** advisory fails the check.

`AGENTS.md` holds the full agent-facing development guide (architecture, conventions, lifecycle ordering).

---

## Observability & Operations

- **Metrics**: when adding a server/client protocol, add a counter in `metrics/metrics.go` and observe it at the correct insertion point — for servers in the access-log interceptor/middleware **after the handler returns** (status and duration are then known; TCP/UDP/WebSocket observe per message inside the `OnData` loop), for clients around the real RPC (`Invoke`/`Do`); `Call()` is a stub and must stay metric-free.
- **Health**: business checks go through `RegisterHealthChecker`, which merges them into `/health` + `/ready` (same 2s context, error text redacted). Never start a separate metrics/health port — everything goes through the Manager.
- **Tracing**: `tracer.type` selects `grpc|http|stdout` for standard OTLP (explicit exporter + provider) and `uptrace` for the uptrace-go SDK (which owns its provider). Server interceptors (fiber/http/grpc) extract through the unified propagator and re-inject W3C + B3 downstream; `tracestate` is passed through only, never stored or sanitized. `SkipPaths` defaults to skipping `/health`, `/metrics`, `/docs` (explicitly empty means trace everything).
- **Logs & secrets**: infra logs Info on success and Error on failure; DSN/URI userinfo, passwords, tokens, api-keys and secrets never enter logs (DSNs go through `redactDSN()`, everything else records only endpoint/username). Remote addresses such as `consul://user:pass@...` are `Redacted()` automatically.
- **Goroutines**: every server/manager background goroutine uses `defer wg.Done()`, `go func()` carries no `error` return, and errors are logged internally. TCP splits its WaitGroups into accept and connection phases for a two-phase stop; fiber uses `ShutdownWithTimeout` (a bare `fasthttp Shutdown` hangs on a custom listener).
- **gRPC interceptors**: tracing + logging are merged into a **single** `ChainUnaryInterceptor(tracing, logging)` / `WithChainUnaryInterceptor` (repeated `Chain` calls append rather than overwrite on grpc ≥ v1.83.2, but a single call is version-proof); streaming RPCs must pair `ChainStreamInterceptor` / `WithChainStreamInterceptor` (tracing + logging + counters). `NewMetadataInterceptor` in `server/grpc/metadata.go` is a deliberate no-op placeholder — do not wire it.

---

## Known Reserves & Unreachable Features

Kept as-is per the actual code — not deleted, not hidden:

- `registry/mdns/`: 100% commented out, kept as a memorial, unsupported, and no `zeroconf` dependency will be added.
- `server/grpc/metadata.go` `NewMetadataInterceptor`: a no-op placeholder, deliberately unwired.
- `logger/fiber.go`, `tracer/fiber.go`: deleted in the v3 migration (zero references); the Fiber side uses `server/fiber`'s built-in chain.
- The scaffold's `tool.go.gotmpl` (`ReadResource`/`GetPrompt`) and `resource.go.gotmpl` (`CallTool`/`GetPrompt`) return an explicit `not implemented` error (matching `project/mcp/handler.go.gotmpl`), not a silent `nil, nil`.
- `manager.enable_swagger` / `swagger_path`: kept unimplemented (see above).
- By-design defaults: the Manager binds `127.0.0.1:8888` (loopback only — an external bind must be configured explicitly); TLS is 1.2+ only; `0` means disabled/unlimited; gRPC keepalive, NATS exhaustion and friends stay as they are; a non-positive `BodyLimit` fills the default (no opt-out in this version); negative TCP/UDP timeouts, session counts and rate limits are clamped with a loud log rather than aborting startup.

---

## License

MIT © 2024 HereweTech Co.LTD
