package storage

import (
	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/i18n"
)

// legacyNumberScale is the scale a number field without an explicit column
// type projects into.
const legacyNumberScale = 10

// ColumnShape is a projection column's dialect-independent type. A string
// column always carries its bound; an unbounded string is a text column.
type ColumnShape struct {
	Type   approval.ColumnDataType `json:"type"`
	Length int                     `json:"length,omitempty"`
	Scale  int                     `json:"scale,omitempty"`
}

// accepts reports whether every value a column of shape before can hold also
// fits s, so that data moves from before to s unchanged: the same shape, a
// widened string bound, string to text, integer to decimal, or more scale.
func (s ColumnShape) accepts(before ColumnShape) bool {
	if s == before {
		return true
	}

	switch s.Type {
	case approval.ColumnText:
		return before.Type == approval.ColumnString
	case approval.ColumnString:
		return before.Type == approval.ColumnString && s.Length >= before.Length
	case approval.ColumnDecimal:
		return before.Type == approval.ColumnInteger ||
			(before.Type == approval.ColumnDecimal && s.Scale >= before.Scale)
	default:
		return false
	}
}

// shapeOf resolves the column shape a form field projects into. The field's
// explicit column type wins; a field without one falls back by kind.
func shapeOf(field approval.FormFieldDefinition) ColumnShape {
	switch field.ColumnType {
	case "":
		switch field.Kind {
		case approval.FieldNumber:
			return ColumnShape{Type: approval.ColumnDecimal, Scale: legacyNumberScale}
		case approval.FieldDateRange:
			return ColumnShape{Type: approval.ColumnJSON}
		case approval.FieldBoolean:
			return ColumnShape{Type: approval.ColumnBoolean}
		default:
			return ColumnShape{Type: approval.ColumnText}
		}

	case approval.ColumnString:
		if field.Validation != nil && field.Validation.MaxLength != nil && *field.Validation.MaxLength > 0 {
			return ColumnShape{Type: approval.ColumnString, Length: *field.Validation.MaxLength}
		}

		if field.Kind == approval.FieldDate {
			if length := field.Granularity.MaxLength(); length > 0 {
				return ColumnShape{Type: approval.ColumnString, Length: length}
			}
		}

		return ColumnShape{Type: approval.ColumnText}

	case approval.ColumnDecimal:
		scale := 0
		if field.Scale != nil && *field.Scale > 0 {
			scale = *field.Scale
		}

		return ColumnShape{Type: approval.ColumnDecimal, Scale: scale}

	case approval.ColumnInteger, approval.ColumnBoolean, approval.ColumnDate,
		approval.ColumnDatetime, approval.ColumnJSON, approval.ColumnText:
		return ColumnShape{Type: field.ColumnType}

	default:
		return ColumnShape{Type: approval.ColumnText}
	}
}

// columnRole tells a built-in column from a data column.
type columnRole int

const (
	roleData columnRole = iota
	roleID
	roleInstanceID
	roleFlowVersionID
	roleRowIndex
	roleProjectedAt
)

// columnSpec is one physical column of a projection table.
type columnSpec struct {
	Name  string
	Role  columnRole
	Shape ColumnShape
	// SourceKey is the row key a data column reads; a fixed-row cell column
	// reads "<cell>.value" or "<cell>.label".
	SourceKey string
	// Label is the column comment.
	Label string
}

// continues reports whether next holds the same values as c: the same field in
// the same shape. Two field keys may share a column name.
func (c columnSpec) continues(next columnSpec) bool {
	return c.SourceKey == next.SourceKey && c.Shape == next.Shape
}

// tableSpec is one physical projection table: the main table (FieldKey
// empty) or the child table of one detail-table field.
type tableSpec struct {
	Name     string
	FieldKey string
	Label    string
	Columns  []columnSpec
}

// IsChild reports whether the table projects a detail-table field.
func (t tableSpec) IsChild() bool { return t.FieldKey != "" }

// column finds a column by name.
func (t tableSpec) column(name string) (columnSpec, bool) {
	for _, column := range t.Columns {
		if column.Name == name {
			return column, true
		}
	}

	return columnSpec{}, false
}

// buildTables derives a flow's projection tables from the structure of the
// version they mirror: the main table holds one row per instance with a
// column per scalar field, and each detail table gets a child table with one
// row per detail line. flowName labels the tables in comments.
func buildTables(tableName, flowName string, fields []projectedField) []tableSpec {
	main := tableSpec{
		Name:    MainTableName(tableName),
		Label:   flowName,
		Columns: []columnSpec{builtinColumn(roleID), builtinColumn(roleInstanceID), builtinColumn(roleFlowVersionID)},
	}
	tables := []tableSpec{main}

	for _, field := range fields {
		if field.Class == classTable {
			tables = append(tables, buildChildTable(tableName, flowName, field))

			continue
		}

		tables[0].Columns = append(tables[0].Columns, dataColumns(field)...)
	}

	tables[0].Columns = append(tables[0].Columns, builtinColumn(roleProjectedAt))

	return tables
}

func buildChildTable(tableName, flowName string, field projectedField) tableSpec {
	child := tableSpec{
		Name:     childTableName(tableName, field.Key),
		FieldKey: field.Key,
		Label:    commentLabel(field, field.Label),
		Columns:  []columnSpec{builtinColumn(roleID), builtinColumn(roleInstanceID), builtinColumn(roleRowIndex)},
	}

	if flowName != "" {
		child.Label = flowName + " - " + child.Label
	}

	for _, column := range field.Columns {
		child.Columns = append(child.Columns, dataColumns(column)...)
	}

	child.Columns = append(child.Columns, builtinColumn(roleProjectedAt))

	return child
}

// builtinColumns names each column the projection maintains itself and the
// message commenting it.
var builtinColumns = map[columnRole]struct{ name, message string }{
	roleID:            {columnID, "approval_form_table_column_id"},
	roleInstanceID:    {columnInstanceID, "approval_form_table_column_instance_id"},
	roleFlowVersionID: {columnFlowVersionID, "approval_form_table_column_flow_version_id"},
	roleRowIndex:      {columnRowIndex, "approval_form_table_column_row_index"},
	roleProjectedAt:   {columnProjectedAt, "approval_form_table_column_projected_at"},
}

// builtinColumn is a built-in column, commented in the configured language so
// a report author reading the tables needs no key.
func builtinColumn(role columnRole) columnSpec {
	column := builtinColumns[role]

	return columnSpec{Name: column.name, Role: role, Label: i18n.T(column.message)}
}

// dataColumns are the columns a scalar field or detail-table row key projects
// into: its own, or a fixed-row cell's code and name.
func dataColumns(field projectedField) []columnSpec {
	names := physicalNames(field)
	if field.Class != classCell {
		return []columnSpec{{Name: names[0], Shape: field.Shape, SourceKey: field.Key, Label: commentLabel(field, field.Label)}}
	}

	text := ColumnShape{Type: approval.ColumnText}
	data := map[string]any{"label": field.Label}

	return []columnSpec{
		{Name: names[0], Shape: text, SourceKey: field.Key + ".value", Label: commentLabel(field, i18n.T("approval_form_table_column_cell_value", data))},
		{Name: names[1], Shape: text, SourceKey: field.Key + ".label", Label: commentLabel(field, i18n.T("approval_form_table_column_cell_label", data))},
	}
}

// commentLabel is a label as the comment of a field's column or table shows
// it: a retired field's says so, since new rows leave it NULL.
func commentLabel(field projectedField, label string) string {
	if !field.IsRetired {
		return label
	}

	return i18n.T("approval_form_table_column_retired", map[string]any{"label": label})
}
