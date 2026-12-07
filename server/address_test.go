package server

import "testing"

func TestIsWildcardAddress(t *testing.T) {
	for _, addr := range []string{"", ":9980", "0.0.0.0:9980", "[::]:9980", "0.0.0.0", "::"} {
		if !IsWildcardAddress(addr) {
			t.Errorf("IsWildcardAddress(%q) = false, want true", addr)
		}
	}

	for _, addr := range []string{"127.0.0.1:9980", "192.0.2.10:9980", "[::1]:9980", "localhost:9980"} {
		if IsWildcardAddress(addr) {
			t.Errorf("IsWildcardAddress(%q) = true, want false", addr)
		}
	}
}
