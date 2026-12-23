package storage

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/coldsmirk/vef-framework-go/approval"
)

// opSummary renders a plan's ops as "<kind> <table>[.<column>]" for compact
// assertions.
func opSummary(plan layoutPlan) []string {
	names := map[opKind]string{
		opCreateTable:   "create",
		opDropTable:     "drop",
		opAddColumn:     "add",
		opDropColumn:    "drop-column",
		opTableComment:  "comment",
		opColumnComment: "comment-column",
	}

	out := make([]string, len(plan.ops))
	for i, op := range plan.ops {
		out[i] = names[op.kind] + " " + op.table.Name
		if op.kind == opAddColumn || op.kind == opDropColumn || op.kind == opColumnComment {
			out[i] += "." + op.column.Name
		}
	}

	return out
}

func leaveTables(fields ...approval.FormFieldDefinition) []tableSpec {
	return buildTables("leave", "Leave", projectFields(fields))
}

func TestPlanLayout(t *testing.T) {
	items := approval.FormFieldDefinition{Key: "items", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{textField("name")}}

	t.Run("CreatesEveryTableFromNothing", func(t *testing.T) {
		plan := planLayout(nil, leaveTables(textField("reason"), items))
		assert.Equal(t, []string{"create apv_form_leave", "create apv_form_leave__items"}, opSummary(plan), "Every table is created")
		assert.False(t, plan.recreated, "Creating tables recreates no column")
	})

	t.Run("UnchangedOnlyRestatesComments", func(t *testing.T) {
		tables := leaveTables(textField("reason"))
		plan := planLayout(tables, tables)
		assert.Equal(t, []string{"comment apv_form_leave"}, opSummary(plan), "An unchanged layout only refreshes the table comment")
	})

	t.Run("AddsAndDropsColumns", func(t *testing.T) {
		plan := planLayout(leaveTables(textField("reason"), textField("old")), leaveTables(textField("reason"), textField("note")))
		assert.Equal(t, []string{"drop-column apv_form_leave.old", "add apv_form_leave.note", "comment apv_form_leave"}, opSummary(plan),
			"A removed field drops its column and a new one adds its column")
		assert.False(t, plan.recreated, "Adding and dropping fields recreates no column")
	})

	t.Run("RetypeRecreatesColumn", func(t *testing.T) {
		plan := planLayout(leaveTables(textField("due")), leaveTables(dateField("due")))
		assert.Equal(t, []string{"drop-column apv_form_leave.due", "add apv_form_leave.due", "comment apv_form_leave"}, opSummary(plan),
			"A retyped column is dropped and added again")
		assert.True(t, plan.recreated, "Existing rows must be refilled")
	})

	t.Run("RelabelUpdatesColumnComment", func(t *testing.T) {
		before := textField("reason")
		after := textField("reason")
		after.Label = "Why"

		plan := planLayout(leaveTables(before), leaveTables(after))
		assert.Equal(t, []string{"comment-column apv_form_leave.reason", "comment apv_form_leave"}, opSummary(plan),
			"A relabeled field only refreshes its comment")
		assert.False(t, plan.recreated, "Relabeling changes no data")
	})

	t.Run("DropsRemovedChildTable", func(t *testing.T) {
		plan := planLayout(leaveTables(textField("reason"), items), leaveTables(textField("reason")))
		assert.Equal(t, []string{"comment apv_form_leave", "drop apv_form_leave__items"}, opSummary(plan), "A removed detail field drops its table")
	})

	t.Run("RetypedChildColumn", func(t *testing.T) {
		retyped := items
		retyped.Columns = []approval.FormFieldDefinition{dateField("name")}

		plan := planLayout(leaveTables(items), leaveTables(retyped))
		assert.Contains(t, opSummary(plan), "drop-column apv_form_leave__items.name", "The child column is dropped")
		assert.Contains(t, opSummary(plan), "add apv_form_leave__items.name", "The child column is added again")
		assert.True(t, plan.recreated, "A recreated child column needs refilling")
	})

	t.Run("RetiredFieldsKeepColumnAndTable", func(t *testing.T) {
		before := projectFields([]approval.FormFieldDefinition{textField("reason"), textField("note"), items})
		after := succeed("leave", before, []approval.FormFieldDefinition{textField("reason")}, nil)

		plan := planLayout(buildTables("leave", "Leave", before), buildTables("leave", "Leave", after))
		assert.Equal(t, []string{"comment-column apv_form_leave.note", "comment apv_form_leave", "comment apv_form_leave__items"}, opSummary(plan),
			"Retiring changes comments alone")
		assert.False(t, plan.recreated, "Existing rows keep their values")
	})

	t.Run("AnotherFieldTakingTheColumnName", func(t *testing.T) {
		plan := planLayout(leaveTables(textField("Note")), leaveTables(textField("note")))
		assert.Equal(t, []string{"drop-column apv_form_leave.note", "add apv_form_leave.note", "comment apv_form_leave"}, opSummary(plan),
			"The column is emptied of the other field's values")
		assert.True(t, plan.recreated, "Existing rows must be refilled")
	})

	t.Run("AnotherDetailFieldTakingTheTableName", func(t *testing.T) {
		upper := items
		upper.Key = "Items"

		plan := planLayout(leaveTables(upper), leaveTables(items))
		assert.Equal(t, []string{"comment apv_form_leave", "drop apv_form_leave__items", "create apv_form_leave__items"}, opSummary(plan),
			"The child table is emptied of the other field's rows")
		assert.True(t, plan.recreated, "Existing rows must be refilled")
	})
}
