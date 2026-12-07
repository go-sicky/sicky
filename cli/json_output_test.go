/**
 * @file json_output_test.go
 * @package cli
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// captureStdout runs fn with os.Stdout replaced by a pipe and returns
// everything it wrote along with its exit code. The commands print through
// fmt, which resolves os.Stdout at call time, so the swap is sufficient.
func captureStdout(t *testing.T, fn func() int) (out string, code int) {
	t.Helper()

	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}

	// Restored by defer as well, so a failing command cannot leave later
	// tests writing into a closed pipe.
	defer func() { os.Stdout = old }()

	os.Stdout = w

	code = fn()

	if err := w.Close(); err != nil {
		t.Fatalf("close stdout pipe: %v", err)
	}

	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}

	_ = r.Close()

	return string(data), code
}

// doctorJSONReport mirrors the documented `sicky doctor --json` shape.
type doctorJSONReport struct {
	OK     bool `json:"ok"`
	Checks []struct {
		Name   string `json:"name"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	} `json:"checks"`
}

func TestDoctorJSON(t *testing.T) {
	out, code := captureStdout(t, func() int {
		return doctorRun([]string{"--json"})
	})

	var report doctorJSONReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("doctor --json output is not valid JSON: %v\noutput: %q", err, out)
	}

	if len(report.Checks) == 0 {
		t.Fatalf("doctor --json reported no checks: %q", out)
	}

	seen := make(map[string]bool, len(report.Checks))
	allOK := true
	for _, c := range report.Checks {
		if c.Name == "" {
			t.Errorf("doctor check with empty name: %+v", c)
		}

		seen[c.Name] = true
		if !c.OK {
			allOK = false
		}
	}

	for _, want := range []string{"go", "go.mod", "config", "port :3000", "port :8888"} {
		if !seen[want] {
			t.Errorf("doctor --json is missing check %q (got %v)", want, seen)
		}
	}

	if report.OK != allOK {
		t.Errorf("report ok = %v, but checks imply %v", report.OK, allOK)
	}

	// The documented rule is that the exit code follows the same pass/fail
	// result as the text output.
	wantCode := 0
	if !report.OK {
		wantCode = 1
	}

	if code != wantCode {
		t.Errorf("doctor --json exit = %d, want %d (ok=%v)", code, wantCode, report.OK)
	}
}

func TestDoctorTextShape(t *testing.T) {
	out, code := captureStdout(t, func() int {
		return doctorRun(nil)
	})

	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], "  [ok] go ") {
		t.Errorf("doctor text output lost the go line: %q", out)
	}

	if !strings.Contains(out, "  [ok] port :3000 ") {
		t.Errorf("doctor text output lost the port line: %q", out)
	}

	if strings.Contains(out, `"checks"`) {
		t.Errorf("doctor text output leaked JSON: %q", out)
	}

	if code == 0 {
		if !strings.HasSuffix(out, "  doctor: all required checks passed\n") {
			t.Errorf("doctor text output lost its footer: %q", out)
		}
	} else if !strings.Contains(out, "  [FAIL] go not in PATH") {
		t.Errorf("doctor text failure is unexplained: %q", out)
	}
}

func TestInfoJSON(t *testing.T) {
	out, code := captureStdout(t, func() int {
		return infoRun([]string{"--json"})
	})

	if code != 0 {
		t.Fatalf("info --json exit = %d", code)
	}

	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("info --json output is not valid JSON: %v\noutput: %q", err, out)
	}

	want := map[string]string{
		"version":    Version,
		"branch":     Branch,
		"commit":     Commit,
		"build_time": BuildTime,
		"go":         runtime.Version(),
		"os":         runtime.GOOS,
		"arch":       runtime.GOARCH,
		"module":     detectModule(),
		"project":    detectProjectName(),
	}

	if len(got) != len(want) {
		t.Errorf("info --json keys = %v, want %v", got, want)
	}

	for key, wantValue := range want {
		value, ok := got[key].(string)
		if !ok {
			t.Errorf("info --json %q = %v, want a string", key, got[key])
			continue
		}

		if value != wantValue {
			t.Errorf("info --json %q = %q, want %q", key, value, wantValue)
		}
	}
}

func TestInfoTextUnchanged(t *testing.T) {
	out, code := captureStdout(t, func() int {
		return infoRun(nil)
	})

	if code != 0 {
		t.Fatalf("info exit = %d", code)
	}

	want := fmt.Sprintf(
		"sicky %s (%s, %s)\n  built:   %s\n  go:      %s %s/%s\n  module:  %s\n  project: %s\n",
		Version, Branch, Commit, BuildTime, runtime.Version(), runtime.GOOS, runtime.GOARCH, detectModule(), detectProjectName(),
	)
	if out != want {
		t.Errorf("info text output changed:\n got: %q\nwant: %q", out, want)
	}
}

func TestConfigValidateJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	body := `{"sicky":{"log_level":"info","tracer":{"type":"bogus"}}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	out, code := captureStdout(t, func() int {
		return configValidate([]string{"--config", path, "--json"})
	})

	if code != 0 {
		t.Fatalf("config validate --json exit = %d", code)
	}

	var report struct {
		OK       bool     `json:"ok"`
		File     string   `json:"file"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("config validate --json output is not valid JSON: %v\noutput: %q", err, out)
	}

	if !report.OK {
		t.Errorf("config validate --json ok = false, want true")
	}

	if filepath.Base(report.File) != "config.json" {
		t.Errorf("config validate --json file = %q, want the validated config.json", report.File)
	}

	if len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], "bogus") {
		t.Errorf("config validate --json warnings = %v, want one unknown-tracer warning", report.Warnings)
	}
}

func TestConfigValidateJSONNoWarnings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	if err := os.WriteFile(path, []byte(`{"sicky":{"log_level":"info"}}`), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	out, _ := captureStdout(t, func() int {
		return configValidate([]string{"--config", path, "--json"})
	})

	var report struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("config validate --json output is not valid JSON: %v\noutput: %q", err, out)
	}

	// Empty must encode as [] rather than null so consumers can range over it.
	if report.Warnings == nil {
		t.Errorf("config validate --json encoded warnings as null: %q", out)
	}

	if len(report.Warnings) != 0 {
		t.Errorf("config validate --json warnings = %v, want none", report.Warnings)
	}
}

func TestConfigValidateTextUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	body := `{"sicky":{"log_level":"info","tracer":{"type":"bogus"}}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	out, code := captureStdout(t, func() int {
		return configValidate([]string{"--config", path})
	})

	if code != 0 {
		t.Fatalf("config validate exit = %d", code)
	}

	if !strings.HasPrefix(out, "  ok: ") {
		t.Errorf("config validate text lost its ok line: %q", out)
	}

	if !strings.HasSuffix(out, "(1 warnings)\n  warn: sicky.tracer.type unknown: bogus\n") {
		t.Errorf("config validate text lost its warning line: %q", out)
	}

	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Errorf("config validate text lines = %d, want 2: %q", len(lines), out)
	}
}
