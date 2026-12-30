package migration

import (
	"fmt"
	"regexp"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/sqlmigration"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
)

// TestMigrationScripts is a smoke check that this module's embedded DDL resolves
// through the shared sqlmigration.LoadScript loader (the same one Migrate uses)
// and that every expected table is created in EVERY supported dialect — so the
// three scripts and expectedTables can never silently drift apart.
func TestMigrationScripts(t *testing.T) {
	for _, kind := range []config.DBKind{config.Postgres, config.MySQL, config.SQLite} {
		t.Run(string(kind), func(t *testing.T) {
			sql, err := sqlmigration.LoadScript(scripts, kind)
			require.NoErrorf(t, err, "Should load %s migration SQL", kind)

			for _, table := range expectedTables {
				// Trailing \b is a word boundary so one table name cannot
				// satisfy the assertion for another it prefixes.
				pattern := regexp.MustCompile("CREATE TABLE IF NOT EXISTS " + regexp.QuoteMeta(table) + "\\b")
				assert.Regexpf(t, pattern, sql, "%s script should create table %s", kind, table)
			}
		})
	}

	t.Run("UnsupportedKind", func(t *testing.T) {
		_, err := sqlmigration.LoadScript(scripts, "unknown")
		require.Error(t, err, "Should error for unsupported database kind")
		assert.Contains(t, err.Error(), "unsupported database kind", "Should include kind info in error")
	})
}

