package storage

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/expression/exprlang"
)

// misfits records the values a conversion could not carry.
type misfits map[string][]any

func (m misfits) record(key string, value any) { m[key] = append(m[key], value) }

func mustStep(t *testing.T, fields []approval.FormFieldDefinition, rules ...approval.FieldMigration) *step {
	t.Helper()

	var migration *approval.FormMigration
	if rules != nil {
		migration = &approval.FormMigration{Fields: rules}
	}

	s, err := compileStep(exprlang.New(), projectFields(fields), migration)
	require.NoError(t, err, "The step should compile")

	return s
}

func textField(key string) approval.FormFieldDefinition {
	return approval.FormFieldDefinition{Key: key, Kind: approval.FieldInput, ColumnType: approval.ColumnText}
}

func dateField(key string) approval.FormFieldDefinition {
	return approval.FormFieldDefinition{Key: key, Kind: approval.FieldDate, ColumnType: approval.ColumnDate}
}

func TestCompileStep(t *testing.T) {
	t.Run("RejectsBrokenExpression", func(t *testing.T) {
		_, err := compileStep(exprlang.New(), projectFields([]approval.FormFieldDefinition{textField("a")}),
			&approval.FormMigration{Fields: []approval.FieldMigration{{Key: "a", Expr: "value +"}}})
		assert.Error(t, err, "An expression that does not compile must fail the step")
	})

	t.Run("NilMigrationConvertsByKey", func(t *testing.T) {
		s := mustStep(t, []approval.FormFieldDefinition{textField("a")})
		assert.Empty(t, s.rules, "A version without rules carries values by key")
	})
}

func TestStepApply(t *testing.T) {
	ctx := context.Background()

	t.Run("ByKeyDropsUnknownFields", func(t *testing.T) {
		got := mustStep(t, []approval.FormFieldDefinition{textField("a"), textField("b")}).
			apply(ctx, map[string]any{"a": "x", "gone": "y"}, misfits{}.record)
		assert.Equal(t, map[string]any{"a": "x"}, got, "Fields the version lacks are dropped and absent ones stay absent")
	})

	t.Run("Rename", func(t *testing.T) {
		got := mustStep(t, []approval.FormFieldDefinition{textField("purpose")}, approval.FieldMigration{Key: "purpose", From: "reason"}).
			apply(ctx, map[string]any{"reason": "trip"}, misfits{}.record)
		assert.Equal(t, map[string]any{"purpose": "trip"}, got, "A renamed field reads its source")
	})

	t.Run("RetypeWithExpression", func(t *testing.T) {
		m := misfits{}
		s := mustStep(t, []approval.FormFieldDefinition{dateField("due")}, approval.FieldMigration{
			Key: "due", Expr: `value == nil || value == "" ? nil : date(value, "2006/01/02")`, Default: "2000-01-01",
		})

		assert.Equal(t, map[string]any{"due": "2026-06-22"}, s.apply(ctx, map[string]any{"due": "2026/06/22"}, m.record),
			"A time result is held as the date field holds it")
		assert.Equal(t, map[string]any{"due": nil}, s.apply(ctx, map[string]any{"due": ""}, m.record),
			"The expression may map a value to NULL")
		assert.Equal(t, map[string]any{"due": "2000-01-01"}, s.apply(ctx, map[string]any{"due": "soon"}, m.record),
			"A failing expression takes the default")
		assert.Equal(t, misfits{"due": {"soon"}}, m, "The failure is reported with its source value")
	})

	t.Run("MisfitWithoutRuleIsNull", func(t *testing.T) {
		m := misfits{}
		got := mustStep(t, []approval.FormFieldDefinition{dateField("due")}).
			apply(ctx, map[string]any{"due": "tomorrow"}, m.record)
		assert.Equal(t, map[string]any{"due": nil}, got, "A value that does not fit and has no rule becomes NULL")
		assert.Equal(t, misfits{"due": {"tomorrow"}}, m, "The misfit is reported")
	})

	t.Run("MisfitResultTakesDefault", func(t *testing.T) {
		m := misfits{}
		got := mustStep(t, []approval.FormFieldDefinition{dateField("due")}, approval.FieldMigration{Key: "due", Expr: "value", Default: "2000-01-01"}).
			apply(ctx, map[string]any{"due": "tomorrow"}, m.record)
		assert.Equal(t, map[string]any{"due": "2000-01-01"}, got, "A result that does not fit takes the default")
		assert.Len(t, m["due"], 1, "The misfit is reported")
	})

	t.Run("ExpressionBackfillsAbsentField", func(t *testing.T) {
		got := mustStep(t, []approval.FormFieldDefinition{textField("status")}, approval.FieldMigration{Key: "status", Expr: `row.approved ? "yes" : "no"`}).
			apply(ctx, map[string]any{"approved": true}, misfits{}.record)
		assert.Equal(t, map[string]any{"status": "yes"}, got, "An expression computes a new field from the source row")
	})

	t.Run("DetailTable", func(t *testing.T) {
		items := approval.FormFieldDefinition{Key: "items", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{
			textField("title"),
			{Key: "qty", Kind: approval.FieldNumber, ColumnType: approval.ColumnInteger},
		}}
		m := misfits{}
		got := mustStep(t, []approval.FormFieldDefinition{items},
			approval.FieldMigration{Key: "items", From: "lines"},
			approval.FieldMigration{Key: "items.title", From: "name"},
		).apply(ctx, map[string]any{"lines": []any{
			map[string]any{"name": "hotel", "qty": 2.0},
			map[string]any{"name": "taxi", "qty": 1.5},
			"broken",
		}}, m.record)

		assert.Equal(t, map[string]any{"items": []any{
			map[string]any{"title": "hotel", "qty": 2.0},
			map[string]any{"title": "taxi", "qty": nil},
		}}, got, "Rows carry over with renamed columns, and a misfit cell is NULL")
		assert.Equal(t, misfits{"items.qty": {1.5}, "items": {"broken"}}, m, "A misfit cell and a malformed row are reported")
	})
}

