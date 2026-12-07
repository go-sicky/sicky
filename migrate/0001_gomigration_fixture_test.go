// This file's name is deliberate. Bun derives a Go migration's ID from the
// name of the file that calls Register/MustRegister, so the fixture can only
// register at all when it looks like a migration file: a timestamp prefix, an
// underscore, and a lowercase name. Renaming it breaks the fixture by design.
package migrate

import (
	"context"

	"github.com/uptrace/bun"
	bunmigrate "github.com/uptrace/bun/migrate"
)

// registerGoMigrationFixture adds one Go migration to m. It is the fixture
// behind the WithMigrations tests: the migration must show up in Status, and
// Up must actually execute it against the test database.
func registerGoMigrationFixture(m *bunmigrate.Migrations) {
	m.MustRegister(fixtureUp, fixtureDown)
}

// fixtureUp creates the table the WithMigrations test then looks for.
func fixtureUp(ctx context.Context, db *bun.DB) error {
	_, err := db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS go_migration_fixture (id INTEGER PRIMARY KEY)")

	return err
}

// fixtureDown removes it again so the Down path is exercised too.
func fixtureDown(ctx context.Context, db *bun.DB) error {
	_, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS go_migration_fixture")

	return err
}
