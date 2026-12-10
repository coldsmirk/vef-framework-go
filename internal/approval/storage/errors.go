package storage

import "errors"

var (
	// ErrInvalidGeneratedIdentifier indicates a form field key that cannot be
	// turned into a safe SQL identifier.
	ErrInvalidGeneratedIdentifier = errors.New("approval/storage: generated identifier is not SQL-safe")

	// ErrReservedColumnName indicates a form field key mapping to one of the
	// built-in columns.
	ErrReservedColumnName = errors.New("approval/storage: field key collides with a reserved column")

	// ErrDuplicateColumnName indicates two field keys mapping to the same
	// column, or two detail-table keys to the same child table.
	ErrDuplicateColumnName = errors.New("approval/storage: duplicate generated column name")

	// ErrInvalidColumnType indicates a form field declaring a column type that
	// is not a defined approval.ColumnDataType.
	ErrInvalidColumnType = errors.New("approval/storage: field has an invalid column data type")
)
