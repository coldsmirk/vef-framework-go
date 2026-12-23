package storage

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/coldsmirk/vef-framework-go/approval"
)

func fixedItems() *approval.FixedRowItems {
	return &approval.FixedRowItems{Items: []approval.FieldOption{{Value: "1", Label: "A"}}}
}

func fixedGrouping(key string) *approval.FixedRowGrouping {
	return &approval.FixedRowGrouping{
		Key:    key,
		Groups: []approval.FixedRowGroup{{Value: "g1", Label: "G1", Items: []approval.FieldOption{{Value: "1", Label: "A"}}}},
	}
}

func TestValidateTableFormSchema(t *testing.T) {
	t.Run("AcceptsCleanFields", func(t *testing.T) {
		assert.NoError(t, ValidateTableFormSchema("leave", []approval.FormFieldDefinition{
			{Key: "reason", Kind: approval.FieldTextarea},
			{Key: "amount", Kind: approval.FieldNumber},
		}), "Ordinary keys should map to columns")
	})

	t.Run("AcceptsNil", func(t *testing.T) {
		assert.NoError(t, ValidateTableFormSchema("leave", nil), "An empty form projects into the built-in columns alone")
	})

	t.Run("RejectsLeadingDigit", func(t *testing.T) {
		err := ValidateTableFormSchema("leave", []approval.FormFieldDefinition{{Key: "123abc", Kind: approval.FieldInput}})
		assert.ErrorIs(t, err, ErrInvalidGeneratedIdentifier, "A key starting with a digit is no identifier")
	})

	t.Run("RejectsEmptySanitizedKey", func(t *testing.T) {
		err := ValidateTableFormSchema("leave", []approval.FormFieldDefinition{{Key: "   ", Kind: approval.FieldInput}})
		assert.ErrorIs(t, err, ErrInvalidGeneratedIdentifier, "A key that sanitizes to nothing has no column")
	})

	t.Run("RejectsReservedColumns", func(t *testing.T) {
		for _, key := range []string{"id", "instance_id", "flow_version_id", "row_index", "projected_at"} {
			err := ValidateTableFormSchema("leave", []approval.FormFieldDefinition{{Key: key, Kind: approval.FieldInput}})
			assert.ErrorIs(t, err, ErrReservedColumnName, "Key %q must not shadow a built-in column", key)
		}
	})

	t.Run("RejectsSanitizedDuplicates", func(t *testing.T) {
		err := ValidateTableFormSchema("leave", []approval.FormFieldDefinition{
			{Key: "a.b", Kind: approval.FieldInput},
			{Key: "a-b", Kind: approval.FieldInput},
		})
		assert.ErrorIs(t, err, ErrDuplicateColumnName, "Two keys sanitizing to one column must collide")
	})

	t.Run("RejectsUnknownColumnType", func(t *testing.T) {
		err := ValidateTableFormSchema("leave", []approval.FormFieldDefinition{{Key: "a", Kind: approval.FieldInput, ColumnType: "blob"}})
		assert.ErrorIs(t, err, ErrInvalidColumnType, "An unknown column type has no mapping")
	})
}

