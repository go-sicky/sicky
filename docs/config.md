# Configuration reference

Sicky reads JSON, YAML, TOML or another Viper-supported format. The default is
`config` + `json`, searched at `/etc`, `/etc/<app>`, `$HOME/.<app>` and the
current directory. `-C/--config` selects another base name or a remote provider
(for example `consul://localhost:8500/app/config`), `--config-type` selects the
format.

```json
{
  "log_level": "info",
  "manager": { "address": "127.0.0.1:8888" },
  "infra": {
    "bun": { "driver": "postgres", "dsn": "postgres://user:pass@host/db?sslmode=disable" }
  },
  "tracer": { "type": "none" },
  "registry": { "local": { "registry_file_path": "/var/lib/app/registry" } },
  "broker": {}
}
```

`server`, `service` and application-specific blocks are read by the application,
not by `sicky.Config`. `ConfigUnmarshal` supports either the flat layout above
or a nested `{"sicky": {...}}` envelope.

## Top-level keys

| Key | Meaning |
|---|---|
| `log_level` | `trace`, `debug`, `info`, `notice`, `warn`, `error`, `fatal`, `silence` |
| `manager` | Manager HTTP server; present block = enabled |
| `infra` | Connection blocks: `badger`, `bun`, `clickhouse`, `elastic`, `mongo`, `mqtt`, `nats`, `redis`, `ristretto`, `s3` |
| `tracer` | `type` (`none`/`grpc`/`http`/`stdout`/`uptrace`) plus endpoint/DSN/headers/sample rate |
| `registry` | `consul`, `redis`, `local`, plus `pool_purge_interval` |
| `broker` | `nats`, `jetstream`, `nsq` |

Each infra block is presence-means-enabled: a non-nil block with missing
required fields aborts startup instead of silently skipping the connection.
Named instances use `instances`, `default_instance` and `no_default`; see
[`AGENTS.md`](../AGENTS.md) §3.5 for the full rules.

## Manager

| Key | Default | Meaning |
|---|---|---|
| `enable` | nil (on when the block exists) | Tri-state; `false` disables |
| `address` | `127.0.0.1:8888` | Loopback by default |
| `advertise_address` | `address` | Address published to the registry |
| `auth_token` | empty | Bearer token for `/config` and `/services` |
| `protect_metrics` | false | Apply the same guard to `/metrics` |
| `expose_config` | false | Serve `/config` (secrets redacted) |
| `enable_pprof` | false | Guarded `/debug/pprof/` |
| `enable_openapi` | false | Serve the OpenAPI document |
| `openapi_path` | `/openapi.json` | Document path |
| `enable_swagger` / `swagger_path` | false / `/swagger.json` | Reserved: fields exist but the Manager does not serve Swagger |
| `health_cache_ttl` | 0 | Cache `/health` + `/ready` for N seconds |
| `allowed_hosts` | empty | Extra Host values accepted without a token |
| `read_timeout` / `write_timeout` / `idle_timeout` | 10/10/60 | Seconds |
| `shutdown_timeout` | 5 | Seconds |
| `tls_cert_pem` / `tls_key_pem` | empty | Both or neither; half-config fails `Start` |

Endpoint paths (`metrics_path`, `health_path`, `live_path`, `ready_path`,
`version_path`, `info_path`, `config_path`, `service_pool_path`,
`openapi_path`) must be exact `http.ServeMux` paths: no trailing slash, no
`{...}` wildcard. A collision with the pprof subtree is rejected.

## Environment variables

`SICKY_` is the default prefix (`Options.EnvPrefix` changes it), and dots map to
underscores. Viper only resolves keys it already knows, so a `SICKY_*` variable
for a key absent from the config file is dropped — unless it is one of the
sensitive keys bound explicitly (manager auth/TLS, tracer DSN/headers, infra
credentials, `log_level`). Those bind at the flat path and at every nested path
where `ConfigUnmarshal` finds a `sicky.Config`. An ignored `SICKY_*` variable is
logged at Warn.

Never commit credentials. DSNs/URIs are redacted in logs; `/config` redacts
secrets when exposed.

## Reload

`SIGHUP` re-reads the source and applies only:

- `log_level`,
- `manager.auth_token`, `protect_metrics`, `expose_config`, `allowed_hosts`,
  `health_cache_ttl`.

Infra, tracer, registry, broker, listeners, TLS, timeouts and endpoint paths
need a restart; a change is reported and ignored. See [`reload.md`](reload.md).

## Validation

`ManagerConfig.Validate` rejects a half TLS pair and invalid endpoint paths.
Infra `Validate` rejects a present block with missing required fields and a
negative timing value. `validateConfig` clamps a few tracer/manager timing
values with a Warn instead of aborting. `sicky config validate` lints the file
(unknown framework keys, sensitive-key names) without starting the process; it
does not run the per-component `Validate` methods.
