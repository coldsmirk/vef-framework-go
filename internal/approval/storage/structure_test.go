package storage

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/i18n"
)

func tableField(key string, columns ...approval.FormFieldDefinition) approval.FormFieldDefinition {
	return approval.FormFieldDefinition{Key: key, Kind: approval.FieldTable, Columns: columns}
}

// outline renders a structure as its keys, a detail table's columns in
// brackets after it and a retired one in parentheses.
func outline(fields []projectedField) []string {
	var keys []string

	for _, field := range fields {
		key := field.Key
		if field.IsRetired {
			key = "(" + key + ")"
		}

		keys = append(keys, key)

		for _, column := range outline(field.Columns) {
			keys = append(keys, field.Key+"."+column)
		}
	}

	return keys
}

func TestProjectFields(t *testing.T) {
	fields := projectFields([]approval.FormFieldDefinition{
		{Key: "reason", Kind: approval.FieldTextarea},
		{
			Key: "checks", Kind: approval.FieldTable, Label: "Checks",
			FixedRows: &approval.TableFixedRows{ItemKey: "item", Grouped: fixedGrouping("group")},
			Columns:   []approval.FormFieldDefinition{{Key: "qty", Kind: approval.FieldNumber, Label: "Qty"}},
		},
	})

	assert.Equal(t, []projectedField{
		{Key: "reason", Label: "reason", Shape: ColumnShape{Type: approval.ColumnText}},
		{Key: "checks", Label: "Checks", Class: classTable, Columns: []projectedField{
			{Key: "group", Label: i18n.T("approval_form_table_column_group"), Class: classCell, Shape: cellShape},
			{Key: "item", Label: "item", Class: classCell, Shape: cellShape},
			{Key: "qty", Label: "Qty", Shape: ColumnShape{Type: approval.ColumnDecimal, Scale: legacyNumberScale}},
		}},
	}, fields, "A field without a label takes its key; a detail table lists its cells first, carried as JSON, then its columns")
}

