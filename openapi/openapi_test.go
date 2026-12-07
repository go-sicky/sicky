package openapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type schemaEmbedded struct {
	Code string `json:"code"`
	Hint string `json:"hint,omitempty"`
}

type schemaWidget struct {
	schemaEmbedded
	Name     string          `json:"name"`
	Count    int             `json:"count,omitempty"`
	Price    float64         `json:"price"`
	Active   bool            `json:"active"`
	Note     *string         `json:"note,omitempty"`
	Optional *string         `json:"optional"`
	Created  time.Time       `json:"created"`
	ID       uuid.UUID       `json:"id"`
	Blob     []byte          `json:"blob"`
	Tags     []string        `json:"tags"`
	Scores   map[string]int  `json:"scores"`
	Labels   map[int]string  `json:"labels"`
	Raw      json.RawMessage `json:"raw"`
	Ignored  string          `json:"-"`
	private  string
}

type schemaNode struct {
	Value string      `json:"value"`
	Next  *schemaNode `json:"next,omitempty"`
}

func TestSchemaOfStruct(t *testing.T) {
	// Keep the unexported field referenced so the test itself does not trip
	// the unused-field check; the schema must still skip it.
	_ = schemaWidget{private: "hidden"}

	schema := SchemaOf(schemaWidget{})
	if schema["type"] != "object" {
		t.Fatalf("type = %v, want object", schema["type"])
	}

	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties missing: %#v", schema)
	}

	wantProperties := map[string]map[string]any{
		"code":     {"type": "string"},
		"hint":     {"type": "string"},
		"name":     {"type": "string"},
		"count":    {"type": "integer"},
		"price":    {"type": "number"},
		"active":   {"type": "boolean"},
		"note":     {"type": "string"},
		"optional": {"type": "string"},
		"created":  {"type": "string", "format": "date-time"},
		"id":       {"type": "string", "format": "uuid"},
		"blob":     {"type": "string", "format": "byte"},
		"tags":     {"type": "array", "items": map[string]any{"type": "string"}},
		"scores":   {"type": "object", "additionalProperties": map[string]any{"type": "integer"}},
		"labels":   {"type": "object"},
		"raw":      {},
	}

	for name, want := range wantProperties {
		got, ok := properties[name].(map[string]any)
		if !ok {
			t.Errorf("property %q missing or not an object: %#v", name, properties[name])

			continue
		}

		if !reflect.DeepEqual(got, want) {
			t.Errorf("property %q = %#v, want %#v", name, got, want)
		}
	}

	for _, name := range []string{"Ignored", "ignored", "private"} {
		if _, ok := properties[name]; ok {
			t.Errorf("unexpected property %q", name)
		}
	}

	gotRequired, ok := schema["required"].([]string)
	if !ok {
		t.Fatalf("required missing: %#v", schema)
	}

	wantRequired := map[string]bool{
		"code":     true,
		"name":     true,
		"price":    true,
		"active":   true,
		"created":  true,
		"id":       true,
		"blob":     true,
		"tags":     true,
		"scores":   true,
		"labels":   true,
		"raw":      true,
		"hint":     false,
		"count":    false,
		"note":     false,
		"optional": false,
	}

	if len(gotRequired) != 11 {
		t.Fatalf("required = %v, want 11 entries", gotRequired)
	}

	for _, name := range gotRequired {
		if !wantRequired[name] {
			t.Errorf("unexpected required field %q", name)
		}
	}
}

func TestSchemaOfPointerAndTypeForms(t *testing.T) {
	fromValue := SchemaOf(schemaNode{})
	fromPointer := SchemaOf((*schemaNode)(nil))
	fromType := SchemaOf(reflect.TypeFor[schemaNode]())

	if !reflect.DeepEqual(fromValue, fromPointer) || !reflect.DeepEqual(fromValue, fromType) {
		t.Fatalf("forms disagree:\nvalue: %#v\npointer: %#v\ntype: %#v", fromValue, fromPointer, fromType)
	}
}