// TestAddedColumns emulates a schema an earlier release created — every
// addedColumn missing from a table that already holds rows — and asserts that
// Verify refuses it with the forward remedy, Migrate restores the columns
// without disturbing the rows, and a repeated Migrate is a no-op.
func TestAddedColumns(t *testing.T) {
	testx.ForEachDB(t, func(t *testing.T, env *testx.DBEnv) {
		require.NoError(t, Migrate(env.Ctx, env.DB, env.DS.Kind), "Schema should provision")
		require.NoError(t, Verify(env.Ctx, env.DB, env.DS.Kind), "A fresh schema should declare every added column")

		fresh, err := sqlmigration.LoadTableColumns(env.Ctx, env.DB, env.DS.Kind, "apv_flow")
		require.NoError(t, err, "Should inspect fresh schema")
		require.NotContains(t, fresh, "binding_mode", "Fresh schemas omit retired columns")

		_, err = env.DB.NewRaw("ALTER TABLE apv_flow ADD COLUMN binding_mode VARCHAR(16) NOT NULL DEFAULT 'standalone'").Exec(env.Ctx)
		require.NoError(t, err, "Should emulate a legacy flow")
		require.NoError(t, Verify(env.Ctx, env.DB, env.DS.Kind), "A remaining legacy column must not prevent startup")

		keyColumn := "key"
		if env.DS.Kind == config.MySQL {
			keyColumn = "`key`"
		}

		for _, statement := range []string{
			"INSERT INTO apv_flow_category (id, tenant_id, code, name) VALUES ('category-1', 'tenant-1', 'category', 'Category')",
			"INSERT INTO apv_flow (id, tenant_id, category_id, code, name) VALUES ('flow-1', 'tenant-1', 'category-1', 'flow', 'Flow')",
			"INSERT INTO apv_flow_version (id, flow_id, version) VALUES ('version-1', 'flow-1', 1)",
			fmt.Sprintf("INSERT INTO apv_flow_node (id, flow_version_id, %s, kind, name) VALUES ('node-1', 'version-1', 'approval-1', 'approval', 'Review')", keyColumn),
		} {
			_, err := env.DB.NewRaw(statement).Exec(env.Ctx)
			require.NoError(t, err, "Fixture row should insert")
		}

		for _, column := range addedColumns {
			_, err := env.DB.NewRaw(fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", column.Table, column.Name)).Exec(env.Ctx)
			require.NoError(t, err, "Dropping %s.%s should emulate an older schema", column.Table, column.Name)
		}

		err = Verify(env.Ctx, env.DB, env.DS.Kind)
		require.ErrorIs(t, err, ErrSchemaOutdated, "An older schema should fail verification")
		assert.ErrorContains(t, err, "auto_migrate", "The error should name the forward remedy, not a recreate")

		require.NoError(t, Migrate(env.Ctx, env.DB, env.DS.Kind), "Migration should add the missing columns")
		require.NoError(t, Migrate(env.Ctx, env.DB, env.DS.Kind), "Migration should be idempotent")
		require.NoError(t, Verify(env.Ctx, env.DB, env.DS.Kind), "The upgraded schema should verify")

		upgraded, err := sqlmigration.LoadTableColumns(env.Ctx, env.DB, env.DS.Kind, "apv_flow")
		require.NoError(t, err, "Should inspect upgraded schema")
		assert.Equal(t, fresh, upgraded, "Upgrade should reproduce fresh flow columns")

		node := approval.FlowNode{ID: "node-1"}
		require.NoError(t, env.DB.NewSelect().Model(&node).WherePK().Scan(env.Ctx), "The existing node should survive the upgrade")
		assert.Equal(t, "Review", node.Name, "Existing node data should be unchanged")
		assert.Zero(t, node.PassCount, "Existing rows should take the column default")
		assert.Equal(t, approval.RejectUnreachable, node.RejectRule, "Existing nodes should go on rejecting as before")

		flow := approval.Flow{ID: "flow-1"}
		require.NoError(t, env.DB.NewSelect().Model(&flow).WherePK().Scan(env.Ctx), "The existing flow should survive the upgrade")
		assert.False(t, flow.IsShared, "An existing flow should stay a tenant flow")
	})
}

// TestStorageModeMovesToTheFlow upgrades a schema whose versions still carry a
// storage mode: table storage stays on where a flow has tables or a live
// version meant to have them, and a table name left over from neither is
// released rather than turning it on.
func TestStorageModeMovesToTheFlow(t *testing.T) {
	testx.ForEachDB(t, func(t *testing.T, env *testx.DBEnv) {
		require.NoError(t, Migrate(env.Ctx, env.DB, env.DS.Kind), "Schema should provision")

		statements := []string{
			"ALTER TABLE apv_flow_version ADD COLUMN storage_mode VARCHAR(8) NOT NULL DEFAULT 'json'",
			"INSERT INTO apv_flow_category (id, tenant_id, code, name) VALUES ('category-1', 'tenant-1', 'category', 'Category')",
		}

		for _, flow := range []string{"built", "unbuilt", "drafted", "switched_back", "idle"} {
			statements = append(statements, fmt.Sprintf(
				"INSERT INTO apv_flow (id, tenant_id, category_id, code, name) VALUES ('%s', 'tenant-1', 'category-1', '%s', '%s')", flow, flow, flow,
			))
		}

		for _, version := range [][5]string{
			{"built-1", "built", "1", "published", "table"},
			{"unbuilt-1", "unbuilt", "1", "published", "table"},
			{"drafted-1", "drafted", "1", "published", "json"},
			{"drafted-2", "drafted", "2", "draft", "table"},
			{"switched_back-1", "switched_back", "1", "archived", "table"},
			{"switched_back-2", "switched_back", "2", "published", "json"},
		} {
			statements = append(statements, fmt.Sprintf(
				"INSERT INTO apv_flow_version (id, flow_id, version, status, storage_mode) VALUES ('%s', '%s', %s, '%s', '%s')",
				version[0], version[1], version[2], version[3], version[4],
			))
		}

		statements = append(statements,
			"INSERT INTO apv_form_storage (id, flow_id, table_name, version_id) VALUES ('storage-1', 'built', 'built', 'built-1')",
			"INSERT INTO apv_form_storage (id, flow_id, table_name) VALUES ('storage-2', 'unbuilt', 'unbuilt')",
			"INSERT INTO apv_form_storage (id, flow_id, table_name) VALUES ('storage-3', 'drafted', 'drafted')",
			"INSERT INTO apv_form_storage (id, flow_id, table_name) VALUES ('storage-4', 'switched_back', 'switched_back')",
			"INSERT INTO apv_form_storage (id, flow_id, table_name) VALUES ('storage-5', 'idle', 'idle')",
		)

		for _, statement := range statements {
			_, err := env.DB.NewRaw(statement).Exec(env.Ctx)
			require.NoError(t, err, "Fixture statement should run: %s", statement)
		}

		require.NoError(t, Migrate(env.Ctx, env.DB, env.DS.Kind), "Migration should move the mode to the flow")
		require.NoError(t, Migrate(env.Ctx, env.DB, env.DS.Kind), "Migration should be idempotent")

		columns, err := sqlmigration.LoadTableColumns(env.Ctx, env.DB, env.DS.Kind, "apv_flow_version")
		require.NoError(t, err, "Should inspect the upgraded schema")
		assert.NotContains(t, columns, "storage_mode", "The version should no longer carry a storage mode")

		var enabled []approval.FormStorage
		require.NoError(t, env.DB.NewSelect().Model(&enabled).OrderBy("id").Scan(env.Ctx), "Should load the remaining storages")

		names := make([]string, 0, len(enabled))
		for _, storage := range enabled {
			names = append(names, storage.TableName)
		}

		assert.Equal(t, []string{"built", "unbuilt", "drafted"}, names, "Only flows meant to have tables should keep table storage")
	})
}

// formFieldsColumn matches a form_fields column definition — the column name
// followed by any JSON/text column type — inside the apv_flow_version CREATE
// TABLE. The (?s) flag lets .*? span the intervening column lines, and \s
// tolerance keeps it resilient to reformatting. Anchoring on the CREATE TABLE
// header (with a non-greedy reach to the first form_fields token) scopes the
// assertion to the table body: the postgres COMMENT ON COLUMN line naming the
// same column appears only after the statement closes.
var formFieldsColumn = regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS\s+apv_flow_version\s*\(.*?\bform_fields\b\s+(?:JSONB|JSON|TEXT)`)

// TestFlowVersionFormFieldsColumn guards the form_fields column: every dialect
// script must define it on apv_flow_version, so a dialect that forgets the
// deploy-derived field list (form_schema stored verbatim, form_fields the flat
// projection the framework reads) fails here instead of at first deploy on that
// database.
func TestFlowVersionFormFieldsColumn(t *testing.T) {
	for _, kind := range []config.DBKind{config.Postgres, config.MySQL, config.SQLite} {
		t.Run(string(kind), func(t *testing.T) {
			sql, err := sqlmigration.LoadScript(scripts, kind)
			require.NoErrorf(t, err, "Should load %s migration SQL", kind)

			assert.Regexpf(t, formFieldsColumn, sql,
				"%s apv_flow_version CREATE TABLE must define a form_fields column", kind)
		})
	}
}

// varcharWidth extracts a column's declared VARCHAR width from inside one
// CREATE TABLE body. The optional backticks make it work on the MySQL script
// too, and anchoring on the table header keeps a same-named column in another
// table (every table has an id, several have a key) out of the match.
func varcharWidth(t *testing.T, sql, table, column string) int {
	t.Helper()

	pattern := regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS\s+` + regexp.QuoteMeta(table) +
		`\s*\([^;]*?` + "`?" + regexp.QuoteMeta(column) + "`?" + `\s+VARCHAR\((\d+)\)`)

	match := pattern.FindStringSubmatch(sql)
	require.Lenf(t, match, 2, "Should find a VARCHAR width for %s.%s", table, column)

	width, err := strconv.Atoi(match[1])
	require.NoErrorf(t, err, "Should parse the width of %s.%s", table, column)

	return width
}

