package approval

// FormMigration describes how a version's form data derives from the data of
// the version it was deployed against, for a flow that has table storage (see
// FormStorage). Such a flow keeps one set of projection tables across its
// versions; the tables always hold every instance projected into the structure
// of the version they mirror, so an older instance's data is carried forward
// version by version through these rules. The instance's own form_data is never
// rewritten.
type FormMigration struct {
	// BaseVersionID is the version that was published when this one was
	// deployed; the rules read its data. Empty when no version was published.
	BaseVersionID string `json:"baseVersionId,omitempty"`
	// Fields lists the rules. A field without a rule takes the base value
	// stored under its own key.
	Fields []FieldMigration `json:"fields,omitempty"`
	// Dropped lists the fields — or "<tableField>.<column>" for a detail
	// table's — whose column or table goes for good. A field an earlier
	// version had and this one does not otherwise keeps its column, retired,
	// with the values it holds.
	Dropped []string `json:"dropped,omitempty"`
}

// FieldMigration derives one field — or one column of a detail table — from
// the base version's data.
type FieldMigration struct {
	// Key names the target: a field key, or "<tableField>.<column>" for a
	// detail-table column.
	Key string `json:"key"`
	// From names the source in the base version: a field key for a field, a
	// column key inside the source row for a column. Empty reads the same key.
	From string `json:"from,omitempty"`
	// Expr is an expression over `value` (the source value, nil when absent)
	// and `row` (the object holding it: the whole form for a field, the
	// source row for a column). Empty takes the source value as is. Not
	// allowed on a detail-table field itself.
	Expr string `json:"expr,omitempty"`
	// Default replaces a value the expression fails on or the target column
	// cannot hold. Omitted means NULL.
	Default any `json:"default,omitempty"`
}