func TestSchemaOfPrimitives(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  map[string]any
	}{
		{name: "nil", value: nil, want: map[string]any{}},
		{name: "any", value: reflect.TypeFor[any](), want: map[string]any{}},
		{name: "string", value: "", want: map[string]any{"type": "string"}},
		{name: "int", value: 0, want: map[string]any{"type": "integer"}},
		{name: "float", value: 0.0, want: map[string]any{"type": "number"}},
		{name: "bool", value: false, want: map[string]any{"type": "boolean"}},
		{name: "func", value: func() {}, want: map[string]any{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SchemaOf(tc.value); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("SchemaOf = %#v, want %#v", got, tc.want)
			}
		})
	}
}

// TestSchemaOfRecursionStops pins the depth guard: a self-referential type
// must terminate at the fixed bound instead of recursing forever.
func TestSchemaOfRecursionStops(t *testing.T) {
	schema := SchemaOf(schemaNode{})

	depth := 0
	current := schema

	for {
		properties, ok := current["properties"].(map[string]any)
		if !ok {
			break
		}

		next, ok := properties["next"].(map[string]any)
		if !ok {
			break
		}

		current = next
		depth++

		if depth > maxSchemaDepth+2 {
			t.Fatalf("schema recursion exceeded the guard at depth %d", depth)
		}
	}

	if depth != maxSchemaDepth+1 {
		t.Fatalf("recursion depth = %d, want %d", depth, maxSchemaDepth+1)
	}

	if len(current) != 0 {
		t.Fatalf("leaf schema = %#v, want an empty schema", current)
	}
}

type validationWidget struct {
	Name  string `json:"name"`
	Count int    `json:"count,omitempty"`
}

func TestRegistryAddAndDocument(t *testing.T) {
	reg := NewRegistry()

	if err := reg.Add(Operation{
		Method:      http.MethodGet,
		Path:        "/widgets",
		OperationID: "listWidgets",
		Tags:        []string{"widgets"},
		Responses: map[string]Response{
			"200": {Description: "ok"},
		},
	}); err != nil {
		t.Fatalf("Add GET: %v", err)
	}

	if err := reg.Add(Operation{
		Method:      http.MethodPost,
		Path:        "/widgets",
		OperationID: "createWidget",
		Tags:        []string{"widgets", "write"},
		RequestType: validationWidget{},
		Responses: map[string]Response{
			"201": {Description: "created"},
		},
	}); err != nil {
		t.Fatalf("Add POST: %v", err)
	}

	reg.AddSecurityScheme("bearer", BearerAuth("access token"))

	doc := reg.Document(Info{Title: "Widgets", Version: "1.0.0"})
	if doc.OpenAPI != Version {
		t.Fatalf("OpenAPI = %q, want %q", doc.OpenAPI, Version)
	}

	item, ok := doc.Paths["/widgets"]
	if !ok {
		t.Fatalf("path /widgets missing from %#v", doc.Paths)
	}

	if item.Get == nil || item.Get.OperationID != "listWidgets" {
		t.Fatalf("GET operation = %#v", item.Get)
	}

	if item.Post == nil || item.Post.OperationID != "createWidget" {
		t.Fatalf("POST operation = %#v", item.Post)
	}

	if item.Post.RequestBody == nil || !item.Post.RequestBody.Required {
		t.Fatalf("derived request body = %#v", item.Post.RequestBody)
	}

	media, ok := item.Post.RequestBody.Content[jsonMediaType]
	if !ok {
		t.Fatalf("json media type missing: %#v", item.Post.RequestBody.Content)
	}

	properties, ok := media.Schema["properties"].(map[string]any)
	if !ok || properties["name"] == nil {
		t.Fatalf("derived schema = %#v", media.Schema)
	}

	if len(doc.Tags) != 2 || doc.Tags[0].Name != "widgets" || doc.Tags[1].Name != "write" {
		t.Fatalf("tags = %#v", doc.Tags)
	}

	scheme, ok := doc.Components.SecuritySchemes["bearer"]
	if !ok || scheme.Type != "http" || scheme.Scheme != "bearer" {
		t.Fatalf("security scheme = %#v", scheme)
	}
}

