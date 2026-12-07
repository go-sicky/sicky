# Configuration reload

Sicky can re-read its configuration source while the process keeps serving.
`SIGHUP` triggers a reload, and a local file can additionally be watched.

## What a reload applies

| Setting | Reloadable |
|---|---|
| `log_level` | yes |
| `manager.auth_token` | yes |
| `manager.protect_metrics` | yes |
| `manager.expose_config` | yes |
| `manager.allowed_hosts` | yes |
| `manager.health_cache_ttl` | yes |
| `infra.*` | no — connections are open |
| `tracer.*` | no — the provider is built at startup |
| `registry.*`, `broker.*` | no — clients are connected |
| server and manager listeners, TLS material, timeouts, endpoint paths | no |

A change to a non-reloadable setting is reported and ignored; the running
value stays in force. This is deliberate: accepting an edited database DSN
without reconnecting would leave the process talking to the old database while
the operator believes otherwise.

## Triggering a reload

```sh
kill -HUP "$(pidof myservice)"
```

`SIGHUP` runs the framework pass first, then every callback registered with
`sicky.OnReload`, so a callback observes the newly applied values.

To watch a local file instead:

```go
err := sicky.Init(&sicky.Options{
    AppName:     "myservice",
    WatchConfig: true,
})
```

The watcher is off by default because viper owns its goroutine for the
lifetime of the process and exposes no stop. Remote sources (Consul and other
viper remote providers) reload on `SIGHUP` only.

## Programmatic use

```go
cfg, err := sicky.Reload()
if err != nil {
    // The previous configuration is still in force.
}
```

`Reload` reads the source, parses a complete new tree and only then applies it.
A read or parse failure returns an error and changes nothing. The returned
`*sicky.Config` is the parsed tree, which is useful for logging the new values.

Components that need to refresh their own state register a callback:

```go
sicky.RegisterReloadable("feature-flags", func(cfg *sicky.Config) error {
    return flags.Refresh()
})
```

Callbacks run after the framework settings are applied. A callback failure is
logged and does not roll back the framework settings already applied.

## What `/config` shows

The manager's `/config` endpoint reports the configuration actually in force:
reloadable values from the new tree, non-reloadable sections from the previous
one. A reload that ignored a setting is therefore visible rather than
misleading.

## Metrics

`sicky_config_reloads_total{result="ok|error"}` counts the framework pass and
each `OnReload` callback outcome.

## Failure semantics

- A missing or malformed file: error returned, previous configuration kept.
- A rejected `manager` path or half TLS pair in the new file: `ManagerConfig`
  validation only runs at `Start`, so the reload applies the reloadable subset;
  listener-level settings are never re-applied.
- A reload that removes the `manager` block: the running manager keeps its
  settings and logs a warning until restart.
