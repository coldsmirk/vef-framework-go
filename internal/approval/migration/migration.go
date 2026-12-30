package migration

import (
	"context"
	"embed"
	"fmt"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/sqlmigration"
	"github.com/coldsmirk/vef-framework-go/orm"
)

//go:embed scripts/*.sql
var scripts embed.FS

// expectedTables lists all tables the approval module requires.
var expectedTables = []string{
	"apv_flow_category",
	"apv_flow",
	"apv_flow_initiator",
	"apv_flow_version",
	"apv_flow_node",
	"apv_flow_node_assignee",
	"apv_flow_node_cc",
	"apv_flow_edge",
	"apv_instance",
	"apv_submission_key",
	"apv_business_projection",
	"apv_node_visit",
	"apv_task",
	"apv_action_log",
	"apv_cc_record",
	"apv_delegation",
	"apv_form_snapshot",
	"apv_urge_record",
	"apv_annotation",
	"apv_void_record",
	"apv_form_storage",
}

// obsoleteTables lists tables that earlier versions of the approval
// module created but no longer uses. Migrate drops them unconditionally:
// apv_event_outbox / apv_parallel_record were replaced by the
// framework-level outbox, and apv_flow_form_field was dead DDL — form
// schemas live in apv_flow_version.form_schema (JSONB) and no code ever
// read or wrote the table.
var obsoleteTables = []string{
	"apv_event_outbox",
	"apv_parallel_record",
	"apv_flow_form_field",
}

// jsonColumn spells a JSON document column on the dialects that have a type
// for one; the others keep it as text.
var jsonColumn = map[config.DBKind]string{config.Postgres: "JSONB", config.MySQL: "JSON"}

// addedColumns are the approval columns introduced after their table first
// shipped: Migrate adds them to an existing table and Verify requires them.
var addedColumns = []sqlmigration.AddedColumn{
	{Table: "apv_flow", Name: "void_policy", Definition: "VARCHAR(16) NOT NULL DEFAULT 'disabled'", Comment: "Void Policy"},
	{Table: "apv_flow", Name: "void_flow_code", Definition: "VARCHAR(64)", Comment: "Void Request Flow Code"},
	{Table: "apv_flow", Name: "business_kind", Definition: "VARCHAR(64)", Comment: "Business Kind"},
	{Table: "apv_flow_version", Name: "business_kind", Definition: "VARCHAR(64)", Comment: "Business Kind"},
	{Table: "apv_instance", Name: "business_kind", Definition: "VARCHAR(64)", Comment: "Business Kind"},
	{Table: "apv_flow_node", Name: "pass_count", Definition: "INTEGER NOT NULL DEFAULT 0", Comment: "Pass Count"},
	{Table: "apv_flow", Name: "initiation_window", Definition: "TEXT", DialectDefinitions: jsonColumn, Comment: "Initiation Window"},
	{Table: "apv_flow", Name: "is_shared", Definition: "BOOLEAN NOT NULL DEFAULT false", Comment: "Shared"},
	{Table: "apv_task", Name: "predecessor_id", Definition: "VARCHAR(32)", Comment: "Predecessor"},
	{Table: "apv_task", Name: "predecessor_name", Definition: "VARCHAR(128)", Comment: "Predecessor Name"},
	{Table: "apv_task", Name: "predecessor_department_id", Definition: "VARCHAR(32)", Comment: "Predecessor Dept"},
	{Table: "apv_task", Name: "predecessor_department_name", Definition: "VARCHAR(128)", Comment: "Predecessor Dept Name"},
	{Table: "apv_task", Name: "handover_reason", Definition: "VARCHAR(64)", Comment: "Handover Reason"},
	{Table: "apv_flow_version", Name: "form_migration", Definition: "TEXT", DialectDefinitions: jsonColumn, Comment: "Form Migration"},
	{Table: "apv_flow_node", Name: "group_quorum", Definition: "TEXT", DialectDefinitions: jsonColumn, Comment: "Group Quorum"},
	{Table: "apv_task", Name: "assignee_rule_ids", Definition: "TEXT", DialectDefinitions: jsonColumn, Comment: "Assignee Rules"},
	{Table: "apv_task", Name: "approver_groups", Definition: "TEXT", DialectDefinitions: jsonColumn, Comment: "Approver Groups"},
	{Table: "apv_flow_node", Name: "reject_rule", Definition: "VARCHAR(16) NOT NULL DEFAULT 'unreachable'", Comment: "Reject Rule"},
	{Table: "apv_form_storage", Name: "layout_revision", Definition: "INTEGER NOT NULL DEFAULT 1", Comment: "Layout Revision"},
}

// releaseIdleTableNames settles which flows keep table storage as the storage
// mode moves from the version to the flow, where an apv_form_storage row turns
// it on: a name saved for a flow that has no tables and no live table-mode
// version was idle, and must not turn it on.
const releaseIdleTableNames = `
DELETE FROM apv_form_storage
WHERE version_id IS NULL
  AND NOT EXISTS (
    SELECT 1 FROM apv_flow_version v
    WHERE v.flow_id = apv_form_storage.flow_id AND v.status <> 'archived' AND v.storage_mode = 'table'
  )`

// Migrate runs the approval module's DDL migration for the given
// database kind. Obsolete tables from earlier revisions are dropped
// before the schema probe so upgrades stay clean.
//
// The scripts' CREATE TABLE IF NOT EXISTS statements provision missing tables,
// and addedColumns brings an existing table up to date. Nothing else about an
// existing table is migrated: Verify reports any other drift as
// ErrSchemaOutdated.
func Migrate(ctx context.Context, db orm.DB, kind config.DBKind) error {
	return sqlmigration.Run(ctx, db, sqlmigration.Plan{
		Label:          "approval",
		Kind:           kind,
		Scripts:        scripts,
		ExpectedTables: expectedTables,
		Pre:            []func(ctx context.Context, db orm.DB) error{dropObsoleteTables},
		AddedColumns:   addedColumns,
		RetiredColumns: []sqlmigration.RetiredColumn{
			{Table: "apv_flow", Name: "binding_mode"},
			{Table: "apv_flow", Name: "business_binding"},
			{Table: "apv_flow_version", Name: "storage_mode", Before: releaseIdleTableNames},
		},
	})
}

// dropObsoleteTables removes tables retired in past schema revisions.
// IF EXISTS keeps the statement idempotent across both fresh and
// upgraded databases.
func dropObsoleteTables(ctx context.Context, db orm.DB) error {
	for _, table := range obsoleteTables {
		if _, err := db.NewRaw("DROP TABLE IF EXISTS " + table).Exec(ctx); err != nil {
			return fmt.Errorf("drop %s: %w", table, err)
		}
	}

	return nil
}
