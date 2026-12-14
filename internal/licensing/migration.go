package licensing

import (
	"context"
	"embed"
	"fmt"
	"slices"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/sqlmigration"
	"github.com/coldsmirk/vef-framework-go/orm"
)

const tableLicense = "sys_license"

//go:embed scripts/*.sql
var scripts embed.FS

var expectedPrimaryKey = []string{"id"}

type columnRequirement struct {
	name      string
	kind      sqlmigration.ColumnKind
	nullable  bool
	minLength int
}

var requiredColumns = []columnRequirement{
	{name: "id", kind: sqlmigration.ColumnVarchar, minLength: 64},
	{name: "created_at", kind: sqlmigration.ColumnTimestamp},
	{name: "deployment_id", kind: sqlmigration.ColumnVarchar, minLength: 64},
	{name: "content", kind: sqlmigration.ColumnText, nullable: true},
	{name: "imported_at", kind: sqlmigration.ColumnTimestamp, nullable: true},
	{name: "imported_by", kind: sqlmigration.ColumnVarchar, nullable: true, minLength: 32},
	{name: "observed_at_unix_ms", kind: sqlmigration.ColumnInt64},
}

// Migrate provisions sys_license. The scripts are replayable across
// PostgreSQL, MySQL and SQLite.
func Migrate(ctx context.Context, db orm.DB, kind config.DBKind) error {
	return sqlmigration.Run(ctx, db, sqlmigration.Plan{
		Label:          "license",
		Kind:           kind,
		Scripts:        scripts,
		ExpectedTables: []string{tableLicense},
	})
}

// Verify asserts that sys_license exists, is keyed by id and declares the
// columns the license store reads and writes. It runs on every boot regardless
// of vef.license.auto_migrate.
func Verify(ctx context.Context, db orm.DB, kind config.DBKind) error {
	exists, err := sqlmigration.TableExists(ctx, db, kind, tableLicense)
	if err != nil {
		return fmt.Errorf("verify table %s: %w", tableLicense, err)
	}

	if !exists {
		return outdated("missing table %s (enable vef.license.auto_migrate or apply its DDL)", tableLicense)
	}

	primaryKey, err := sqlmigration.LoadTablePrimaryKey(ctx, db, kind, tableLicense)
	if err != nil {
		return fmt.Errorf("load primary key for %s: %w", tableLicense, err)
	}

	if !slices.Equal(primaryKey, expectedPrimaryKey) {
		return outdated("table %s is keyed by %v, expected %v", tableLicense, primaryKey, expectedPrimaryKey)
	}

	columns, err := sqlmigration.LoadTableColumns(ctx, db, kind, tableLicense)
	if err != nil {
		return fmt.Errorf("load columns for %s: %w", tableLicense, err)
	}

	for _, required := range requiredColumns {
		actual, ok := columns[required.name]
		if !ok {
			return outdated("missing column %s.%s", tableLicense, required.name)
		}

		if actual.Kind != required.kind {
			return outdated("column %s.%s has type %s, want %s", tableLicense, required.name, actual.Kind, required.kind)
		}

		if actual.Nullable != required.nullable {
			return outdated("column %s.%s nullable=%t, want nullable=%t", tableLicense, required.name, actual.Nullable, required.nullable)
		}

		if required.minLength > 0 && actual.MaxLength > 0 && actual.MaxLength < required.minLength {
			return outdated("column %s.%s has length %d, want at least %d", tableLicense, required.name, actual.MaxLength, required.minLength)
		}
	}

	return nil
}

func outdated(format string, args ...any) error {
	return fmt.Errorf(
		"%w: %s; recreate or align %s with the schema required by this version",
		ErrSchemaOutdated,
		fmt.Sprintf(format, args...),
		tableLicense,
	)
}
