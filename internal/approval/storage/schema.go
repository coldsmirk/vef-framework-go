package storage

import (
	"fmt"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/i18n"
	"github.com/coldsmirk/vef-framework-go/result"
)

// Built-in column names. A form field key colliding with one of them is
// rejected rather than silently shadowing the built-in column.
const (
	columnID            = "id"
	columnInstanceID    = "instance_id"
	columnFlowVersionID = "flow_version_id"
	columnRowIndex      = "row_index"
	columnProjectedAt   = "projected_at"
)

var reservedColumns = map[string]struct{}{
	columnID:            {},
	columnInstanceID:    {},
	columnFlowVersionID: {},
	columnRowIndex:      {},
	columnProjectedAt:   {},
}

// ValidateTableFormSchema verifies that every form field key can be turned
// into a safe, unique, non-reserved physical column identifier, and every
// detail-table key into a unique child table name beside the flow's storage
// table name. It gates both a deploy to a flow with table storage and turning
// table storage on, so an unmappable key surfaces to the admin as an
// approval.ErrInvalidFormDesign naming the field, rather than when tables are
// built.
func ValidateTableFormSchema(tableName string, fields []approval.FormFieldDefinition) error {
	seen := reservedColumnPool()
	childNames := map[string]string{}

	for _, field := range fields {
		if field.Kind == approval.FieldTable {
			if err := validateChildTableSchema(tableName, field, childNames); err != nil {
				return err
			}

			continue
		}

		if err := validateColumnField(field.Key, field, seen); err != nil {
			return err
		}
	}

	return nil
}

// unmappable refuses a form for a field the tables cannot hold. message tells
// the form's designer which field and why; cause says it to errors.Is.
func unmappable(cause error, message string) error {
	return fmt.Errorf("%w: %w", result.Err(message, result.WithCode(approval.ErrCodeInvalidFormDesign)), cause)
}

// reservedColumnPool seeds a fresh identifier pool with the built-in columns.
func reservedColumnPool() map[string]struct{} {
	pool := make(map[string]struct{}, len(reservedColumns))
	for name := range reservedColumns {
		pool[name] = struct{}{}
	}

	return pool
}

// validateColumnField checks one field's mapping into the given identifier
// pool: a known column-type override, a safe sanitized identifier, and no
// collision with built-ins or earlier fields. path names the field in errors:
// its key, after "<table>." for a detail table's column.
func validateColumnField(path string, field approval.FormFieldDefinition, seen map[string]struct{}) error {
	if field.ColumnType != "" && !field.ColumnType.IsValid() {
		return unmappable(ErrInvalidColumnType, i18n.T("approval_form_table_field_type_invalid", map[string]any{
			"field": path,
			"type":  field.ColumnType,
		}))
	}

	return validateGeneratedColumnName(path, sanitizeForIdentifier(field.Key), seen)
}

func validateGeneratedColumnName(path, column string, seen map[string]struct{}) error {
	if err := approval.ValidateBusinessIdentifier(column); err != nil || column == "" {
		return unmappable(ErrInvalidGeneratedIdentifier, i18n.T("approval_form_table_field_key_invalid", map[string]any{
			"field": path,
			"max":   identifierMaxLen,
		}))
	}

	if _, reserved := reservedColumns[column]; reserved {
		return unmappable(ErrReservedColumnName, i18n.T("approval_form_table_field_reserved", map[string]any{
			"field":  path,
			"column": column,
		}))
	}

	if _, dup := seen[column]; dup {
		return unmappable(ErrDuplicateColumnName, i18n.T("approval_form_table_field_duplicate", map[string]any{
			"field":  path,
			"column": column,
		}))
	}

	seen[column] = struct{}{}

	return nil
}

// fixedRowColumnNames derives the two physical columns materialized for a
// fixed-row table's {value, label} group or item cell, so SQL reports can
// group and display directly without parsing JSON.
func fixedRowColumnNames(cellKey string) (valueCol, labelCol string) {
	base := sanitizeForIdentifier(cellKey)

	return base + "_value", base + "_label"
}

func validateFixedRowColumns(tableKey, cellKey string, pool map[string]struct{}) error {
	path := tableKey + "." + cellKey
	valueCol, labelCol := fixedRowColumnNames(cellKey)

	for _, column := range []string{valueCol, labelCol} {
		if err := validateGeneratedColumnName(path, column, pool); err != nil {
			return err
		}
	}

	return nil
}

// validateChildTableSchema checks a detail-table field's physical mapping:
// the truncated child-name segment must be a safe, unique identifier, and
// every column — the materialized fixed-row cell columns included — must map
// safely within the child table's own pool. childNames holds the segments
// taken so far, each with the key that took it.
func validateChildTableSchema(tableName string, field approval.FormFieldDefinition, childNames map[string]string) error {
	// De-dupe on the same truncated segment generation emits, so two long
	// keys sharing a prefix collide here rather than in the database.
	suffix := childTableSuffix(tableName, field.Key)

	if err := approval.ValidateBusinessIdentifier(suffix); err != nil || suffix == "" {
		return unmappable(ErrInvalidGeneratedIdentifier, i18n.T("approval_form_table_child_key_invalid", map[string]any{
			"field": field.Key,
		}))
	}

	if other, dup := childNames[suffix]; dup {
		return unmappable(ErrDuplicateColumnName, i18n.T("approval_form_table_child_duplicate", map[string]any{
			"field":  field.Key,
			"other":  other,
			"length": childSuffixRoom(tableName),
		}))
	}

	childNames[suffix] = field.Key

	pool := reservedColumnPool()

	if field.FixedRows != nil {
		if field.FixedRows.Grouped != nil {
			if err := validateFixedRowColumns(field.Key, field.FixedRows.Grouped.Key, pool); err != nil {
				return err
			}
		}

		if err := validateFixedRowColumns(field.Key, field.FixedRows.ItemKey, pool); err != nil {
			return err
		}
	}

	for _, column := range field.Columns {
		if err := validateColumnField(field.Key+"."+column.Key, column, pool); err != nil {
			return err
		}
	}

	return nil
}
