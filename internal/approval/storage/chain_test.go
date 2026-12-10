package storage

import (
	"context"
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

	s, err := compileStep(exprlang.New(), fields, migration)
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
		_, err := compileStep(exprlang.New(), []approval.FormFieldDefinition{textField("a")},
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

func TestChainProject(t *testing.T) {
	ctx := context.Background()
	v1 := mustStep(t, []approval.FormFieldDefinition{textField("reason"), textField("note")})
	v2 := mustStep(t, []approval.FormFieldDefinition{textField("purpose")}, approval.FieldMigration{Key: "purpose", From: "reason"})
	v3 := mustStep(t, []approval.FormFieldDefinition{textField("purpose"), textField("note")})
	c := &chain{targetID: "v3", position: map[string]int{"v1": 0, "v2": 1, "v3": 2}, steps: []*step{v1, v2, v3}}

	t.Run("CarriesOldVersionsThroughEveryStep", func(t *testing.T) {
		got, ok := c.project(ctx, "v1", map[string]any{"reason": "trip", "note": "n"}, misfits{}.record)
		require.True(t, ok, "A version in the chain projects")
		assert.Equal(t, map[string]any{"purpose": "trip"}, got,
			"A field removed and added back again stays dropped for instances older than the removal")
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
}

func TestFormValue(t *testing.T) {
	at := time.Date(2026, 6, 22, 9, 30, 0, 0, time.Local)

	assert.Equal(t, "2026-06-22", formValue(ColumnShape{Type: approval.ColumnDate}, at), "A date field holds the date")
	assert.Equal(t, "2026-06-22 09:30:00", formValue(ColumnShape{Type: approval.ColumnDatetime}, at), "A datetime field holds the datetime")
	assert.Equal(t, "2026-06-22 09:30:00", formValue(ColumnShape{Type: approval.ColumnText}, at), "Text holds the datetime")
	assert.Equal(t, at, formValue(ColumnShape{Type: approval.ColumnJSON}, at), "JSON keeps the value")
	assert.Equal(t, 3, formValue(ColumnShape{Type: approval.ColumnDate}, 3), "Other values pass through")
}
