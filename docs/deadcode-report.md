# go-sicky Deadcode Baseline Report

> Generated: 2026-09-05; re-verified 2026-12-10 (volatile `file:line` ranges
> replaced with symbol references; the deleted `service/mcp/protocol` package
> removed from the sentinel list). Policy: report + gate, no deletion.
> `P0` = confirmed dead but deliberately kept. `P1` = defensive/unreachable-via-orchestrator.
> `P2` = reserved placeholders / compat shims. CLI orphans listed here were
> **wired back in** (see §4) and are no longer dead.

## P0 — confirmed dead code, deliberately kept (~270 lines / ~11KB)

| Location | Size | Reason to keep |
|---|---|---|
| `registry/mdns/mdns.go`, `registry/mdns/config.go` | 224 lines | Deprecated by decision; comments kept, no `zeroconf` dep will be added |
| `registry/consul/watcher.go`, commented switch block inside the live `HybridHandler` | ~50 lines | Superseded by `rg.Load()` in the same closure; the surrounding handler and the `Load()` call are live — do NOT delete the function |
| `server/grpc/tracer.go`, the commented `savedCtx` lines | 3 lines | Superseded by `metadata.Join`; safe-delete candidate |
| `server/grpc/metadata.go` `NewMetadataInterceptor` | 13 lines | Placeholder for future baggage propagation; 0 callers by design, now marked `Deprecated: do not mount` |
| ~~`tracer/fiber.go`, `logger/fiber.go` `NewFiberMiddleware` x2~~ | deleted 2026-09-06 | Removed in the Fiber v3 migration (zero importers); `server/fiber`'s built-in chain is the sole owner of the series |
| `registry/pool.go NewPool/SetPool` | 2 funcs | Now marked `Deprecated`: `NewPool` creates a pool disconnected from global state, `SetPool` swaps the `Notify` channel under watchers; use `InitPool`/`PurgePool` instead. Instance methods (`RegisterService/GetService/...`) stay — they serve snapshot readers |
| `server/http/cors.go CORSMiddleware` | 10 lines | Deny-all alias; use `NewCORSMiddleware` with explicit whitelist |

## P1 — defensive / unreachable-via-orchestrator (kept as defense-in-depth)

- `infra/*: if cfg == nil { return nil, nil }` (10 files) — `sicky.Run` already gates on non-nil; only direct calls hit these.
- `infra/bun.go` `default: ErrBunUnsupportedDriver` — unreachable after `Validate()` rejects unknown drivers; kept as defense.
- `sicky.Run` `default: Warn Unknown` tracer selector + `config.go` `case ""` — unreachable after `Ensure()+Validate()`; only direct `New()` with unvalidated config hits them.
- `server/*` constructors called `opts.Logger.Fatal` without `return` — unreachable with the default logger, but with a mock logger execution continued with nil addr. Fixed 2026-09-05: all 12 sites across the 6 constructors now `return nil` after `Fatal` (callers must nil-check, same convention as registry/tracer/broker constructors).
- `Err*` sentinels joined into `Run()` but never `errors.Is`-checked in prod: the `sicky` sentinels, `broker/* ErrBrokerNotConnected`, `server/udp ErrObtainUDPAddress/ErrServerNotRunning`, `ErrTracerNoEndpoint` (0 returns, OTLP uses exporter default). Fixed 2026-09-05: fiber `ErrShutdownTimeout` is now joined when `ShutdownWithTimeout` surfaces `context.DeadlineExceeded` (verified against fasthttp `ShutdownWithContext`, which returns `ctx.Err()` on timeout), mirroring the gRPC server.
- Config read-but-dropped by design: `Tracer.SampleRate` ignored for `uptrace` (server-side sampling), `PrettyPrint/Timestamps` stdout-only, `fiber` has no `ReadHeaderTimeout` field.
- Empty `Config struct{}` placeholders (7): `server`, `client`, `tracer`, `job`, `broker`, `runner`, `runner/static` — all have nil-safe `Ensure()`; only `broker.Config` is referenced (`sicky` `Config`).
- Zero-caller exported registry helpers (public API compat, test-only `Clear()`): `broker/server/client/job/runner Get/Default/List`, `tracer Get/Tracers/Provider/Propagator`, `registry Get/Registries/GetService/RegisterService/GetInstance/UnregisterInstance` (+ now-`Deprecated` `NewPool/SetPool`), `service.Get`, `utils PrintContextInternals/JSONAny/XMLAny/E + ObtainIPs/Net2fd`, `metrics Unregister/UnregisterAll/Get`, `infra GetClickhouse/GetNats/ClearClickhouse` aliases, `infra GetMongoDB` (test-only), `broker.DefaultConfig`, `sicky.go TickerHander` alias.
  - Deliberately NOT marked `Deprecated` (2026-09-05 review): the `Set/Get/Default/List/Clear` sets are coherent public surface consumed by downstream business code (in-tree zero callers is expected — the orchestrator holds concrete refs); likewise `utils/*` generic helpers and `metrics` management API exist for external users. Only the two footguns (`NewPool`/`SetPool`, which break the stable-`NotifyChan` contract) were deprecated. The mis-cased `infra` aliases and typo aliases were already `Deprecated`.

