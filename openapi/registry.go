/*
 * The MIT License (MIT)
 *
 * Copyright (c) 2024 HereweTech Co.LTD
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of
 * this software and associated documentation files (the "Software"), to deal in
 * the Software without restriction, including without limitation the rights to
 * use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of
 * the Software, and to permit persons to whom the Software is furnished to do so,
 * subject to the following conditions:
 *
 * The above copyright notice and this permission notice shall be included in all
 * copies or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS
 * FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR
 * COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER
 * IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN
 * CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
 */

/**
 * @file registry.go
 * @package openapi
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package openapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"
)

var (
	// ErrDuplicateOperation is returned when a method and path pair is
	// registered more than once.
	ErrDuplicateOperation = errors.New("openapi: duplicate operation")

	// ErrInvalidOperation is returned when an operation has an unsupported
	// method or a path that is not absolute.
	ErrInvalidOperation = errors.New("openapi: invalid operation")
)

// registryEntry keeps the routing keys next to the operation they address.
type registryEntry struct {
	method string
	path   string
	op     Operation
}

// Registry collects operations and security schemes in registration order.
// It is safe for concurrent use.
type Registry struct {
	mu      sync.RWMutex
	entries []registryEntry
	schemes map[string]SecurityScheme
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{
		schemes: make(map[string]SecurityScheme),
	}
}

// Add registers one operation. Method is normalized to upper case and must be
// one of GET, POST, PUT, PATCH, DELETE, HEAD, or OPTIONS. Path must start with
// "/" and must not carry a query string or fragment.
//
// When RequestBody is nil and RequestType is set, Add derives a required
// application/json request body from the Go type, so the common case needs
// only the type and no hand-written schema.
func (r *Registry) Add(op Operation) error { //nolint:gocritic // callers build operations inline; by-value keeps the stored copy immutable
	if r == nil {
		return ErrInvalidOperation
	}

	method := strings.ToUpper(strings.TrimSpace(op.Method))
	if !validMethod(method) {
		return fmt.Errorf("%w: unsupported method %q", ErrInvalidOperation, op.Method)
	}

	if !strings.HasPrefix(op.Path, "/") {
		return fmt.Errorf("%w: path %q must start with /", ErrInvalidOperation, op.Path)
	}

	if strings.ContainsAny(op.Path, "?#") {
		return fmt.Errorf("%w: path %q must not contain a query string or fragment", ErrInvalidOperation, op.Path)
	}

	op.Method = method

	if op.RequestBody == nil && op.RequestType != nil {
		op.RequestBody = &RequestBody{
			Required: true,
			Content: map[string]MediaType{
				jsonMediaType: {Schema: SchemaOf(op.RequestType)},
			},
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Compare the OpenAPI spelling too: "/widgets/:id" and "/widgets/{id}"
	// describe the same document path, and registering both would silently
	// merge two operations into one PathItem.
	documentPath := toOpenAPIPath(op.Path)

	for i := range r.entries {
		entry := &r.entries[i]
		if entry.method == method && toOpenAPIPath(entry.path) == documentPath {
			return fmt.Errorf("%w: %s %s", ErrDuplicateOperation, method, op.Path)
		}
	}

	r.entries = append(r.entries, registryEntry{method: method, path: op.Path, op: op})

	return nil
}

// Lookup returns a copy of the operation registered for method and path. The
// method is normalized before comparison, so callers may pass the raw request
// method.
func (r *Registry) Lookup(method, path string) (*Operation, bool) {
	if r == nil {
		return nil, false
	}

	method = strings.ToUpper(strings.TrimSpace(method))

	r.mu.RLock()
	defer r.mu.RUnlock()

	for i := range r.entries {
		entry := &r.entries[i]
		if entry.method == method && entry.path == path {
			op := entry.op

			return &op, true
		}
	}

	return nil, false
}

// Document builds a document snapshot from the registered operations. The
// returned operations are value copies, so replacing a registry entry later
// does not mutate a document already handed to a caller. Nested maps are
// shared with the registry and must be treated as read-only.
func (r *Registry) Document(info Info) *Document {
	doc := &Document{
		OpenAPI: Version,
		Info:    info,
		Paths:   make(map[string]PathItem),
	}

	if r == nil {
		return doc
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	seenTags := make(map[string]struct{})
	for i := range r.entries {
		entry := &r.entries[i]
		op := entry.op
		// The registry stores the server's own pattern so Lookup can match a
		// request; OpenAPI requires "{param}" templating in the document.
		path := toOpenAPIPath(entry.path)
		item := doc.Paths[path]

		if !item.set(entry.method, &op) {
			// Add rejects unknown methods, so this only guards entries that
			// bypassed Add through a future code path.
			continue
		}

		doc.Paths[path] = item

		for _, tag := range op.Tags {
			if tag == "" {
				continue
			}

			if _, ok := seenTags[tag]; ok {
				continue
			}

			seenTags[tag] = struct{}{}
			doc.Tags = append(doc.Tags, Tag{Name: tag})
		}
	}

	if len(r.schemes) > 0 {
		doc.Components.SecuritySchemes = make(map[string]SecurityScheme, len(r.schemes))
		maps.Copy(doc.Components.SecuritySchemes, r.schemes)
	}

	return doc
}

// AddSecurityScheme registers a reusable security scheme. An empty name is
// ignored because the document could not reference it.
func (r *Registry) AddSecurityScheme(name string, scheme SecurityScheme) { //nolint:gocritic // public API; schemes are built inline
	if r == nil || name == "" {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.schemes == nil {
		r.schemes = make(map[string]SecurityScheme)
	}

	r.schemes[name] = scheme
}

// Handler serves the document as JSON. Only GET and HEAD are accepted; every
// other method receives 405 with an Allow header.
func (r *Registry) Handler(info Info) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

			return
		}

		payload, err := json.Marshal(r.Document(info))
		if err != nil {
			http.Error(w, "internal server error", http.StatusInternalServerError)

			return
		}

		w.Header().Set("Content-Type", jsonMediaType)
		w.WriteHeader(http.StatusOK)

		if req.Method == http.MethodHead {
			return
		}

		_, _ = w.Write(payload)
	})
}

// YAML renders the document as YAML. It marshals the JSON document first so
// the YAML keys use the same lower-camel names as the wire format.
func (r *Registry) YAML(info Info) ([]byte, error) {
	payload, err := json.Marshal(r.Document(info))
	if err != nil {
		return nil, err
	}

	var generic map[string]any
	if err := json.Unmarshal(payload, &generic); err != nil {
		return nil, err
	}

	return yaml.Marshal(generic)
}

// ExportFile writes the document to path. A .yaml or .yml extension writes
// YAML; anything else writes indented JSON. It exists so a build step can
// publish the document (for example `go run ./cmd/export-openapi`) without a
// running server.
func (r *Registry) ExportFile(path string, info Info) error {
	var (
		payload []byte
		err     error
	)

	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		payload, err = r.YAML(info)
	default:
		payload, err = json.MarshalIndent(r.Document(info), "", "  ")
		if err == nil {
			payload = append(payload, '\n')
		}
	}

	if err != nil {
		return err
	}

	// The document describes the public API and is meant to be published.
	return os.WriteFile(path, payload, 0o644) //nolint:gosec // public artifact by design
}

// toOpenAPIPath converts a router pattern to OpenAPI path templating.
// bunrouter uses ":id" and "*rest"; OpenAPI uses "{id}" and has no wildcard,
// so a catch-all is documented as a path parameter.
func toOpenAPIPath(path string) string {
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if len(segment) > 1 && (segment[0] == ':' || segment[0] == '*') {
			segments[i] = "{" + segment[1:] + "}"
		}
	}

	return strings.Join(segments, "/")
}

// validMethod reports whether method is one OpenAPI path-item method.
func validMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

var (
	defaultMu       sync.RWMutex
	defaultRegistry = NewRegistry()
)

// Default returns the package-level registry used by Register and the server
// adapters.
func Default() *Registry {
	defaultMu.RLock()
	defer defaultMu.RUnlock()

	return defaultRegistry
}

// Register adds an operation to the package-level registry.
func Register(op Operation) error { //nolint:gocritic // public API mirrors Registry.Add; operations are built inline
	return Default().Add(op)
}

// AddSecurityScheme registers a security scheme on the package-level
// registry.
func AddSecurityScheme(name string, scheme SecurityScheme) { //nolint:gocritic // public API; schemes are built inline
	Default().AddSecurityScheme(name, scheme)
}

// Reset replaces the package-level registry with an empty one. It exists for
// tests; production code registers once during startup.
func Reset() {
	defaultMu.Lock()
	defer defaultMu.Unlock()

	defaultRegistry = NewRegistry()
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
