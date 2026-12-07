# Contributing

Thanks for improving Go-Sicky. This repository is pre-1.0 and has no CI: the
verification gate is local and enforced by a pre-commit hook.

## First-time setup

```sh
make hook-install   # git config core.hooksPath .githooks (local, not versioned)
```

## The gate

```sh
make verify         # per-commit: fmt-check, vet, lint, build, race
make full           # before release: adds tidy-check, vuln, cover
```

`make verify` is what the hook runs. Bypass with `git commit --no-verify` only
when a failure is provably unrelated to the staged change.

`golangci-lint` is the authoritative linter. `gofmt -l` is not enough: the
formatters section enables `gofumpt` and `goimports`, so run
`golangci-lint fmt` (or `make fmt`) before committing.

## Test discipline

Every fix ships with a regression test **and** a negative control:

1. Revert the source change (or disable the new branch) and confirm the test
   fails for the right reason.
2. Restore the source, verify the content with `grep`/`diff`, and re-run the
   test.

A control that fails to compile proves nothing. A control that passes means the
assertion is not exercising the code path.

Concurrency changes must pass `go test -race`. Packages whose own source starts
a goroutine carry a `goleak` `TestMain`; a new exemption belongs in
`internal/leakcheck`, with a reason.

Scaffold changes must keep the generated projects building: `go test ./cli`
runs `TestScaffoldBuilds`, which renders and compiles the templates.

## Code style

The repository has a few rules that `gofmt` does not enforce (AGENTS.md §3.8):

- blank line after a block when sibling code follows (R1),
- blank line above a `return` preceded by sibling code (R2),
- lowercase structured-log messages (`logger.Info("server started")`),
- US spelling, exported symbols documented, why-comments on error branches,
- every non-test Go file ends with the standard vim modeline footer.

Keep edits surgical and preserve the license header.

## Pull requests

- Describe the problem, the behavior change, and the verification you ran.
- Call out breaking changes explicitly (config keys, public API, wire formats).
- Do not mix unrelated refactors into a fix.
- Update `AGENTS.md` when architecture or invariants change; update the
  human-facing docs under `docs/` when behavior or configuration changes.
- Add user-visible changes to `CHANGELOG.md`.

## Documentation audiences

- `AGENTS.md` is the AI-agent guide: architecture, invariants, conventions and
  the historical decision log.
- `docs/` is for humans: configuration, operations, security and usage guides,
  indexed by [`docs/README.md`](docs/README.md).
