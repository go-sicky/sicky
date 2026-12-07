/*
 * The MIT License (MIT)
 *
 * Copyright (c) 2024 HereweTech Co.LTD
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy of
 * this software and associated documentation files (the "Software"), to deal in
 * the Software without restriction, including without limitation the rights to
 * use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of
 * the Software, and to permit persons to whom the Software is furnished to do so,
 * subject to the following conditions:
 *
 * The above copyright notice and this permission notice shall be included in all
 * copies or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS
 * FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR
 * COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER
 * IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN
 * CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
 */

/**
 * @file migrate.go
 * @package migrate
 * @author Dr.NP <np@herewe.tech>
 * @since 12/07/2026
 */

package migrate

import (
	"context"
	"errors"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/uptrace/bun"
	bunmigrate "github.com/uptrace/bun/migrate"
)

// DefaultDir is where the CLI looks for migrations.
const DefaultDir = "migrations"

// GoMigrationsFile declares the Migrations variable a generated Go migration
// registers into. CreateGo refuses to write a file without it.
const GoMigrationsFile = "migrations.go"

// stampLayout is the timestamp prefix Bun uses as a migration ID.
const stampLayout = "20060102150405"

// ErrNoDatabase reports a migration request without an initialized Bun DB.
var ErrNoDatabase = errors.New("migrate: database is not initialized")

// ErrNoGoMigrations reports a Go migration request for a directory that has no
// migrations.go. The generated file calls Migrations.MustRegister, so writing
// it into a package without that variable produces a tree that cannot build.
var ErrNoGoMigrations = errors.New(
	"migrate: " + GoMigrationsFile + " not found: run `sicky new` or add a package migrations file declaring var Migrations",
)

// Status is one migration's state, suitable for CLI/MCP output.
type Status struct {
	Name       string    `json:"name"`
	Applied    bool      `json:"applied"`
	MigratedAt time.Time `json:"migrated_at,omitzero"`
}

// Runner wraps a Bun migrator and the discovered migration set.
type Runner struct {
	migrator   *bunmigrate.Migrator
	migrations *bunmigrate.Migrations
	dir        string
}

// New discovers *.up.sql / *.down.sql files below dir. A missing directory is
// created: `sicky migrate create` is usually the first command a project runs.
//
// Options extend the discovery without changing the default behavior: a
// caller may pass a set of its own (see WithMigrations) and the SQL files below
// dir are still discovered into it.
func New(db *bun.DB, dir string, opts ...Option) (*Runner, error) {
	if db == nil {
		return nil, ErrNoDatabase
	}

	var cfg options

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	if strings.TrimSpace(dir) == "" {
		dir = DefaultDir
	}

	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("migrate: create directory %s: %w", dir, err)
	}

	migrations := cfg.migrations
	if migrations == nil {
		migrations = bunmigrate.NewMigrations(bunmigrate.WithMigrationsDirectory(dir))
	}

	if err := migrations.Discover(os.DirFS(dir)); err != nil {
		return nil, fmt.Errorf("migrate: discover %s: %w", dir, err)
	}

	return &Runner{
		migrator:   bunmigrate.NewMigrator(db, migrations),
		migrations: migrations,
		dir:        dir,
	}, nil
}

// Option configures a Runner created by New.
type Option func(*options)

// options is the resolved configuration behind New's variadic options.
type options struct {
	migrations *bunmigrate.Migrations
}

// WithMigrations supplies the migration set the project builds itself, which
// is how Go migrations registered from a package's init reach the runner. The
// SQL files below the runner's directory are still discovered into that set:
// Bun merges by migration name, so one project can mix both kinds and the
// ordering follows the timestamp prefix either way.
func WithMigrations(migrations *bunmigrate.Migrations) Option {
	return func(o *options) {
		if migrations != nil {
			o.migrations = migrations
		}
	}
}

// Dir returns the directory the runner reads.
func (r *Runner) Dir() string {
	if r == nil {
		return ""
	}

	return r.dir
}

// Up applies every pending migration and returns the group that ran.
func (r *Runner) Up(ctx context.Context) (*bunmigrate.MigrationGroup, error) {
	if r == nil || r.migrator == nil {
		return nil, ErrNoDatabase
	}

	if err := r.migrator.Init(ctx); err != nil {
		return nil, err
	}

	if err := r.migrator.Lock(ctx); err != nil {
		return nil, err
	}

	defer func() {
		_ = r.migrator.Unlock(ctx)
	}()

	return r.migrator.Migrate(ctx)
}

// Down rolls back the last applied migration group.
func (r *Runner) Down(ctx context.Context) (*bunmigrate.MigrationGroup, error) {
	if r == nil || r.migrator == nil {
		return nil, ErrNoDatabase
	}

	if err := r.migrator.Init(ctx); err != nil {
		return nil, err
	}

	if err := r.migrator.Lock(ctx); err != nil {
		return nil, err
	}

	defer func() {
		_ = r.migrator.Unlock(ctx)
	}()

	return r.migrator.Rollback(ctx)
}

