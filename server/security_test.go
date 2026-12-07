package server

import (
	"strings"
	"testing"
)

func TestSecurityHeadersEnsureDefaults(t *testing.T) {
	c := (&SecurityHeadersConfig{}).Ensure()

	if c.HSTSMaxAge != DefaultHSTSMaxAge {
		t.Fatalf("HSTSMaxAge = %d, want %d", c.HSTSMaxAge, DefaultHSTSMaxAge)
	}

	if c.FrameOptions != DefaultFrameOptions {
		t.Fatalf("FrameOptions = %q, want %q", c.FrameOptions, DefaultFrameOptions)
	}

	if c.ReferrerPolicy != DefaultReferrerPolicy {
		t.Fatalf("ReferrerPolicy = %q, want %q", c.ReferrerPolicy, DefaultReferrerPolicy)
	}
}

func TestSecurityHeadersValidate(t *testing.T) {
	if err := (&SecurityHeadersConfig{}).Validate(); err != nil {
		t.Fatalf("empty config: %v", err)
	}

	for _, cfg := range []*SecurityHeadersConfig{
		{HSTSMaxAge: -2},
		{FrameOptions: "DENY\r\nX-Evil: 1"},
		{ContentSecurityPolicy: strings.Repeat("x", maxSecurityHeaderValue+1)},
	} {
		if err := cfg.Validate(); err == nil {
			t.Fatalf("config %+v must be rejected", cfg)
		}
	}
}
