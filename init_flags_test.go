package sicky

import (
	"errors"
	"os"
	"testing"
)

func resetInitForTest(t *testing.T) {
	t.Helper()

	oldArgs := os.Args
	oldInitialized := initialized
	oldOptions := options

	t.Cleanup(func() {
		os.Args = oldArgs
		initialized = oldInitialized
		options = oldOptions
	})

	initialized = false
	options = nil
}

func TestInitUnknownFlagReturnsError(t *testing.T) {
	resetInitForTest(t)

	os.Args = []string{"sicky", "--definitely-not-a-flag"}

	err := Init(&Options{DisableConfig: true})
	if err == nil {
		t.Fatal("Init returned nil for an unknown flag")
	}

	if errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("unexpected ErrAlreadyInitialized: %v", err)
	}
}

func TestInitHelpReturnsSentinel(t *testing.T) {
	resetInitForTest(t)

	os.Args = []string{"sicky", "--help"}

	err := Init(&Options{DisableConfig: true})
	if !errors.Is(err, ErrHelpShown) {
		t.Fatalf("Init = %v, want ErrHelpShown", err)
	}
}
