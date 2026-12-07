# Static Files & Uploads (`server/http` + `server/fiber`)

Both HTTP stacks share one implementation under `server/fileserve`, so the
configuration schema, the security defaults and the observable semantics are
identical. This is the current reference; the implementation plan and its
decision log live in
[`docs/superpowers/plans/2026-12-04-static-upload.md`](superpowers/plans/2026-12-04-static-upload.md).

- **Static mounts** serve a local directory (or any `fs.FS`) read-only.
- **Upload** is an opt-in multipart endpoint that stores files below a local
  directory; it has no built-in authentication.

Neither feature is enabled unless it appears in the server configuration (or is
mounted through the Go API).

## Configuration

Both `server/http` and `server/fiber` accept the same blocks:

```json
{
  "server": {
    "http": {
      "body_limit": 33554432,
      "static": [
        {
          "prefix": "/assets",
          "dir": "./public/assets",
          "index": ["index.html"],
          "browse": false,
          "spa": false,
          "dotfiles": false,
          "follow_symlinks": false,
          "cache_control": "public, max-age=3600",
          "byte_range": true
        },
        { "prefix": "/", "dir": "./public", "spa": true }
      ],
      "upload": {
        "prefix": "/upload",
        "dir": "./data/uploads",
        "field": "file",
        "max_files": 1,
        "max_file_bytes": 10485760,
        "max_total_bytes": 33554432,
        "allowed_extensions": [".png", ".jpg", ".pdf"],
        "allowed_mime_prefixes": ["image/", "application/pdf"],
        "date_layout": "2006/01/02",
        "create_dir": true,
        "serve_prefix": "/uploads",
        "serve_cache_control": "public, max-age=86400"
      }
    }
  }
}
```

### `static[]`

| Field | Default | Notes |
| --- | --- | --- |
| `prefix` | required | `/` or a path starting with `/`; no trailing slash, no `:`, `*`, `?`, `#`, no `..` segments. Normalized by `Ensure()`. |
| `dir` | required | Relative paths resolve against the process working directory; the absolute path is logged at startup. Mutually exclusive with the Go-only `FS` field. |
| `index` | `["index.html"]` | An empty list also falls back to the default; fiber's `IndexNames` cannot express "disable". |
| `browse` | `false` | Escaped HTML listing shared by both stacks; dotfile entries are filtered. |
| `spa` | `false` | Fallback to the mount's index only for extension-less paths whose `Accept` contains `text/html`. Missing assets stay 404. |
| `dotfiles` | `false` | Any path segment starting with `.` is a 404 when false. |
| `follow_symlinks` | `false` | When false, a final-component symlink is a 404. When true, only relative in-root links are followed; `os.Root` still rejects absolute links and escapes. |
| `cache_control` | `no-cache` | Written verbatim; CR/LF and values over 256 bytes are rejected. |
| `byte_range` | `true` | Pointer type; an explicit `false` ignores `Range` and omits `Accept-Ranges`. |

### `upload`

| Field | Default | Notes |
| --- | --- | --- |
| `prefix` | required | `POST` endpoint. Normalized like a mount prefix. |
| `dir` | required | Storage root. Relative paths resolve against the working directory. |
| `field` | `file` | Multipart field name. Other fields are drained and ignored. |
| `max_files` | `1` | More file parts than this is a 400. |
| `max_total_bytes` | effective `body_limit` | An explicit value larger than `body_limit` fails `Start()` with `ErrUploadExceedsBodyLimit`. |
| `max_file_bytes` | `min(10 MiB, max_total_bytes)` | Per-file cap; the effective limit is narrowed by the remaining request budget. |
| `allowed_extensions` | empty | Lowercased, leading `.` added automatically. Empty means no extension restriction; a public `serve_prefix` requires this or `allowed_mime_prefixes`. |
| `allowed_mime_prefixes` | empty | Matched against the sniffed media type. Empty means no MIME restriction; see the `serve_prefix` requirement above. |
| `date_layout` | `"2006/01/02"` | Pointer: `null`/omitted selects the default, an explicit `""` stores files flat. |
| `create_dir` | `true` | Pointer: an explicit `false` fails `Start()` when the directory does not exist. |
| `serve_prefix` | empty | Empty keeps uploaded files private. Non-empty adds a read-only static mount at that prefix and requires an allow list unless `allow_unsafe_serve` is set. |
| `serve_cache_control` | `public, max-age=86400` | Cache policy of the generated read-only mount. |
| `allow_unsafe_serve` | `false` | Explicit opt-out: permits a public `serve_prefix` with no type allow list. `Start()` logs a warning and uploaded HTML/SVG remain dangerous. |

Prefix collisions (between mounts, the upload endpoint and `serve_prefix`) fail
`Start()`. A missing static directory also fails `Start()`; upload directories
are created when `create_dir` is true.

## Static semantics

| Request | Result |
| --- | --- |
| `GET`/`HEAD` file | 200 with `Content-Type`, `Last-Modified`, weak `ETag`, `Accept-Ranges`, `Cache-Control`, `X-Content-Type-Options: nosniff` |
| `If-None-Match` / `If-Modified-Since` hit | 304 |
| `Range` (enabled) | 206 / 416 with `Content-Range` |
| Directory without trailing slash | 301 to the same path with `/` (query preserved) |
| Directory with an index | 200 index |
| Directory without index, `browse: false` | 404 plain text |
| Directory without index, `browse: true` | 200 escaped listing |
| `spa: true`, extension-less, `Accept: text/html`, miss | 200 index with `Cache-Control: no-cache` |
| `spa: true`, missing asset with an extension | 404 |
| Dotfile, `..`, NUL, control character, backslash | 404 |
| Symlink escaping the root or absolute | 404 |
| Any other method | 405 |

