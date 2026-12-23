package storage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/expression/exprlang"
)

func published(fields ...approval.FormFieldDefinition) []projectedField {
	return projectFields(fields)
}

func converting(rules ...approval.FieldMigration) MigrationRules {
	return MigrationRules{Fields: rules}
}

func stringField(key string, length int) approval.FormFieldDefinition {
	return approval.FormFieldDefinition{
		Key: key, Kind: approval.FieldInput, ColumnType: approval.ColumnString,
		Validation: &approval.ValidationRule{MaxLength: &length},
	}
}

func TestPlanDesign(t *testing.T) {
	engine := exprlang.New()
	textShape := ColumnShape{Type: approval.ColumnText}
	dateShape := ColumnShape{Type: approval.ColumnDate}

	t.Run("WithoutBaseEverythingIsAdded", func(t *testing.T) {
		plan, err := planDesign(engine, "leave", nil, []approval.FormFieldDefinition{textField("a")}, MigrationRules{})
		require.NoError(t, err, "A first design needs no rules")
		assert.Equal(t, []Change{{Key: "a", Kind: ChangeAdded, After: &textShape}}, plan.changes, "Every field is added")
	})

	t.Run("UnchangedFieldIsNoChange", func(t *testing.T) {
		relabeled := textField("a")
		relabeled.Label = "New label"

		plan, err := planDesign(engine, "leave", published(textField("a")), []approval.FormFieldDefinition{relabeled}, MigrationRules{})
		require.NoError(t, err, "Relabeling needs no rule")
		assert.Equal(t, []Change{}, plan.changes, "A relabeled field is no change, reported as an empty list rather than nil")
	})

	t.Run("AddedAndRemoved", func(t *testing.T) {
		plan, err := planDesign(engine, "leave", published(textField("old")), []approval.FormFieldDefinition{textField("new")}, MigrationRules{})
		require.NoError(t, err, "Adding and removing need no rules")
		assert.Equal(t, []Change{
			{Key: "new", Kind: ChangeAdded, After: &textShape},
			{Key: "old", Kind: ChangeRemoved, IsRetained: true},
		}, plan.changes, "The new field is added, and the old one removed with its column kept")
		assert.Empty(t, plan.missing, "No rule is required")
	})

	t.Run("IncompatibleRetypeRequiresExpression", func(t *testing.T) {
		plan, err := planDesign(engine, "leave", published(textField("due")), []approval.FormFieldDefinition{dateField("due")}, MigrationRules{})
		require.NoError(t, err, "The plan reports what is missing")
		assert.Equal(t, []Change{{Key: "due", Kind: ChangeRetyped, Before: &textShape, After: &dateShape, IsRuleRequired: true}},
			plan.changes, "Text to date is an incompatible retype")
		assert.Equal(t, []string{"due"}, plan.missing, "The retype needs a rule")

		plan, err = planDesign(engine, "leave", published(textField("due")), []approval.FormFieldDefinition{dateField("due")},
			converting(approval.FieldMigration{Key: "due", Default: "2000-01-01"}))
		require.NoError(t, err, "A default alone is a valid rule")
		assert.Equal(t, []string{"due"}, plan.missing, "A default alone does not say how values convert")

		plan, err = planDesign(engine, "leave", published(textField("due")), []approval.FormFieldDefinition{dateField("due")},
			converting(approval.FieldMigration{Key: "due", Expr: `date(value, "2006/01/02")`}))
		require.NoError(t, err, "An expression covers the retype")
		assert.Empty(t, plan.missing, "Nothing is missing")
	})

	t.Run("CompatibleRetypeNeedsNoRule", func(t *testing.T) {
		plan, err := planDesign(engine, "leave", published(stringField("name", 10)), []approval.FormFieldDefinition{stringField("name", 20)}, MigrationRules{})
		require.NoError(t, err, "Widening needs no rule")
		require.Len(t, plan.changes, 1, "The widening is reported")
		assert.Equal(t, ChangeRetyped, plan.changes[0].Kind, "A widened bound is a retype")
		assert.False(t, plan.changes[0].IsRuleRequired, "Every old value still fits")
		assert.Empty(t, plan.missing, "No rule is required")
	})

	t.Run("Rename", func(t *testing.T) {
		plan, err := planDesign(engine, "leave", published(textField("reason")), []approval.FormFieldDefinition{textField("purpose")},
			converting(approval.FieldMigration{Key: "purpose", From: "reason"}))
		require.NoError(t, err, "A rename reads an existing source")
		assert.Equal(t, []Change{{Key: "purpose", Kind: ChangeRenamed, From: "reason", After: &textShape}}, plan.changes,
			"The source is consumed, so it is not reported removed; the target shape is reported without a before")
	})

	t.Run("RenameWithRetype", func(t *testing.T) {
		plan, err := planDesign(engine, "leave", published(textField("reason")), []approval.FormFieldDefinition{dateField("due")},
			converting(approval.FieldMigration{Key: "due", From: "reason"}))
		require.NoError(t, err, "The plan reports what is missing")
		assert.Equal(t, []string{"due"}, plan.missing, "Renaming into an incompatible type also needs an expression")
		assert.Equal(t, &textShape, plan.changes[0].Before, "The shapes are reported")
	})

	t.Run("DetailTable", func(t *testing.T) {
		before := approval.FormFieldDefinition{Key: "lines", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{textField("name"), textField("gone")}}
		after := approval.FormFieldDefinition{Key: "items", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{textField("title"), dateField("when")}}

		plan, err := planDesign(engine, "leave", published(before), []approval.FormFieldDefinition{after},
			converting(approval.FieldMigration{Key: "items", From: "lines"}, approval.FieldMigration{Key: "items.title", From: "name"}))
		require.NoError(t, err, "Table and column renames read existing sources")
		assert.Equal(t, []Change{
			{Key: "items", Kind: ChangeRenamed, From: "lines"},
			{Key: "items.title", Kind: ChangeRenamed, From: "name", After: &textShape},
			{Key: "items.when", Kind: ChangeAdded, After: &dateShape},
			{Key: "items.gone", Kind: ChangeRemoved, IsRetained: true},
		}, plan.changes, "The table is renamed and its columns diffed")
	})

	t.Run("DroppedField", func(t *testing.T) {
		base := published(textField("a"), textField("old"), tableField("t", textField("c"), textField("gone")))
		fields := []approval.FormFieldDefinition{textField("a"), tableField("t", textField("c"))}

		plan, err := planDesign(engine, "leave", base, fields, MigrationRules{Dropped: []string{"old", "t.gone"}})
		require.NoError(t, err, "A removed field may be dropped")
		assert.Equal(t, []Change{{Key: "t.gone", Kind: ChangeRemoved}, {Key: "old", Kind: ChangeRemoved}}, plan.changes,
			"Neither column is kept")
		assert.Equal(t, []RetiredField{}, plan.retired, "Nothing was retired before")
	})

	t.Run("RetiredBefore", func(t *testing.T) {
		note := textField("note")
		note.Label = "Note"
		base := succeed(
			"leave",
			published(textField("a"), note, tableField("t", textField("c"), textField("gone")), tableField("u", textField("c"))),
			[]approval.FormFieldDefinition{textField("a"), tableField("t", textField("c"))}, nil,
		)
		fields := []approval.FormFieldDefinition{textField("a"), tableField("t", textField("c"))}
		retired := []RetiredField{{Key: "t.gone", Label: "gone"}, {Key: "note", Label: "Note"}, {Key: "u", Label: "u", IsTable: true}}

		plan, err := planDesign(engine, "leave", base, fields, MigrationRules{})
		require.NoError(t, err, "Fields retired before need no rules")
		assert.Empty(t, plan.changes, "Staying retired is no change")
		assert.Equal(t, retired, plan.retired, "Every kept column is listed, a retired detail table as one")

		plan, err = planDesign(engine, "leave", base, fields, MigrationRules{Dropped: []string{"note", "t.gone", "u"}})
		require.NoError(t, err, "A field retired before may be dropped")
		assert.Empty(t, plan.changes, "Dropping it changes nothing of the form")
		assert.Equal(t, retired, plan.retired, "It stays listed, so the choice can be taken back")
	})

	t.Run("Restored", func(t *testing.T) {
		base := succeed("leave", published(textField("a"), textField("due"), tableField("t", textField("c"))), []approval.FormFieldDefinition{textField("a")}, nil)

		plan, err := planDesign(engine, "leave", base, []approval.FormFieldDefinition{textField("a"), textField("due"), tableField("t", textField("c"), textField("d"))}, MigrationRules{})
		require.NoError(t, err, "Restoring in the same shape needs no rule")
		assert.Equal(t, []Change{
			{Key: "due", Kind: ChangeRestored, After: &textShape},
			{Key: "t", Kind: ChangeRestored},
			{Key: "t.d", Kind: ChangeAdded, After: &textShape},
		}, plan.changes, "The field and the detail table continue what was kept")
		assert.Empty(t, plan.retired, "Nothing stays retired")

		plan, err = planDesign(engine, "leave", base, []approval.FormFieldDefinition{textField("a"), dateField("due")}, MigrationRules{})
		require.NoError(t, err, "The plan reports what is missing")
		assert.Equal(t, []Change{{Key: "due", Kind: ChangeRestored, Before: &textShape, After: &dateShape, IsRuleRequired: true}}, plan.changes,
			"Restoring in another type converts the kept values")
		assert.Equal(t, []string{"due"}, plan.missing, "The conversion needs a rule")
	})

	t.Run("RenamedFromRetired", func(t *testing.T) {
		base := succeed("leave", published(textField("a"), textField("note")), []approval.FormFieldDefinition{textField("a")}, nil)

		plan, err := planDesign(engine, "leave", base, []approval.FormFieldDefinition{textField("a"), textField("remark")},
			converting(approval.FieldMigration{Key: "remark", From: "note"}))
		require.NoError(t, err, "A new field may take a retired one's values")
		assert.Equal(t, []Change{{Key: "remark", Kind: ChangeRenamed, From: "note", After: &textShape}}, plan.changes, "It is a rename")
		assert.Empty(t, plan.retired, "The source is used up")
	})

	t.Run("NameTaken", func(t *testing.T) {
		plan, err := planDesign(engine, "leave", published(textField("Note")), []approval.FormFieldDefinition{textField("note")}, MigrationRules{})
		require.NoError(t, err, "Two keys may share a column name one after the other")
		assert.Contains(t, plan.changes, Change{Key: "Note", Kind: ChangeRemoved}, "The removed field's column cannot be kept")

		base := succeed("leave", published(textField("a"), textField("Note")), []approval.FormFieldDefinition{textField("a")}, nil)
		plan, err = planDesign(engine, "leave", base, []approval.FormFieldDefinition{textField("a"), textField("note")}, MigrationRules{})
		require.NoError(t, err, "The name may be a retired field's")
		assert.Contains(t, plan.changes, Change{Key: "Note", Kind: ChangeRemoved}, "Losing a retired column is a change to report")
		assert.Empty(t, plan.retired, "It is no longer retired")
	})

	t.Run("InvalidDrops", func(t *testing.T) {
		base := published(textField("a"), textField("b"), tableField("t", textField("c")))
		fields := []approval.FormFieldDefinition{textField("a"), textField("b2")}

		for name, key := range map[string]string{"FieldStillThere": "a", "Unknown": "missing", "Renamed": "b", "ColumnOfRemovedTable": "t.c", "Empty": ""} {
			_, err := planDesign(engine, "leave", base, fields, MigrationRules{
				Fields: []approval.FieldMigration{{Key: "b2", From: "b"}}, Dropped: []string{key},
			})
			assert.ErrorIs(t, err, approval.ErrFormMigrationInvalid, "Dropping %s must be refused", name)
		}
	})

	t.Run("InvalidRules", func(t *testing.T) {
		base := published(textField("a"), approval.FormFieldDefinition{Key: "t", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{textField("c")}})
		fields := []approval.FormFieldDefinition{
			dateField("a"),
			{Key: "t", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{textField("c")}},
		}

		cases := map[string][]approval.FieldMigration{
			"DuplicateKey":        {{Key: "a", Expr: "nil"}, {Key: "a", Expr: "nil"}},
			"EmptyKey":            {{Key: "", Expr: "nil"}},
			"UnknownTarget":       {{Key: "missing", Expr: "nil"}},
			"UnknownSource":       {{Key: "a", From: "missing", Expr: "nil"}},
			"SourceShapeClass":    {{Key: "a", From: "t", Expr: "nil"}},
			"BrokenExpression":    {{Key: "a", Expr: "value +"}},
			"DefaultDoesNotFit":   {{Key: "a", Expr: "nil", Default: "not a date"}},
			"TableTakesNoExpr":    {{Key: "t", Expr: "value"}},
			"UnknownSourceColumn": {{Key: "t.c", From: "missing"}},
			"TableTakesNoDefault": {{Key: "t", Default: "x"}},
		}

		for name, rules := range cases {
			_, err := planDesign(engine, "leave", base, fields, converting(rules...))
			assert.ErrorIs(t, err, approval.ErrFormMigrationInvalid, "Rule set %s must be refused", name)
		}
	})
}
