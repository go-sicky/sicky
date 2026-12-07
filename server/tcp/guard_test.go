package tcp

import (
	"errors"
	"testing"

	"github.com/go-sicky/sicky/server"
)

func TestRequireProductionGuards(t *testing.T) {
	_, err := NewWithError(nil, &Config{
		Address:                 "127.0.0.1:0",
		RequireProductionGuards: true,
	})
	if !errors.Is(err, server.ErrInsecureProductionConfig) {
		t.Fatalf("missing guards = %v, want ErrInsecureProductionConfig", err)
	}

	if _, err := NewWithError(nil, &Config{
		Address:                 "127.0.0.1:0",
		RequireProductionGuards: true,
		ReadTimeout:             5,
		MaxSessions:             10,
	}); err != nil {
		t.Fatalf("complete guards: %v", err)
	}
}
