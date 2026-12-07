package migrate

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	bunmigrate "github.com/uptrace/bun/migrate"
)

func newTestDB(t *testing.T) *bun.DB {
	t.Helper()

	sqldb, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}

	t.Cleanup(func() { _ = sqldb.Close() })

	db := bun.NewDB(sqldb, sqlitedialect.New())
	t.Cleanup(func() { _ = db.Close() })

	return db
}

func writeMigration(t *testing.T, dir, name, up, down string) {
	t.Helper()

	for suffix, body := range map[string]string{".up.sql": up, ".down.sql": down} {
		if err := os.WriteFile(filepath.Join(dir, name+suffix), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s%s: %v", name, suffix, err)
		}
	}
}

func TestRunnerUpStatusDown(t *testing.T) {
	dir := t.TempDir()
	writeMigration(t, dir, "0001_create_demo",
		"CREATE TABLE demo (id INTEGER PRIMARY KEY, name TEXT NOT NULL);",
		"DROP TABLE demo;",
	)

	runner, err := New(newTestDB(t), dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()

	group, err := runner.Up(ctx)
	if err != nil {
		t.Fatalf("Up: %v", err)
	}

	if group.IsZero() {
		t.Fatal("Up applied nothing")
	}

	status, err := runner.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}

	if len(status) != 1 || !status[0].Applied {
		t.Fatalf("status = %+v, want one applied migration", status)
	}

	// A second Up is a no-op, not an error.
	group, err = runner.Up(ctx)
	if err != nil {
		t.Fatalf("second Up: %v", err)
	}

	if !group.IsZero() {
		t.Fatalf("second Up applied %s, want no pending migrations", group)
	}

	group, err = runner.Down(ctx)
	if err != nil {
		t.Fatalf("Down: %v", err)
	}

	if group.IsZero() {
		t.Fatal("Down rolled back nothing")
	}
}

func TestCreateWritesTimestampedPair(t *testing.T) {
	dir := t.TempDir()

	files, err := Create(dir, "add_users")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if len(files) != 2 {
		t.Fatalf("files = %v, want two", files)
	}

	for _, file := range files {
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("stat %s: %v", file, err)
		}
	}
}

func TestNewRejectsNilDB(t *testing.T) {
	if _, err := New(nil, t.TempDir()); !errors.Is(err, ErrNoDatabase) {
		t.Fatalf("New(nil) = %v, want ErrNoDatabase", err)
	}
}

// writeMigrationsVar writes the file CreateGo requires: the package that holds
// the Migrations variable a generated Go migration registers into.
func writeMigrationsVar(t *testing.T, dir string) {
	t.Helper()

	body := "package migrations\n\nvar Migrations = newTestMigrations()\n"
	if err := os.WriteFile(filepath.Join(dir, GoMigrationsFile), []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", GoMigrationsFile, err)
	}
}

func TestCreateGoWritesSkeleton(t *testing.T) {
	dir := t.TempDir()
	writeMigrationsVar(t, dir)

	path, err := CreateGo(dir, "add_users")
	if err != nil {
		t.Fatalf("CreateGo: %v", err)
	}

	if filepath.Ext(path) != ".go" {
		t.Fatalf("path = %s, want a .go file", path)
	}

	base := filepath.Base(path)
	// Bun reads the migration ID back out of the file name; the timestamp
	// prefix and the normalized name are what makes it discoverable.
	if len(base) < len("20060102150405_add_users.go") || !strings.HasSuffix(base, "_add_users.go") {
		t.Fatalf("file name = %s, want <timestamp>_add_users.go", base)
	}

	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	body := string(src)
	for _, want := range []string{
		"package migrations",
		`"context"`,
		`"github.com/uptrace/bun"`,
		"Migrations.MustRegister(up, down)",
		"func up(ctx context.Context, db *bun.DB) error {",
		"func down(ctx context.Context, db *bun.DB) error {",
		"return nil",
		"vim600:",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("generated migration missing %q:\n%s", want, body)
		}
	}
}

func TestCreateGoRequiresMigrationsVar(t *testing.T) {
	dir := t.TempDir()

	_, err := CreateGo(dir, "add_users")
	if !errors.Is(err, ErrNoGoMigrations) {
		t.Fatalf("CreateGo without %s = %v, want ErrNoGoMigrations", GoMigrationsFile, err)
	}

	// The refusal must name the file the user has to add: the error is the
	// only instruction a CLI user sees.
	if !strings.Contains(err.Error(), GoMigrationsFile) || !strings.Contains(err.Error(), "sicky new") {
		t.Errorf("error does not explain the fix: %v", err)
	}

	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		t.Fatalf("read dir: %v", readErr)
	}

	if len(entries) != 0 {
		t.Fatalf("a refused CreateGo wrote %v", entries)
	}
}

// TestNewWithMigrationsUsesProvidedSet is the WithMigrations contract: a set
// the caller built (Go migrations registered from a package's init, plus the
// SQL files under dir) becomes the runner's migration list, and Up executes
// the Go function against the database.
func TestNewWithMigrationsUsesProvidedSet(t *testing.T) {
	dir := t.TempDir()
	writeMigration(t, dir, "0002_create_demo",
		"CREATE TABLE demo (id INTEGER PRIMARY KEY, name TEXT NOT NULL);",
		"DROP TABLE demo;",
	)

	set := bunmigrate.NewMigrations(bunmigrate.WithMigrationsDirectory(dir))
	registerGoMigrationFixture(set)

	db := newTestDB(t)

	runner, err := New(db, dir, WithMigrations(set))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()

	status, err := runner.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}

	names := make([]string, 0, len(status))
	for _, s := range status {
		names = append(names, s.Name)

		if s.Applied {
			t.Errorf("migration %s is applied before Up", s.Name)
		}
	}

	// The fixture file is named 0001_... and the SQL pair 0002_...; both must
	// be present, which proves Discover still ran into the provided set.
	if len(status) != 2 || names[0] != "0001" || names[1] != "0002" {
		t.Fatalf("status = %v, want the Go (0001) and SQL (0002) migrations", names)
	}

	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("Up: %v", err)
	}

	// The Go migration's up function is the only thing that creates this
	// table, so its presence proves the provided set was executed rather than
	// merely listed.
	var count int
	if err := db.NewSelect().ColumnExpr("count(*)").TableExpr("go_migration_fixture").Scan(ctx, &count); err != nil {
		t.Fatalf("Go migration did not run: %v", err)
	}

	if _, err := runner.Down(ctx); err != nil {
		t.Fatalf("Down: %v", err)
	}

	if err := db.NewSelect().ColumnExpr("count(*)").TableExpr("go_migration_fixture").Scan(ctx, &count); err == nil {
		t.Fatal("Down did not drop the table the Go migration created")
	}
}