func TestRegistryRejectsInvalidAndDuplicate(t *testing.T) {
	reg := NewRegistry()

	invalid := []Operation{
		{Method: http.MethodTrace, Path: "/trace"},
		{Method: http.MethodGet, Path: "widgets"},
		{Method: http.MethodGet, Path: "/widgets?limit=1"},
	}

	for _, op := range invalid {
		if err := reg.Add(op); !errors.Is(err, ErrInvalidOperation) {
			t.Errorf("Add(%q, %q) = %v, want ErrInvalidOperation", op.Method, op.Path, err)
		}
	}

	if err := reg.Add(Operation{Method: http.MethodGet, Path: "/widgets"}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	err := reg.Add(Operation{Method: "get", Path: "/widgets"})
	if !errors.Is(err, ErrDuplicateOperation) {
		t.Fatalf("duplicate Add = %v, want ErrDuplicateOperation", err)
	}
}

func TestRegistryHandler(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Add(Operation{Method: http.MethodGet, Path: "/widgets"}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	handler := reg.Handler(Info{Title: "Widgets", Version: "1.0.0"})

	get := httptest.NewRecorder()
	handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/openapi.json", http.NoBody))

	if get.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", get.Code)
	}

	if got := get.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}

	var document map[string]any
	if err := json.Unmarshal(get.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode document: %v", err)
	}

	if document["openapi"] != Version {
		t.Fatalf("openapi = %v, want %s", document["openapi"], Version)
	}

	head := httptest.NewRecorder()
	handler.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/openapi.json", http.NoBody))

	if head.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", head.Code)
	}

	if head.Body.Len() != 0 {
		t.Fatalf("HEAD body = %q, want empty", head.Body.String())
	}

	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/openapi.json", http.NoBody))

	if post.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", post.Code)
	}

	if post.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", post.Header().Get("Allow"))
	}
}

