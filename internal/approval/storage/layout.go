package storage

import (
	"cmp"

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

// cellShape is the shape a fixed-row {value, label} cell carries through a
// conversion; it projects into two text columns.
var cellShape = ColumnShape{Type: approval.ColumnJSON}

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

// rowKey is one key of a detail-table row a conversion carries: a column, or
// a fixed-row group or item cell.
type rowKey struct {
	Key   string
	Shape ColumnShape
}

// rowKeys lists the keys of a detail-table field's rows: the fixed-row cells
// first, then the columns.
func rowKeys(field approval.FormFieldDefinition) []rowKey {
	keys := make([]rowKey, 0, len(field.Columns)+2)

	if field.FixedRows != nil {
		if field.FixedRows.Grouped != nil {
			keys = append(keys, rowKey{Key: field.FixedRows.Grouped.Key, Shape: cellShape})
		}

		keys = append(keys, rowKey{Key: field.FixedRows.ItemKey, Shape: cellShape})
	}

	for _, column := range field.Columns {
		keys = append(keys, rowKey{Key: column.Key, Shape: shapeOf(column)})
	}

	return keys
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

// buildTables derives a flow's projection tables from the form fields of the
// version they mirror: the main table holds one row per instance with a
// column per scalar field, and each detail-table field gets a child table
// with one row per detail line. flowName labels the tables in comments.
func buildTables(tableName, flowName string, fields []approval.FormFieldDefinition) ([]tableSpec, error) {
	if err := ValidateTableFormSchema(fields); err != nil {
		return nil, err
	}

	main := tableSpec{
		Name:    MainTableName(tableName),
		Label:   flowName,
		Columns: []columnSpec{builtinColumn(roleID), builtinColumn(roleInstanceID), builtinColumn(roleFlowVersionID)},
	}
	tables := []tableSpec{main}

	for _, field := range fields {
		if field.Kind == approval.FieldTable {
			tables = append(tables, buildChildTable(tableName, flowName, field))

			continue
		}

		tables[0].Columns = append(tables[0].Columns, dataColumn(field))
	}

	tables[0].Columns = append(tables[0].Columns, builtinColumn(roleProjectedAt))

	return tables, nil
}

func buildChildTable(tableName, flowName string, field approval.FormFieldDefinition) tableSpec {
	label := fieldLabel(field)
	child := tableSpec{
		Name:     childTableName(tableName, field.Key),
		FieldKey: field.Key,
		Label:    label,
		Columns:  []columnSpec{builtinColumn(roleID), builtinColumn(roleInstanceID), builtinColumn(roleRowIndex)},
	}

	if flowName != "" {
		child.Label = flowName + " - " + label
	}

	if rows := field.FixedRows; rows != nil {
		if rows.Grouped != nil {
			child.Columns = append(child.Columns, cellColumns(rows.Grouped.Key, i18n.T("approval_form_table_column_group"))...)
		}

		child.Columns = append(child.Columns, cellColumns(rows.ItemKey, cmp.Or(rows.ItemTitle, rows.ItemKey))...)
	}

	for _, column := range field.Columns {
		child.Columns = append(child.Columns, dataColumn(column))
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

func dataColumn(field approval.FormFieldDefinition) columnSpec {
	return columnSpec{
		Name:      sanitizeForIdentifier(field.Key),
		Shape:     shapeOf(field),
		SourceKey: field.Key,
		Label:     fieldLabel(field),
	}
}

func cellColumns(cellKey, label string) []columnSpec {
	valueCol, labelCol := fixedRowColumnNames(cellKey)
	text := ColumnShape{Type: approval.ColumnText}
	data := map[string]any{"label": label}

	return []columnSpec{
		{Name: valueCol, Shape: text, SourceKey: cellKey + ".value", Label: i18n.T("approval_form_table_column_cell_value", data)},
		{Name: labelCol, Shape: text, SourceKey: cellKey + ".label", Label: i18n.T("approval_form_table_column_cell_label", data)},
	}
}

func fieldLabel(field approval.FormFieldDefinition) string {
	return cmp.Or(field.Label, field.Key)
}
