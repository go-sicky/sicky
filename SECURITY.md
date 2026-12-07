# Security Policy

## Supported versions

The framework is pre-1.0. Security fixes land on the `main` branch and the
latest tagged release; older tags are not maintained. Pin a commit or tag and
re-run `make vuln` when you upgrade.

## Reporting a vulnerability

Do **not** open a public issue for a suspected vulnerability. Use GitHub's
private vulnerability reporting (Security → Advisories → "Report a
vulnerability") on `github.com/go-sicky/sicky`, or contact the maintainer
listed in `go.mod` / the repository profile.

Please include:

- the affected package and version/commit,
- a minimal reproduction (config, request, or Go snippet),
- the impact you believe it has,
- any suggested fix.

You will get an acknowledgement as soon as the report is triaged. Please give
us a reasonable window to ship a fix before publishing details.

## Scope

In scope:

- the framework packages in this repository (`server/`, `client/`, `infra/`,
  `registry/`, `broker/`, `auth/`, `manager.go`, the CLI and scaffolds),
- the security defaults documented in [`docs/security.md`](docs/security.md).

Out of scope:

- vulnerabilities in third-party services or dependencies that are already
  covered by `govulncheck` and have no framework-side fix,
- misconfiguration of a deployed service (for example exposing the Manager or
  an upload endpoint without authentication),
- the deprecated `registry/mdns` package (it is fully commented out).

## Dependency scanning

`make vuln` runs `govulncheck` through `scripts/vuln-allow.sh`. Known,
accepted advisories are listed in `.vuln-allow` with their reasoning. A new
advisory fails the target; do not add an entry without a written justification.

## Framework security defaults

- The Manager binds `127.0.0.1:8888`; external binds are explicit.
- `/config` and `/services` require a Bearer token or loopback; `/metrics`
  stays public unless `manager.protect_metrics` is set.
- TLS is 1.2+; a half-configured cert/key pair fails startup instead of
  silently serving plaintext.
- CORS is deny-by-default; `*` with credentials is rejected.
- Static/upload mounts are opt-in; uploads have no built-in authentication and
  must sit behind an auth middleware or gateway.
- JWT verification pins the configured algorithm; token detail is never
  forwarded to clients.

See [`docs/security.md`](docs/security.md) for the full list and configuration
examples.
