package storage

import (
	"context"
	"fmt"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/sqlmigration"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// Reserve turns table storage on for a flow without building its tables,
// which its next publish does; a flow with a published version goes through
// Enable. The name must be free: unique across flows, and not that of a table
// the database already holds.
func (p *Projector) Reserve(ctx context.Context, db orm.DB, flow *approval.Flow, tableName string) (*approval.FormStorage, error) {
	if flow.BusinessKind != nil {
		return nil, approval.ErrFormTableNotApplicable
	}

	if err := ValidateTableName(tableName); err != nil {
		return nil, err
	}

	storage, err := LoadStorage(ctx, db, flow.ID)
	if err != nil {
		return nil, err
	}

	if storage != nil {
		return nil, approval.ErrFormTableEnabled
	}

	taken, err := db.NewSelect().
		Model((*approval.FormStorage)(nil)).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("table_name", tableName) }).
		Exists(ctx)
	if err != nil {
		return nil, fmt.Errorf("check form storage name: %w", err)
	}

	if !taken {
		if taken, err = sqlmigration.TableExists(ctx, db, p.kind, MainTableName(tableName)); err != nil {
			return nil, fmt.Errorf("check form table: %w", err)
		}
	}

	if taken {
		return nil, approval.ErrFormTableNameTaken
	}

	storage = &approval.FormStorage{FlowID: flow.ID, TableName: tableName, LayoutRevision: currentLayout}
	if _, err := db.NewInsert().Model(storage).Exec(ctx); err != nil {
		return nil, fmt.Errorf("insert form storage: %w", err)
	}

	return storage, nil
}

// Enable turns table storage on for a flow and builds its tables from every
// instance, projected into the published version. A flow without a published
// version gets its tables when it first publishes one. A build that fails part
// way leaves table storage on, to be finished by Rebuild or taken back by
// Disable.
func (p *Projector) Enable(ctx context.Context, flowID, tableName string) (*Report, error) {
	// Checked before the published form is, whose detail tables' names depend
	// on it.
	if err := ValidateTableName(tableName); err != nil {
		return nil, err
	}

	report := newReport()

	err := p.withFlowLock(ctx, flowID, func(ctx context.Context) error {
		version, err := loadProjectable(ctx, p.db, flowID, tableName)
		if err != nil {
			return err
		}

		var (
			flow    *approval.Flow
			storage *approval.FormStorage
		)

		// The flow row lock orders this against a deploy and a business kind
		// assignment, which both depend on whether the flow has table storage.
		if err := p.db.RunInTx(ctx, func(ctx context.Context, tx orm.DB) error {
			if flow, err = loadFlow(ctx, tx, flowID, func(q orm.SelectQuery) { q.ForUpdate() }); err != nil {
				return err
			}

			storage, err = p.Reserve(ctx, tx, flow, tableName)

			return err
		}); err != nil {
			return err
		}

		if version == nil {
			return nil
		}

		report, err = p.align(ctx, flow, storage, version)

		return err
	})
	if err != nil {
		return nil, err
	}

	return report, nil
}

// PreviewEnable reports what Enable would write for a flow — how many
// instances, and which of their values do not fit the published version's
// columns and would be written as NULL — without writing anything.
func (p *Projector) PreviewEnable(ctx context.Context, flowID string) (*Report, error) {
	flow, err := loadFlow(ctx, p.db, flowID)
	if err != nil {
		return nil, err
	}

	if flow.BusinessKind != nil {
		return nil, approval.ErrFormTableNotApplicable
	}

	// Only the values matter here, so the tables need no name; Enable checks
	// the detail tables' names once one is chosen.
	version, err := loadProjectable(ctx, p.db, flowID, "")
	if err != nil {
		return nil, err
	}

	report := newReport()
	if version == nil {
		return report, nil
	}

	c, err := p.buildChain(ctx, p.db, "", version)
	if err != nil {
		return nil, err
	}

	tables, err := c.layout("", currentLayout)
	if err != nil {
		return nil, err
	}

	failures := newTally()

	if err := p.scanInstances(ctx, flowID, func(instances []approval.Instance) {
		items := c.projectAll(ctx, instances, failures)
		for _, table := range tables {
			projectionRows(table, items)
		}

		report.InstanceCount += len(instances)
	}); err != nil {
		return nil, err
	}

	report.Failures = failures.list()

	return report, nil
}