// mustChain chains versions v1, v2, … of a flow, deriving each one's structure
// from the one before.
func mustChain(t *testing.T, versions ...approval.FlowVersion) *chain {
	t.Helper()

	var structure []projectedField

	c := &chain{tableName: "leave", position: map[string]int{}}
	for i, version := range versions {
		structure = succeed("leave", structure, version.FormFields, version.FormMigration)

		s, err := compileStep(exprlang.New(), structure, version.FormMigration)
		require.NoError(t, err, "The step should compile")

		c.targetID = fmt.Sprintf("v%d", i+1)
		c.formFields = version.FormFields
		c.position[c.targetID] = i
		c.steps = append(c.steps, s)
	}

	return c
}

func TestChainProject(t *testing.T) {
	ctx := context.Background()
	c := mustChain(t,
		approval.FlowVersion{FormFields: []approval.FormFieldDefinition{textField("reason"), textField("note"), textField("secret")}},
		approval.FlowVersion{
			FormFields: []approval.FormFieldDefinition{textField("purpose")},
			FormMigration: &approval.FormMigration{
				Fields:  []approval.FieldMigration{{Key: "purpose", From: "reason"}},
				Dropped: []string{"secret"},
			},
		},
		approval.FlowVersion{FormFields: []approval.FormFieldDefinition{textField("purpose"), textField("note"), textField("secret")}},
	)

	t.Run("CarriesOldVersionsThroughEveryStep", func(t *testing.T) {
		got, ok := c.project(ctx, "v1", map[string]any{"reason": "trip", "note": "n", "secret": "s"}, misfits{}.record)
		require.True(t, ok, "A version in the chain projects")
		assert.Equal(t, map[string]any{"purpose": "trip", "note": "n"}, got,
			"A renamed field moves, one removed and added back keeps its value, and a dropped one stays gone")
	})

	t.Run("TargetVersionIsUnchanged", func(t *testing.T) {
		data := map[string]any{"purpose": "p", "note": "n"}
		got, ok := c.project(ctx, "v3", data, misfits{}.record)
		require.True(t, ok, "The target projects")
		assert.Equal(t, data, got, "The target's own data needs no step")
	})

	t.Run("UnknownVersion", func(t *testing.T) {
		_, ok := c.project(ctx, "v4", map[string]any{}, misfits{}.record)
		assert.False(t, ok, "A version outside the chain cannot project")
	})

	t.Run("RetiredValuesAreCarriedAsTheyAre", func(t *testing.T) {
		items := func(columns ...approval.FormFieldDefinition) approval.FormFieldDefinition {
			return approval.FormFieldDefinition{Key: "items", Kind: approval.FieldTable, Columns: columns}
		}
		retiring := mustChain(t,
			approval.FlowVersion{FormFields: []approval.FormFieldDefinition{dateField("due"), items(textField("name"), textField("size"))}},
			approval.FlowVersion{FormFields: []approval.FormFieldDefinition{items(textField("name"))}},
			approval.FlowVersion{FormFields: []approval.FormFieldDefinition{textField("a")}},
		)

		m := misfits{}
		got, ok := retiring.project(ctx, "v1", map[string]any{
			"due": "soon", "items": []any{map[string]any{"name": "pen", "size": "L"}},
		}, m.record)
		require.True(t, ok, "A version in the chain projects")
		assert.Equal(t, map[string]any{
			"due": "soon", "items": []any{map[string]any{"name": "pen", "size": "L"}},
		}, got, "A retired field, column and detail table keep what the instance holds")
		assert.Empty(t, m, "A retired value is not checked again on the way")
	})
}

