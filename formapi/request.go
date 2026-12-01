// Package formapi defines wire contracts shared between form schemas,
// designers, and backend APIs.
package formapi

import "strings"

// DynamicValueKind classifies how a form parameter value is supplied: a fixed
// literal configured at design time, or a value resolved by the form runtime
// from scope or an expression before issuing a request.
type DynamicValueKind string

const (
	// DynamicValueLiteral is a fixed value, identical for every evaluation.
	DynamicValueLiteral DynamicValueKind = "literal"
	// DynamicValueReference is read from the form runtime's scope by dot path,
	// such as a field key or a context path like "$applicant.departmentId".
	DynamicValueReference DynamicValueKind = "reference"
	// DynamicValueExpression is evaluated by the form runtime against current
	// form values and context (for example, cascading option queries).
	DynamicValueExpression DynamicValueKind = "expression"
)

// IsValid reports whether the dynamic value kind is one of the defined values.
func (k DynamicValueKind) IsValid() bool {
	switch k {
	case DynamicValueLiteral, DynamicValueReference, DynamicValueExpression:
		return true
	default:
		return false
	}
}

// DynamicValue represents a single configurable parameter value in a form
// request or API catalog entry. Exactly one payload field is meaningful per
// Kind: Value for a literal, Path for a reference, Source for an expression.
type DynamicValue struct {
	// Kind selects which payload field carries the value.
	Kind DynamicValueKind `json:"kind"`
	// Value holds a literal value. Deliberately not omitempty — a literal
	// false, 0, or "" is an explicit value chosen by the author and must
	// survive JSON round-trips.
	Value any `json:"value"`
	// Path is the dot-separated scope path read when Kind is DynamicValueReference.
	Path string `json:"path,omitempty"`
	// Source is the expression source evaluated when Kind is DynamicValueExpression.
	Source string `json:"source,omitempty"`
}

// IsBound reports whether this value depends on live form or runtime state
// (reference or expression) rather than a fixed literal.
func (v DynamicValue) IsBound() bool {
	return v.Kind == DynamicValueReference || v.Kind == DynamicValueExpression
}

// Request addresses a backend RPC operation invoked by a form data source or
// action sequence, carrying unevaluated parameter values for both request
// channels (Params and Meta).
//
// Parameters may be literals or bound to live form state, so a request does
// not necessarily resolve identically for every record. Ask HasBoundParams
// before assuming one call can serve an entire table or column.
type Request struct {
	// Resource is the API resource name.
	Resource string `json:"resource"`
	// Action is the operation name on that resource.
	Action string `json:"action"`
	// Version is the resource version (e.g. "v1"). Empty means the default.
	Version string `json:"version,omitempty"`
	// Params are unevaluated values sent in Request.Params (decoded by api.P structs).
	Params map[string]DynamicValue `json:"params,omitempty"`
	// Meta are unevaluated values sent in Request.Meta (decoded by api.M structs
	// and built-in meta types such as page.Pageable).
	Meta map[string]DynamicValue `json:"meta,omitempty"`
}

// HasBoundParams reports whether any parameter in Params or Meta is bound to
// live form or runtime state by reference or expression.
func (r *Request) HasBoundParams() bool {
	if r == nil {
		return false
	}

	return hasBoundValues(r.Params) || hasBoundValues(r.Meta)
}

func hasBoundValues(values map[string]DynamicValue) bool {
	for _, value := range values {
		if value.IsBound() {
			return true
		}
	}

	return false
}

// OptionMapping specifies which keys of a returned record map to a form
// option's fields and hierarchy. Empty keys fall back to defaults: "label",
// "value", "disabled", "description", and "children". Setting ParentKey tells
// consumers to assemble flat records into a tree and ignore ChildrenKey.
type OptionMapping struct {
	// LabelKey is the record key holding the display label.
	LabelKey string `json:"labelKey,omitempty"`
	// ValueKey is the record key holding the stored value.
	ValueKey string `json:"valueKey,omitempty"`
	// DisabledKey is the record key marking an option as unselectable.
	DisabledKey string `json:"disabledKey,omitempty"`
	// DescriptionKey is the record key holding secondary description text.
	DescriptionKey string `json:"descriptionKey,omitempty"`
	// ChildrenKey is the record key holding nested child records (defaults to "children").
	ChildrenKey string `json:"childrenKey,omitempty"`
	// ParentKey is the record key holding a flat record's parent value; when set,
	// consumers assemble the tree from it and ignore ChildrenKey.
	ParentKey string `json:"parentKey,omitempty"`
}

// Normalize trims surrounding whitespace from every mapping key and returns
// nil when all keys are blank (meaning every option attribute uses its default).
func (m *OptionMapping) Normalize() *OptionMapping {
	if m == nil {
		return nil
	}

	normalized := OptionMapping{
		LabelKey:       strings.TrimSpace(m.LabelKey),
		ValueKey:       strings.TrimSpace(m.ValueKey),
		DisabledKey:    strings.TrimSpace(m.DisabledKey),
		DescriptionKey: strings.TrimSpace(m.DescriptionKey),
		ChildrenKey:    strings.TrimSpace(m.ChildrenKey),
		ParentKey:      strings.TrimSpace(m.ParentKey),
	}

	if normalized == (OptionMapping{}) {
		return nil
	}

	return &normalized
}
