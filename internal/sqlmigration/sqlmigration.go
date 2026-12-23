package sqlmigration

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// ErrUnsupportedDBKind indicates the configured database dialect has
// no migration script or schema lookup query for the supplied Plan.
var ErrUnsupportedDBKind = errors.New("sqlmigration: unsupported database kind")

// RetiredColumn names a column that an upgrade removes when present.
type RetiredColumn struct {
	Table, Name string
	// Before is an optional statement run just before the column is dropped,
	// for data elsewhere that must take over what the column decided. It runs
	// once, since the column is gone afterwards, and may read every table the
	// migration ends up with.
	Before string
}

// Plan describes one module's migration. Label appears in error
// messages so logs identify which module is being migrated.
type Plan struct {
	// Label is a short, human-readable identifier ("storage",
	// "event inbox", ...). Used as the error prefix and as the
	// migration lock name.
	Label string
	// Kind is the database dialect.
	Kind config.DBKind
	// Scripts is the SQL bundle — typically a //go:embed FS. Run looks up
	// "scripts/<kind>.sql" within it.
	Scripts fs.FS
	// ExpectedTables names every table the migration must end up with.
	// The migration is skipped when all of them already exist.
	ExpectedTables []string
	// Pre is an optional list of steps that run before the
	// needs-migration probe (e.g. dropping obsolete tables left over
	// from earlier schema revisions). Each hook should be idempotent.
	Pre []func(ctx context.Context, db orm.DB) error
	// AddedColumns lists columns introduced after their table first shipped.
	// After the Pre hooks, Run adds each one an existing table lacks; a table
	// the migration is about to create gets them from its script.
	AddedColumns []AddedColumn
	// RetiredColumns names obsolete columns removed from existing tables, last:
	// once missing columns are added and missing tables created.
	RetiredColumns []RetiredColumn
}

// Run executes the supplied Plan under the module's migration lock, so
// concurrently booting nodes provision a schema exactly once instead of
// racing the probe. It is a no-op when every expected table and added column
// is already present and Pre hooks have completed without error.
func Run(ctx context.Context, db orm.DB, plan Plan) error {
	return WithLock(ctx, db, plan.Kind, plan.Label, func(ctx context.Context, db orm.DB) error {
		return runLocked(ctx, db, plan)
	})
}

func runLocked(ctx context.Context, db orm.DB, plan Plan) error {
	for _, hook := range plan.Pre {
		if err := hook(ctx, db); err != nil {
			return fmt.Errorf("%s pre-migration: %w", plan.Label, err)
		}
	}

	if err := addMissingColumns(ctx, db, plan); err != nil {
		return fmt.Errorf("%s: %w", plan.Label, err)
	}

	if err := createMissingTables(ctx, db, plan); err != nil {
		return fmt.Errorf("%s: %w", plan.Label, err)
	}

	for _, column := range plan.RetiredColumns {
		if err := retireColumn(ctx, db, plan.Kind, column); err != nil {
			return fmt.Errorf("%s: retire %s.%s: %w", plan.Label, column.Table, column.Name, err)
		}
	}

	return nil
}

// createMissingTables runs the dialect's script unless every expected table
// already exists.
func createMissingTables(ctx context.Context, db orm.DB, plan Plan) error {
	needed, err := needsMigration(ctx, db, plan)
	if err != nil {
		return fmt.Errorf("check migration status: %w", err)
	}

	if !needed {
		return nil
	}

	sql, err := LoadScript(plan.Scripts, plan.Kind)
	if err != nil {
		return err
	}

	if _, err := db.NewRaw(sql).Exec(ctx); err != nil {
		return fmt.Errorf("execute migration: %w", err)
	}

	return nil
}

func retireColumn(ctx context.Context, db orm.DB, kind config.DBKind, column RetiredColumn) error {
	columns, err := LoadTableColumns(ctx, db, kind, column.Table)
	if err != nil {
		return err
	}

	if _, exists := columns[column.Name]; !exists {
		return nil
	}

	if column.Before != "" {
		if _, err := db.NewRaw(column.Before).Exec(ctx); err != nil {
			return fmt.Errorf("carry over: %w", err)
		}
	}

	_, err = db.NewDropColumn().Table(column.Table).Column(column.Name).Exec(ctx)

	return err
}

// LoadScript returns the DDL script for the given dialect from the supplied
// script bundle. Exported so callers that need the SQL text (e.g.
// integration tests) can re-use the lookup convention.
func LoadScript(scripts fs.FS, kind config.DBKind) (string, error) {
	filename := "scripts/" + string(kind) + ".sql"

	data, err := fs.ReadFile(scripts, filename)
	if err != nil {
		return "", fmt.Errorf("%w %q", ErrUnsupportedDBKind, kind)
	}

	return string(data), nil
}

func needsMigration(ctx context.Context, db orm.DB, plan Plan) (bool, error) {
	count, err := CountTables(ctx, db, plan.Kind, plan.ExpectedTables)
	if err != nil {
		return false, err
	}

	return count < len(plan.ExpectedTables), nil
}
