# CLI reference

The `sicky` binary is both the framework CLI and the scaffold generator. It is
built from `cmd/sicky`; `sicky help` prints the same command list.

## Commands

| Command | Purpose |
|---|---|
| `serve` (alias `s`) | Run the framework MCP meta-server |
| `mcp` | Synonym of `serve` |
| `run` (alias `r`) | Run the current project with `go run .` (`--watch` restarts) |
| `doctor` | Check toolchain, `go.mod`, config and ports (`--json`) |
| `info` (alias `i`) | Print version/runtime/module information (`--json`) |
| `config` (alias `c`) | `validate [--json]`, `init`, `show`, `hash-password` |
| `migrate` | `up`, `down`, `status [--json]`, `create <name> [--go]` |
| `proto` (alias `p`) | `build` `.proto` files, `new` a proto stub |
| `new` (alias `n`) | Scaffold a project |
| `generate` (alias `g`) | Generate code in an existing project |
| `version` (alias `v`) | Print version information |
| `help` | Show usage |

## `sicky serve` / `sicky mcp`

| Flag | Default | Meaning |
|---|---|---|
| `--transport` | `stdio` | `stdio` or `http` (Streamable HTTP) |
| `--listen` | `127.0.0.1:3000` | Streamable HTTP listen address |
| `--token` | `$SICKY_MCP_TOKEN` | Static bearer token (ignored when JWT is configured) |
| `--allowed-hosts` | empty | Extra Host values accepted without a token |
| `--jwt-secret` | empty | HS256/384/512 secret |
| `--jwt-public-key-file` | empty | PEM public key for RS*/ES* |
| `--jwt-algorithm` | HS256 with a secret | JWT algorithm |
| `--jwt-issuer` | empty | Required `iss` |
| `--jwt-audience` | empty | Required `aud` (comma separated) |
| `--name` | `sicky-mcp-server` | Server name in `initialize` |
| `--version` | CLI version | Server version |

Logs always go to stderr; stdio is the JSON-RPC channel. See
[`mcp.md`](mcp.md) for the guard rules and tool scopes.

## `sicky new`

| Flag | Default | Meaning |
|---|---|---|
| `--type` | interactive prompt | `standard`, `mcp`, `interactive` |
| `--module` | prompted/derived | Go module path |
| `--output`/`-o` | `.` | Parent output directory |
| `--no-grpc` | false | Skip the gRPC server |
| `--fiber` | true | Add Fiber (`--fiber=false` skips) |
| `--http` | false | Add net/http (bunrouter) |
| `--no-auth` | false | Skip the auth/session example |
| `--model` | empty | Comma-separated bun models (requires `--type standard` and `--http`) |
| `--dialect` | `postgres` | SQL dialect for model migrations: `postgres`, `mysql`, `sqlite`, `mssql`, `dameng` |
| `--license` | prompted | `MIT`, `Apache-2.0`, `GPL-3.0`, `BSD-3-Clause`, `Commercial` |
| `--author` | git | Author stamped on file headers |
| `--copyright` | git | Copyright holder |
| `--force` | false | Overwrite a non-empty target directory |

`--model` requires the standard layering and an HTTP server. `sicky new` runs
`git init` only when the target is not already inside a git working tree.

## `sicky generate`

Fifteen schematics: `handler`, `model`, `tool`, `resource`, `prompt`, `doc`,
`server`, `client`, `service`, `broker`, `job`, `middleware`, `proto`,
`config`, `docker`.

- `sicky generate model <name>` — bun model, service, HTTP handler, request/
  response DTOs and a migration pair. Flags: `--output`, `--force`,
  `--no-wire`, `--dialect`.
- `sicky generate client <kind>` — `http`, `grpc`, `tcp`, `udp` (WebSocket
  clients are application code, not framework code).
- `sicky generate server <kind>` — `fiber`, `http`, `grpc`, `tcp`, `udp`,
  `websocket`.

## `sicky migrate`

Reads `sicky.infra.bun` from the project config. `up`/`down`/`status` need a
reachable database; `create` does not.

```sh
sicky migrate up
sicky migrate down
sicky migrate status
sicky migrate status --json
sicky migrate create add_users
sicky migrate create --go add_owner
```

`--go` writes a Go migration that registers itself in
`migrations/migrations.go`; it must run through the project's generated
`cmd/migrate`, because the CLI cannot import the project package. See
[`migrations.md`](migrations.md).

## JSON output

`doctor --json`, `info --json`, `config validate --json` and
`migrate status --json` print machine-readable objects on stdout and keep the
exit status meaningful. Errors still go to stderr; an unreadable config has no
JSON error envelope (key off the exit code).

## Exit codes

`0` success, `1` failure (invalid flags, unreadable config, failed migration,
transport error). `-h`/`--help` and `--version` return `0`.
