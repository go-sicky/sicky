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
 * @file validate.go
 * @package openapi
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package openapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
)

// ErrValidation is returned when a request body fails OpenAPI validation.
// Callers should not forward the wrapped detail to clients.
var ErrValidation = errors.New("openapi: request validation failed")

// ValidateBody checks body against op's request body and returns the decoded
// request value.
//
// A nil operation or an operation without a request body passes through and
// returns (nil, nil). A required request body must be non-empty. The schema's
// top-level required keys are checked before the typed decode so a missing
// field is reported even when the Go struct would accept its zero value.
//
// When op.RequestType is set, the body is decoded into a fresh instance of
// that type and returned as a pointer; unknown fields are accepted, matching
// encoding/json's default behavior. An empty body with no required request
// body returns (nil, nil).
func ValidateBody(op *Operation, body []byte) (any, error) {
	if op == nil || op.RequestBody == nil {
		return nil, nil //nolint:nilnil // no request body is a valid passthrough
	}

	if len(bytes.TrimSpace(body)) == 0 {
		if op.RequestBody.Required {
			return nil, fmt.Errorf("%w: request body is required", ErrValidation)
		}

		return nil, nil //nolint:nilnil // an optional body may be absent
	}

	if !json.Valid(body) {
		return nil, fmt.Errorf("%w: malformed json body", ErrValidation)
	}

	required := requiredKeys(op.RequestBody.Content[jsonMediaType].Schema)
	if len(required) > 0 {
		var object map[string]any
		if err := json.Unmarshal(body, &object); err != nil {
			return nil, fmt.Errorf("%w: request body must be a json object", ErrValidation)
		}

		for _, key := range required {
			if _, ok := object[key]; !ok {
				return nil, fmt.Errorf("%w: missing required field %q", ErrValidation, key)
			}
		}
	}

	if op.RequestType == nil {
		return nil, nil //nolint:nilnil // validation-only operation, no typed target
	}

	typ := reflect.TypeOf(op.RequestType)
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}

	target := reflect.New(typ)
	if err := json.Unmarshal(body, target.Interface()); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrValidation, err)
	}

	return target.Interface(), nil
}

// requiredKeys reads the top-level required keyword. SchemaOf emits []string,
// while a document decoded from JSON carries []any.
func requiredKeys(schema map[string]any) []string {
	raw, ok := schema["required"]
	if !ok {
		return nil
	}

	switch keys := raw.(type) {
	case []string:
		return keys
	case []any:
		result := make([]string, 0, len(keys))

		for _, item := range keys {
			if key, ok := item.(string); ok {
				result = append(result, key)
			}
		}

		return result
	default:
		return nil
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