## P2 — reserved / compat shims (kept)

- `cli/generate_extra.go:24 firstPositional` — reserved extension point, `//lint:ignore U1000`.
- `Deprecated:` aliases: `infra GetClickhouse/GetNats/ClearClickhouse`, `infra/clickhouse.go ErrClickhouseDSNEmpty/ClickhouseConfig/InitClickhouse`, `infra/nats.go Nats*`, `sicky.go TickerHander/ErrNatsBrokerNil/ErrNsqBrokerNil/ErrJetstreamBrokerNil`, `broker/message.go MsgJson/MsgMsgpack`, `broker/jetstream MaxConsummers`, `Jetstream/JetStream`, `Nsq/NSQ`, `Mcp/MCP` type aliases, `server/http TLSKeyPem tls_key_pem_deprecated`, `server/grpc DisableReflection`, `tracer/uptrace SampleRate`.
- Scaffold `not implemented` gotmpl stubs (`tool.go`, `resource.go`, `handler.go`) — fail loudly by design.
- `manager.go` health probes no longer use a switch: `probeComponents` iterates a `defs` slice with `ping`/`local` function fields, and the four local-only components (`badger/ristretto/mqtt/nats`) report through their `local` callback. No dead branch remains.

## Gate whitelist (mirrors `.golangci.yml`)

`staticcheck U1000` exclusions cover exactly: `registry/mdns/*`, `server/grpc/metadata.go`, `server/http/cors.go CORSMiddleware`, `cli/generate_extra.go firstPositional`, empty-`Config.Ensure`, `Deprecated` aliases, defense-in-depth `default` branches. Any **new** unused symbol outside this list fails CI. (`logger/fiber.go + tracer/fiber.go` exclusion dropped 2026-09-06: files deleted in the Fiber v3 migration.)

## §4 — CLI orphans wired back (2026-09-05, no longer dead)

- `cli/sicky.go Run()` now dispatches: `serve/s`, `mcp`, `run/r`, `doctor`, `info/i`, `config/c`, `proto/p`, `new/n`, `generate/g`, `version/v`, `help`. `helpRun` documents all of them.
- `cli/mcp.go serveMCP()` is the single implementation; `serveRun` delegates (dedup; also gains the `pflag.ErrHelp → 0` handling `serve` previously lacked).
- `cli/generate.go generateRun` now dispatches all `generate_extra.go` stubs: `server, client, service, broker, job, middleware, proto, config, docker` (plus existing `handler, tool, resource, doc`). `generateProtoFile` is shared with `sicky proto new`.
- `cli/run.go` fixed: custom `--config` now also forwards non-default `--config-type` (previously silently dropped, forcing json parsing).
- Build fix included: `cli/new.go newContext` gained `Servers/Registry/Tracer/DockerRegistry` compat fields + `normalizeNewContext`; new `cli/generate_flags.go` provides the missing `parseGenerateFlags/writeGuard` helpers (`generate_extra.go` + `config_cmd.go` referenced them but they were never committed — `go build ./...` failed before this change).
