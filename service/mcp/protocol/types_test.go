package protocol

import (
	"encoding/json"
	"errors"
	"testing"
)

// TestNewResponseMarshalsOrErrors: a result json.Marshal rejects used to be
// discarded, producing a response with neither result nor error. JSON-RPC
// forbids that shape and the client waits on an id it can never resolve.
func TestNewResponseMarshalsOrErrors(t *testing.T) {
	id := &RequestID{value: "7"}

	resp := NewResponse(id, map[string]any{"ok": true})
	if resp.Error != nil || len(resp.Result) == 0 {
		t.Fatalf("marshalable result = %+v, want a result", resp)
	}

	// A func value is not representable in JSON.
	resp = NewResponse(id, map[string]any{"f": func() {}})
	if resp.Error == nil {
		t.Fatalf("unmarshalable result = %+v, want an internal error", resp)
	}

	if resp.Error.Code != ErrCodeInternalError {
		t.Fatalf("error code = %d, want %d", resp.Error.Code, ErrCodeInternalError)
	}

	if len(resp.Result) != 0 {
		t.Fatalf("error response must not carry a result, got %s", resp.Result)
	}

	// The response must still be valid JSON-RPC on the wire.
	if _, err := json.Marshal(resp); err != nil {
		t.Fatalf("marshal response: %v", err)
	}
}

// TestNewErrorResponseShape pins the wire contract the client parses.
func TestNewErrorResponseShape(t *testing.T) {
	resp := NewErrorResponse(nil, ErrCodeParseError, ErrParseError.Error())

	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if string(decoded["jsonrpc"]) != `"2.0"` {
		t.Fatalf("jsonrpc = %s, want 2.0", decoded["jsonrpc"])
	}

	if _, ok := decoded["error"]; !ok {
		t.Fatalf("response %s carries no error", raw)
	}

	if _, ok := decoded["id"]; ok {
		t.Fatalf("nil id must be omitted, got %s", raw)
	}
}

// TestNewErrorResponseWithData preserves the optional data payload.
func TestNewErrorResponseWithData(t *testing.T) {
	resp := NewErrorResponseWithData(nil, ErrCodeInvalidParams, ErrInvalidParams.Error(), errors.New("detail"))

	if resp.Error == nil || resp.Error.Data == nil {
		t.Fatalf("response = %+v, want error data", resp)
	}
}