func TestValidateTableFormSchemaChildTables(t *testing.T) {
	t.Run("RejectsReservedChildColumn", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{
			{Key: "items", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{{Key: "row_index", Kind: approval.FieldNumber}}},
		}
		assert.ErrorIs(t, ValidateTableFormSchema("leave", fields), ErrReservedColumnName, "Child columns must not shadow row_index")
	})

	t.Run("RejectsTableKeysSanitizingToSameName", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{
			{Key: "line items", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{{Key: "a", Kind: approval.FieldInput}}},
			{Key: "line-items", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{{Key: "a", Kind: approval.FieldInput}}},
		}
		assert.ErrorIs(t, ValidateTableFormSchema("leave", fields), ErrDuplicateColumnName, "Two table fields must not share a child table")
	})

	t.Run("RejectsKeysCollidingAfterTruncation", func(t *testing.T) {
		long := func(tail string) string { return "expense_details_breakdown_lines_" + tail }
		fields := []approval.FormFieldDefinition{
			{Key: long("january"), Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{{Key: "a", Kind: approval.FieldInput}}},
			{Key: long("february"), Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{{Key: "a", Kind: approval.FieldInput}}},
		}
		assert.ErrorIs(t, ValidateTableFormSchema("leave", fields), ErrDuplicateColumnName,
			"Keys colliding after suffix truncation must fail at deploy")
	})

	t.Run("TruncationFollowsTheTableName", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{
			tableField("expense_details_line_january", textField("a")),
			tableField("expense_details_line_february", textField("a")),
		}
		assert.NoError(t, ValidateTableFormSchema(strings.Repeat("n", 24), fields), "Keys differing within 28 characters keep apart")

		err := ValidateTableFormSchema(strings.Repeat("n", tableNameMaxLen), fields)
		assert.ErrorIs(t, err, ErrDuplicateColumnName, "The longest name leaves 20 characters, where the keys are the same")
	})

	t.Run("AllowsSameColumnKeyAcrossTables", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{
			{Key: "amount", Kind: approval.FieldNumber},
			{Key: "a", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{{Key: "amount", Kind: approval.FieldNumber}}},
			{Key: "b", Kind: approval.FieldTable, Columns: []approval.FormFieldDefinition{{Key: "amount", Kind: approval.FieldNumber}}},
		}
		assert.NoError(t, ValidateTableFormSchema("leave", fields), "Column pools are per table")
	})

	t.Run("RejectsColumnCollidingWithItemCell", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{{
			Key: "checks", Kind: approval.FieldTable,
			FixedRows: &approval.TableFixedRows{ItemKey: "item", Single: fixedItems()},
			Columns:   []approval.FormFieldDefinition{{Key: "item_value", Kind: approval.FieldInput}},
		}}
		assert.ErrorIs(t, ValidateTableFormSchema("leave", fields), ErrDuplicateColumnName,
			"A column colliding with <itemKey>_value must be rejected")
	})

	t.Run("RejectsColumnCollidingWithGroupCell", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{{
			Key: "checks", Kind: approval.FieldTable,
			FixedRows: &approval.TableFixedRows{ItemKey: "item", Grouped: fixedGrouping("group")},
			Columns:   []approval.FormFieldDefinition{{Key: "group_label", Kind: approval.FieldInput}},
		}}
		assert.ErrorIs(t, ValidateTableFormSchema("leave", fields), ErrDuplicateColumnName,
			"A column colliding with <groupKey>_label must be rejected")
	})

	t.Run("RejectsGroupKeySanitizingToItemKey", func(t *testing.T) {
		fields := []approval.FormFieldDefinition{{
			Key: "checks", Kind: approval.FieldTable,
			FixedRows: &approval.TableFixedRows{ItemKey: "check_key", Grouped: fixedGrouping("Check-Key")},
			Columns:   []approval.FormFieldDefinition{{Key: "note", Kind: approval.FieldInput}},
		}}
		assert.ErrorIs(t, ValidateTableFormSchema("leave", fields), ErrDuplicateColumnName,
			"A group key sanitizing to the item key's columns must be rejected")
	})

	t.Run("RejectsUnmappableCellKeys", func(t *testing.T) {
		item := []approval.FormFieldDefinition{{
			Key: "checks", Kind: approval.FieldTable,
			FixedRows: &approval.TableFixedRows{ItemKey: "123item", Single: fixedItems()},
		}}
		assert.ErrorIs(t, ValidateTableFormSchema("leave", item), ErrInvalidGeneratedIdentifier, "An unmappable item key must be rejected")

		group := []approval.FormFieldDefinition{{
			Key: "checks", Kind: approval.FieldTable,
			FixedRows: &approval.TableFixedRows{ItemKey: "item", Grouped: fixedGrouping("9group")},
		}}
		assert.ErrorIs(t, ValidateTableFormSchema("leave", group), ErrInvalidGeneratedIdentifier, "An unmappable group key must be rejected")
	})
}
