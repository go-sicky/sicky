# Go-Sicky（中文文档）

> 英文原版：[README.md](./README.md) · Agent 开发指南：[AGENTS.md](./AGENTS.md)

一个模块化、可扩展的 Go 微服务与网络应用框架。

[![Go Version](https://img.shields.io/badge/Go-1.27.0-00ADD8?style=flat&logo=go)](https://go.dev/)
[![License](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Go-Sicky 把每个服务都会重复一遍的事情——HTTP/gRPC/TCP/UDP/WebSocket 服务端、出站客户端、
消息 Broker、服务发现、数据库与缓存、链路追踪、指标、健康检查、JWT 鉴权、弹性组件、
OpenAPI 以及项目脚手架——收进同一套生命周期、同一份配置和同一组约定里，
让应用代码只剩下业务逻辑。

---

## 目录

- [为什么选择 Go-Sicky](#为什么选择-go-sicky)
- [功能特性](#功能特性)
- [安装](#安装)
- [快速开始](#快速开始)
- [架构与生命周期](#架构与生命周期)
- [配置](#配置)
- [API 示例](#api-示例)
- [CLI](#cli)
- [包索引](#包索引)
- [可观测性与运维](#可观测性与运维)
- [已知限制](#已知限制)
- [开发与验证](#开发与验证)
- [License](#license)

---

## 为什么选择 Go-Sicky

- **一个编排器。** `sicky.Init` + `sicky.Run` 负责加载配置、构建所有组件、启动 loopback
  Manager、启动服务、等待信号，并按相反顺序完整拆卸。任何启动失败都会走完整个 shutdown
  流程后以 join 后的 error 返回；编排器内部绝不调用 `os.Exit`。
- **自注册。** 构造函数会把实例注册进包级注册表（`server.Set`、`broker.Set`、
  `registry.Set`……），构造即被发现，编排器无需逐项登记。
- **配置出现即启用。** 写了 `infra.redis` / `registry.consul` / `broker.nats` 块就一定会
  初始化，不会出现“配了但被静默跳过”；必选组件通过 `Options.MustInfra`、`MustBroker`、
  `MustRegistry` 强制校验。
- **默认安全，风险显式。** Manager 默认只绑 loopback，CORS 默认拒绝，上传没有隐式鉴权，
  绑定所有网卡或关闭生产防护会打 Warn，TLS 只支持 1.2+。
- **全链路可观测。** 每个 server、client、broker、job、runner、registry、infra 驱动、
  弹性适配器和 MCP 工具都有 `sicky_*` Prometheus 指标；支持 OTLP/gRPC、OTLP/HTTP、
  Stdout、Uptrace 四种追踪出口和基于 slog 的结构化日志。

---

## 功能特性

### 多协议 Server（6 个实现）

| 协议 | 实现 | 网络 | 默认监听 | 说明 |
|---|---|---|---|---|
| HTTP（Fiber） | `gofiber/fiber/v3` | `tcp` | `:9990` | CORS、安全响应头、静态/上传、Swagger、访问日志 |
| net/http | 标准库 + `uptrace/bunrouter` | `tcp` | `:9980` | 通过 `Handle`/`Handler` 注册路由，支持静态/上传、CORS、安全响应头 |
| gRPC | `google.golang.org/grpc` | `tcp` | `:0` | 系统分配临时端口；反射默认关闭；`Use`/`UseStream` 运行期追加中间件 |
| TCP | 原生 socket | `tcp` | `:9981` | 会话、按连接累计接收上限、生产防护开关 |
| UDP | 原生 socket | `udp` | `:9982` | 会话跟踪、按来源限流、防伪造放大 |
| WebSocket | Fiber + `gofiber/contrib/v3/websocket` | `tcp` | `:9991` | 默认路径 `/conn`、Origin 策略、4 MiB 消息上限、ping/空闲回收 |

> 这些是兼容性默认值。所有构造函数在绑定所有网卡（`:port`、`0.0.0.0`、`::`）时会打 Warn；
> 本地服务建议显式写 `127.0.0.1`，容器内需要外部访问时再显式写 `0.0.0.0:<port>`。
> 详见 [`docs/security.md`](docs/security.md)。
>
> `sicky new` 生成的新项目把业务 server 绑定到 loopback（`127.0.0.1:3000`、
> `127.0.0.1:9980`、`127.0.0.1:44945`）；框架自身默认值不变。需要接受其他主机/容器流量时，
> 显式设置 `server.<protocol>.address`。

六个 server 都提供两种构造方式：`New(opts, cfg)` 在地址无法解析时按启动配置错误处理
（默认 logger 会退出进程）；`NewWithError(opts, cfg)` 返回 `server.ErrInvalidAddress`，
由调用方决定。`Stop` 受 `shutdown_timeout`（默认 10s）约束；干净停止后可以再次 `Start`，
但 gRPC 例外——`*grpc.Server` 是一次性的，重启会返回 `grpc.ErrServerStopped`
（服务必须在 `Start` 之前注册）。

### 客户端（4 个）

| 客户端 | 能力 |
|---|---|
| gRPC | `addr` 直连或基于注册池的 `service` 服务发现（NotifyChan watcher + 30s resync）、TLS/mTLS（两个 PEM 字段必须成对）、`dial_timeout`/`call_timeout`、balancer、流式调用指标 |
| HTTP | 每实例独立的 `http.Client`/`http.Transport`、超时、连接池、keep-alive 开关、自定义 CA/客户端证书；从不使用 `http.DefaultClient` |
| TCP | 拨号 + `Conn()`（`*net.TCPConn`）；分帧、编解码、重连由应用负责 |
| UDP | 拨号 + `Conn()`（`*net.UDPConn`）；同样是原始 socket 契约 |

所有客户端的 `Call()` 都返回 `client.ErrClientNotImplemented`；真实 RPC 才打指标
（gRPC `Invoke`/`NewStream`，HTTP `Do`）。

### 可插拔基础设施（10 个组件）

| 组件 | 库 | 用途 |
|---|---|---|
| Redis | `redis/go-redis/v9` | 缓存 / KV / 分布式状态 |
| Bun | `uptrace/bun` | SQL ORM —— PostgreSQL、MySQL、SQLite、MSSQL、达梦（`oracledialect`） |
| Ristretto | `dgraph-io/ristretto/v2` | 进程内高性能缓存 |
| Badger | `dgraph-io/badger/v4` | 嵌入式 KV |
| Elasticsearch | `elastic/go-elasticsearch/v9` | 全文检索 |
| ClickHouse | `uptrace/go-clickhouse` | 分析型数据库 |
| MongoDB | `go.mongodb.org/mongo-driver/v2` | 文档数据库 |
| MQTT | `eclipse/paho.mqtt.golang` | 物联网消息 |
| NATS | `nats-io/nats.go` | 轻量消息连接 |
| S3 | `aws-sdk-go-v2` | 对象存储 |

规则由代码强制：配置节出现即启用；`Init*` 对缺失的必填字段直接中止启动；每个配置都有
nil-safe 的 `Ensure()` 和 `Validate()`（timing 字段 0 填默认、负值 abort；NATS 的
`max_reconnects: -1` 是特批例外，表示无限重连）；单例首次写入胜出，重复 `Init` 会关闭
刚建好的重复连接而不是泄漏；业务代码一律通过 `Get*()` 读取单例，避免与
`Init*`/`Clear*`/`Shutdown*` 形成 data race。

所有组件都支持具名实例（`instances`、`default_instance`、`no_default`），每个实例都是
完整配置，不继承顶层字段。具名实例 fail-fast，在 `/health` 中以 `component:name` 出现，
指标使用相同 label。详见[基础设施多实例](#基础设施多实例)。

### 消息 Broker（3 个）

- **NATS Core** —— 轻量 fire-and-forget pub/sub（at-most-once 投递），支持重连参数、
  TLS、token/用户名密码、creds 文件与 NKey 文件。
- **NATS JetStream** —— 连接时创建持久化流，每个订阅一个 JetStream consumer；
  `max_consumers` 默认 256。
- **NSQ** —— 分布式 at-least-once 消息，支持 `max_in_flight`、`msg_timeout`、
  `max_attempts` 与压缩设置。

`Message.Format` / `Message.Scan` 会返回编解码 error，调用方必须检查。`Format` 失败时
消息**原样保留**（`Body`、`Mime` 都不变），所以忽略错误再发布，发出去的是消息原本携带的
内容而不是空载荷。NSQ/JetStream 的 handler 发生 panic 时消息会被 NAK 而不是丢失。

### 服务发现（3 个可用 + 1 个已废弃）

- **Consul** —— Agent API，标签/元数据无损往返，watch 刷新。
- **Redis** —— Hash + Pub/Sub 通知。
- **Local** —— 文件系统 JSON（`registry/local`）；`registry_file_path` 必须是绝对路径，
  目录以 `0700` 创建，`cleanup_on_start` 只删除 `<uuid>.json`，`stale_after` 可选过期。
- ~~mDNS~~ —— **已废弃**：`registry/mdns/` 全部注释，仅作纪念保留，不再支持，
  也不会引入 `zeroconf` 依赖。

`registry.Pool` 保存当前发现视图，`NotifyChan()` 在多次 `PurgePool` 之间保持稳定，
`PurgePool` 做深拷贝，读者不会共享可变状态。

### 可观测性

- **追踪** —— OTLP/gRPC、OTLP/HTTP、Stdout 三种标准 exporter（OpenTelemetry SDK），
  以及基于 `uptrace-go` 的 Uptrace。统一安装 W3C TraceContext + Baggage + B3；
  server 提取后向下游重注，client 在 `Invoke`、流式打开和 `Do` 时注入。
  `tracer.type: none` 即关闭。
- **指标** —— `sicky_` 前缀的 Prometheus 指标族，覆盖 server、client、broker、job、
  runner、registry、infra、manager、resilience、MCP，加上标准的 `build_info`、`go_*`、
  `process_*` collector，全部由 Manager `/metrics` 暴露。详见
  [`docs/metrics.md`](docs/metrics.md)。
- **日志** —— 基于 slog 的结构化 logger，附 gRPC 适配器。⚠️ `Level()` 只在本包自己
  构造 handler 时有效（`NewGeneral(nil)` / `NewGRPC(nil)`）：`NewGeneral()` 采用
  `slog.Default()`、`NewGeneral(l)` 采用 `l`，两者自己持有阈值，在这两种写法上调用
  `Level()` 是**静默无效**的。要改阈值就改你传入的 logger，要确认真实生效的级别用
  `Enabled()`。
- **Manager** —— 一个 HTTP server，8 个内置端点，另有可选的 pprof 与 OpenAPI。

#### Manager 端点

| 路径 | 默认 | 访问控制 | 用途 |
|---|---|---|---|
| `/metrics` | `/metrics` | 默认公开（`protect_metrics` 后要求 Bearer 或 loopback） | Prometheus 抓取 |
| `/health` | `/health` | 公开 | 深度健康：10 个 infra、全部具名实例、自定义 infra probe、业务 checker |
| `/ready` | `/ready` | 公开 | 就绪探针，聚合逻辑与 `/health` 相同 |
| `/live` | `/live` | 公开 | 静态 200，只做存活判断，不跑探针 |
| `/version` | `/version` | 公开 | 应用版本 |
| `/info` | `/info` | 公开 | 应用名与版本 |
| `/config` | `/config` | 先过 Bearer/loopback 守卫；`expose_config=false` 时 403 | 脱敏后的当前配置 |
| `/services` | `/services` | Bearer 或 loopback | 注册池快照 |
| `/debug/pprof/` | 可选 | Bearer 或 loopback | `enable_pprof: true` |
| OpenAPI 文档 | 可选 | 公开 | `enable_openapi: true`，路径由 `openapi_path` 指定 |

健康语义：只有 `unhealthy` 会拉低整体状态；`not_configured` 照常上报但视为健康；后端错误
文本不会回显（详情只进服务端日志）；NATS/MQTT 本地客户端未连接时报告 `disconnected`。
infra 探针在 2s deadline 下并发执行并 recover panic；业务 checker 串行执行，拥有独立的
2s 预算。并发 `/health` 与 `/ready` 请求通过 `singleflight` 合并；`health_cache_ttl`
可选地在聚合之上再加一层 TTL 缓存。

访问控制：设置 `auth_token` 后 `/config`、`/services` 要求
`Authorization: Bearer <token>`；未设置 token 时这两个端点只接受 loopback，并且 Host
必须匹配 loopback 名称、监听地址或 `allowed_hosts`（用于阻止 DNS rebinding）。失败 token
按来源 IP 限速。Manager 默认绑定 `127.0.0.1:8888`，对外监听必须显式配置。可选
`tls_cert_pem`/`tls_key_pem` 提供 HTTPS（TLS 1.2+；只配一半会让 `Start` 直接失败）。

### 后台任务与并发

- **Cron** —— 基于 `gocron/v2`，每个 `Task` 可配 `Timeout` 看门狗，handler panic 会被
  recover。
- **Ticker** —— 固定间隔任务；`Stop` 会等循环退出，支持 Start-Stop-Start。
- **Static Runner** —— goroutine 池任务分发。队列满时 `Task()` 会阻塞，**绝不能在
  handler 内调用**（死锁）；`TryTask(task, timeout)` 是有界替代（`timeout <= 0`
  非阻塞），`Len()` 返回排队深度。

`Timeout` 是看门狗：超时后该次运行被记为失败并返回 `job.ErrTaskTimeout`，但泄漏的那次
运行**无法被终止**。handler panic 会被 recover 并记为 `job.ErrTaskPanic`。
`job.Classify(err)` 按**错误身份**（不是错误文本）映射到 `sicky_job_runs_total` 的
`ok`/`error`/`timeout`/`panic` 标签——handler 自己返回的错误里恰好含 "timed out" 字样时
会被记成 `error`，因为它本就是错误。

### 安全与 API 基础设施

- **JWT**（`auth/jwt`）—— HS256/384/512、RS256/384/512、ES256/384/512 签发与校验；
  默认强制 `exp`；锁定允许的算法；OIDC/JWKS 通过 `NewVerifierWithKeyFunc` 接入；
  提供 HTTP、Fiber、gRPC 中间件与 scope/role 辅助函数。
- **弹性组件**（`resilience`）—— 进程内 token bucket 限流、带半开探测的熔断、
  带退避/抖动/可重试判定的重试、bulkhead 信号量，附 HTTP/Fiber/gRPC 适配层与指标；
  全部按需挂载，不进入默认链路。
- **OpenAPI**（`openapi`）—— 代码优先的 OpenAPI 3.1 注册表、反射生成 schema、
  两套 HTTP 栈的请求体校验中间件、JSON/YAML/文件导出，以及可选的 Manager 端点。
  没有 Swagger UI。
- **静态文件与上传**（`server/fileserve`）—— `server/http` 与 `server/fiber` 共用一套
  实现：index、可选目录浏览、SPA 回退、ETag/Last-Modified/Range、点文件与符号链接策略、
  UUIDv7 命名 + 扩展名/嗅探 MIME 白名单 + 原子落盘，以及可选的只读挂载。
  上传**没有内置鉴权**。
- **CORS** —— 两套 HTTP 栈都默认拒绝；显式通配规则、请求头回显、暴露响应头、
  正确的 `Vary`。
- **安全响应头** —— 可选 `security_headers`：nosniff、frame options、CSP、
  Referrer-Policy、Permissions-Policy、仅 TLS 的 HSTS。
- **迁移** —— `sicky migrate` 执行 SQL；Bun Go 迁移通过生成的 `cmd/migrate`；
  支持 PostgreSQL/MySQL/SQLite/MSSQL/达梦 的方言矩阵。

### MCP（Model Context Protocol）

- 基于官方 Go SDK（`github.com/modelcontextprotocol/go-sdk`），不再有手写协议实现或旧
  SSE 端点。
- 支持 Tools、Resources、Prompts，工具提示（`readOnlyHint`、`destructiveHint`、
  `idempotentHint`、`openWorldHint`）会转发给客户端。
- 传输：stdio 与 Streamable HTTP（`sicky serve --transport http`）；HTTP 由 bearer
  token 和/或 loopback + Host/Origin 规则守卫。
- JWT 鉴权（`--jwt-secret` / `--jwt-public-key-file`）+ 工具级 `requiredScopes`；
  校验后的 principal 可供工具处理器读取，HTTP guard 对每个请求校验 token。
- `sicky mcp` 暴露只读框架工具（`sicky_version`、`sicky_info`、`sicky_doctor`、
  `sicky_config_validate`）；`.mcp.json.example` 给出 stdio 客户端配置。
- 工具调用有 `sicky_mcp_tool_calls_total{tool,result}` 与
  `sicky_mcp_tool_duration_seconds{tool}` 指标。详见 [`docs/mcp.md`](docs/mcp.md)。

### CLI

12 个命令全部注册并有实现：`serve|s`、`mcp`、`run|r`、`doctor`、`info|i`、`config|c`、
`migrate`、`proto|p`、`new|n`、`generate|g`、`version|v`、`help`。详见 [CLI](#cli)。

---

## 安装

要求 Go 1.27.0 及以上；脚手架项目同样固定为 `go 1.27.0`。

```bash
go install github.com/go-sicky/sicky/cmd/sicky@latest
```

或作为依赖引入：

```bash
go get github.com/go-sicky/sicky
```

---

## 快速开始

### 1. 写配置文件

`config.json`：

```json
{
  "log_level": "info",
  "manager": {
    "address": "127.0.0.1:8888"
  }
}
```

`manager.enable` 是三态的：省略即启用（配置块存在即启用），`false` 才关闭，
`true` 与省略等价——所以 `"manager": {}` 就足以启用。Go 侧对应
`ManagerConfig.Enabled()`；反过来，代码里手写 `&sicky.Config{}`（Manager 字段为 nil）
会**不启动** Manager，也就没有 `/metrics` 和 `/health`，`Run` 会对此打 Warn。
`Options.DisableManager` 是程序内的强制开关。

### 2. 写业务服务

`main.go`：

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
            return // --version / --help：正常退出
        }
        log.Fatalf("init failed: %v", err)
    }

    // New() 自动注册：service.Set()
    svc := svcStandard.New(&service.Options{Name: "myapp"}, nil)

    // New() 自动注册：server.Set()
    srv := srvFiber.New(&server.Options{Name: "http-server"}, &srvFiber.Config{
        Address: ":8080",
    })

    srv.App().Get("/", func(c fiber.Ctx) error {
        return c.JSON(fiber.Map{"message": "Hello from Go-Sicky!"})
    })

    svc.Servers(srv)

    // Viper → struct，然后 Run 阻塞到信号到来
    cfg := &sicky.Config{}
    if err := sicky.ConfigUnmarshal(cfg); err != nil {
        log.Fatalf("config unmarshal failed: %v", err)
    }
    if err := sicky.Run(cfg); err != nil {
        log.Fatalf("run failed: %v", err)
    }
}
```

`Init` 返回 `ErrVersionShown` / `ErrHelpShown` / `ErrAlreadyInitialized`；未知 flag 返回
error，不再由库直接退出进程。`Run` 会在完整 shutdown 后返回 join 后的 error。
生成的项目还会带上 `-C/--config`、migrate、auth 与 HTTP 分层，见
[`docs/cli.md`](docs/cli.md)。

### 3. 运行

```bash
go run .
```

业务接口在 `http://localhost:8080/`；Manager 的健康检查在
`http://localhost:8888/health`（另有 `/metrics`、`/ready`、`/live`、`/version`、`/info`）。

---

## 架构与生命周期

```
┌────────────────────────────────────────────────────────────────────┐
│                        sicky（编排器）                              │
│  Init():  flags（-C/--config、--config-type、-V/--version、-h）     │
│           + FlagSwitch bool 扩展                                    │
│           → Viper：本地文件（/etc、/etc/<app>、~/.<app>、CWD）       │
│             或远端（consul://…）、SICKY_ 环境变量、敏感键绑定        │
│           → 返回 error（ContinueOnError；哨兵；绝不 os.Exit）        │
│  Run():   validateConfig（钳制非法值并 Warn）                       │
│           → beforeStart hooks                                      │
│           → Infra(10) → Tracer → Registry（池 + watch + purge）     │
│           → Broker(3) → flag 回调 → Manager → Services.Start       │
│           → Registry.Register → afterStart hooks                   │
│           → 等待（TERM/INT/QUIT/ABRT，HUP→reload，ctx 取消）         │
│           → beforeStop hooks → Deregister + Services.Stop（逆序）   │
│           → Broker.Disconnect → Client.Disconnect + Clear          │
│           → Registry.Stop + Clear → Tracer.Stop → Manager.Stop      │
│           → Infra.Shutdown → afterStop hooks                       │
├────────────────────────────────────────────────────────────────────┤
│                          service.Service                           │
│   ┌──────────┐   ┌─────────────┐   ┌─────┐（官方 SDK）              │
│   │ Standard │   │ Interactive │   │ MCP │                          │
│   └──────────┘   └─────────────┘   └─────┘                          │
├────────────────────────────────────────────────────────────────────┤
│  server.Server  ←→  broker.Broker  ←→  client.Client               │
│  job.Job        ←→  runner.Runner                                  │
├────────────────────────────────────────────────────────────────────┤
│  registry.Registry   tracer.Tracer（OTLP/gRPC | OTLP/HTTP |        │
│                                      Stdout | Uptrace + B3）        │
├────────────────────────────────────────────────────────────────────┤
│                           infra（10 组件）                          │
│  Redis Bun Ristretto Badger Elastic ClickHouse Mongo MQTT NATS S3  │
└────────────────────────────────────────────────────────────────────┘
```

### 启动顺序

| 阶段 | 顺序 |
|---|---|
| Hook | `beforeStart` |
| Infra | Badger → Bun → ClickHouse → Elastic → MQTT → Mongo → NATS → Redis → Ristretto → S3（任一失败即中止启动） |
| Tracer | OTLP/gRPC、OTLP/HTTP、Stdout 或 Uptrace；配置非法只打 Warn，追踪保持关闭 |
| Registry | Consul / Redis / Local → `InitPool` → `Watch` → 池清理 ticker |
| Broker | NATS → NSQ → JetStream |
| Flags | `FlagSwitch` 回调 |
| Manager | 配置块启用时启动 HTTP server（绑定失败中止启动） |
| Services | 按 `service.Ordered()` 的注册顺序启动；每个 service 依次启动 servers、brokers、jobs、registries、tracers，然后注册自己的实例 |

### 停机顺序

服务停机与启动相反：执行 `beforeStop` hooks，按注册逆序 Deregister 并 Stop
（只处理真正启动成功的 service），然后依次断开 brokers、断开并清空 clients、
停止并清空 registries、停止并清空 tracer、停止 Manager，最后关闭 infra
（Ristretto → Badger → Elastic → NATS → Redis → Bun → ClickHouse → S3 → Mongo →
MQTT）。所有 error 都 join 进 `Run` 的返回值，任何一步失败都不会中断后续清理。

第二次信号只会 cancel context。强制关机超时取 `max(30s, manager.shutdown_timeout)`；
超时只 cancel 并记日志，进程退出与否由调用方决定。

### 生命周期 Hook

| Hook | 签名 | 时机 |
|---|---|---|
| `sicky.BeforeStart` | `func(context.Context) error` | infra 构建之前 |
| `sicky.AfterStart` | `func(context.Context) error` | 所有 service 启动并注册之后 |
| `sicky.BeforeStop` | `func(context.Context) error` | 拆卸开始之前 |
| `sicky.AfterStop` | `func(context.Context) error` | 完整 shutdown 之后 |
| `sicky.OnReload` | `func(context.Context) error` | SIGHUP，独立 goroutine，进程继续服务 |
| `sicky.RegisterHealthChecker` | `func(context.Context) error` | 并入 `/health` 与 `/ready` |
| `sicky.RegisterInfraProbe` | `func(context.Context) error` | 追加自定义 infra 探针 |
| `sicky.RegisterReloadable` | `func(*sicky.Config) error` | 框架 reload 应用完设置之后 |

Server 级 hook（`server.Options.BeforeStart` 等）签名是 `func() error`（无 ctx），
在该 server 的 `Start`/`Stop` 内执行。Hook 失败只记日志并 join 进返回值，
不会让健康进程被误杀。

### 自注册

每个组件在构造时把自己注册进全局池：

```go
svc := svcStandard.New(...)   // → service.Set(svc)
srv := srvFiber.New(...)      // → server.Set(srv)
brk := brkNats.New(...)       // → broker.Set(brk)
```

首个注册的实例成为该包的默认单例（`package.Default()`），所以默认值取决于哪个
`New()` 先跑——在 `Run` 里就是配置顺序，而不是显式指定。`service.Ordered()` 提供
确定的启动/停止顺序。

---

## 配置

Go-Sicky 用 [Viper](https://github.com/spf13/viper) 读配置：本地文件、远端 provider、
环境变量与命令行 flag。

### 命令行 flags

- `--config` / `-C` —— 配置名或路径，默认 `config`。**短 flag 是大写 `C`**。
  可以是本地文件名，也可以是 `REMOTE://ADDR/PATH`（例如
  `consul://localhost:8500/app/config`）。
- `--config-type` —— 配置格式，默认 `json`，无短 flag。
- `--version` / `-V` —— 打印 `AppName Version (Branch) Build Commit BuildTime`
  并返回 `sicky.ErrVersionShown`。
- `-h` / `--help` —— 返回 `sicky.ErrHelpShown`，退出码由调用方决定。
- `sicky.Init(opts, switches...)` 还可注册额外的 bool 型 `FlagSwitch`（带回调）。
  第二次 `Init` 返回 `sicky.ErrAlreadyInitialized`。

⚠️ 不存在小写 `-c`；也不存在“自动创建配置文件”。

### 启动选项（`sicky.Options`）

| 字段 | 默认 | 含义 |
|---|---|---|
| `AppName` | `sicky` | 应用名，用于配置查找路径与 Manager `/info` |
| `Version` / `Branch` / `Commit` / `BuildTime` | `latest` / `main` / 空 | `-V` 打印；`Version` 由 Manager 提供 |
| `EnvPrefix` | `SICKY` | 环境变量前缀 |
| `DisableConfig` | false | 完全跳过配置文件加载（代码驱动配置） |
| `DisableManager` | false | 即使配置块存在也不启动 Manager |
| `WatchConfig` | false | 监听本地配置文件并在变化时 `Reload` |
| `Silence` | false | 把 logger 调到 `silence` |
| `MustInfra` | 空 | 必选 infra（`component` 或 `component:instance`），缺失则 `Run` 失败 |
| `MustBroker` / `MustRegistry` | false | 未配置 broker/registry 时让 `Run` 失败 |
| `Context` | background | 取消它会结束信号等待并开始关机 |

### 配置文件查找

按顺序查找；`<config>` 默认 `config`，扩展名默认 `json`：

1. `/etc/<config>.<type>`
2. `/etc/<app-name>/<config>.<type>`
3. `$HOME/.<app-name>/<config>.<type>`（经 `os.UserHomeDir()` 解析）
4. `./<config>.<type>`

从当前工作目录加载会打 Warn——确认 CWD 可信。`Options.DisableConfig` 可完全跳过文件
加载（代码驱动配置），`Options.WatchConfig` 监听本地文件变更并 reload（viper 持有
watcher goroutine 直到进程结束；远端源只在 SIGHUP 时 reload）。

### 远端配置

配置路径带 scheme 即走远端 provider：

```bash
-C consul://localhost:8500/myapp/config
```

地址里的凭据（如 `consul://user:pass@host/path`）在日志中经 `url.Redacted()` 脱敏。

### 环境变量

默认前缀 `SICKY_`（`Options.EnvPrefix` 可改），点转下划线。viper 只解析**已知键**：
配置文件里出现过的键，以及显式绑定的敏感键（manager 鉴权/TLS、tracer DSN/headers、
infra 凭据、`log_level` 等，见 `env.go` 的 `sensitiveEnvKeys`）。
对 viper 陌生的 `SICKY_*` 变量会打 Warn，而不是无声消失。

```bash
SICKY_LOG_LEVEL=debug          # 显式绑定：文件里没有 log_level 也生效
SICKY_INFRA_REDIS_PASSWORD=*** # 显式绑定（凭据类键已预绑定）
SICKY_MANAGER_ADDRESS=:9999    # 前提：文件已有 manager.address
SICKY_INFRA_REDIS_ADDR=localhost:6379   # 前提：文件已有 infra.redis.addr
```

绑定对嵌套 `{"sicky": {...}}` 的脚手架配置同样有效；具名实例也可以：
`SICKY_INFRA_S3_INSTANCES_GALLERY_SECRET_KEY`（实例名必须已出现在配置文件中）。
实例名里的 `-` 也会出现在环境变量名里，shell override 建议用 `_`。

### 完整配置示例

> 下面的注释只是文档说明，不是 JSON。viper 的 `json` 解析器不接受 `//`，使用前请删除。
> 每个 `infra`/`registry`/`broker` 块都是**出现即启用**：整段复制会启动所有组件，
> 并在占位 DSN 上启动失败。只保留实际运行的组件块。
>
> `server`、`service` 与应用自定义块**不属于** `sicky.Config`，由应用自己读取并传入
> 自己的类型。`ConfigUnmarshal` 同时支持这里的扁平布局和 `{"sicky": { ... }}` 包装。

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

### 字段说明

**Manager**

- `enable` 是三态（`*bool`）：省略即因为配置块存在而启用，`false` 关闭。
  `advertise_address` 为空时回退到 `address`。
- `enable_swagger` / `swagger_path` 是**保留未实现**字段：字段存在且有默认值，但 Manager
  不提供 Swagger。Fiber server 自己有可用的 `enable_swagger`/`swagger_page_title`/
  `swagger_validator_url`。
- `allowed_hosts` 追加允许免 token 的 Host 值（host 或 host:port）；loopback 名称与监听
  地址总是允许。
- `ReadHeaderTimeout`（5s）与 `MaxHeaderBytes`（1 MiB）是硬编码的。
- 端点路径必须是精确的 `http.ServeMux` 路径：不能有结尾 `/`，不能有 `{...}` 通配。
  非法路径或冲突会让 `Start` 失败；与 pprof 子树冲突也会被拒绝。

**Infra**

- Redis：`tls_skip_verify` 跳过证书校验，仅用于本地测试；
  `dial/read/write_timeout_sec`、`pool_size`、`min_idle_conns` 映射 go-redis 设置。
- Bun：DSN 为无歧义形式时可省略 `driver`——`postgres://`、`postgresql://`、`unix://`、
  `dm://`、`sqlserver://`，或 MySQL 的 `user:pass@tcp(...)`/`user:pass@unix(...)`；
  裸路径与键值串仍须显式写 `driver`（`ErrBunDriverMissing`）。未知 driver 直接 abort，
  不会回落 PostgreSQL。`slow_duration` 只是 query hook 的开关：`> 0` 打开，`<= 0` 关闭，
  负值 abort（`ErrBunSlowInvalid`）。`debug` 不再隐含 `verbose`。
- NATS：token / 用户名密码 / creds 文件 / NKey 文件 四选一；配了 `root_ca_file` 却没开
  `enable_tls` 会 abort；`max_reconnects: -1` 表示无限重连；文件路径都会 `os.Stat`。
- MQTT：有密码没用户名会 abort（`ErrMQTTPasswordOrphan`）；`clean_session` 是 `*bool`
  （nil = paho 默认）；固定了 CA 却 `enable_tls: false` 会 abort。
- Elastic：`addresses` 或 `cloud_id` 至少其一；`timeout_sec` 只约束启动检查，
  单次请求超时走调用方 context。
- ClickHouse：`dsn` 必须使用 `ch://` 或 `clickhouse://` scheme
  （`ErrClickHouseDSNInvalid`）；无法解析的 DSN 直接拒绝，不会 panic。
- Mongo：库名优先级 显式参数 > `cfg.db` > URI path；健康检查使用 `primary` readpref
  的 ping。
- S3：`region` 必填，`bucket` 可选；只有 `access_key` 没有 `secret_key`
  （或只有 `session_token`）会 abort；`endpoint` 给 MinIO/LocalStack 用；
  `request_timeout_sec` 约束 HTTP 客户端，`timeout` 约束启动检查。
- Ristretto：`num_counters`、`max_cost`、`buffer_items` 直接对应 Ristretto 配置。

**Tracer**

- `type`：`none`（默认）| `grpc` | `http` | `stdout` | `uptrace`。
- `service_name` / `service_version` 为空时回退到 `AppName` / `Version`。
- `grpc` 与 `http` 必须有 `endpoint`（`ErrTracerNoEndpoint`）；`stdout` 不使用；
  `uptrace` 必须有 `dsn`（`ErrTracerNoDSN`）。
- `insecure` 是普通 bool：省略或 `false` 都走 TLS。明文 collector（例如本地
  `localhost:4317`）必须写 `insecure: true`。
- `sample_rate` 超出 `(0, 1]` 会被重填为 `1.0`；Uptrace 忽略它（服务端采样）。
  `trust_remote_sampled` 表示跟随上游 parent 的采样决定，而不是重新采样。
- `headers` 会成为 OTLP exporter 的 header（token 放这里，绝不进日志）；
  `pretty_print`/`timestamps` 只对 Stdout 生效。

**Registry**

- `pool_purge_interval` 单位是秒；`0`/缺省填 60，**负值**表示关闭刷新 ticker。
- Consul 标签无损编码（保持顺序）；Redis 使用 Hash + Pub/Sub；Local 要求绝对路径，
  并可用 `stale_after` 让条目过期。

**Broker**

- NATS 与 NSQ 使用各自的 `url`/`endpoint`；JetStream 额外有 stream 块，
  `max_consumers` 默认 256，`subjects` 是流的 subject 过滤器。
- NSQ/JetStream 的 handler panic 会把消息 NAK。

### Server 配置

`server` 由应用自己持有。六个实现的典型配置：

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

- HTTP/Fiber 的时长是 `time.Duration` 字符串（`"10s"`）；TCP/UDP/Manager 的时长是
  **整数秒**。这是历史差异，故意保留——统一会破坏现有配置。
- `body_limit` 默认 4 MiB，非正值会被重填，本版没有 opt-out。
- TCP `max_message_bytes` 是按连接累计接收上限（`0` = 不限）。UDP 没有消息上限，
  但有 `max_packets_per_second` 与 `max_sessions`。TCP/UDP 的 `0` 表示关闭/不限；
  设 `require_production_guards: true` 可把启动 Warn 变成错误。
- WebSocket `max_message_bytes` 永远有上限（默认 4 MiB），放宽只能调大数值。
  `origins` 为空时浏览器必须同源；`*` 接受所有来源。
- `trust_proxy` 只信任 **loopback** 代理；私有/链路本地地址永远不信任。其他位置的代理
  写进 `trust_proxy_proxies`。

### 热加载

SIGHUP 会重新读取配置源，只应用可热更子集：`log_level`、`manager.auth_token`、
`manager.protect_metrics`、`manager.expose_config`、`manager.allowed_hosts`、
`manager.health_cache_ttl`。读取或解析失败时什么都不改，继续使用上一份配置。
infra、tracer、registry、broker、监听地址、TLS、超时与端点路径需要重启；
对这些项的修改会被报告并忽略。`sicky.Reload()` 可按需执行同一套流程；
`sicky.RegisterReloadable(name, fn)` 注册应用回调，回调会收到新解析出的
`*sicky.Config`。详见 [`docs/reload.md`](docs/reload.md)。

---

## API 示例

### 建服务

```go
import (
    svcStandard "github.com/go-sicky/sicky/service/standard"
    "github.com/go-sicky/sicky/service"
)

svc := svcStandard.New(&service.Options{
    Name:    "user-service",
    Version: "1.0.0",
}, nil) // 第二个 *service.Config 可 nil
```

`Standard`、`Interactive`、`MCP` 共用同一个 `service.Service` 接口。`Standard` 与 `MCP`
的配置支持 `disable_jobs`、`disable_server_register`、`disable_tracing`；
`Interactive` 另有 `startup_info`、`prompt`、`prompt_color`、`stop_command`。

### Fiber HTTP Server

```go
srv := srvFiber.New(&server.Options{Name: "api"}, &srvFiber.Config{
    Address:          ":8080",
    EnableSwagger:    true,
    SwaggerPageTitle: "My API",
})

srv.App().Get("/users", listUsers)
srv.App().Post("/users", createUser)
// 函数中间件与路由组同样可用：
srv.App().Use(requestLogger)
```

### net/http（bunrouter）Server

`server/http` 通过 `Handler` 接口注册路由；`App()` 返回底层的 `*http.Server`：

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
_ = srv.Use(resilience.HTTPLimit(limiter)) // 必须在 Start 之前
```

`Use` 会重建 router 并重新挂载已注册的 handler；`Start` 之后调用返回
`server.ErrServerRunning`。

### CORS 与安全响应头

两套 HTTP 栈都默认拒绝：`cors.allowed_origins` 为空时不发
`Access-Control-Allow-Origin`。`"*"` 与 `allow_credentials: true` 组合会被
`CORSConfig.Validate()` 拒绝，server 构造 fail-closed 到 deny-all。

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

- `allowed_methods` 留空时通告 `GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS, QUERY`。
- `allowed_headers` 留空时回显浏览器的 `Access-Control-Request-Headers`
  （请求没带时回退到 `Content-Type, Authorization, X-Request-ID, B3`），
  框架没见过的自定义头不会弄挂预检。
- `exposed_headers` 留空时浏览器脚本读不到额外响应头。
- 预检响应带有正确的 `Vary`，共享缓存不会把一个客户端的预检结果重放给另一个。
- 废弃的 `server/http.CORSMiddleware` 是 deny-all 别名；请用
  `NewCORSMiddleware` + 显式白名单。

安全响应头是可选的，两套栈行为一致；不配置则完全保持原有响应头：

```go
SecurityHeaders: &server.SecurityHeadersConfig{
    FrameOptions:          "DENY",
    ContentSecurityPolicy: "default-src 'self'",
    ReferrerPolicy:        "no-referrer",
    PermissionsPolicy:     "camera=(), microphone=()",
    HSTSMaxAge:            31536000,
    HSTSIncludeSubDomains: true, // 只在 TLS 下发送
},
```

### 静态文件与上传（HTTP + Fiber）

`server/http` 与 `server/fiber` 共用 `server/fileserve`，同一静态/上传请求在两个栈上
返回一致的状态码与关键响应头（405 body、重定向 body 等框架原生细节可能不同）。
挂载由配置驱动，在首次 `Start()` 内、业务 handler 之后注册。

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

- 仅 `GET`/`HEAD`（否则 405）；支持 index、可选目录浏览（`browse`）、
  可选 SPA 回退（`spa`，只对 `Accept: text/html` 生效，API 客户端仍拿到真实 404）、
  ETag/Last-Modified/Range（304/206/416）。
- 点文件与越界符号链接一律拒绝（`dotfiles`、`follow_symlinks`）；本地路径全部经过
  `os.Root`。
- 上传显式开启（配置里出现 `upload` 块）。文件名为 `<uuidv7>.<ext>`，扩展名白名单 +
  嗅探 MIME 双重校验，临时文件 + rename 原子提交。**没有内置鉴权**，
  生产环境必须放在鉴权中间件/网关之后。
- `max_total_bytes` 默认取有效的 `body_limit`；显式配置得更大时 `Start()` 报错并点名
  两个字段。
- `serve_prefix` 默认为空，上传文件默认私有。公开挂载必须配置扩展名或 MIME 白名单
  （否则 `Start()` 失败），或显式设置 `allow_unsafe_serve`；不可信文件附加 CSP sandbox，
  非栅格类型使用 `Content-Disposition: attachment`。
- Go API：`NewStatic(cfg)`、`NewUpload(cfg, bodyLimit)` 返回对应栈的 `Handler`；
  `Config.Static`/`Config.Upload` 只是调用它们。

完整参考：[`docs/static-files-and-uploads.md`](docs/static-files-and-uploads.md)。

### gRPC Server

```go
srv := srvGrpc.New(&server.Options{Name: "grpc"}, &srvGrpc.Config{
    Address: ":9090",
})

pb.RegisterUserServiceServer(srv.App(), &userServer{})

// Config.UnaryInterceptors / StreamInterceptors 作为初始链；
// Use / UseStream 在 Start 前后追加。
srv.Use(authUnary)
srv.UseStream(authStream)
```

内置链是 recovery → tracing → access logger，之后才是应用链（配置项在前，`Use` 按注册
顺序），所以访问日志仍能观测到被拒绝的请求。`Use`/`UseStream` 交换的是原子链：下一个
RPC 看到新链，进行中的 RPC 保持启动时的链。nil 中间件会打 Warn 而不是 panic。

### TCP Server

```go
type MyHandler struct{}

func (h *MyHandler) OnConnect(sess *srvTCP.Session) error { return nil }

func (h *MyHandler) OnData(sess *srvTCP.Session, data []byte) error {
    return sess.Send([]byte("Echo: " + string(data)))
}

// ... 另需实现 OnClose、OnError

srv := srvTCP.New(&server.Options{Name: "tcp"}, &srvTCP.Config{
    Address:         ":9981",
    BufferSize:      4096,
    MaxMessageBytes: 1 << 20, // 可选：按连接累计上限；0 = 不限
})
srv.Handle(&MyHandler{})
```

TCP/UDP 对 accept/read 错误使用 capped 指数退避 + jitter，`On*` 回调全部 panic 隔离，
`Send` 串行化并带写 deadline，连接结束后立即从会话池移除。

### UDP Server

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

数据报的源地址就是会话标识（应用需要别的键时可用 `SetKey`）；按来源限流使用同一个地址，
并且限流表本身有上限，避免防护逻辑反而成为内存耗尽入口。

### WebSocket Server

```go
srv := srvWS.New(&server.Options{Name: "ws"}, &srvWS.Config{
    Address: ":9991",
    Path:    "/ws",
    Origins: []string{"https://app.example.com"}, // 空 = 浏览器必须同源
})
srv.Handle(&MyWSHandler{})
```

发送需要消息类型：`sess.Send(websocket.TextMessage, data)`（常量来自
`gofiber/contrib/v3/websocket`）。`max_message_bytes` 永远生效（默认 4 MiB）；
错误/panic 处理器保证 panic 值不会发给客户端，详情只留在服务端日志。

### gRPC Client（TLS + 服务发现）

```go
// 直连模式。dial_timeout 约束单次连接；call_timeout 给没有 deadline 的
// unary RPC 加默认超时。
clt := cltGrpc.New(&client.Options{Name: "user-client"}, &cltGrpc.Config{
    Addr:        "127.0.0.1:9090",
    DialTimeout: 10 * time.Second,
    CallTimeout: 30 * time.Second,
})

// 服务发现模式：从注册池解析（Instance.Servers[type == "grpc"]），
// 跟随池更新。
disc := cltGrpc.New(&client.Options{Name: "user-client"}, &cltGrpc.Config{
    Service:  "user-service",
    Balancer: "round_robin",
})

// mTLS：两个字段必须成对 —— 配一半直接失败
//（nil client + ErrIncompleteTLSConfig），绝不静默明文。
secure := cltGrpc.New(&client.Options{Name: "user-client"}, &cltGrpc.Config{
    Addr:       "10.0.0.5:9090",
    TLSCAPEM:   caPEM,
    TLSCertPEM: certPEM,
    TLSKeyPEM:  keyPEM,
})
defer secure.Disconnect()
```

`Disconnect` 是幂等的；之后再 `Connect` 返回 `ErrClientDisconnected`。
`connection_timeout` 已废弃并被忽略——请用 `dial_timeout`。

### HTTP Client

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

每个 client 拥有自己的 `http.Client` 与 `http.Transport`，从不使用
`http.DefaultClient` 的进程级连接池。单请求 dial 覆盖用
`DoWithTransport(req, dial)`，覆盖值随请求 context 传递，两个覆盖不会静默退化成第一个。

### TCP/UDP Client（原始 socket）

`client/tcp` 与 `client/udp` 只负责拨号和关闭，连接交给你。框架不提供分帧、编解码、
心跳或重连，这些都属于应用层。

```go
clt := cltTCP.New(&client.Options{Name: "tcp"}, &cltTCP.Config{Addr: "127.0.0.1:9981"})
if err := clt.Connect(); err != nil { /* ... */ }
defer clt.Disconnect()

conn := clt.Conn() // *net.TCPConn，未连接时为 nil
if conn == nil { /* 未连接 */ }
// 自行设置 deadline 并读写原始 socket。
```

`Disconnect` 后 `Conn()` 返回 nil。请通过 `Disconnect` 关闭，而不是直接关原始 socket，
以保持客户端状态一致。

### 消息（NATS）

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
    // 处理订单...
    return nil
}); err != nil { /* ... */ }
```

`Message.Format` / `Scan` 会返回编解码 error，调用方必须检查。`Format` 失败时消息
**原样保留**（`Body`、`Mime` 都不变），所以忽略错误再发布，发出去的是消息原本携带的
内容而不是空载荷；`Scan` 对 `Raw` 消息是文档化的 passthrough，返回 nil 且不解码。
NSQ/JetStream 的 handler panic 会 NAK，消息会被重投而不是丢失。

JetStream 额外有 stream 块：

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

### 后台任务

```go
j := jobCron.New(&job.Options{Name: "cleanup"}, &jobCron.Config{})
j.Add(&jobCron.Task{
    Expression: "0 0 * * *",
    Timeout:    5 * time.Minute, // 可选看门狗：超时记为失败
    Handler: func() error {
        return nil
    },
})
if err := j.Start(); err != nil { /* ... */ }
```

看门狗与分类语义见[后台任务与并发](#后台任务与并发)。

### 任务 Runner（背压）

```go
if err := r.TryTask(&runner.Task{Data: work}, 100*time.Millisecond); errors.Is(err, runner.ErrPoolFull) {
    // shedding：稍后重试或丢弃
}

_ = r.Len() // 排队深度，可做观测
```

### 基础设施

```go
import "github.com/go-sicky/sicky/infra"

// 单例一律用 getter：未配置时返回 nil；直接读导出的全局变量
// 会和 Init*/Clear*/Shutdown* 构成 data race。
rdb := infra.GetRedis()
_ = rdb.Set(ctx, "key", "value", 0)
val, _ := rdb.Get(ctx, "key").Result()

// Bun（SQL）
_ = infra.GetBun().NewSelect().Model(&users).Scan(ctx)

// Ristretto（缓存）
cache := infra.GetRistretto()
cache.Set("token:123", userData, 1)
cached, ok := cache.Get("token:123")

// Badger（KV）
_ = infra.GetBadger().Update(func(txn *badger.Txn) error {
    return txn.Set([]byte("key"), []byte("value"))
})

// 其余：infra.GetMongoDB("mydb")、infra.GetS3()、infra.GetNATS()、
// infra.GetElastic()、infra.GetClickHouse()、infra.GetMQTT()、infra.GetBadger()。
```

### 基础设施多实例

所有 infra 组件都支持可选的具名实例。实例写在 `instances` 下，是**完整配置**，
不继承顶层字段。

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
// 配置在 infra.redis.instances.cache / .session。
cache := infra.GetRedis("cache")
session := infra.GetRedis("session")

// S3 的 client 和 bucket 一起取。
s3Client := infra.GetS3("gallery")
s3Bucket := infra.GetS3Bucket("gallery")

// 不带名字仍然返回共享单例。
defaultRedis := infra.GetRedis()

// 清理单个/多个/全部具名引用；都不负责 Close，
// 关闭由 Shutdown* / sicky.Run 负责。
infra.ClearRedis("cache")
infra.ClearRedis("session")
infra.ClearRedisAll()
```

- `InitX` 启动时创建默认实例和全部具名实例；任一具名实例构建失败会中止启动（fail-fast）。
- `/health` 会同时上报 `redis:cache`、`s3:gallery` 等具名组件；指标使用相同的
  `component:name` label。若某个具名实例被选为默认，它的操作指标仍打组件级 label，
  保证按组件的 dashboard 继续能看到它的操作。
- 顶层配置完整时 `default_instance` 被忽略；`no_default: true` 在全新初始化时只创建
  具名实例，已存在的单例按 first-wins 保留。
- `GetS3Bucket(name)` 返回共享单例或具名实例的 bucket。`GetS3("default")` 不是保留别名：
  单例用 `GetS3()` / `GetS3("")`，或者真的把实例命名为 `default`。
- `sicky.Options.MustInfra` 接受 `component` 或 `component:instance`（如 `s3:public`）；
  后者要求该具名实例已经注册。
- Ristretto 是例外：顶层配置永远是默认，`default_instance` 无效；
  `no_default` + `default_instance` 仍然报冲突。
- 具名实例按名称排序创建。同一配置块内归一化后重名的实例会被拒绝
  （`ErrInstanceNameDuplicate`）；重复 `Init` 时 first-wins，保留已存在的实例。
- 实例密钥可以通过环境变量提供，例如 `SICKY_INFRA_S3_INSTANCES_GALLERY_SECRET_KEY`；
  前提是实例名已经出现在配置文件中。实例名里的 `-` 也会出现在环境变量名里，
  shell override 建议用 `_`。

### 服务注册与发现

```go
import "github.com/go-sicky/sicky/registry"

// 读取当前发现视图（深拷贝）。
instances, err := registry.Load()
if err != nil { /* ... */ }
for _, ins := range instances {
    for _, srv := range ins.Servers {
        // 选择端点
    }
}

// 注册自己的实例并跟随实时变化。
if err := registry.Register(&registry.Instance{
    ServiceName:      "user-service",
    AdvertiseAddress: "10.0.0.5",
    Servers: map[string]*registry.Server{
        "grpc": {Type: "grpc", AdvertiseAddress: "10.0.0.5", Port: 9090},
    },
}); err != nil { /* ... */ }

for range registry.NotifyChan() {
    // 重新加载端点；池快照是深拷贝
}
```

所有后端对“Deregister 一个不存在的实例”都按 no-op 处理，双重 shutdown 不会把干净的
停止变成失败。`Stop` 之后再 `Watch` 返回该后端的 `ErrWatchStopped`。

### 生命周期 Hook 与健康检查

```go
sicky.BeforeStart(func(ctx context.Context) error {
    logger.Info("About to start services")
    return nil
})

sicky.AfterStop(func(ctx context.Context) error {
    logger.Info("All services stopped, cleaning up")
    return nil
})

// SIGHUP 热加载（进程继续服务；失败只记日志）
// 框架先重读 log_level 与可热更的 manager 设置，再执行回调。
sicky.OnReload(func(ctx context.Context) error {
    logger.Info("Reloading on SIGHUP")
    return nil
})

// 业务健康检查，并入 /health 和 /ready。
sicky.RegisterHealthChecker("order-db", func(ctx context.Context) error {
    return orderStore.Ping(ctx)
})

// 无需重启即可应用的应用设置。
sicky.RegisterReloadable("notify", func(cfg *sicky.Config) error {
    return notifier.Apply(cfg)
})
```

### 追踪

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

Fiber/HTTP/gRPC server 经统一 propagator 提取 W3C TraceContext、Baggage 与 B3，
并向下游重注；gRPC 与 HTTP client 在出站时注入。`SkipPaths` 默认跳过 `/health`、
`/metrics`、`/docs`（显式配空 = 全量追踪）。`tracestate` 只透传，
从不存储或脱敏。

### JWT 鉴权

```go
verifier, err := jwt.NewVerifier(&jwt.Config{
    Algorithm:    "RS256",
    PublicKeyPEM: publicKeyPEM,
    Issuer:       "https://issuer.example",
    Audience:     []string{"my-api"},
    Leeway:       30 * time.Second,
})

auth := jwt.NewAuthenticator(verifier)

// net/http（bunrouter）
_ = srvHTTP.Use(auth.HTTP, jwt.RequireScopeHTTP("read"))

// Fiber
srvFiber.App().Use(auth.Fiber, jwt.RequireScopeFiber("read"))

// gRPC（中间件在 Start 之前写入初始链）
srvGRPC := srvGrpc.New(&server.Options{Name: "grpc"}, &srvGrpc.Config{
    UnaryInterceptors:  []grpc.UnaryServerInterceptor{auth.Unary(), jwt.RequireScopeUnary("read")},
    StreamInterceptors: []grpc.StreamServerInterceptor{auth.Stream(), jwt.RequireScopeStream("read")},
})
```

handler 内用 `jwt.PrincipalFromContext(ctx)` 读取身份，`Principal.HasScope` /
`HasRole` 是常用判断。失败统一返回 401/403（gRPC 为
`Unauthenticated`/`PermissionDenied`），不回显 token 细节。详见
[`docs/auth.md`](docs/auth.md)。

### 弹性组件

```go
limiter := resilience.NewLimiter(100, 200)       // 100/s，burst 200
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

适配层按需挂载。推荐顺序是 limiter → breaker → bulkhead（最便宜的拒绝在前，
bulkhead 最靠近实际工作）。HTTP 拒绝返回 429（限流）和 503（熔断/bulkhead）；
gRPC 映射为 `ResourceExhausted` 与 `Unavailable`。HTTP 重试只重放 `GET`/`HEAD`。
指标：`sicky_resilience_decisions_total{primitive,result}` 与
`sicky_resilience_duration_seconds{primitive}`。详见
[`docs/resilience.md`](docs/resilience.md)。

### OpenAPI（代码优先）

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
    RequestType: Widget{}, // schema 由 Go 类型反射得到
    Responses:   map[string]openapi.Response{"201": {Description: "created"}},
})

openapi.AddSecurityScheme("bearer", openapi.BearerAuth("access token"))

// handler 执行前校验请求体。
_ = srvHTTP.Use(srvHTTP.NewOpenAPIValidator(openapi.Default()))
```

设置 `manager.enable_openapi: true` 后由 Manager 在 `openapi_path` 提供文档。
没有 Swagger UI，也没有运行期路由发现；`Registry.ExportFile` 可把 JSON/YAML 写到
构建产物。详见 [`docs/openapi.md`](docs/openapi.md)。

### 数据库迁移

```bash
sicky migrate up
sicky migrate down
sicky migrate status
sicky migrate status --json
sicky migrate create add_users        # SQL up/down 一对文件
sicky migrate create --go add_owner   # 生成 migrations/<stamp>_add_owner.go
```

SQL 迁移放在 `migrations/`，由 `sicky migrate` 执行。Go 迁移必须通过项目生成的
`cmd/migrate` 运行（CLI 无法导入项目包）：

```go
migrations := &bunmigrate.Migrations{}
runner, err := migrate.New(db, "migrations", migrate.WithMigrations(migrations))
```

方言：`postgres`、`mysql`、`sqlite`、`mssql`、`dameng`，通过
`sicky generate model --dialect` 与 `sicky new --dialect` 选择。详见
[`docs/migrations.md`](docs/migrations.md)。

### 错误码 + 通用 envelope

```go
import "github.com/go-sicky/sicky/utils"

_ = utils.RegisterErrorCode(40010, "order already paid", utils.StatusConflict)
err := utils.NewCodedError(40010, "", dbErr) // 支持 Unwrap
code := utils.CodeOf(err)                    // 沿链找，默认 5000
_ = utils.StatusOf(code)                     // 注册表里的 HTTP 状态

ok := utils.OkT(order)                       // 成功 envelope
fail := utils.FailT[any](utils.CodeNotFound, "").
    WithRequestID(reqID)                     // message/status 走注册表
```

---

## CLI

12 个命令全部注册并有实现（`cli/sicky.go` 的 `Run()`）。无参数 `sicky`，或首个参数以
`-` 开头，都会进入 `serve`；未知命令 exit 1。

| 命令 | 用途 |
|---|---|
| `serve`（别名 `s`） | 以 MCP server 运行（`--transport stdio\|http`、`--listen`、`--token`、`--allowed-hosts`、`--jwt-secret`、`--jwt-public-key-file`、`--jwt-algorithm`、`--jwt-issuer`、`--jwt-audience`、`--name`、`--version`） |
| `mcp` | `serve` 的同义命令（同一实现，仅 usage 名不同） |
| `run`（别名 `r`） | 通过 `go run .` 运行当前项目（`-C/--config`、`--config-type`、`-w/--watch`） |
| `doctor` | 检查工具链（go/protoc/docker）、go.mod、配置与端口（`--json`） |
| `info`（别名 `i`） | 打印版本 + 运行时 + 模块信息（`--json`） |
| `config`（别名 `c`） | `validate [--json]` / `init` / `show [--show-secrets]` / `hash-password` |
| `migrate` | `up` / `down` / `status [--json]` / `create <name> [--go]` |
| `proto`（别名 `p`） | `build [--dir proto] [--dry-run]` / `new <name>` |
| `new`（别名 `n`） | 脚手架（`--type standard\|mcp\|interactive`、`--module`、`--output/-o`、`--no-grpc`、`--fiber`、`--http`、`--no-auth`、`--model`、`--dialect`、`--license`、`--author`、`--copyright`、`--force`） |
| `generate`（别名 `g`） | 在已有项目中生成代码（15 个 schematic） |
| `version`（别名 `v`） | 打印版本信息 |
| `help` | 显示帮助 |

### 项目脚手架

```bash
# 标准微服务（项目名是必填位置参数）
sicky new myapp --type standard --module github.com/myorg/myapp

# 可选 flag：
#   --output/-o <dir>        输出目录（默认 "."）
#   --no-grpc                跳过 gRPC server
#   --fiber / --fiber=false  添加/跳过 Fiber（默认 true）
#   --http                   添加 net/http（bunrouter）
#   --no-auth                跳过 auth/session 示例
#   --model User,Order       生成 bun model 并接线
#                            （要求 --type standard 且 --http）
#   --dialect mysql          --model 迁移使用的 SQL 方言
#   --license / --author / --copyright
#   --force                  覆盖非空目标目录

# MCP server
sicky new my-mcp --type mcp --module github.com/myorg/my-mcp

# 交互式 CLI 服务
sicky new my-cli --type interactive --module github.com/myorg/my-cli
```

HTTP 鉴权分层（`handler/auth.http.go`、`service/auth.go`）只在同时选择
`--type standard` 与 `--http` 时生成；session/JWT 层（`app/session.go`）由
`--no-auth` 控制。`sicky new` 只在目标不在 git 工作树内时执行 `git init`，
因此在 monorepo 里脚手架不会嵌套第二个仓库。

### `sicky generate`

15 个 schematic：

| Schematic | 参数 / flags |
|---|---|
| `handler` | `<name> [--type fiber\|http]` |
| `model` | `<name>... [--output <dir>] [--force] [--no-wire] [--dialect ...]` —— model、service、handler、DTO、迁移对 |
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

### 运行 MCP 与迁移

```bash
# stdio 传输（stdout 是 JSON-RPC 通道；日志走 stderr）
sicky serve --transport stdio --name my-mcp

# Streamable HTTP：没有 --token 时只接受 loopback 客户端。
sicky serve --transport http --listen 127.0.0.1:3000

# 远程 HTTP 客户端需要 bearer token（TLS 建议由反向代理终结）。
sicky serve --transport http --listen 0.0.0.0:3000 --token "$SICKY_MCP_TOKEN"

# JWT 鉴权 + 工具级 scope
sicky serve --transport http --listen 127.0.0.1:3000 \
  --jwt-secret "$SICKY_JWT_SECRET" --jwt-issuer https://issuer.example --jwt-audience my-api

# 迁移
sicky migrate up
sicky migrate status
sicky migrate create add_users
go run ./cmd/migrate up   # Go 迁移在项目内执行
```

### JSON 输出与退出码

`doctor --json`、`info --json`、`config validate --json` 和 `migrate status --json`
在 stdout 打印机器可读对象，退出码仍有意义。错误走 stderr；配置不可读时没有 JSON
错误 envelope（以退出码为准）。`0` 成功，`1` 失败，`-h`/`--help`/`--version` 返回 `0`。
详见 [`docs/cli.md`](docs/cli.md)。

---

## 包索引

| 包 | 说明 |
|---|---|
| `sicky` | 编排器 —— `Init`、`Run`、`Reload`、`Viper`、`ConfigUnmarshal`、生命周期 hook、`FlagSwitch`、`RegisterHealthChecker`、`RegisterInfraProbe`、`RegisterReloadable`、Manager、`Must*` 必选校验 |
| `server` | Server 接口 + `server.Options`/hooks + `ErrInvalidAddress`/`ErrIncompleteTLSConfig`/`ErrServerRunning` |
| `server/fiber` | Fiber v3 实现：CORS、安全响应头、静态/上传、Swagger、访问日志 |
| `server/http` | net/http + bunrouter 实现：`Handler` 注册、`Use` 中间件、静态/上传 |
| `server/grpc` | gRPC 实现：TLS、recovery、tracing、访问日志、`Use`/`UseStream`、反射 |
| `server/tcp` | 原生 TCP：会话、消息上限、生产防护 |
| `server/udp` | 原生 UDP：会话、按来源限流 |
| `server/websocket` | WebSocket：Origin 策略、消息上限、ping/空闲回收 |
| `server/fileserve` | 两个 HTTP 实现共用的静态挂载与上传策略 |
| `broker` | Broker 接口 + `Message`、`Format`/`Scan` 契约 |
| `broker/nats`、`broker/jetstream`、`broker/nsq` | Broker 实现 |
| `client` | Client 接口 + `ErrClientNotImplemented` |
| `client/grpc`、`client/http`、`client/tcp`、`client/udp` | 客户端实现（gRPC TLS + 注册池发现、`ErrClientDisconnected`；TCP/UDP 原始 `Conn()`） |
| `service` | Service 接口 + options/注册/排序 |
| `service/standard` | 后台微服务 |
| `service/interactive` | 交互式 CLI 服务 |
| `service/mcp` | 官方 SDK MCP server（`SDKServer`）、HTTP guard、JWT 工具级 scope |
| `registry` | Registry 接口、`Pool`、`NotifyChan`、深拷贝快照 |
| `registry/consul`、`registry/redis`、`registry/local` | 发现后端（`registry/mdns` 已废弃） |
| `tracer` | Tracer 接口 + 统一 W3C/B3 propagator |
| `tracer/grpc`、`tracer/http`、`tracer/stdout`、`tracer/uptrace` | 追踪出口 |
| `infra` | 10 个驱动 + `instances.go`（具名实例）+ `infra.go`（共享 `mu`、`Get*`/`Clear*`/`Shutdown*`） |
| `job` | Job 接口 + 哨兵 + `Classify` |
| `job/cron`、`job/ticker` | Job 实现 |
| `runner` | Runner 接口 + `ErrPoolFull` |
| `runner/static` | goroutine 池实现 |
| `logger` | 基于 slog 的结构化日志 + gRPC 适配器 |
| `metrics` | Prometheus `sicky_*` 指标族、label 防护与 `Observe*` 辅助函数 |
| `migrate` | Bun 迁移执行器：SQL 文件 + `WithMigrations`（Go 迁移） |
| `resilience` | 限流、熔断、重试、bulkhead + HTTP/Fiber/gRPC 适配层 |
| `openapi` | 代码优先 OpenAPI 3.1 注册表、反射 schema、校验、导出 |
| `auth/jwt` | JWT 签发/校验、`Principal`、HTTP/Fiber/gRPC 中间件与 scope 辅助 |
| `utils` | Metadata、网络、HTTP envelope、错误码 + `EnvelopeT[T]`、DSN 脱敏、退避/日志采样、时长归一化、连接关闭判断、调试辅助 |
| `internal` | 请求 `Context` 载体；`internal/leakcheck` 共享 goleak 策略 |
| `cli` | 12 个 `sicky` 命令与脚手架生成器 |
| `cmd/sicky` | 二进制入口（`os.Exit(cli.Run())`） |

---

## 可观测性与运维

- **指标插入点**：在 `metrics/metrics.go` 增加指标族，并在结果已知处观测——
  server 在 handler 返回后（TCP/UDP/WebSocket 在 `OnData` 循环中按消息），
  client 在真实 RPC 周围（`Invoke`/`NewStream`、`Do`），infra 用
  `ObserveInfraOp`。`Call()` 是占位实现，必须保持不打指标。
- **基数**：`method` 会归一化（未知为 `OTHER`），未匹配路由折叠为 `unmatched`，
  出站 host 折叠为 `other`；`uri`/`url`/`dsn` 永远不进 label。topic label 按决定
  保持全保真——新增高基数 topic 时观察 `/metrics` 行数。
- **健康**：业务检查走 `RegisterHealthChecker`，自定义 infra 探针走
  `RegisterInfraProbe`。不要另起 metrics/health 端口，一律走 Manager。
- **追踪**：`tracer.type` 选择出口。server 提取后重注；`SkipPaths` 避免追踪探针。
  TCP/UDP/WebSocket 没有标准载体，按设计不追踪。
- **日志与密钥**：infra 成功打 Info、失败打 Error。DSN/URI userinfo、password、
  token、api-key、secret 一律不进日志；DSN 走 `redactDSN()`，远端地址走
  `url.Redacted()`，`/config` 会脱敏敏感字段。
- **goroutine**：所有 server/manager 后台 goroutine 用 `defer wg.Done()`；
  `go func()` 不带 error 返回，错误内部记日志。TCP 分 accept 与连接两组 WaitGroup
  做两阶段停止；fiber 用 `ShutdownWithTimeout`（裸 fasthttp `Shutdown` 在自定义
  listener 上会 hang）。
- **gRPC 拦截器**：内置链在单个 `ChainUnaryInterceptor`/`ChainStreamInterceptor`
  调用中组装；`Config.UnaryInterceptors` 与 `Use` 在运行期追加应用中间件。
  `server/grpc/metadata.go` 的 `NewMetadataInterceptor` 是故意保留的 no-op 占位，
  不要接线。

---

## 已知限制

按实际代码如实保留，不删除、不隐瞒：

- `registry/mdns/`：全部注释，纪念保留，不再支持，也不会引入 `zeroconf`。
- `server/grpc/metadata.go` 的 `NewMetadataInterceptor`：no-op 占位，故意不接线。
- `logger/fiber.go`、`tracer/fiber.go`：v3 迁移时已删除（零引用）；Fiber 侧统一用
  `server/fiber` 内建链路。
- 脚手架里 `tool.go.gotmpl`（`ReadResource`/`GetPrompt`）与
  `resource.go.gotmpl`（`CallTool`/`GetPrompt`）返回显式 `not implemented` error，
  不是静默 `nil, nil`。
- `manager.enable_swagger` / `manager.swagger_path`：保留未实现（Fiber 自己的
  Swagger 字段可用）。
- 没有 WebSocket 客户端；`client/tcp` 与 `client/udp` 是原始 socket，没有分帧/重连。
- 没有分布式锁、幂等存储、outbox/saga、OIDC discovery/JWKS 刷新、GraphQL、
  gRPC-Gateway、DI 容器或 feature flag——这些属于应用层或独立库。
- `service/interactive.Stop` 无法取消已经阻塞的 stdin 读取。
- TCP `read_timeout` 约束的是两次读之间的间隔，不是连接总寿命。
- `job`/`runner` 指标使用不透明的 UUID `task` label。
- 以下为 by-design 默认值：Manager 绑定 `127.0.0.1:8888`；TLS 只做 1.2+；
  `0` 表示禁用/不限；gRPC keepalive 与 NATS 重连参数保持按需配置；
  `BodyLimit` 非正填默认（本版无 opt-out）；TCP/UDP 负超时/会话数/限流会被钳制
  并大声记日志，而不是中止启动；`--initdb` 是开发期引导，不是生产迁移路径。

更多：[`docs/limitations.md`](docs/limitations.md)。

---

## 开发与验证

本仓库**没有 CI**，验证门是本地的。

```sh
make hook-install   # 每个 clone 一次：设置 git config core.hooksPath .githooks
make verify         # 每次提交的门：fmt-check、vet、lint、build、race（热缓存约 19 秒）
make full           # 另外加 tidy-check、vuln、cover —— 发版前跑
make help           # 列出全部 target
```

pre-commit hook 执行的就是 `make verify`，所以提交不可能悄悄绕过它。只有在失败原因
可证明与暂存改动无关时，才用 `git commit --no-verify`。

`golangci-lint` 是权威 linter 与格式化器（在 `gofmt` 之上启用 `gofumpt` +
`goimports`）；格式门是 `golangci-lint fmt --diff`，不是 `gofmt -l`。block 后空行、
日志小写、文件 footer 等规则见 [`AGENTS.md`](AGENTS.md) §3.8。

`make vuln` 包装 `govulncheck`；它没有白名单开关，所以 `scripts/vuln-allow.sh`
把发现与 `.vuln-allow` 求差集，清单里每条都写明为什么判定为不可达。**新**的公告会让
检查失败。

`AGENTS.md` 是完整的 agent 开发指南（架构、不变量、约定、决策记录）。人类文档索引在
[`docs/README.md`](docs/README.md)；机器可读索引是 [`llms.txt`](llms.txt)。

### 文档地图

| 文档 | 内容 |
|---|---|
| [`docs/config.md`](docs/config.md) | 配置键、环境变量、Manager、热加载 |
| [`docs/cli.md`](docs/cli.md) | 命令、flag、JSON 输出与退出码 |
| [`docs/metrics.md`](docs/metrics.md) | 每个 `sicky_*` 指标及其 label |
| [`docs/security.md`](docs/security.md) | 网络暴露、安全响应头、上传、鉴权边界 |
| [`docs/auth.md`](docs/auth.md) | JWT 签发/校验与 HTTP/Fiber/gRPC 中间件 |
| [`docs/resilience.md`](docs/resilience.md) | 限流、熔断、重试、bulkhead 与适配层 |
| [`docs/openapi.md`](docs/openapi.md) | 代码优先 OpenAPI、schema 与校验 |
| [`docs/reload.md`](docs/reload.md) | SIGHUP/文件监听热加载与可热更子集 |
| [`docs/migrations.md`](docs/migrations.md) | SQL/Go 迁移与方言矩阵 |
| [`docs/mcp.md`](docs/mcp.md) | MCP 传输、HTTP guard、工具 scope、annotations |
| [`docs/static-files-and-uploads.md`](docs/static-files-and-uploads.md) | 静态挂载、上传端点与安全模型 |
| [`docs/limitations.md`](docs/limitations.md) | 有意边界与已知缺口 |

---

## License

MIT © 2024 HereweTech Co.LTD
