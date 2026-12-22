package storage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/expression/exprlang"
)

func baseVersion(fields ...approval.FormFieldDefinition) *approval.FlowVersion {
	version := &approval.FlowVersion{FormFields: fields}
	version.ID = "base"

	return version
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
		plan, err := planDesign(engine, nil, []approval.FormFieldDefinition{textField("a")}, nil)
		require.NoError(t, err, "A first design needs no rules")
		assert.Nil(t, plan.base, "There is no base")
		assert.Equal(t, []Change{{Key: "a", Kind: ChangeAdded, After: &textShape}}, plan.changes, "Every field is added")
	})

	t.Run("UnchangedFieldIsNoChange", func(t *testing.T) {
		relabeled := textField("a")
		relabeled.Label = "New label"

		plan, err := planDesign(engine, baseVersion(textField("a")), []approval.FormFieldDefinition{relabeled}, nil)
		require.NoError(t, err, "Relabeling needs no rule")
		assert.Equal(t, []Change{}, plan.changes, "A relabeled field is no change, reported as an empty list rather than nil")
	})

	t.Run("AddedAndRemoved", func(t *testing.T) {
		plan, err := planDesign(engine, baseVersion(textField("old")), []approval.FormFieldDefinition{textField("new")}, nil)
		require.NoError(t, err, "Adding and removing need no rules")
		assert.Equal(t, []Change{
			{Key: "new", Kind: ChangeAdded, After: &textShape},
			{Key: "old", Kind: ChangeRemoved},
		}, plan.changes, "The new field is added and the old one removed")
		assert.Empty(t, plan.missing, "No rule is required")
	})

	t.Run("IncompatibleRetypeRequiresExpression", func(t *testing.T) {
		plan, err := planDesign(engine, baseVersion(textField("due")), []approval.FormFieldDefinition{dateField("due")}, nil)
		require.NoError(t, err, "The plan reports what is missing")
		assert.Equal(t, []Change{{Key: "due", Kind: ChangeRetyped, Before: &textShape, After: &dateShape, IsRuleRequired: true}},
			plan.changes, "Text to date is an incompatible retype")
		assert.Equal(t, []string{"due"}, plan.missing, "The retype needs a rule")

		plan, err = planDesign(engine, baseVersion(textField("due")), []approval.FormFieldDefinition{dateField("due")},
			[]approval.FieldMigration{{Key: "due", Default: "2000-01-01"}})
		require.NoError(t, err, "A default alone is a valid rule")
		assert.Equal(t, []string{"due"}, plan.missing, "A default alone does not say how values convert")

		plan, err = planDesign(engine, baseVersion(textField("due")), []approval.FormFieldDefinition{dateField("due")},
			[]approval.FieldMigration{{Key: "due", Expr: `date(value, "2006/01/02")`}})
		require.NoError(t, err, "An expression covers the retype")
		assert.Empty(t, plan.missing, "Nothing is missing")
	})

	t.Run("CompatibleRetypeNeedsNoRule", func(t *testing.T) {
		plan, err := planDesign(engine, baseVersion(stringField("name", 10)), []approval.FormFieldDefinition{stringField("name", 20)}, nil)
		require.NoError(t, err, "Widening needs no rule")
		require.Len(t, plan.changes, 1, "The widening is reported")
		assert.Equal(t, ChangeRetyped, plan.changes[0].Kind, "A widened bound is a retype")
		assert.False(t, plan.changes[0].IsRuleRequired, "Every old value still fits")
		assert.Empty(t, plan.missing, "No rule is required")
	})

	t.Run("Rename", func(t *testing.T) {
		plan, err := planDesign(engine, baseVersion(textField("reason")), []approval.FormFieldDefinition{textField("purpose")},
			[]approval.FieldMigration{{Key: "purpose", From: "reason"}})
		require.NoError(t, err, "A rename reads an existing source")
		assert.Equal(t, []Change{{Key: "purpose", Kind: ChangeRenamed, From: "reason", After: &textShape}}, plan.changes,
			"The source is consumed, so it is not reported removed; the target shape is reported without a before")
	})

	t.Run("RenameWithRetype", func(t *testing.T) {
		plan, err := planDesign(engine, baseVersion(textField("reason")), []approval.FormFieldDefinition{dateField("due")},
			[]approval.FieldMigration{{Key: "due", From: "reason"}})
		require.NoError(t, err, "The plan reports what is missing")
		assert.Equal(t, []string{"due"}, plan.missing, "Renaming into an incompatible type also needs an expression")
		assert.Equal(t, &textShape, plan.changes[0].Before, "The shapes are reported")
	})

	t.Run("DetailTable", func(t *testing.T) {
		before := approval.FormFieldDefinition{Key: "lines", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{textField("name"), textField("gone")}}
		after := approval.FormFieldDefinition{Key: "items", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{textField("title"), dateField("when")}}

		plan, err := planDesign(engine, baseVersion(before), []approval.FormFieldDefinition{after},
			[]approval.FieldMigration{{Key: "items", From: "lines"}, {Key: "items.title", From: "name"}})
		require.NoError(t, err, "Table and column renames read existing sources")
		assert.Equal(t, []Change{
			{Key: "items", Kind: ChangeRenamed, From: "lines"},
			{Key: "items.title", Kind: ChangeRenamed, From: "name", After: &textShape},
			{Key: "items.when", Kind: ChangeAdded, After: &dateShape},
			{Key: "items.gone", Kind: ChangeRemoved},
		}, plan.changes, "The table is renamed and its columns diffed")
	})

	t.Run("InvalidRules", func(t *testing.T) {
		base := baseVersion(textField("a"), approval.FormFieldDefinition{Key: "t", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{textField("c")}})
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
			_, err := planDesign(engine, base, fields, rules)
			assert.ErrorIs(t, err, approval.ErrFormMigrationInvalid, "Rule set %s must be refused", name)
		}
	})
}
