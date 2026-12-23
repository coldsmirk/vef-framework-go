package storage

import (
	"fmt"

	"github.com/coldsmirk/vef-framework-go/approval"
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
// table storage on, so an unmappable key surfaces as a form-design error to
// the admin rather than when tables are built.
func ValidateTableFormSchema(tableName string, fields []approval.FormFieldDefinition) error {
	seen := reservedColumnPool()
	childNames := map[string]struct{}{}

	for _, field := range fields {
		if field.Kind == approval.FieldTable {
			if err := validateChildTableSchema(tableName, field, childNames); err != nil {
				return err
			}

			continue
		}

		if err := validateColumnField(field, seen); err != nil {
			return err
		}
	}

	return nil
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
// collision with built-ins or earlier fields.
func validateColumnField(field approval.FormFieldDefinition, seen map[string]struct{}) error {
	if field.ColumnType != "" && !field.ColumnType.IsValid() {
		return fmt.Errorf("%w: field key %q declares column type %q",
			ErrInvalidColumnType, field.Key, field.ColumnType)
	}

	return validateGeneratedColumnName(field.Key, sanitizeForIdentifier(field.Key), seen)
}

func validateGeneratedColumnName(sourceKey, column string, seen map[string]struct{}) error {
	if err := approval.ValidateBusinessIdentifier(column); err != nil || column == "" {
		return fmt.Errorf("%w: field key %q maps to invalid column %q",
			ErrInvalidGeneratedIdentifier, sourceKey, column)
	}

	if _, reserved := reservedColumns[column]; reserved {
		return fmt.Errorf("%w: field key %q collides with built-in column %q",
			ErrReservedColumnName, sourceKey, column)
	}

	if _, dup := seen[column]; dup {
		return fmt.Errorf("%w: field key %q maps to already-used column %q",
			ErrDuplicateColumnName, sourceKey, column)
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
	valueCol, labelCol := fixedRowColumnNames(cellKey)
	if err := validateGeneratedColumnName(cellKey+".value", valueCol, pool); err != nil {
		return fmt.Errorf("in table %q: %w", tableKey, err)
	}

	if err := validateGeneratedColumnName(cellKey+".label", labelCol, pool); err != nil {
		return fmt.Errorf("in table %q: %w", tableKey, err)
	}

	return nil
}

// validateChildTableSchema checks a detail-table field's physical mapping:
// the truncated child-name segment must be a safe, unique identifier, and
// every column — the materialized fixed-row cell columns included — must map
// safely within the child table's own pool.
func validateChildTableSchema(tableName string, field approval.FormFieldDefinition, childNames map[string]struct{}) error {
	// De-dupe on the same truncated segment generation emits, so two long
	// keys sharing a prefix collide here rather than in the database.
	suffix := childTableSuffix(tableName, field.Key)

	if err := approval.ValidateBusinessIdentifier(suffix); err != nil || suffix == "" {
		return fmt.Errorf("%w: table field key %q maps to invalid name %q",
			ErrInvalidGeneratedIdentifier, field.Key, suffix)
	}

	if _, dup := childNames[suffix]; dup {
		return fmt.Errorf("%w: table field key %q maps to already-used table name %q",
			ErrDuplicateColumnName, field.Key, suffix)
	}

	childNames[suffix] = struct{}{}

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
		if err := validateColumnField(column, pool); err != nil {
			return fmt.Errorf("in table %q: %w", field.Key, err)
		}
	}

	return nil
}
