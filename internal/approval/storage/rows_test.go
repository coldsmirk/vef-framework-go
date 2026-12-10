package storage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
)

func TestLookupRowValue(t *testing.T) {
	row := map[string]any{
		"plain": "p",
		"item":  map[string]any{"value": "c1", "label": "Item 1"},
		"a.b":   "direct",
		"flat":  "not an object",
	}

	cases := []struct {
		key     string
		want    any
		present bool
	}{
		{"plain", "p", true},
		{"item.value", "c1", true},
		{"item.label", "Item 1", true},
		{"a.b", "direct", true},
		{"item.missing", nil, false},
		{"flat.value", nil, false},
		{"absent", nil, false},
	}

	for _, tc := range cases {
		got, present := lookupRowValue(row, tc.key)
		assert.Equal(t, tc.present, present, "Whether %q is present", tc.key)
		assert.Equal(t, tc.want, got, "The value of %q", tc.key)
	}
}

func TestRowArgs(t *testing.T) {
	tables, err := buildTables("check", "", []approval.FormFieldDefinition{
		{Key: "total", Kind: approval.FieldNumber, ColumnType: approval.ColumnInteger},
		{
			Key: "checks", Kind: approval.FieldTable,
			FixedRows: &approval.TableFixedRows{ItemKey: "item", Single: fixedItems()},
			Columns:   []approval.FormFieldDefinition{{Key: "qty", Kind: approval.FieldNumber, ColumnType: approval.ColumnInteger}},
		},
	})
	require.NoError(t, err, "The fields should derive tables")

	m := misfits{}
	item := projected{instanceID: "inst-1", versionID: "ver-1", misfit: m.record}

	t.Run("MainRow", func(t *testing.T) {
		args := rowArgs(tables[0], item, 0, map[string]any{"total": 2.5})
		require.Len(t, args, 4, "id, instance_id, flow_version_id and total; projected_at is left to its default")
		assert.NotEmpty(t, args[0], "A fresh id is generated")
		assert.Equal(t, []any{"inst-1", "ver-1", nil}, args[1:], "A misfit value binds NULL")
		assert.Equal(t, []any{2.5}, m["total"], "The misfit is reported under its field")
	})

	t.Run("ChildRow", func(t *testing.T) {
		args := rowArgs(tables[1], item, 3, map[string]any{"item": map[string]any{"value": "1", "label": "A"}, "qty": 4.0})
		require.Len(t, args, 6, "id, instance_id, row_index, both cell columns and qty")
		assert.Equal(t, []any{"inst-1", 3, "1", "A", int64(4)}, args[1:], "Cells split into value and label, and the row index is bound")
	})

	t.Run("ChildMisfitIsQualified", func(t *testing.T) {
		rowArgs(tables[1], item, 0, map[string]any{"qty": "many"})
		assert.Equal(t, []any{"many"}, m["checks.qty"], "A child misfit is reported as <table>.<column>")
	})
}

func TestTableRows(t *testing.T) {
	tables, err := buildTables("t", "", []approval.FormFieldDefinition{{Key: "items", Kind: approval.FieldTable}})
	require.NoError(t, err, "The fields should derive tables")

	data := map[string]any{"items": []any{map[string]any{"a": 1.0}}}

	assert.Equal(t, []map[string]any{data}, tableRows(tables[0], data, misfits{}.record), "The main table projects the whole data")
	assert.Equal(t, []map[string]any{{"a": 1.0}}, tableRows(tables[1], data, misfits{}.record), "A child table projects its rows")
	assert.Empty(t, tableRows(tables[1], map[string]any{}, misfits{}.record), "An absent detail field projects no rows")
}

func TestPlaceholders(t *testing.T) {
	assert.Equal(t, "?", placeholders(1), "One placeholder")
	assert.Equal(t, "?, ?, ?", placeholders(3), "Placeholders are comma separated")
}
