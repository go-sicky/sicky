# Security Hardening

This page covers the opt-in hardening added after the P0 audit. The framework
keeps historical behaviour unless a block is explicitly configured.

## Network exposure

The six servers still default to wildcard binds (`:9980`, `:9990`, `:9981`,
`:9982`, `:9991`, `:0`) for backward compatibility. `server.New` logs a
warning when a wildcard address is used:

```text
server binds to all interfaces; set a specific address for production
```

For a local-only service set an explicit loopback address:

```json
{
  "server": {
    "http": { "address": "127.0.0.1:9980" },
    "fiber": { "address": "127.0.0.1:3000" },
    "grpc": { "address": "127.0.0.1:44945" }
  }
}
```

For a container deployment, keep the container bind explicit
(`0.0.0.0:<port>`) and expose only the business port. The Manager already
binds `127.0.0.1:8888`; use an explicit `manager.address` plus `auth_token`
when it must be reachable.

`/metrics` stays public by default for Prometheus scraping. Set
`manager.protect_metrics: true` to apply the same Bearer-or-loopback guard
used by `/config` and `/services`; a remote scraper then needs the manager
`auth_token`.

`manager.enable_pprof: true` exposes `/debug/pprof/` with the same
Bearer-or-loopback guard; it is off by default. `manager.health_cache_ttl`
caches `/health` and `/ready` component results for that many seconds; zero
keeps the historical fresh-probe behavior.

When a non-local registry is used, set `advertise_address` explicitly. A
loopback bind address would otherwise be published to Consul/Redis peers.

## TCP/UDP production guards

TCP and UDP keep their historical `0 = disabled/unlimited` defaults, and
`server.New` still logs a warning when the guards are off. A deployment that
wants a hard gate can opt in:

```json
{
  "server": {
    "tcp": {
      "require_production_guards": true,
      "read_timeout": 30,
      "max_sessions": 1024
    },
    "udp": {
      "require_production_guards": true,
      "max_sessions": 1024,
      "max_packets_per_second": 1000
    }
  }
}
```

With the flag set, a missing guard is a startup error
(`server.ErrInsecureProductionConfig`); omitting the flag preserves the old
warning-only behavior.

The TCP and UDP clients accept an optional `dial_timeout`. Zero keeps the
operating system's default; negative values are clamped to zero.

## Security headers

Both HTTP stacks expose the same opt-in block. Absence of the block means no
new headers, so existing projects are unchanged.

```json
{
  "server": {
    "http": {
      "security_headers": {
        "hsts_max_age": 31536000,
        "hsts_include_subdomains": true,
        "frame_options": "DENY",
        "content_security_policy": "default-src 'self'",
        "referrer_policy": "no-referrer",
        "permissions_policy": "geolocation=(), microphone=(), camera=()"
      }
    }
  }
}
```

- `X-Content-Type-Options: nosniff` is always set when the block is present.
- HSTS is emitted only on a TLS request; `hsts_max_age: -1` disables it.
- `content_security_policy` is empty by default because a restrictive policy
  must be tailored to the application. Set it deliberately.
- Header values containing CR/LF are rejected at startup.

## Uploads and auth

- A public `serve_prefix` requires an extension or MIME allow list unless
  `allow_unsafe_serve` is set. Untrusted mounts add CSP sandbox and force
  non-raster files to `Content-Disposition: attachment`.
- The upload endpoint has no built-in authentication. Put it behind auth or a
  gateway.
- Generated auth uses bcrypt password hashes, expiring HMAC tokens and login
  throttling. OIDC/OAuth is deliberately application-layer; the framework
  does not implement an identity provider.
