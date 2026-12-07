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
 * @file schema.go
 * @package openapi
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package openapi

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// maxSchemaDepth bounds reflection on self-referential types. A schema nested
// deeper than this collapses to the empty schema instead of recursing forever.
const maxSchemaDepth = 12

const (
	schemaTypeKey = "type"
	schemaObject  = "object"
)

var (
	timeType       = reflect.TypeFor[time.Time]()
	uuidType       = reflect.TypeFor[uuid.UUID]()
	rawMessageType = reflect.TypeFor[json.RawMessage]()
)

// SchemaOf returns the JSON Schema (a draft 2020-12 subset) for v.
//
// v accepts three forms: a value, a pointer to a value, or a reflect.Type. A
// struct value and a pointer to that struct produce the same schema, so
// callers can pass either the type itself or a zero value of it:
//
//	SchemaOf(Widget{})
//	SchemaOf((*Widget)(nil))
//	SchemaOf(reflect.TypeOf(Widget{}))
//
// Struct fields are read with encoding/json's naming rules: exported fields
// use the name from their json tag, or the Go field name when the tag has no
// name; json:"-" is skipped and anonymous struct fields are inlined. A field
// is required when it has no omitempty option and is not a pointer. The
// package deliberately does not emit additionalProperties:false, so unknown
// keys remain valid.
func SchemaOf(v any) map[string]any {
	if v == nil {
		return map[string]any{}
	}

	typ, ok := v.(reflect.Type)
	if !ok {
		typ = reflect.TypeOf(v)
	}

	return schemaForType(typ, 0)
}

// schemaForType builds the schema for t. depth counts struct nesting only.
func schemaForType(t reflect.Type, depth int) map[string]any {
	if t == nil || depth > maxSchemaDepth {
		return map[string]any{}
	}

	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if t == nil || depth > maxSchemaDepth {
		return map[string]any{}
	}

	switch t {
	case timeType:
		return stringSchema("date-time")
	case uuidType:
		return stringSchema("uuid")
	case rawMessageType:
		// Raw JSON has no fixed shape; leave it unconstrained.
		return map[string]any{}
	}

	switch t.Kind() { //nolint:exhaustive // every unsupported kind degrades to the empty schema
	case reflect.Interface:
		return map[string]any{}
	case reflect.Struct:
		return structSchema(t, depth)
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return stringSchema("byte")
		}

		return map[string]any{
			schemaTypeKey: "array",
			"items":       schemaForType(t.Elem(), depth+1),
		}
	case reflect.Array:
		return map[string]any{
			schemaTypeKey: "array",
			"items":       schemaForType(t.Elem(), depth+1),
		}
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			// JSON object keys are strings; a non-string key cannot be
			// represented, so only the container type is advertised.
			return map[string]any{schemaTypeKey: schemaObject}
		}

		return map[string]any{
			schemaTypeKey:          schemaObject,
			"additionalProperties": schemaForType(t.Elem(), depth+1),
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{schemaTypeKey: "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{schemaTypeKey: "number"}
	case reflect.Bool:
		return map[string]any{schemaTypeKey: "boolean"}
	case reflect.String:
		return map[string]any{schemaTypeKey: "string"}
	default:
		return map[string]any{}
	}
}

// stringSchema returns a string schema with the optional format keyword.
func stringSchema(format string) map[string]any {
	schema := map[string]any{schemaTypeKey: "string"}
	if format != "" {
		schema["format"] = format
	}

	return schema
}

// structSchema builds an object schema, inlining embedded structs.
func structSchema(t reflect.Type, depth int) map[string]any {
	schema := map[string]any{schemaTypeKey: schemaObject}
	properties := make(map[string]any)
	required := make([]string, 0, t.NumField())

	for field := range t.Fields() {
		if field.PkgPath != "" && (!field.Anonymous || !isInlineStruct(field.Type)) {
			// Unexported fields are invisible to encoding/json, except that
			// an embedded struct of an unexported type still promotes its
			// own exported fields.
			continue
		}

		name, omitempty, skip := jsonField(&field)
		if skip {
			continue
		}

		fieldType := field.Type
		if field.Anonymous && name == "" && isInlineStruct(fieldType) {
			inner := schemaForType(derefType(fieldType), depth+1)
			if innerProperties, ok := inner["properties"].(map[string]any); ok {
				maps.Copy(properties, innerProperties)
			}

			if innerRequired, ok := inner["required"].([]string); ok {
				for _, key := range innerRequired {
					if !slices.Contains(required, key) {
						required = append(required, key)
					}
				}
			}

			continue
		}

		if name == "" {
			// encoding/json falls back to the Go field name when the tag
			// carries options but no name.
			name = field.Name
		}

		properties[name] = schemaForType(fieldType, depth+1)

		if !omitempty && fieldType.Kind() != reflect.Pointer && !slices.Contains(required, name) {
			required = append(required, name)
		}
	}

	if len(properties) > 0 {
		schema["properties"] = properties
	}

	if len(required) > 0 {
		schema["required"] = required
	}

	return schema
}

// jsonField extracts the effective JSON name and whether the field is
// optional. skip reports json:"-".
func jsonField(field *reflect.StructField) (name string, omitempty, skip bool) {
	tag, ok := field.Tag.Lookup("json")
	if !ok {
		return "", false, false
	}

	if tag == "-" {
		return "", false, true
	}

	name, options, _ := strings.Cut(tag, ",")

	return name, strings.Contains(options, "omitempty"), false
}

// isInlineStruct reports whether an anonymous field is promoted into its
// parent object by encoding/json.
func isInlineStruct(t reflect.Type) bool {
	t = derefType(t)

	return t.Kind() == reflect.Struct && t != timeType
}

// derefType removes every pointer layer from t.
func derefType(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
