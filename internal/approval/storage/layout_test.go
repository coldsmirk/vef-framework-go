package storage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/i18n"
)

func columnNames(table tableSpec) []string {
	names := make([]string, len(table.Columns))
	for i, column := range table.Columns {
		names[i] = column.Name
	}

	return names
}

func TestColumnShapeAccepts(t *testing.T) {
	text := ColumnShape{Type: approval.ColumnText}
	str := func(n int) ColumnShape { return ColumnShape{Type: approval.ColumnString, Length: n} }
	dec := func(scale int) ColumnShape { return ColumnShape{Type: approval.ColumnDecimal, Scale: scale} }
	integer := ColumnShape{Type: approval.ColumnInteger}
	date := ColumnShape{Type: approval.ColumnDate}

	cases := []struct {
		name          string
		before, after ColumnShape
		want          bool
	}{
		{"SameShape", date, date, true},
		{"WidenedString", str(10), str(20), true},
		{"NarrowedString", str(20), str(10), false},
		{"StringToText", str(10), text, true},
		{"TextToString", text, str(10), false},
		{"IntegerToDecimal", integer, dec(2), true},
		{"DecimalToInteger", dec(0), integer, false},
		{"MoreScale", dec(2), dec(4), true},
		{"LessScale", dec(4), dec(2), false},
		{"TextToDate", text, date, false},
		{"DateToText", date, text, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.after.accepts(tc.before), "Whether %v takes every value of %v", tc.after, tc.before)
		})
	}
}

func TestShapeOf(t *testing.T) {
	maxLen := 50
	scale := 2

	cases := []struct {
		name  string
		field approval.FormFieldDefinition
		want  ColumnShape
	}{
		{"LegacyNumber", approval.FormFieldDefinition{Kind: approval.FieldNumber}, ColumnShape{Type: approval.ColumnDecimal, Scale: legacyNumberScale}},
		{"LegacyDateRange", approval.FormFieldDefinition{Kind: approval.FieldDateRange}, ColumnShape{Type: approval.ColumnJSON}},
		{"LegacyOther", approval.FormFieldDefinition{Kind: approval.FieldDate}, ColumnShape{Type: approval.ColumnText}},
		{"BooleanWithoutColumnType", approval.FormFieldDefinition{Kind: approval.FieldBoolean}, ColumnShape{Type: approval.ColumnBoolean}},
		{"Boolean", approval.FormFieldDefinition{Kind: approval.FieldBoolean, ColumnType: approval.ColumnBoolean}, ColumnShape{Type: approval.ColumnBoolean}},
		{
			"BoundedString",
			approval.FormFieldDefinition{Kind: approval.FieldInput, ColumnType: approval.ColumnString, Validation: &approval.ValidationRule{MaxLength: &maxLen}},
			ColumnShape{Type: approval.ColumnString, Length: 50},
		},
		{"UnboundedString", approval.FormFieldDefinition{Kind: approval.FieldInput, ColumnType: approval.ColumnString}, ColumnShape{Type: approval.ColumnText}},
		{
			"GranularDateString",
			approval.FormFieldDefinition{Kind: approval.FieldDate, ColumnType: approval.ColumnString, Granularity: approval.DateGranularityMonth},
			ColumnShape{Type: approval.ColumnString, Length: approval.DateGranularityMonth.MaxLength()},
		},
		{"Decimal", approval.FormFieldDefinition{Kind: approval.FieldNumber, ColumnType: approval.ColumnDecimal, Scale: &scale}, ColumnShape{Type: approval.ColumnDecimal, Scale: 2}},
		{"DecimalWithoutScale", approval.FormFieldDefinition{Kind: approval.FieldNumber, ColumnType: approval.ColumnDecimal}, ColumnShape{Type: approval.ColumnDecimal}},
		{"Date", approval.FormFieldDefinition{Kind: approval.FieldDate, ColumnType: approval.ColumnDate}, ColumnShape{Type: approval.ColumnDate}},
		{"Unknown", approval.FormFieldDefinition{Kind: approval.FieldInput, ColumnType: "blob"}, ColumnShape{Type: approval.ColumnText}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, shapeOf(tc.field), "Shape of %+v", tc.field)
		})
	}
}

