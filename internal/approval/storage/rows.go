package storage

import (
	"context"
	"fmt"
	"strings"

	"github.com/coldsmirk/vef-framework-go/id"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// maxBindArgs bounds the arguments of one generated statement, well under
// every dialect's limit (SQLite 32766, PostgreSQL and MySQL 65535), so a
// large detail table is inserted in several statements.
const maxBindArgs = 10000

// projected is one instance's form data in the structure of the version the
// tables mirror, and where its values that do not fit are reported.
type projected struct {
	instanceID string
	versionID  string
	data       map[string]any
	misfit     misfitFunc
}

// writeProjection replaces the rows of the given instances in every table:
// the delete clears each instance's previous projection, the inserts write
// the current one. Replace-never-append keeps repeated writes from stacking.
func writeProjection(ctx context.Context, db orm.DB, tables []tableSpec, items []projected) error {
	if len(items) == 0 {
		return nil
	}

	instanceIDs := make([]any, len(items))
	for i, item := range items {
		instanceIDs[i] = item.instanceID
	}

	for _, table := range tables {
		if _, err := db.NewRaw(
			fmt.Sprintf("DELETE FROM %s WHERE instance_id IN (%s)", table.Name, placeholders(len(instanceIDs))),
			instanceIDs...,
		).Exec(ctx); err != nil {
			return fmt.Errorf("clear rows of %q: %w", table.Name, err)
		}

		if err := insertRows(ctx, db, table, projectionRows(table, items)); err != nil {
			return err
		}
	}

	return nil
}

// projectionRows binds the rows the instances project into one table,
// reporting each value that does not fit its column to its instance's misfit.
func projectionRows(table tableSpec, items []projected) [][]any {
	var rows [][]any

	for _, item := range items {
		for i, row := range tableRows(table, item.data, item.misfit) {
			rows = append(rows, rowArgs(table, item, i, row))
		}
	}

	return rows
}

// tableRows resolves the rows one table projects: the whole data as the main
// table's single row, or a detail-table field's row list for a child table.
func tableRows(table tableSpec, data map[string]any, misfit misfitFunc) []map[string]any {
	if !table.IsChild() {
		return []map[string]any{data}
	}

	return asRows(table.FieldKey, data[table.FieldKey], misfit)
}

// rowArgs binds one row's values in column order; projected_at is left to its
// database default.
func rowArgs(table tableSpec, item projected, rowIndex int, row map[string]any) []any {
	args := make([]any, 0, len(table.Columns))

	for _, column := range table.Columns {
		switch column.Role {
		case roleProjectedAt:
			continue
		case roleID:
			args = append(args, id.Generate())
		case roleInstanceID:
			args = append(args, item.instanceID)
		case roleFlowVersionID:
			args = append(args, item.versionID)
		case roleRowIndex:
			args = append(args, rowIndex)
		default:
			raw, present := lookupRowValue(row, column.SourceKey)
			if !present {
				args = append(args, nil)

				continue
			}

			value, ok := fit(column.Shape, raw)
			if !ok {
				item.misfit(qualifiedKey(table, column.SourceKey), raw)
			}

			args = append(args, value)
		}
	}

	return args
}

// insertRows writes rows with multi-row INSERTs of at most maxBindArgs
// arguments each.
func insertRows(ctx context.Context, db orm.DB, table tableSpec, rows [][]any) error {
	if len(rows) == 0 {
		return nil
	}

	names := make([]string, 0, len(table.Columns))
	for _, column := range table.Columns {
		if column.Role != roleProjectedAt {
			names = append(names, column.Name)
		}
	}

	rowPlaceholder := "(" + placeholders(len(names)) + ")"
	perStatement := max(1, maxBindArgs/len(names))

	for start := 0; start < len(rows); start += perStatement {
		chunk := rows[start:min(start+perStatement, len(rows))]
		values := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)*len(names))

		for i, row := range chunk {
			values[i] = rowPlaceholder

			args = append(args, row...)
		}

		if _, err := db.NewRaw(
			fmt.Sprintf("INSERT INTO %s (%s) VALUES %s", table.Name, strings.Join(names, ", "), strings.Join(values, ", ")),
			args...,
		).Exec(ctx); err != nil {
			return fmt.Errorf("insert rows into %q: %w", table.Name, err)
		}
	}

	return nil
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

// lookupRowValue reads a column's value from a row. Direct keys are tried
// first; a dotted key ("<cell>.value") reads one nested object level.
func lookupRowValue(row map[string]any, key string) (any, bool) {
	if raw, ok := row[key]; ok {
		return raw, true
	}

	parent, child, hasDot := strings.Cut(key, ".")
	if !hasDot {
		return nil, false
	}

	nested, ok := row[parent].(map[string]any)
	if !ok {
		return nil, false
	}

	raw, present := nested[child]

	return raw, present
}

func qualifiedKey(table tableSpec, key string) string {
	if table.IsChild() {
		return table.FieldKey + "." + key
	}

	return key
}