func TestRegistryYAML(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Add(Operation{
		Method:      http.MethodGet,
		Path:        "/widgets",
		OperationID: "listWidgets",
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	payload, err := reg.YAML(Info{Title: "Widgets", Version: "1.0.0"})
	if err != nil {
		t.Fatalf("YAML: %v", err)
	}

	text := string(payload)
	if !strings.Contains(text, "openapi: 3.1.0") {
		t.Fatalf("YAML missing version:\n%s", text)
	}

	if !strings.Contains(text, "operationId: listWidgets") {
		t.Fatalf("YAML missing operation:\n%s", text)
	}
}

func TestValidateBody(t *testing.T) {
	op := &Operation{
		RequestBody: &RequestBody{
			Required: true,
			Content: map[string]MediaType{
				jsonMediaType: {Schema: map[string]any{
					"type":     "object",
					"required": []string{"name"},
				}},
			},
		},
		RequestType: validationWidget{},
	}

	if _, err := ValidateBody(nil, []byte(`{}`)); err != nil {
		t.Fatalf("nil operation = %v, want nil", err)
	}

	if _, err := ValidateBody(&Operation{}, []byte(`{}`)); err != nil {
		t.Fatalf("operation without body = %v, want nil", err)
	}

	_, err := ValidateBody(op, []byte(`{"count":1}`))
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "name") {
		t.Fatalf("missing required = %v, want ErrValidation naming name", err)
	}

	decoded, err := ValidateBody(op, []byte(`{"name":"gadget","count":2,"extra":true}`))
	if err != nil {
		t.Fatalf("valid body = %v", err)
	}

	widget, ok := decoded.(*validationWidget)
	if !ok {
		t.Fatalf("decoded type = %T, want *validationWidget", decoded)
	}

	if widget.Name != "gadget" || widget.Count != 2 {
		t.Fatalf("decoded = %#v", widget)
	}

	if _, err := ValidateBody(op, []byte(`{`)); !errors.Is(err, ErrValidation) {
		t.Fatalf("invalid json = %v, want ErrValidation", err)
	}

	if _, err := ValidateBody(op, nil); !errors.Is(err, ErrValidation) {
		t.Fatalf("empty required body = %v, want ErrValidation", err)
	}

	optional := &Operation{RequestBody: &RequestBody{Content: map[string]MediaType{}}}
	if value, err := ValidateBody(optional, nil); value != nil || err != nil {
		t.Fatalf("empty optional body = (%v, %v), want (nil, nil)", value, err)
	}

	pointerType := &Operation{
		RequestBody: op.RequestBody,
		RequestType: &validationWidget{},
	}

	decoded, err = ValidateBody(pointerType, []byte(`{"name":"pointer"}`))
	if err != nil {
		t.Fatalf("pointer request type = %v", err)
	}

	if widget, ok := decoded.(*validationWidget); !ok || widget.Name != "pointer" {
		t.Fatalf("pointer request type decoded = %#v", decoded)
	}
}

func TestDefaultRegistry(t *testing.T) {
	t.Cleanup(Reset)
	Reset()

	if err := Register(Operation{Method: http.MethodGet, Path: "/healthz"}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	if op, ok := Default().Lookup(http.MethodGet, "/healthz"); !ok || op.Path != "/healthz" {
		t.Fatalf("Lookup = %#v, %v", op, ok)
	}

	Reset()

	if _, ok := Default().Lookup(http.MethodGet, "/healthz"); ok {
		t.Fatal("Reset did not clear the default registry")
	}
}

func TestExportFile(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Add(Operation{Method: http.MethodGet, Path: "/widgets"}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	dir := t.TempDir()
	info := Info{Title: "Widgets", Version: "1.0.0"}

	jsonPath := filepath.Join(dir, "openapi.json")
	if err := reg.ExportFile(jsonPath, info); err != nil {
		t.Fatalf("ExportFile json: %v", err)
	}

	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("read json: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("exported json does not parse: %v", err)
	}

	if doc["openapi"] != Version {
		t.Fatalf("exported version = %v, want %s", doc["openapi"], Version)
	}

	yamlPath := filepath.Join(dir, "openapi.yaml")
	if err := reg.ExportFile(yamlPath, info); err != nil {
		t.Fatalf("ExportFile yaml: %v", err)
	}

	raw, err = os.ReadFile(yamlPath)
	if err != nil {
		t.Fatalf("read yaml: %v", err)
	}

	if !strings.Contains(string(raw), "openapi: "+Version) {
		t.Fatalf("exported yaml missing version:\n%s", raw)
	}
}

func TestDocumentUsesOpenAPIPathTemplating(t *testing.T) {
	reg := NewRegistry()
	for _, path := range []string{"/widgets/:id", "/files/*path"} {
		if err := reg.Add(Operation{Method: http.MethodGet, Path: path}); err != nil {
			t.Fatalf("Add %s: %v", path, err)
		}
	}

	doc := reg.Document(Info{Title: "t", Version: "1"})

	for _, want := range []string{"/widgets/{id}", "/files/{path}"} {
		if _, ok := doc.Paths[want]; !ok {
			t.Fatalf("document paths missing %q: %#v", want, doc.Paths)
		}
	}

	for _, raw := range []string{"/widgets/:id", "/files/*path"} {
		if _, ok := doc.Paths[raw]; ok {
			t.Fatalf("document leaked the router pattern %q", raw)
		}
	}
}

func TestAddRejectsEquivalentTemplating(t *testing.T) {
	reg := NewRegistry()

	if err := reg.Add(Operation{Method: http.MethodGet, Path: "/widgets/:id"}); err != nil {
		t.Fatalf("Add router pattern: %v", err)
	}

	err := reg.Add(Operation{Method: http.MethodGet, Path: "/widgets/{id}"})
	if !errors.Is(err, ErrDuplicateOperation) {
		t.Fatalf("Add equivalent templating = %v, want ErrDuplicateOperation", err)
	}
}