func TestChainLayout(t *testing.T) {
	c := mustChain(t,
		approval.FlowVersion{FormFields: []approval.FormFieldDefinition{textField("reason"), textField("note")}},
		approval.FlowVersion{FormFields: []approval.FormFieldDefinition{textField("reason")}},
	)

	t.Run("RetiredFields", func(t *testing.T) {
		tables, err := c.layout("", layoutRetiredFields)
		require.NoError(t, err, "Clean fields derive tables")
		assert.Equal(t, []string{"id", "instance_id", "flow_version_id", "reason", "note", "projected_at"}, columnNames(tables[0]),
			"A field an earlier version had keeps its column")
	})

	t.Run("ActiveFields", func(t *testing.T) {
		tables, err := c.layout("", layoutActiveFields)
		require.NoError(t, err, "Clean fields derive tables")
		assert.Equal(t, []string{"id", "instance_id", "flow_version_id", "reason", "projected_at"}, columnNames(tables[0]),
			"Tables built before retired fields kept their columns have none")
	})

	t.Run("RejectsInvalidFields", func(t *testing.T) {
		invalid := mustChain(t, approval.FlowVersion{FormFields: []approval.FormFieldDefinition{textField("id")}})
		_, err := invalid.layout("", currentLayout)
		assert.ErrorIs(t, err, ErrReservedColumnName, "Invalid fields cannot derive tables")
	})
}

func TestFormValue(t *testing.T) {
	at := time.Date(2026, 6, 22, 9, 30, 0, 0, time.Local)

	assert.Equal(t, "2026-06-22", formValue(ColumnShape{Type: approval.ColumnDate}, at), "A date field holds the date")
	assert.Equal(t, "2026-06-22 09:30:00", formValue(ColumnShape{Type: approval.ColumnDatetime}, at), "A datetime field holds the datetime")
	assert.Equal(t, "2026-06-22 09:30:00", formValue(ColumnShape{Type: approval.ColumnText}, at), "Text holds the datetime")
	assert.Equal(t, at, formValue(ColumnShape{Type: approval.ColumnJSON}, at), "JSON keeps the value")
	assert.Equal(t, 3, formValue(ColumnShape{Type: approval.ColumnDate}, 3), "Other values pass through")
}