// Status returns every discovered migration and whether it is applied.
func (r *Runner) Status(ctx context.Context) ([]Status, error) {
	if r == nil || r.migrator == nil {
		return nil, ErrNoDatabase
	}

	if err := r.migrator.Init(ctx); err != nil {
		return nil, err
	}

	migrations, err := r.migrator.MigrationsWithStatus(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]Status, 0, len(migrations))
	for i := range migrations {
		migration := migrations[i]
		out = append(out, Status{
			Name:       migration.Name,
			Applied:    migration.IsApplied(),
			MigratedAt: migration.MigratedAt,
		})
	}

	return out, nil
}

// Create writes a timestamped up/down SQL pair below dir. SQL is used
// deliberately: the CLI is a separate binary and cannot import the project's
// Go migration package. Go migrations are written by CreateGo and run through
// the project's own `go run ./cmd/migrate`.
func Create(dir, name string) ([]string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = DefaultDir
	}

	name, err := normalizeMigrationName(name)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}

	stamp := time.Now().Format(stampLayout)
	base := filepath.Join(dir, stamp+"_"+name)

	up := base + ".up.sql"
	down := base + ".down.sql"

	if err := os.WriteFile(up, []byte("-- Write the forward migration here.\n"), 0o600); err != nil {
		return nil, err
	}

	if err := os.WriteFile(down, []byte("-- Write the rollback migration here.\n"), 0o600); err != nil {
		return nil, err
	}

	return []string{up, down}, nil
}

// CreateGo writes a timestamped Go migration below dir and returns its path.
//
// Bun derives a Go migration's ID from the name of the file that calls
// Register, so the file is named exactly like its SQL sibling
// (20060102150405_name.go) and must not be renamed after it has been applied.
//
// The generated file belongs to the project's migrations package and calls
// Migrations.MustRegister, so a directory without migrations.go is refused
// with ErrNoGoMigrations rather than left with a file that cannot compile.
func CreateGo(dir, name string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = DefaultDir
	}

	name, err := normalizeMigrationName(name)
	if err != nil {
		return "", err
	}

	migrationsFile := filepath.Join(dir, GoMigrationsFile)

	info, statErr := os.Stat(migrationsFile)
	switch {
	case statErr != nil:
		return "", fmt.Errorf("%w (%s)", ErrNoGoMigrations, migrationsFile)
	case info.IsDir():
		return "", fmt.Errorf("%w (%s is a directory)", ErrNoGoMigrations, migrationsFile)
	}

	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}

	stamp := time.Now().Format(stampLayout)
	path := filepath.Join(dir, stamp+"_"+name+".go")

	content := fmt.Sprintf(goMigrationTemplate, stamp, name) + vimFooter()

	// The template is fixed text plus a validated name, so a format failure is
	// a bug in this package rather than something the caller can fix. Running
	// it anyway keeps a malformed stub from ever reaching a project.
	formatted, err := format.Source([]byte(content))
	if err != nil {
		return "", fmt.Errorf("migrate: format %s: %w", path, err)
	}

	if err := os.WriteFile(path, formatted, 0o600); err != nil {
		return "", err
	}

	return path, nil
}

// normalizeMigrationName lowercases and validates a migration name. The name
// lands in a file name Bun parses with ^(\d{1,14})_([0-9a-z_\-]+)\. so
// everything outside that grammar is rejected instead of silently mangled.
func normalizeMigrationName(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return "", errors.New("migrate: migration name is required")
	}

	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return "", fmt.Errorf("migrate: invalid migration name %q", name)
		}
	}

	return name, nil
}

// goMigrationTemplate is the skeleton CreateGo writes. The first two verbs are
// the timestamp (the migration ID Bun reads back from the file name) and the
// normalized name.
const goMigrationTemplate = `// Migration %[2]s: write the forward and rollback steps below.
// Bun derives this migration's ID (%[1]s) from the file name, so do not rename
// the file after it has been applied.
package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(up, down)
}

// up applies the migration.
func up(ctx context.Context, db *bun.DB) error {
	// _, err := db.NewCreateTable().Model((*YourModel)(nil)).Exec(ctx)
	return nil
}

// down rolls the migration back.
func down(ctx context.Context, db *bun.DB) error {
	// _, err := db.NewDropTable().Model((*YourModel)(nil)).IfExists().Exec(ctx)
	return nil
}
`

// vimFooter is the editor modeline every generated Go file carries. It is
// duplicated from the CLI's header policy on purpose: the migrate package is
// imported by generated projects and must not depend on the CLI.
func vimFooter() string {
	return "\n" +
		"/*\n" +
		" * Local variables:\n" +
		" * tab-width: 4\n" +
		" * c-basic-offset: 4\n" +
		" * End:\n" +
		" * vim600: sw=4 ts=4 fdm=marker\n" +
		" * vim<600: sw=4 ts=4\n" +
		" */\n"
}

/*
 * Local variables:
 * tab-width: 4
 * c-basic-offset: 4
 * End:
 * vim600: sw=4 ts=4 fdm=marker
 * vim<600: sw=4 ts=4
 */
