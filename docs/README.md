# Documentation

Human-facing documentation. AI-agent instructions, architecture invariants
and the historical decision log live in [`AGENTS.md`](../AGENTS.md); the
project overview and machine-readable index are in [`llms.txt`](../llms.txt).

Current references:

- [`metrics.md`](metrics.md) — every `sicky_*` metric, labels and helpers.
- [`static-files-and-uploads.md`](static-files-and-uploads.md) — HTTP/Fiber static mounts, upload endpoint, security model and Go API.
- [`security.md`](security.md) — network exposure, opt-in security headers and upload/auth boundaries.
- [`auth.md`](auth.md) — JWT signer/verifier and HTTP/Fiber/gRPC middleware.
- [`resilience.md`](resilience.md) — limiter, circuit breaker, retry and bulkhead primitives plus middleware extension points.
- [`reload.md`](reload.md) — SIGHUP/file-watch configuration reload, what applies without a restart and what does not.
- [`openapi.md`](openapi.md) — code-first OpenAPI 3.1 registry, reflection schemas, validation adapters and the manager endpoint.
- [`mcp.md`](mcp.md) — official-SDK MCP server, transports, access rules (JWT and static token), tool scopes, annotations and metrics.
- [`deadcode-report.md`](deadcode-report.md) — dead-code baseline and stale-reference audit.
- [`migrations.md`](migrations.md) — `sicky migrate` and the generated SQL migration layout.
- [`cli.md`](cli.md) — command and flag reference, JSON outputs and exit codes.
- [`config.md`](config.md) — configuration keys, environment variables, manager and reload.
- [`limitations.md`](limitations.md) — deliberate boundaries and known gaps.

Repository documents:

- [`../CHANGELOG.md`](../CHANGELOG.md) — user-visible changes and breaking changes.
- [`../SECURITY.md`](../SECURITY.md) — reporting policy, scope and security defaults.
- [`../CONTRIBUTING.md`](../CONTRIBUTING.md) — local verification gate, test discipline and style.
- [`../llms.txt`](../llms.txt) — concise index for AI tools.

Historical records (dated plans and specs, kept for decision context, not
current instructions):

- [`superpowers/plans/2026-12-04-static-upload.md`](superpowers/plans/2026-12-04-static-upload.md) — static files and upload implementation plan.
- [`superpowers/plans/2026-10-19-cli-scaffold-layering.md`](superpowers/plans/2026-10-19-cli-scaffold-layering.md) — CLI scaffold layering plan.
- [`superpowers/specs/2026-10-19-cli-scaffold-layering-design.md`](superpowers/specs/2026-10-19-cli-scaffold-layering-design.md) — CLI scaffold layering design.
