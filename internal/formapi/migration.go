package formapi

import (
	"context"
	"embed"
	"fmt"
	"slices"

	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/sqlmigration"
	"github.com/coldsmirk/vef-framework-go/orm"
)

const tableFormAPI = "sys_form_api"

//go:embed scripts/*.sql
var scripts embed.FS

var (
	expectedTables     = []string{tableFormAPI}
	expectedPrimaryKey = []string{"id"}
	expectedUniqueKey  = []string{"resource", "action", "version"}
)

type columnRequirement struct {
	name      string
	kind      sqlmigration.ColumnKind
	nullable  bool
	minLength int
}

var requiredColumns = []columnRequirement{
	{name: "id", kind: sqlmigration.ColumnVarchar, minLength: 32},
	{name: "created_at", kind: sqlmigration.ColumnTimestamp},
	{name: "updated_at", kind: sqlmigration.ColumnTimestamp},
	{name: "created_by", kind: sqlmigration.ColumnVarchar, minLength: 32},
	{name: "updated_by", kind: sqlmigration.ColumnVarchar, minLength: 32},
	{name: "resource", kind: sqlmigration.ColumnVarchar, minLength: 128},
	{name: "action", kind: sqlmigration.ColumnVarchar, minLength: 128},
	{name: "version", kind: sqlmigration.ColumnVarchar, minLength: 32},
	{name: "label", kind: sqlmigration.ColumnVarchar, minLength: 128},
	{name: "description", kind: sqlmigration.ColumnVarchar, minLength: 512},
	{name: "group_name", kind: sqlmigration.ColumnVarchar, minLength: 64},
	{name: "sort_order", kind: sqlmigration.ColumnInt32},
	{name: "mapping", kind: sqlmigration.ColumnJSON, nullable: true},
	{name: "params", kind: sqlmigration.ColumnJSON, nullable: true},
	{name: "is_enabled", kind: sqlmigration.ColumnBool},
}

// Migrate provisions the sys_form_api table for the given database dialect.
// The embedded scripts are replayable across PostgreSQL, MySQL, and SQLite.
func Migrate(ctx context.Context, db orm.DB, kind config.DBKind) error {
	return sqlmigration.Run(ctx, db, sqlmigration.Plan{
		Label:          "formapi",
		Kind:           kind,
		Scripts:        scripts,
		ExpectedTables: expectedTables,
	})
}

// Verify asserts that sys_form_api exists and declares its required columns,
// primary key (id), and unique index on (resource, action, version). It runs on
// every startup regardless of vef.form_api.auto_migrate.
func Verify(ctx context.Context, db orm.DB, kind config.DBKind) error {
	exists, err := sqlmigration.TableExists(ctx, db, kind, tableFormAPI)
	if err != nil {
		return fmt.Errorf("verify table %s: %w", tableFormAPI, err)
	}

	if !exists {
		return outdated("missing table %s (enable vef.form_api.auto_migrate or apply its DDL)", tableFormAPI)
	}

	primaryKey, err := sqlmigration.LoadTablePrimaryKey(ctx, db, kind, tableFormAPI)
	if err != nil {
		return fmt.Errorf("load primary key for %s: %w", tableFormAPI, err)
	}

	if len(primaryKey) == 0 {
		return outdated("table %s has no primary key, expected %v", tableFormAPI, expectedPrimaryKey)
	}

	if !slices.Equal(primaryKey, expectedPrimaryKey) {
		return outdated("table %s is keyed by %v, expected %v", tableFormAPI, primaryKey, expectedPrimaryKey)
	}

	indexes, err := sqlmigration.LoadTableIndexes(ctx, db, kind, tableFormAPI)
	if err != nil {
		return fmt.Errorf("load indexes for %s: %w", tableFormAPI, err)
	}

	hasUnique := slices.ContainsFunc(indexes, func(index sqlmigration.Index) bool {
		return index.Unique && slices.Equal(index.Columns, expectedUniqueKey)
	})
	if !hasUnique {
		return outdated("table %s is missing a unique index on %v", tableFormAPI, expectedUniqueKey)
	}

	columns, err := sqlmigration.LoadTableColumns(ctx, db, kind, tableFormAPI)
	if err != nil {
		return fmt.Errorf("load columns for %s: %w", tableFormAPI, err)
	}

	for _, required := range requiredColumns {
		actual, ok := columns[required.name]
		if !ok {
			return outdated("missing column %s.%s", tableFormAPI, required.name)
		}

		if actual.Kind != required.kind {
			return outdated("column %s.%s has type %s, want %s", tableFormAPI, required.name, actual.Kind, required.kind)
		}

		if actual.Nullable != required.nullable {
			return outdated("column %s.%s nullable=%t, want nullable=%t", tableFormAPI, required.name, actual.Nullable, required.nullable)
		}

		if required.minLength > 0 && actual.MaxLength > 0 && actual.MaxLength < required.minLength {
			return outdated("column %s.%s has length %d, want at least %d", tableFormAPI, required.name, actual.MaxLength, required.minLength)
		}
	}

	return nil
}

func outdated(format string, args ...any) error {
	return fmt.Errorf(
		"%w: %s; recreate or align %s with the schema required by this version",
		ErrSchemaOutdated,
		fmt.Sprintf(format, args...),
		tableFormAPI,
	)
}

func registerMigration(
	lc fx.Lifecycle,
	cfg *config.FormAPIConfig,
	db orm.DB,
	dataSources *config.DataSourcesConfig,
) {
	lc.Append(fx.StartHook(func(ctx context.Context) error {
		kind := dataSources.Primary().Kind

		if cfg.AutoMigrate {
			if err := Migrate(ctx, db, kind); err != nil {
				return err
			}
		}

		return Verify(ctx, db, kind)
	}))
}
