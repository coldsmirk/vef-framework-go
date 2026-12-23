package storage

import (
	"fmt"
	"strings"

	"github.com/coldsmirk/vef-framework-go/config"
)

// The DDL renderers interpolate table and column names: buildTables composes
// them only from a validated storage table name and field keys that passed
// ValidateTableFormSchema or, for a retired field, namePool.admit. Comments are user text and go through
// quoteComment, since DDL cannot bind arguments.

// createTableStatements renders the CREATE TABLE of a projection table and,
// where the dialect needs separate statements, its instance_id index and
// comments. Constraints and indexes are left unnamed where the dialect picks
// a unique name itself: names derived from long table names would truncate
// into collisions.
func createTableStatements(kind config.DBKind, table tableSpec) []string {
	t := typesFor(kind)
	lines := make([]string, 0, len(table.Columns)+1)

	for _, column := range table.Columns {
		line := "    " + column.Name + " " + columnDefinition(kind, t, table, column)
		if kind == config.MySQL && column.Label != "" {
			line += " COMMENT " + quoteComment(kind, column.Label)
		}

		lines = append(lines, line)
	}

	if table.IsChild() && kind == config.MySQL {
		lines = append(lines, "    INDEX ("+columnInstanceID+")")
	}

	create := fmt.Sprintf("CREATE TABLE %s (\n%s\n)", table.Name, strings.Join(lines, ",\n"))
	if kind == config.MySQL && table.Label != "" {
		create += " COMMENT " + quoteComment(kind, table.Label)
	}

	statements := []string{create}

	if table.IsChild() {
		switch kind {
		case config.Postgres:
			statements = append(statements, fmt.Sprintf("CREATE INDEX ON %s (%s)", table.Name, columnInstanceID))
		case config.SQLite:
			statements = append(statements, fmt.Sprintf("CREATE INDEX %s ON %s (%s)", sqliteIndexName(table.Name), table.Name, columnInstanceID))
		}
	}

	if kind == config.Postgres {
		if stmt, ok := tableCommentStatement(kind, table); ok {
			statements = append(statements, stmt)
		}

		for _, column := range table.Columns {
			if stmt, ok := columnCommentStatement(kind, table, column); ok {
				statements = append(statements, stmt)
			}
		}
	}

	return statements
}

// columnDefinition renders a column's type and constraints. Data columns are
// nullable: one table holds the rows of every version, and required-ness is
// the form validator's to enforce.
func columnDefinition(kind config.DBKind, t sqlTypes, table tableSpec, column columnSpec) string {
	switch column.Role {
	case roleID:
		return t.pk + " PRIMARY KEY"
	case roleInstanceID:
		// The main table holds one row per instance; a child table one row
		// per detail line.
		if table.IsChild() {
			return t.id + " NOT NULL"
		}

		return t.id + " NOT NULL UNIQUE"

	case roleFlowVersionID:
		return t.id + " NOT NULL"
	case roleRowIndex:
		return t.integer + " NOT NULL"
	case roleProjectedAt:
		return t.timestamp + " NOT NULL DEFAULT " + t.now
	default:
		return sqlType(kind, t, column.Shape)
	}
}

// addColumnStatements renders adding a data column, with its comment.
func addColumnStatements(kind config.DBKind, table tableSpec, column columnSpec) []string {
	definition := column.Name + " " + columnDefinition(kind, typesFor(kind), table, column)
	if kind == config.MySQL && column.Label != "" {
		definition += " COMMENT " + quoteComment(kind, column.Label)
	}

	statements := []string{fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s", table.Name, definition)}

	if stmt, ok := columnCommentStatement(kind, table, column); ok && kind == config.Postgres {
		statements = append(statements, stmt)
	}

	return statements
}

func dropTableStatement(name string) string {
	return "DROP TABLE IF EXISTS " + name
}

func dropColumnStatement(table, column string) string {
	return fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", table, column)
}

// tableCommentStatement renders setting a table's comment; SQLite has none.
func tableCommentStatement(kind config.DBKind, table tableSpec) (string, bool) {
	switch kind {
	case config.Postgres:
		return fmt.Sprintf("COMMENT ON TABLE %s IS %s", table.Name, quoteComment(kind, table.Label)), true
	case config.MySQL:
		return fmt.Sprintf("ALTER TABLE %s COMMENT = %s", table.Name, quoteComment(kind, table.Label)), true
	default:
		return "", false
	}
}

// columnCommentStatement renders setting a column's comment; SQLite has none.
// MySQL restates the column definition, so there it serves data columns
// alone, whose definition is their type: a built-in column's carries its key,
// and MySQL comments it inline when its table is created.
func columnCommentStatement(kind config.DBKind, table tableSpec, column columnSpec) (string, bool) {
	if column.Label == "" {
		return "", false
	}

	switch kind {
	case config.Postgres:
		return fmt.Sprintf("COMMENT ON COLUMN %s.%s IS %s", table.Name, column.Name, quoteComment(kind, column.Label)), true
	case config.MySQL:
		return fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s %s COMMENT %s",
			table.Name, column.Name, columnDefinition(kind, typesFor(kind), table, column), quoteComment(kind, column.Label)), true
	default:
		return "", false
	}
}

// quoteComment renders user text as a string literal: single quotes double,
// and MySQL, which reads backslash escapes in literals by default, also gets
// its backslashes doubled.
func quoteComment(kind config.DBKind, s string) string {
	if kind == config.MySQL {
		s = strings.ReplaceAll(s, `\`, `\\`)
	}

	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