func TestSucceed(t *testing.T) {
	type version struct {
		fields    []approval.FormFieldDefinition
		migration *approval.FormMigration
	}

	form := func(fields ...approval.FormFieldDefinition) version { return version{fields: fields} }
	with := func(v version, migration approval.FormMigration) version {
		v.migration = &migration

		return v
	}
	rename := func(key, from string) approval.FieldMigration { return approval.FieldMigration{Key: key, From: from} }

	checks := func(rows *approval.TableFixedRows, columns ...approval.FormFieldDefinition) approval.FormFieldDefinition {
		field := tableField("checks", columns...)
		field.FixedRows = rows

		return field
	}

	cases := []struct {
		name     string
		versions []version
		want     []string
	}{
		{"FirstVersion", []version{form(textField("a"), tableField("t", textField("c")))}, []string{"a", "t", "t.c"}},
		{"RemovedFieldRetires", []version{form(textField("a"), textField("b")), form(textField("a"))}, []string{"a", "(b)"}},
		{
			"RetiredFieldStaysRetired",
			[]version{form(textField("a"), textField("b")), form(textField("a")), form(textField("a"), textField("c"))},
			[]string{"a", "c", "(b)"},
		},
		{
			"RestoredFieldIsActiveAgain",
			[]version{form(textField("a"), textField("b")), form(textField("a")), form(textField("b"), textField("a"))},
			[]string{"b", "a"},
		},
		{
			"RenamedFieldMoves",
			[]version{form(textField("a")), with(form(textField("b")), approval.FormMigration{Fields: []approval.FieldMigration{rename("b", "a")}})},
			[]string{"b"},
		},
		{
			"RetiredFieldRenamed",
			[]version{
				form(textField("a"), textField("b")), form(textField("a")),
				with(form(textField("a"), textField("c")), approval.FormMigration{Fields: []approval.FieldMigration{rename("c", "b")}}),
			},
			[]string{"a", "c"},
		},
		{
			"DroppedFieldGoes",
			[]version{form(textField("a"), textField("b")), with(form(textField("a")), approval.FormMigration{Dropped: []string{"b"}})},
			[]string{"a"},
		},
		{
			"RetiredFieldDroppedLater",
			[]version{
				form(textField("a"), textField("b")), form(textField("a")),
				with(form(textField("a")), approval.FormMigration{Dropped: []string{"b"}}),
			},
			[]string{"a"},
		},
		{"DetailTableRetiresWhole", []version{form(tableField("t", textField("c"))), form(textField("a"))}, []string{"a", "(t)", "t.c"}},
		{
			"DetailColumnRetires",
			[]version{form(tableField("t", textField("c"), textField("d"))), form(tableField("t", textField("c")))},
			[]string{"t", "t.c", "t.(d)"},
		},
		{
			"DetailColumnOfRenamedTableRetires",
			[]version{
				form(tableField("t", textField("c"), textField("d"), textField("e"))),
				with(form(tableField("u", textField("c"))), approval.FormMigration{
					Fields: []approval.FieldMigration{rename("u", "t")}, Dropped: []string{"u.e"},
				}),
			},
			[]string{"u", "u.c", "u.(d)"},
		},
		{
			"FixedRowCellsRetire",
			[]version{
				form(checks(&approval.TableFixedRows{ItemKey: "item", Grouped: fixedGrouping("group")}, textField("c"))),
				form(checks(nil, textField("c"))),
			},
			[]string{"checks", "checks.c", "checks.(group)", "checks.(item)"},
		},
		{"KeyTakenByAnotherClass", []version{form(tableField("a", textField("c"))), form(textField("a"))}, []string{"a"}},
		{"ColumnNameTaken", []version{form(textField("Amount")), form(textField("amount"))}, []string{"amount"}},
		{"CellColumnNameTaken", []version{
			form(checks(&approval.TableFixedRows{ItemKey: "item", Single: fixedItems()})), form(checks(nil, textField("item_value"))),
		}, []string{"checks", "checks.item_value"}},
		{"ChildTableIsNoColumn", []version{form(tableField("a_b", textField("c"))), form(textField("a b"))}, []string{"a b", "(a_b)", "a_b.c"}},
		{
			// A flow may turn table storage on after versions no table could hold.
			"UnusableNamesAreNotKept",
			[]version{
				form(textField("id"), textField("1st"), textField("Note"), textField("note"), tableField("t", textField("row_index"), textField("c"))),
				form(textField("a")),
			},
			[]string{"a", "(Note)", "(t)", "t.c"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var structure []projectedField
			for _, v := range tc.versions {
				structure = succeed("leave", structure, v.fields, v.migration)
			}

			assert.Equal(t, tc.want, outline(structure), "The structure of the last version")
		})
	}

	t.Run("DetailTableRetiresWhereItsNameStaysFree", func(t *testing.T) {
		january, february := tableField("expense_details_line_january"), tableField("expense_details_line_february")

		for name, want := range map[string][]string{
			strings.Repeat("n", 24):              {february.Key, "(" + january.Key + ")"},
			strings.Repeat("n", tableNameMaxLen): {february.Key},
		} {
			before := succeed(name, nil, []approval.FormFieldDefinition{january}, nil)
			after := succeed(name, before, []approval.FormFieldDefinition{february}, nil)
			assert.Equal(t, want, outline(after), "Under a name of %d characters", len(name))
		}
	})

	t.Run("KeepsTheEarlierStructure", func(t *testing.T) {
		before := succeed("leave", nil, []approval.FormFieldDefinition{textField("a"), tableField("t", textField("c"), textField("d"))}, nil)
		after := succeed("leave", before, []approval.FormFieldDefinition{tableField("t", textField("c"))}, nil)

		require.Equal(t, []string{"t", "t.c", "t.(d)", "(a)"}, outline(after), "Two fields retire")
		assert.Equal(t, []string{"a", "t", "t.c", "t.d"}, outline(before), "Deriving a version leaves the one before it as it was")
	})
}

func TestActiveFields(t *testing.T) {
	structure := succeed(
		"leave",
		projectFields([]approval.FormFieldDefinition{textField("a"), tableField("t", textField("c"), textField("d")), tableField("u")}),
		[]approval.FormFieldDefinition{tableField("t", textField("c"))}, nil,
	)

	assert.Equal(t, []string{"t", "t.c"}, outline(activeFields(structure)), "Retired fields, columns and detail tables are left out")
	assert.Equal(t, []string{"t", "t.c", "t.(d)", "(a)", "(u)"}, outline(structure), "The structure itself is untouched")
}
