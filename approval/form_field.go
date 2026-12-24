package approval

import "github.com/coldsmirk/vef-framework-go/formapi"

// FormFieldDefinition represents a single form field.
type FormFieldDefinition struct {
	// Key is the unique identifier for this field (used in form data keys).
	Key string `json:"key"`
	// Kind is the field type (e.g., "input", "textarea", "select", "number", "date", "datetime", "daterange", "upload", "boolean", "table").
	Kind FieldKind `json:"kind"`
	// Label is the display label.
	Label string `json:"label"`
	// Placeholder is the input placeholder text.
	Placeholder string `json:"placeholder,omitempty"`
	// DefaultValue is the default value for this field.
	DefaultValue any `json:"defaultValue,omitempty"`
	// IsRequired indicates whether this field is required. On a FieldBoolean it
	// means the value must be true. The server enforces it on a field every
	// submission can carry; see Device.
	IsRequired bool `json:"isRequired,omitempty"`
	// Device names the one device whose form presents this field, for a form
	// designed for both. Empty means every designed device presents it. A
	// submission does not say which device it came from, and one from the other
	// device cannot carry this field, so requiring it — by IsRequired or by a
	// node's PermissionRequired — is left to that device's form. A column has
	// no device of its own: it follows its table.
	Device FormDevice `json:"device,omitempty"`
	// IsMultiple indicates whether a selection field (Kind == FieldSelect) holds
	// multiple chosen values as a list (e.g., checkbox-group, multi-select).
	// Drives condition operator validation and the flow designer's operator picker.
	IsMultiple bool `json:"isMultiple,omitempty"`
	// Granularity specifies the calendar granularity of a date or daterange field
	// ("year", "quarter", "month", or "day"; empty defaults to "day"). Valid only
	// on FieldDate and FieldDateRange; deploy validation rejects it on any other
	// kind or with an unrecognized value.
	Granularity DateGranularity `json:"granularity,omitempty"`
	// Options is the list of selectable options (for select, radio, checkbox, etc.).
	Options []FieldOption `json:"options,omitempty"`
	// OptionSource describes where a selection field's options come from when
	// they could not be enumerated into Options: a remote source the host
	// resolves, or a host data dictionary. The framework never resolves a remote
	// one — select validation checks a submitted value against Options and
	// accepts anything when there are none — and carries it for consumers that
	// must render a stored value as its label rather than as the raw value (see
	// formapi.Request.HasBoundParams for when that is a single lookup and
	// when it is per-row). A data dictionary is checked: with a CodeSetLoader
	// registered, a submitted value must be one of the dictionary's codes.
	OptionSource *FieldOptionSource `json:"optionSource,omitempty"`
	// Validation contains validation rules.
	Validation *ValidationRule `json:"validation,omitempty"`
	// Props contains additional component-specific properties.
	Props map[string]any `json:"props,omitempty"`
	// SortOrder controls the display order.
	SortOrder int `json:"sortOrder"`
	// ColumnType is the dialect-independent logical column type used when the
	// flow has table storage (see FormStorage). Empty falls back to a coarse
	// type derived from Kind (back-compat with schemas authored before this field).
	ColumnType ColumnDataType `json:"columnType,omitempty"`
	// Scale is the number of fractional digits for a ColumnDecimal column (the
	// DECIMAL/NUMERIC scale). Nil means an integer-shaped decimal (scale 0).
	Scale *int `json:"scale,omitempty"`
	// Columns defines the row shape of a table field (Kind == FieldTable):
	// each column is itself a field definition and reuses the same kinds and
	// validation rules, except that a column must not be another table —
	// detail tables are single-level by design. For a dynamic table field
	// (FixedRows == nil), Validation.MinLength / MaxLength bound the ROW COUNT,
	// and IsRequired means "at least one row". For a fixed-row table
	// (FixedRows != nil), the read-only item cell under FixedRows.ItemKey (and
	// the group cell under FixedRows.Grouped.Key when grouped) is kept out of
	// Columns.
	Columns []FormFieldDefinition `json:"columns,omitempty"`
	// FixedRows describes fixed-row (matrix/checklist) semantics for a table
	// field (Kind == FieldTable). Nil means dynamic rows (the applicant adds
	// and removes rows freely). Valid only on FieldTable; deploy validation
	// rejects it on any other kind.
	FixedRows *TableFixedRows `json:"fixedRows,omitempty"`
}

