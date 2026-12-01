package formapi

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
