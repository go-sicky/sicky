package http

import (
	"errors"
	"testing"
	"time"
)

func TestConfigEnsureDefaults(t *testing.T) {
	c := (&Config{}).Ensure()

	if c.Timeout != DefaultTimeout {
		t.Fatalf("Timeout = %v, want %v", c.Timeout, DefaultTimeout)
	}

	if c.DialTimeout != DefaultDialTimeout {
		t.Fatalf("DialTimeout = %v, want %v", c.DialTimeout, DefaultDialTimeout)
	}

	if c.IdleConnTimeout != DefaultIdleConnTimeout {
		t.Fatalf("IdleConnTimeout = %v, want %v", c.IdleConnTimeout, DefaultIdleConnTimeout)
	}

	if c.MaxIdleConns != DefaultMaxIdleConns || c.MaxIdleConnsPerHost != DefaultMaxIdleConnsPerHost {
		t.Fatalf("idle pool defaults = %d/%d", c.MaxIdleConns, c.MaxIdleConnsPerHost)
	}
}

func TestConfigEnsureReadsBareSeconds(t *testing.T) {
	c := (&Config{Timeout: 10, DialTimeout: 5}).Ensure()

	if c.Timeout != 10*time.Second {
		t.Fatalf("Timeout = %v, want 10s", c.Timeout)
	}

	if c.DialTimeout != 5*time.Second {
		t.Fatalf("DialTimeout = %v, want 5s", c.DialTimeout)
	}
}

func TestConfigRejectsHalfTLS(t *testing.T) {
	c := (&Config{TLSCertPEM: "cert"}).Ensure()

	if err := c.Validate(); !errors.Is(err, ErrIncompleteTLSConfig) {
		t.Fatalf("Validate = %v, want ErrIncompleteTLSConfig", err)
	}
}