// Disable turns table storage off for a flow and drops its tables. The
// instances' form data is untouched, so turning it on again builds the same
// tables.
func (p *Projector) Disable(ctx context.Context, flowID string) error {
	return p.withFlowLock(ctx, flowID, func(ctx context.Context) error {
		storage, err := p.requireStorage(ctx, flowID)
		if err != nil {
			return err
		}

		version, err := loadPublishedVersion(ctx, p.db, flowID)
		if err != nil {
			return err
		}

		return p.dropTables(ctx, storage, version, func(ctx context.Context, db orm.DB) error {
			if _, err := db.NewDelete().Model(storage).WherePK().Exec(ctx); err != nil {
				return fmt.Errorf("delete form storage: %w", err)
			}

			return nil
		})
	})
}

// Rebuild drops a flow's projection tables and builds them again from every
// instance, projected into the published version. It recovers from an
// interrupted Enable, from an abandoned interrupted publish, from derivation
// rules changed by a framework upgrade, and from a corrected conversion rule.
func (p *Projector) Rebuild(ctx context.Context, flowID string) (*Report, error) {
	var report *Report

	err := p.withFlowLock(ctx, flowID, func(ctx context.Context) error {
		storage, err := p.requireStorage(ctx, flowID)
		if err != nil {
			return err
		}

		version, err := loadPublishedVersion(ctx, p.db, flowID)
		if err != nil {
			return err
		}

		if version == nil {
			return approval.ErrNoPublishedVersion
		}

		flow, err := loadFlow(ctx, p.db, flowID)
		if err != nil {
			return err
		}

		if err := p.dropTables(ctx, storage, version, func(ctx context.Context, db orm.DB) error {
			return recordMirror(ctx, db, storage, nil, false)
		}); err != nil {
			return err
		}

		report, err = p.align(ctx, flow, storage, version)

		return err
	})

	return report, err
}

// requireStorage loads the table storage of a flow that must have it.
func (p *Projector) requireStorage(ctx context.Context, flowID string) (*approval.FormStorage, error) {
	storage, err := LoadStorage(ctx, p.db, flowID)
	if err != nil {
		return nil, err
	}

	if storage == nil {
		return nil, approval.ErrFormTableNotEnabled
	}

	return storage, nil
}

// dropTables drops every table a flow may have — those it mirrors, and those
// of the published version (nil when none is), which an interrupted build may
// have left behind — and records it.
func (p *Projector) dropTables(
	ctx context.Context,
	storage *approval.FormStorage,
	published *approval.FlowVersion,
	record func(context.Context, orm.DB) error,
) error {
	tables, err := p.mirroredTables(ctx, storage)
	if err != nil {
		return err
	}

	if published != nil {
		c, err := p.buildChain(ctx, p.db, storage.TableName, published)
		if err != nil {
			return err
		}

		built, err := c.layout("", currentLayout)
		if err != nil {
			return err
		}

		tables = append(tables, built...)
	}

	return p.ddlScope(ctx, func(ctx context.Context, db orm.DB) error {
		for _, table := range tables {
			if _, err := db.NewRaw(dropTableStatement(table.Name)).Exec(ctx); err != nil {
				return fmt.Errorf("drop projection table %q: %w", table.Name, err)
			}
		}

		return record(ctx, db)
	})
}

// loadProjectable loads the published version table storage would mirror, nil
// when none is, and refuses one whose fields cannot become columns or child
// tables under the given storage table name.
func loadProjectable(ctx context.Context, db orm.DB, flowID, tableName string) (*approval.FlowVersion, error) {
	version, err := loadPublishedVersion(ctx, db, flowID)
	if err != nil || version == nil {
		return nil, err
	}

	if err := ValidateTableFormSchema(tableName, version.FormFields); err != nil {
		return nil, fmt.Errorf("%w: %w", approval.ErrInvalidFormDesign, err)
	}

	return version, nil
}