Static 404s are plain text, never the business JSON envelope. Both stacks add
`X-Content-Type-Options: nosniff`; HTTP's 405 comes from bunrouter and has no
body, fiber's is plain text (see "Known stack differences").

## Upload semantics

1. The endpoint accepts `POST <prefix>` with `multipart/form-data`.
2. The extension allow list is checked first, then the first 512 bytes are
   sniffed. A declared `Content-Type` is only used when sniffing yields
   `application/octet-stream` (office documents and archives).
3. The stored name is `<uuidv7>.<ext>`; the client filename is returned in the
   response and never used as a path.
4. Files are written to a temporary file in the target directory, synced,
   `chmod 0640`, then renamed. A failure removes the temporary file.
5. Multi-file requests roll back the files already stored when a later part is
   rejected.
6. Directories are `0750`; `date_layout` shards below the upload root.

Success response (`utils.WrapHTTPResponse`):

```json
{
  "code": 0,
  "status": 200,
  "timestamp": "2026-12-04T12:00:00Z",
  "message": "OK",
  "data": {
    "files": [
      {
        "id": "01937b6e-...",
        "name": "photo.png",
        "size": 12345,
        "mime": "image/png",
        "path": "2026/12/04/01937b6e-....png",
        "url": "/uploads/2026/12/04/01937b6e-....png"
      }
    ]
  }
}
```

`url` is present only when `serve_prefix` is configured.

| Failure | Status | Metric `result` |
| --- | --- | --- |
| Non-multipart, missing field, too many files, bad filename | 400 | `bad_request` |
| File or request exceeds a limit | 413 | `too_large` |
| Extension or sniffed MIME outside the allow list | 415 | `type_rejected` |
| Storage or rename failure | 500 | `io_error` |

## Security model

- Every served local path is resolved through `os.Root`: `..`, absolute
  symlinks and symlinks escaping the root are refused by the standard library,
  not by string checks alone. Traversal-shaped paths are rejected rather than
  cleaned.
- Dotfiles are denied by default, in the handler and in directory listings.
- Upload filenames are server-generated; the client name is display-only.
- Extension and sniffed-MIME allow lists are both enforced when configured.
  A public `serve_prefix` refuses to start with both lists empty unless
  `allow_unsafe_serve` explicitly acknowledges the risk.
- Uploaded files served through `serve_prefix` are marked untrusted: responses
  carry `Content-Security-Policy: sandbox`, and everything except a small
  raster-image allow list is sent with `Content-Disposition: attachment`.
  An uploaded HTML/SVG document therefore cannot execute on the application's
  origin. This is defence in depth, not a substitute for serving user content
  from a separate origin.
- `upload` has **no built-in authentication**. `Start()` logs a warning; deploy
  it behind an auth middleware or gateway. Uploaded files are private unless
  `serve_prefix` explicitly exposes a read-only mount.
- The upload endpoint is subject to the global `body_limit`; upload limits are
  validated against it rather than silently raising a global DoS bound.

## Go API

```go
cfg := &srvHTTP.Config{Address: ":8080", BodyLimit: 16 << 20}
srv := srvHTTP.New(&server.Options{Name: "api"}, cfg)

staticHandler, err := srvHTTP.NewStatic(&fileserve.StaticConfig{
    Prefix: "/assets",
    Dir:    "./public/assets",
})
srv.Handle(staticHandler)

uploadHandler, err := srvHTTP.NewUpload(&fileserve.UploadConfig{
    Prefix: "/upload",
    Dir:    "./data/uploads",
}, cfg.BodyLimit)
srv.Handle(uploadHandler)
```

The same constructors exist on `server/fiber` and return that stack's
`Handler`. They accept an `fs.FS` (`StaticConfig.FS`) for `embed.FS` or a
caller-supplied filesystem. A handler created outside the server owns its
`*os.Root` and may call `Close()`; server-owned mounts stay open for the life
of the process because the router/app is reused across restarts.

## Observability

| Metric | Labels |
| --- | --- |
| `sicky_upload_files_total` | `server,result` |
| `sicky_upload_bytes_total` | `server,result` |
| `sicky_upload_duration_seconds` | `server` |

Static responses are covered by the normal server RED series; no per-file
labels are added. Static prefixes are skipped by tracing
(`TracerConfig.SkipPrefixes`, default `/static`, `/assets`, `/uploads`, matched
on a segment boundary). See [`metrics.md`](metrics.md).

## Known stack differences

- HTTP answers 405 through bunrouter's method-not-allowed handler (no custom
  body or headers); fiber answers it in the mount guard with plain text.
- fasthttp normalizes `..` before routing, so such a request reaches the app's
  404 instead of the mount; HTTP reaches the mount and is rejected there. Both
  answer 404 and neither can select a file.
- A directory-redirect body is generated by the framework; the status and
  `Location` are identical.
- Fiber parses the multipart form from its buffered body (bounded by
  `BodyLimit`); HTTP streams parts. The client-visible contract is the same.

## Operational checklist

- Raise `body_limit` before configuring larger upload limits; `Start()` refuses
  a mismatch instead of changing the global limit.
- Pre-create static directories (or expect `Start()` to fail). Upload
  directories are created when `create_dir` is true.
- Put the upload endpoint behind auth; there is no built-in token.
- Uploaded files are private until `serve_prefix` is set. When it is set,
  configure `allowed_extensions` or `allowed_mime_prefixes`; otherwise `Start()`
  fails unless `allow_unsafe_serve` is deliberately enabled.
- Mounts register once on the first `Start()`; changing static/upload
  configuration requires a process restart, not just a config reload.
- Files are re-stat'ed per request; replacing a file is visible immediately and
  no stale file-handle cache is kept.
