package formapi

import "strings"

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
