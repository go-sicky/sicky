package cli

import (
	"strings"
	"testing"
)

func TestMetaHandlerExposesTools(t *testing.T) {
	h := newMetaHandler()

	tools := h.Tools()
	if len(tools) < 4 {
		t.Fatalf("tools = %d, want at least 4", len(tools))
	}

	names := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if tool.Name == "" {
			t.Fatal("tool name must not be empty")
		}

		if names[tool.Name] {
			t.Fatalf("duplicate tool %q", tool.Name)
		}

		names[tool.Name] = true
	}

	for _, want := range []string{"sicky_version", "sicky_info", "sicky_doctor", "sicky_config_validate"} {
		if !names[want] {
			t.Errorf("missing tool %q", want)
		}
	}
}

func TestMetaHandlerCallVersion(t *testing.T) {
	h := newMetaHandler()

	res, err := h.CallTool("sicky_version", nil)
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}

	if len(res.Content) != 1 || res.Content[0].Type != "text" {
		t.Fatalf("content = %+v", res.Content)
	}

	if !strings.Contains(res.Content[0].Text, "version") {
		t.Fatalf("version payload = %q", res.Content[0].Text)
	}
}

func TestMetaHandlerRejectsUnknownTool(t *testing.T) {
	h := newMetaHandler()

	if _, err := h.CallTool("does-not-exist", nil); err == nil {
		t.Fatal("unknown tool must return an error")
	}
}
