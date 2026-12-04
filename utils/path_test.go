package utils

import "testing"

func TestMatchPathPrefix(t *testing.T) {
	tests := []struct {
		path   string
		prefix string
		want   bool
	}{
		{"/assets", "/assets", true},
		{"/assets/a.txt", "/assets", true},
		{"/assets/deep/a.txt", "/assets", true},
		{"/assets2/a.txt", "/assets", false},
		{"/other/assets", "/assets", false},
		{"/", "/", true},
		{"/anything", "/", true},
		{"/assets", "", false},
	}

	for _, tc := range tests {
		if got := MatchPathPrefix(tc.path, tc.prefix); got != tc.want {
			t.Errorf("MatchPathPrefix(%q, %q) = %v, want %v", tc.path, tc.prefix, got, tc.want)
		}
	}
}

func TestMatchAnyPathPrefix(t *testing.T) {
	prefixes := []string{"/static", "/assets"}

	if !MatchAnyPathPrefix("/assets/a.js", prefixes) {
		t.Fatal("expected a match")
	}

	if MatchAnyPathPrefix("/api/ping", prefixes) {
		t.Fatal("unexpected match")
	}

	if MatchAnyPathPrefix("/assets", nil) {
		t.Fatal("nil prefixes must not match")
	}
}