func TestBuildTables(t *testing.T) {
	t.Run("MainTable", func(t *testing.T) {
		tables := buildTables("leave", "Leave", projectFields([]approval.FormFieldDefinition{
			{Key: "reason", Kind: approval.FieldTextarea, Label: "Reason"},
			{Key: "Start Date", Kind: approval.FieldDate},
		}))
		require.Len(t, tables, 1, "A form without detail tables has a main table alone")

		main := tables[0]
		assert.Equal(t, "apv_form_leave", main.Name, "The main table is named after the storage name")
		assert.Equal(t, "Leave", main.Label, "The main table is labeled with the flow name")
		assert.False(t, main.IsChild(), "The main table projects no detail field")
		assert.Equal(t, []string{"id", "instance_id", "flow_version_id", "reason", "start_date", "projected_at"}, columnNames(main),
			"Built-in columns frame the field columns")

		column, ok := main.column("start_date")
		require.True(t, ok, "The sanitized column should be found")
		assert.Equal(t, "Start Date", column.SourceKey, "A column reads its original key")
		assert.Equal(t, "Start Date", column.Label, "A field without a label is labeled by its key")

		for name, message := range map[string]string{
			"id":              "approval_form_table_column_id",
			"instance_id":     "approval_form_table_column_instance_id",
			"flow_version_id": "approval_form_table_column_flow_version_id",
			"projected_at":    "approval_form_table_column_projected_at",
		} {
			builtin, ok := main.column(name)
			require.True(t, ok, "The built-in column %s should be found", name)
			assert.Equal(t, i18n.T(message), builtin.Label, "The built-in column %s is commented in the configured language", name)
		}
	})

	t.Run("ChildTable", func(t *testing.T) {
		tables := buildTables("leave", "Leave", projectFields([]approval.FormFieldDefinition{
			{Key: "items", Kind: approval.FieldTable, Label: "Items", Columns: []approval.FormFieldDefinition{
				{Key: "name", Kind: approval.FieldInput, Label: "Name"},
			}},
		}))
		require.Len(t, tables, 2, "One main and one child table")

		child := tables[1]
		assert.Equal(t, "apv_form_leave__items", child.Name, "The child table joins the storage name and field key")
		assert.Equal(t, "Leave - Items", child.Label, "The child label names the flow and the field")
		assert.True(t, child.IsChild(), "The child table projects its field")
		assert.Equal(t, []string{"id", "instance_id", "row_index", "name", "projected_at"}, columnNames(child),
			"Child tables carry row_index instead of flow_version_id")
		assert.Equal(t, []string{"id", "instance_id", "flow_version_id", "projected_at"}, columnNames(tables[0]),
			"A detail field adds no main table column")

		rowIndex, _ := child.column("row_index")
		assert.Equal(t, i18n.T("approval_form_table_column_row_index"), rowIndex.Label, "The row index is commented too")
	})

	t.Run("ChildLabelWithoutFlowName", func(t *testing.T) {
		tables := buildTables("leave", "", projectFields([]approval.FormFieldDefinition{{Key: "items", Kind: approval.FieldTable}}))
		assert.Equal(t, "items", tables[1].Label, "Without a flow name the child is labeled by its field")
	})

	t.Run("GroupedFixedRows", func(t *testing.T) {
		tables := buildTables("check", "Check", projectFields([]approval.FormFieldDefinition{{
			Key: "checks", Kind: approval.FieldTable,
			FixedRows: &approval.TableFixedRows{ItemKey: "checkItem", ItemTitle: "Item", Grouped: fixedGrouping("checkGroup")},
			Columns:   []approval.FormFieldDefinition{{Key: "owner", Kind: approval.FieldInput}},
		}}))

		child := tables[1]
		assert.Equal(t,
			[]string{"id", "instance_id", "row_index", "checkgroup_value", "checkgroup_label", "checkitem_value", "checkitem_label", "owner", "projected_at"},
			columnNames(child), "Cell columns come after row_index, the group before the item")

		value, _ := child.column("checkitem_value")
		assert.Equal(t, "checkItem.value", value.SourceKey, "A cell column reads a dotted key")
		assert.Equal(t, i18n.T("approval_form_table_column_cell_value", map[string]any{"label": "Item"}), value.Label,
			"The item cell is labeled by its title")
		assert.Equal(t, ColumnShape{Type: approval.ColumnText}, value.Shape, "Cell columns are text")

		label, _ := child.column("checkitem_label")
		assert.Equal(t, i18n.T("approval_form_table_column_cell_label", map[string]any{"label": "Item"}), label.Label,
			"The item's label cell is told from its value cell")

		group, _ := child.column("checkgroup_value")
		assert.Equal(t, i18n.T("approval_form_table_column_cell_value", map[string]any{"label": i18n.T("approval_form_table_column_group")}),
			group.Label, "The group cell, which has no title, is labeled as the group rather than by its key")
	})

	t.Run("RetiredFields", func(t *testing.T) {
		retired := func(field projectedField) projectedField {
			field.IsRetired = true

			return field
		}
		label := func(s string) string {
			return i18n.T("approval_form_table_column_retired", map[string]any{"label": s})
		}

		items := projectFields([]approval.FormFieldDefinition{{Key: "items", Kind: approval.FieldTable, Label: "Items"}})[0]
		items.Columns = []projectedField{
			{Key: "name", Label: "Name", Shape: ColumnShape{Type: approval.ColumnText}},
			retired(projectedField{Key: "group", Label: "Group", Class: classCell, Shape: cellShape}),
		}

		tables := buildTables("leave", "Leave", []projectedField{
			items,
			retired(projectedField{Key: "note", Label: "Note", Shape: ColumnShape{Type: approval.ColumnText}}),
			retired(projectedField{Key: "costs", Label: "Costs", Class: classTable}),
		})
		require.Len(t, tables, 3, "A retired detail table keeps its child table")

		note, ok := tables[0].column("note")
		require.True(t, ok, "A retired field keeps its column")
		assert.Equal(t, label("Note"), note.Label, "The comment says the field is retired")

		name, _ := tables[1].column("name")
		assert.Equal(t, "Name", name.Label, "A field the form has is labeled as it is")

		value, ok := tables[1].column("group_value")
		require.True(t, ok, "A retired cell keeps both its columns")
		assert.Equal(t, label(i18n.T("approval_form_table_column_cell_value", map[string]any{"label": "Group"})), value.Label,
			"The cell's own comment is marked retired")
		assert.Equal(t, "Leave - "+label("Costs"), tables[2].Label, "The child table's comment says the detail table is retired")
	})
}