// branchHandleAllowance bounds the sourceHandle segment of an edge key. A
// condition branch id is `branch_<id>`, and branches live in
// apv_flow_node.branches (JSONB), so unlike the node keys NO column bounds it —
// this constant is the schema's own allowance for it.
const branchHandleAllowance = 32

// TestFlowEdgeKeyHoldsComposedNodeKeys guards the one column in this schema that
// stores a COMPOSITION rather than a value: apv_flow_edge.key is React Flow's
// edge id, `xy-edge__<source><sourceHandle>-<target>`, so it has to hold two
// node keys plus a branch handle plus the literal framing — while
// source_node_key / target_node_key each hold one node key and are correctly
// declared at apv_flow_node.key's own width.
//
// It was originally declared at that same component width, which fit only edges
// with no source handle (9 + 26 + 1 + 26 = 62 for today's generated keys); the
// first condition-branch edge overflowed it and failed the whole deploy.
//
// The requirement is derived from what the schema ALLOWS, not from what the
// current key generator emits: a node key may legitimately fill
// source_node_key, so anything narrower than the sum is a latent 22001.
func TestFlowEdgeKeyHoldsComposedNodeKeys(t *testing.T) {
	for _, kind := range []config.DBKind{config.Postgres, config.MySQL, config.SQLite} {
		t.Run(string(kind), func(t *testing.T) {
			sql, err := sqlmigration.LoadScript(scripts, kind)
			require.NoErrorf(t, err, "Should load %s migration SQL", kind)

			source := varcharWidth(t, sql, "apv_flow_edge", "source_node_key")
			target := varcharWidth(t, sql, "apv_flow_edge", "target_node_key")
			key := varcharWidth(t, sql, "apv_flow_edge", "key")

			required := len("xy-edge__") + source + branchHandleAllowance + len("-") + target

			assert.GreaterOrEqualf(t, key, required,
				"%s apv_flow_edge.key (%d) must hold xy-edge__ + source_node_key (%d) + a branch handle + - + target_node_key (%d) = %d",
				kind, key, source, target, required)
		})
	}

	t.Run("NodeKeyColumnsMatchTheirAuthority", func(t *testing.T) {
		for _, kind := range []config.DBKind{config.Postgres, config.MySQL, config.SQLite} {
			sql, err := sqlmigration.LoadScript(scripts, kind)
			require.NoErrorf(t, err, "Should load %s migration SQL", kind)

			authority := varcharWidth(t, sql, "apv_flow_node", "key")

			for _, column := range []string{"source_node_key", "target_node_key"} {
				assert.GreaterOrEqualf(t, varcharWidth(t, sql, "apv_flow_edge", column), authority,
					"%s apv_flow_edge.%s must hold anything apv_flow_node.key (%d) accepts", kind, column, authority)
			}
		}
	})
}

func TestBusinessProjectionSchemaContract(t *testing.T) {
	requiredColumns := map[string][]string{
		"apv_flow_version": {"business_binding"},
		"apv_instance":     {"business_projection_id"},
		"apv_business_projection": {
			"owner_instance_id",
			"applied_owner_instance_id",
			"target_hash",
			"consistency",
			"binding",
			"record_key",
			"desired_status",
			"desired_revision",
			"applied_revision",
			"status",
			"next_attempt_at",
			"lease_until",
		},
	}

	for _, kind := range []config.DBKind{config.Postgres, config.MySQL, config.SQLite} {
		t.Run(string(kind), func(t *testing.T) {
			sql, err := sqlmigration.LoadScript(scripts, kind)
			require.NoErrorf(t, err, "Should load %s migration SQL", kind)

			for table, columns := range requiredColumns {
				for _, column := range columns {
					pattern := regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS\s+` +
						regexp.QuoteMeta(table) + `\s*\([^;]*\b` + regexp.QuoteMeta(column) + `\b`)
					assert.Regexpf(t, pattern, sql,
						"%s table %s should define business projection column %s", kind, table, column)
				}
			}
		})
	}
}
