# OpenAPI (code-first)

`openapi` builds an OpenAPI 3.1 document from Go route definitions. It is
transport-free: the package only produces the document and validates request
bodies, and two thin adapters mount the validation in front of handlers.

There is no Swagger UI, no annotation parser, and no runtime route discovery.
You register the operation once at startup and the registry owns the document
from then on.

## Registering operations

```go
package main

import (
    "net/http"

    "github.com/go-sicky/sicky/openapi"
)

type Widget struct {
    Name  string `json:"name"`
    Count int    `json:"count,omitempty"`
}

func register(srv *httpServer) error {
    if err := openapi.Register(openapi.Operation{
        Method:      http.MethodGet,
        Path:        "/widgets",
        OperationID: "listWidgets",
        Summary:     "List widgets",
        Tags:        []string{"widgets"},
        Responses: map[string]openapi.Response{
            "200": {Description: "widget list"},
        },
    }); err != nil {
        return err
    }

    return openapi.Register(openapi.Operation{
        Method:      http.MethodPost,
        Path:        "/widgets",
        OperationID: "createWidget",
        Tags:        []string{"widgets", "write"},
        RequestType: Widget{}, // schema derived from the Go type
        Responses: map[string]openapi.Response{
            "201": {Description: "created"},
        },
    })
}
```

`Method` and `Path` are registration metadata and never appear in the emitted
document. Methods are case-insensitive and normalized to upper case; supported
values are `GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD` and `OPTIONS`.
Paths must start with `/` and must not carry a query string or fragment.
Registering the same method and path twice returns `openapi.ErrDuplicateOperation`;
an unsupported method or malformed path returns `openapi.ErrInvalidOperation`.

A registry can be created directly with `openapi.NewRegistry()` for tests or
for services that do not want the package singleton. `Default()` returns the
singleton used by `Register`, `AddSecurityScheme` and the server adapters.

### Security schemes

```go
openapi.AddSecurityScheme("bearer", openapi.BearerAuth("access token"))
openapi.AddSecurityScheme("apiKey", openapi.APIKeyAuth("X-API-Key", "header", "tenant key"))
```

Reference a scheme from an operation with
`Security: []map[string][]string{{"bearer": {}}}`. The schemes are copied into
`components.securitySchemes` when the document is built.

### Serving the document

`Registry.Handler(info)` serves JSON and accepts only `GET` and `HEAD` (405
otherwise). `Registry.YAML(info)` renders the same document for a file or CLI
command:

```go
payload, err := openapi.Default().YAML(openapi.Info{
    Title:   "Widgets",
    Version: "1.0.0",
})
```

`Registry.ExportFile(path, info)` writes the document for a build step: a
`.yaml`/`.yml` extension selects YAML, anything else writes indented JSON.

```go
if err := openapi.Default().ExportFile("openapi.json", info); err != nil {
    log.Fatal(err)
}
```

There is no `sicky openapi` CLI command. The registry lives in the running
application, so a separate process cannot reconstruct it; call `ExportFile`
from a small command in the project (or serve it from the manager) instead.

The manager can serve the singleton registry directly: set
`manager.enable_openapi` to `true` and the document is available at
`manager.openapi_path` (default `/openapi.json`). The endpoint is public, like
`/version`; it is not a Swagger UI, only the JSON document. The validators
below do not mount the document themselves.

## Schema rules

`SchemaOf(v)` accepts a value, a pointer, or a `reflect.Type` and produces a
JSON Schema draft 2020-12 subset:

- `time.Time` becomes `{"type":"string","format":"date-time"}`.
- `uuid.UUID` becomes `{"type":"string","format":"uuid"}`.
- `[]byte` becomes `{"type":"string","format":"byte"}`; `json.RawMessage` is
  unconstrained (`{}`).
- Struct fields use `encoding/json` naming: the `json` tag name, or the Go
  field name when the tag has no name. `json:"-"` is skipped and anonymous
  struct fields are inlined.
- A field is **required** when it has no `omitempty` option and is not a
  pointer. Pointer fields are optional regardless of `omitempty`.
- Slices and arrays become arrays, string-keyed maps become objects with
  `additionalProperties`, and non-string-keyed maps degrade to a bare object.
- `additionalProperties:false` is deliberately not emitted, so unknown keys
  stay legal.
- Self-referential types are bounded to a nesting depth of 12; deeper schemas
  collapse to `{}` instead of recursing forever.

`RequestType` is used twice: `Registry.Add` derives a required
`application/json` request body from it when `RequestBody` is nil, and
`ValidateBody` decodes the body into a fresh instance of that type.

## Validation

`openapi.ValidateBody(op, body)` checks a request body before the handler
runs:

- A missing required body fails with `openapi.ErrValidation`.
- Invalid JSON fails with `openapi.ErrValidation`.
- The schema's top-level `required` keys are checked against the decoded
  object **before** the typed decode, so a missing field is reported even
  when the Go struct would accept the zero value.
- When `RequestType` is set, the body is decoded into a fresh `*T`; unknown
  fields are accepted, matching `encoding/json`.

The error wraps `ErrValidation` and carries the missing key or decode reason.
That detail is for logs only — neither adapter echoes it to the client.

## Mounting the adapters

The validators resolve an operation by the registered route pattern and the
request method, so registry paths must use the server's own pattern syntax
(`/widgets/:id`). The document converts those segments to OpenAPI templating
(`/widgets/{id}`); a bunrouter catch-all (`*path`) is documented as a path
parameter (`{path}`), because OpenAPI has no wildcard syntax.

### net/http (bunrouter)

```go
import openapihttp "github.com/go-sicky/sicky/server/http"

srv.Use(openapihttp.NewOpenAPIValidator(openapi.Default()))
```

Call `Use` before `Start`. The middleware reads the body through a 4 MiB cap
only for operations with a request body, restores the bytes for the handler,
and answers 400 with `{"error":"invalid request body"}` on a validation
failure. An oversized body answers 413. Unregistered routes and operations
without a request body pass through untouched.

### Fiber

```go
import openapifiber "github.com/go-sicky/sicky/server/fiber"

app.Use(openapifiber.NewOpenAPIValidator(openapi.Default()))
```

Call `Use` before `Handle`: fiber matches routes in registration order, so a
validator mounted later would be shadowed. Fiber has already buffered the body,
so the adapter reads `c.Body()` directly. Failures answer 400 with the same
generic JSON body.

## Notes

- The document is a snapshot: `Registry.Document` copies the operations, while
  nested maps remain shared and must be treated as read-only.
- `Registry.Reset()` exists for tests. Production code registers once during
  startup.
- The package adds no module dependency; YAML output uses the repository's
  existing `go.yaml.in/yaml/v3` dependency.
