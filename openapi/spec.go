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
 * @file spec.go
 * @package openapi
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package openapi

import "net/http"

const (
	// Version is the OpenAPI specification version emitted by this package.
	Version = "3.1.0"

	// jsonMediaType is the media type used for request and response bodies.
	jsonMediaType = "application/json"
)

// Document is an OpenAPI 3.1 document.
type Document struct {
	OpenAPI    string                `json:"openapi"`
	Info       Info                  `json:"info"`
	Paths      map[string]PathItem   `json:"paths"`
	Components Components            `json:"components,omitzero"`
	Security   []map[string][]string `json:"security,omitempty"`
	Tags       []Tag                 `json:"tags,omitempty"`
}

// Info describes the API metadata.
type Info struct {
	Title       string `json:"title"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

// Tag is a named group of operations.
type Tag struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// PathItem holds the operations available on one path. The zero fields are
// omitted, so a path only advertises the methods it actually serves.
type PathItem struct {
	Get     *Operation `json:"get,omitempty"`
	Post    *Operation `json:"post,omitempty"`
	Put     *Operation `json:"put,omitempty"`
	Patch   *Operation `json:"patch,omitempty"`
	Delete  *Operation `json:"delete,omitempty"`
	Head    *Operation `json:"head,omitempty"`
	Options *Operation `json:"options,omitempty"`
}

// set stores op for method and reports whether method is supported.
func (p *PathItem) set(method string, op *Operation) bool {
	switch method {
	case http.MethodGet:
		p.Get = op
	case http.MethodPost:
		p.Post = op
	case http.MethodPut:
		p.Put = op
	case http.MethodPatch:
		p.Patch = op
	case http.MethodDelete:
		p.Delete = op
	case http.MethodHead:
		p.Head = op
	case http.MethodOptions:
		p.Options = op
	default:
		return false
	}

	return true
}

// Operation is one method and path pair.
type Operation struct {
	// Method and Path are registration metadata. They drive Registry.Add and
	// are never emitted as part of the OpenAPI document.
	Method      string                `json:"-"`
	Path        string                `json:"-"`
	OperationID string                `json:"operationId,omitempty"`
	Summary     string                `json:"summary,omitempty"`
	Description string                `json:"description,omitempty"`
	Tags        []string              `json:"tags,omitempty"`
	Parameters  []Parameter           `json:"parameters,omitempty"`
	RequestBody *RequestBody          `json:"requestBody,omitempty"`
	Responses   map[string]Response   `json:"responses,omitempty"`
	Security    []map[string][]string `json:"security,omitempty"`
	Deprecated  bool                  `json:"deprecated,omitempty"`

	// RequestType is the Go value whose JSON schema Registry.Add derives when
	// RequestBody is nil. Pass a zero struct value or a pointer to one. It is
	// used only by ValidateBody and Add, never serialized.
	RequestType any `json:"-"`
}

// Parameter describes one operation parameter.
type Parameter struct {
	Name        string         `json:"name"`
	In          string         `json:"in"`
	Description string         `json:"description,omitempty"`
	Required    bool           `json:"required,omitempty"`
	Schema      map[string]any `json:"schema,omitempty"`
	Style       string         `json:"style,omitempty"`
}

// RequestBody describes an operation request body.
type RequestBody struct {
	Description string               `json:"description,omitempty"`
	Required    bool                 `json:"required,omitempty"`
	Content     map[string]MediaType `json:"content"`
}

// MediaType carries the schema for one media type.
type MediaType struct {
	Schema map[string]any `json:"schema,omitempty"`
}

// Response describes one operation response.
type Response struct {
	Description string               `json:"description"`
	Content     map[string]MediaType `json:"content,omitempty"`
}

// Components holds reusable document components.
type Components struct {
	Schemas         map[string]map[string]any `json:"schemas,omitempty"`
	SecuritySchemes map[string]SecurityScheme `json:"securitySchemes,omitempty"`
}

// SecurityScheme describes one authentication mechanism.
type SecurityScheme struct {
	Type         string `json:"type"`
	Scheme       string `json:"scheme,omitempty"`
	BearerFormat string `json:"bearerFormat,omitempty"`
	Name         string `json:"name,omitempty"`
	In           string `json:"in,omitempty"`
	Description  string `json:"description,omitempty"`
}

// BearerAuth returns an HTTP bearer security scheme.
func BearerAuth(description string) SecurityScheme {
	return SecurityScheme{
		Type:        "http",
		Scheme:      "bearer",
		Description: description,
	}
}

// APIKeyAuth returns an API key security scheme. in is the parameter
// location: header, query, or cookie.
func APIKeyAuth(name, in, description string) SecurityScheme {
	return SecurityScheme{
		Type:        "apiKey",
		Name:        name,
		In:          in,
		Description: description,
	}
}

// JSONResponse returns a response whose body schema is derived from v. It
// keeps operation literals short: the common case is a description and a Go
// type, not a hand-written media-type map.
func JSONResponse(description string, v any) Response {
	return Response{
		Description: description,
		Content: map[string]MediaType{
			jsonMediaType: {Schema: SchemaOf(v)},
		},
	}
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
