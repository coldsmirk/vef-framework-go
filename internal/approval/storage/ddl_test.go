package storage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/config"
)

func ddlTables(t *testing.T) (main, child tableSpec) {
	t.Helper()

	tables, err := buildTables("leave", "Leave's form", []approval.FormFieldDefinition{
		{Key: "reason", Kind: approval.FieldTextarea, Label: "Reason"},
		{Key: "items", Kind: approval.FieldTable, Label: "Items", Columns: []approval.FormFieldDefinition{
			{Key: "qty", Kind: approval.FieldNumber, ColumnType: approval.ColumnInteger, Label: "Qty"},
		}},
	})
	require.NoError(t, err, "The fields should derive tables")

	return tables[0], tables[1]
}

func TestCreateTableStatements(t *testing.T) {
	main, child := ddlTables(t)

	t.Run("Postgres", func(t *testing.T) {
		assert.Equal(t, []string{
			"CREATE TABLE apv_form_leave (\n" +
				"    id VARCHAR(32) PRIMARY KEY,\n" +
				"    instance_id VARCHAR(32) NOT NULL UNIQUE,\n" +
				"    flow_version_id VARCHAR(32) NOT NULL,\n" +
				"    reason TEXT,\n" +
				"    projected_at TIMESTAMP NOT NULL DEFAULT LOCALTIMESTAMP\n" +
				")",
			"COMMENT ON TABLE apv_form_leave IS 'Leave''s form'",
			"COMMENT ON COLUMN apv_form_leave.reason IS 'Reason'",
		}, createTableStatements(config.Postgres, main), "The main table is created unnamed-constrained, with comments after")

		statements := createTableStatements(config.Postgres, child)
		assert.Contains(t, statements[0], "instance_id VARCHAR(32) NOT NULL,", "A child table holds many rows per instance")
		assert.Contains(t, statements[0], "row_index BIGINT NOT NULL", "A child table orders its rows")
		assert.Contains(t, statements[0], "qty BIGINT,", "Data columns are nullable")
		assert.Equal(t, "CREATE INDEX ON apv_form_leave__items (instance_id)", statements[1], "The instance index is left unnamed")
		assert.Contains(t, statements, "COMMENT ON TABLE apv_form_leave__items IS 'Leave''s form - Items'", "The child is labeled")
	})

	t.Run("MySQL", func(t *testing.T) {
		statements := createTableStatements(config.MySQL, child)
		require.Len(t, statements, 1, "MySQL declares the index and comments inline")
		assert.Contains(t, statements[0], "qty BIGINT COMMENT 'Qty'", "Column comments are inline")
		assert.Contains(t, statements[0], "    INDEX (instance_id)\n)", "The instance index is declared inline and unnamed")
		assert.Contains(t, statements[0], ") COMMENT 'Leave''s form - Items'", "The table comment is inline")
		assert.Contains(t, statements[0], "projected_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP", "projected_at defaults to now")
	})

	t.Run("SQLite", func(t *testing.T) {
		statements := createTableStatements(config.SQLite, child)
		require.Len(t, statements, 2, "SQLite has no comments")
		assert.Contains(t, statements[0], "id TEXT PRIMARY KEY", "SQLite keys are text")
		assert.Equal(t, "CREATE INDEX "+sqliteIndexName("apv_form_leave__items")+" ON apv_form_leave__items (instance_id)", statements[1],
			"SQLite needs a named index, hashed from the table name")
		assert.Len(t, createTableStatements(config.SQLite, main), 1, "The main table needs no extra index")
	})
}

func TestAddColumnStatements(t *testing.T) {
	main, _ := ddlTables(t)
	reason, _ := main.column("reason")

	assert.Equal(t, []string{
		"ALTER TABLE apv_form_leave ADD COLUMN reason TEXT",
		"COMMENT ON COLUMN apv_form_leave.reason IS 'Reason'",
	}, addColumnStatements(config.Postgres, main, reason), "PostgreSQL comments in a second statement")
	assert.Equal(t, []string{"ALTER TABLE apv_form_leave ADD COLUMN reason TEXT COMMENT 'Reason'"},
		addColumnStatements(config.MySQL, main, reason), "MySQL comments inline")
	assert.Equal(t, []string{"ALTER TABLE apv_form_leave ADD COLUMN reason TEXT"},
		addColumnStatements(config.SQLite, main, reason), "SQLite has no comments")
}

func TestCommentStatements(t *testing.T) {
	main, _ := ddlTables(t)
	reason, _ := main.column("reason")

	stmt, ok := tableCommentStatement(config.MySQL, main)
	assert.True(t, ok, "MySQL sets table comments")
	assert.Equal(t, "ALTER TABLE apv_form_leave COMMENT = 'Leave''s form'", stmt, "MySQL alters the table comment")

	stmt, ok = columnCommentStatement(config.MySQL, main, reason)
	assert.True(t, ok, "MySQL sets column comments")
	assert.Equal(t, "ALTER TABLE apv_form_leave MODIFY COLUMN reason TEXT COMMENT 'Reason'", stmt,
		"MySQL restates the column definition")

	_, ok = tableCommentStatement(config.SQLite, main)
	assert.False(t, ok, "SQLite has no table comments")

	id, _ := main.column("id")
	_, ok = columnCommentStatement(config.Postgres, main, id)
	assert.False(t, ok, "A built-in column has no label to comment")
}

func TestQuoteComment(t *testing.T) {
	assert.Equal(t, `'it''s \n'`, quoteComment(config.Postgres, `it's \n`), "PostgreSQL doubles quotes only")
	assert.Equal(t, `'it''s \\n'`, quoteComment(config.MySQL, `it's \n`), "MySQL also doubles backslashes")
}

func TestDropStatements(t *testing.T) {
	assert.Equal(t, "DROP TABLE IF EXISTS apv_form_leave", dropTableStatement("apv_form_leave"), "Dropping tolerates a missing table")
	assert.Equal(t, "ALTER TABLE apv_form_leave DROP COLUMN note", dropColumnStatement("apv_form_leave", "note"), "Dropping a column")
}
