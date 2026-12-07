package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	migratepkg "github.com/go-sicky/sicky/migrate"
)

func TestMigrateCreate(t *testing.T) {
	dir := t.TempDir()

	if code := migrateRun([]string{"create", "add_users", "--dir", dir}); code != 0 {
		t.Fatalf("migrate create exit = %d", code)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}

	if len(entries) != 2 {
		t.Fatalf("files = %d, want 2", len(entries))
	}

	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".sql" {
			t.Errorf("unexpected file %q", entry.Name())
		}
	}
}

func TestMigrateUnknownSubcommand(t *testing.T) {
	if code := migrateRun([]string{"explode", "--dir", t.TempDir()}); code == 0 {
		t.Fatal("unknown subcommand must fail")
	}
}

// writeMigrationsPackage lays down the file a Go migration registers into. The
// body never compiles here; CreateGo only checks that the file exists.
func writeMigrationsPackage(t *testing.T, dir string) {
	t.Helper()

	writeFile(t, filepath.Join(dir, "migrations.go"), "package migrations\n\nvar Migrations = newMigrations()\n")
}

// TestMigrateCreateGo covers the --go form of create: one file, a .go
// extension, and the SQL pair stays absent. The flag is only meaningful with
// the project's own migrations package present.
func TestMigrateCreateGo(t *testing.T) {
	dir := t.TempDir()
	writeMigrationsPackage(t, dir)

	if code := migrateRun([]string{"create", "add_users", "--go", "--dir", dir}); code != 0 {
		t.Fatalf("migrate create --go exit = %d", code)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}

	var goFiles, sqlFiles int
	for _, entry := range entries {
		switch filepath.Ext(entry.Name()) {
		case ".go":
			goFiles++
		case ".sql":
			sqlFiles++
		}
	}

	if goFiles != 2 || sqlFiles != 0 {
		t.Fatalf("files = %d .go / %d .sql, want migrations.go plus one Go migration", goFiles, sqlFiles)
	}
}

// TestMigrateCreateGoNeedsMigrationsPackage: without migrations.go the
// generated file would reference an undeclared Migrations variable, so create
// must refuse and point at `sicky new`.
func TestMigrateCreateGoNeedsMigrationsPackage(t *testing.T) {
	dir := t.TempDir()

	if code := migrateRun([]string{"create", "add_users", "--go", "--dir", dir}); code == 0 {
		t.Fatal("migrate create --go without migrations.go must fail")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}

	if len(entries) != 0 {
		t.Fatalf("a refused create wrote %v", entries)
	}
}

// TestMigrateGoFlagOnlyForCreate: --go on a database subcommand must be
// rejected rather than silently ignored.
func TestMigrateGoFlagOnlyForCreate(t *testing.T) {
	if code := migrateRun([]string{"up", "--go", "--dir", t.TempDir()}); code == 0 {
		t.Fatal("--go outside create must fail")
	}
}

// decodeStatusEntry unmarshals a statusJSON payload and returns entry i as a
// generic map. A map is what lets a test assert a key is absent, which a typed
// struct cannot express for an omitzero field.
func decodeStatusEntry(t *testing.T, data []byte, i int) map[string]any {
	t.Helper()

	var report struct {
		Migrations []map[string]any `json:"migrations"`
	}

	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("unmarshal status JSON: %v\noutput: %q", err, data)
	}

	if i >= len(report.Migrations) {
		t.Fatalf("migrations = %d, want index %d", len(report.Migrations), i)
	}

	return report.Migrations[i]
}

// TestStatusJSONEmpty: nothing discovered must encode the array as [], not
// null, so a consumer can range over it without a nil check.
func TestStatusJSONEmpty(t *testing.T) {
	data, err := statusJSON(nil)
	if err != nil {
		t.Fatalf("statusJSON(nil): %v", err)
	}

	want := "{\n  \"migrations\": []\n}"
	if string(data) != want {
		t.Fatalf("statusJSON(nil) = %q, want %q", data, want)
	}

	var report struct {
		Migrations []json.RawMessage `json:"migrations"`
	}

	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("unmarshal status JSON: %v", err)
	}

	if report.Migrations == nil {
		t.Fatalf("migrations encoded as null: %q", data)
	}

	if len(report.Migrations) != 0 {
		t.Fatalf("migrations = %d, want 0", len(report.Migrations))
	}
}