// TableFixedRows describes the fixed-row contract of a FieldTable field.
// Exactly one of Single and Grouped is populated:
//   - Single holds one flat FixedRowItems set; each row carries
//     {value, label} under ItemKey.
//   - Grouped holds single-level FixedRowGrouping; each row carries
//     {value, label} under Grouped.Key and ItemKey, with group rows contiguous
//     in declared order.
type TableFixedRows struct {
	// ItemKey is the row key holding the snapshotted {value, label} item cell.
	// It is never listed in FormFieldDefinition.Columns and is read-only for the
	// applicant.
	ItemKey string `json:"itemKey"`
	// ItemTitle is the designer's item.title; used for display and validation
	// messages only, and excluded from cross-device contract comparison.
	ItemTitle string `json:"itemTitle,omitempty"`
	// Single describes an ungrouped fixed-row item set.
	Single *FixedRowItems `json:"single,omitempty"`
	// Grouped describes single-level grouped fixed rows.
	Grouped *FixedRowGrouping `json:"grouped,omitempty"`
}

// FixedRowItems describes the row items of a fixed-row table or one group of a
// grouped fixed-row table. Exactly one of Items or Source is populated:
//   - Static (inline or dereferenced ref-to-static) enumerates Items in order;
//     submission validation requires submitted rows to match Items exactly
//     (count, order, value and label).
//   - CodeSet sets Source{Kind: OptionSourceCodeSet, CodeSet}; submission
//     validation checks each row's item value against the host's CodeSetLoader
//     (when registered) and enforces unique values.
//   - Remote sets Source{Kind: OptionSourceRemote, Request, Mapping};
//     submission validation checks row item shape and unique values only.
type FixedRowItems struct {
	// Items holds the frozen static row items in display order.
	Items []FieldOption `json:"items,omitempty"`
	// Source describes a non-static item source (codeSet or remote), post-dereference.
	Source *FieldOptionSource `json:"source,omitempty"`
}

// FixedRowGrouping describes single-level grouping for a fixed-row table.
type FixedRowGrouping struct {
	// Key is the row key holding the snapshotted {value, label} group cell.
	// It must differ from ItemKey and every template column key.
	Key string `json:"key"`
	// Groups lists the declared groups in display and submission order.
	Groups []FixedRowGroup `json:"groups"`
}

// FixedRowGroup describes one declared group in a grouped fixed-row table.
type FixedRowGroup struct {
	// FixedRowItems is embedded so items/source sit beside value/label in JSON.
	FixedRowItems

	// Value is the stable group code used for storage and reporting.
	Value string `json:"value"`
	// Label is the display name of the group.
	Label string `json:"label"`
}

// FieldOption represents a selectable option for select/radio/checkbox fields.
type FieldOption struct {
	Label string `json:"label"`
	Value any    `json:"value"`
}

// FieldOptionSource describes an option source the projection could not
// enumerate. It is the post-dereference view: a ref has already been resolved
// against the form-global sources, so a consumer never has to chase one.
type FieldOptionSource struct {
	// Kind classifies the source.
	Kind OptionSourceKind `json:"kind"`
	// Request addresses the operation returning an OptionSourceRemote source's
	// option records. Deploy validation rejects a remote descriptor without
	// one, so a consumer reading a deployed version's fields can rely on it
	// being set.
	Request *formapi.Request `json:"request,omitempty"`
	// Mapping says how to read a label and a value out of each returned record.
	// Nil means the defaults.
	Mapping *formapi.OptionMapping `json:"mapping,omitempty"`
	// CodeSet names the host data dictionary of an OptionSourceCodeSet source —
	// the code set a mold CodeSetLoader loads and a CodeSetResolver translates.
	// Deploy validation rejects a code set descriptor without one.
	CodeSet string `json:"codeSet,omitempty"`
}

// ValidationRule contains validation constraints for a form field.
type ValidationRule struct {
	MinLength *int     `json:"minLength,omitempty"`
	MaxLength *int     `json:"maxLength,omitempty"`
	Min       *float64 `json:"min,omitempty"`
	Max       *float64 `json:"max,omitempty"`
	Pattern   string   `json:"pattern,omitempty"`
	Message   string   `json:"message,omitempty"`
}