// TestStatusJSONPending: a pending migration carries no migrated_at at all. A
// zero time would render as 0001-01-01T00:00:00Z, which a script cannot tell
// from a real timestamp.
func TestStatusJSONPending(t *testing.T) {
	data, err := statusJSON([]migratepkg.Status{{Name: "20261207100247_key"}})
	if err != nil {
		t.Fatalf("statusJSON: %v", err)
	}

	entry := decodeStatusEntry(t, data, 0)

	if entry["name"] != "20261207100247_key" {
		t.Errorf("name = %v, want 20261207100247_key", entry["name"])
	}

	if entry["applied"] != false {
		t.Errorf("applied = %v, want false", entry["applied"])
	}

	if _, ok := entry["migrated_at"]; ok {
		t.Errorf("pending migration carries migrated_at: %q", data)
	}
}

// TestStatusJSONApplied pins the applied shape: applied is true, the timestamp
// is RFC 3339, and a following pending entry still omits its own timestamp.
// Order follows the input, so a script sees the same sequence status text
// prints.
func TestStatusJSONApplied(t *testing.T) {
	at := time.Date(2026, 12, 7, 10, 2, 47, 0, time.UTC)

	data, err := statusJSON([]migratepkg.Status{
		{Name: "20261207100247_key", Applied: true, MigratedAt: at},
		{Name: "20261207100300_pending"},
	})
	if err != nil {
		t.Fatalf("statusJSON: %v", err)
	}

	applied := decodeStatusEntry(t, data, 0)

	if applied["name"] != "20261207100247_key" {
		t.Errorf("name = %v, want 20261207100247_key", applied["name"])
	}

	if applied["applied"] != true {
		t.Errorf("applied = %v, want true", applied["applied"])
	}

	if applied["migrated_at"] != "2026-12-07T10:02:47Z" {
		t.Errorf("migrated_at = %v, want 2026-12-07T10:02:47Z", applied["migrated_at"])
	}

	pending := decodeStatusEntry(t, data, 1)

	if pending["name"] != "20261207100300_pending" {
		t.Errorf("name = %v, want 20261207100300_pending", pending["name"])
	}

	if _, ok := pending["migrated_at"]; ok {
		t.Errorf("pending migration carries migrated_at: %q", data)
	}
}

// TestMigrateJSONFlagOnlyForStatus: --json is refused on the other subcommands
// rather than ignored, so `up --json` cannot look like it produced a
// parseable report. The check runs before sicky.Init and before any file is
// written, which is what keeps it testable without a database.
func TestMigrateJSONFlagOnlyForStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		args func(dir string) []string
	}{
		{name: "up", args: func(dir string) []string { return []string{"up", "--json", "--dir", dir} }},
		{name: "down", args: func(dir string) []string { return []string{"down", "--json", "--dir", dir} }},
		{name: "create", args: func(dir string) []string {
			return []string{"create", "add_users", "--json", "--dir", dir}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()

			var code int
			stderr := captureStderr(t, func() {
				code = migrateRun(tc.args(dir))
			})

			if code == 0 {
				t.Fatalf("migrate %s --json exit = 0, want non-zero", tc.name)
			}

			if !strings.Contains(stderr, "--json only applies to status") {
				t.Errorf("rejection is unexplained: %q", stderr)
			}

			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("read migrations directory: %v", err)
			}

			if len(entries) != 0 {
				t.Errorf("a refused %s wrote %v", tc.name, entries)
			}
		})
	}
}

func TestConfigHashPassword(t *testing.T) {
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}

	os.Stdout = w
	code := configHashPassword([]string{"--password", "secret"})
	_ = w.Close()
	os.Stdout = old

	if code != 0 {
		t.Fatalf("hash-password exit = %d", code)
	}

	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}

	_ = r.Close()

	hash := strings.TrimSpace(string(data))
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("secret")); err != nil {
		t.Fatalf("printed hash does not verify: %v (output %q)", err, hash)
	}
}

// TestMigrateTemplateJSONShape keeps the generated cmd/migrate on the same
// wire shape as `sicky migrate status --json`. The template cannot import the
// cli helper, so the two wrappers are copies; this pins the fields that make
// them interchangeable for a script.
func TestMigrateTemplateJSONShape(t *testing.T) {
	src := readFile(t, filepath.Join("template", "project", "standard", "cmd", "migrate", "main.go.gotmpl"))

	for _, want := range []string{
		"Migrations []migratepkg.Status `json:\"migrations\"`",
		"json.MarshalIndent",
		`fs.Bool("json"`,
		"jsonOut",
		`"status"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("generated cmd/migrate template missing %q", want)
		}
	}
}
