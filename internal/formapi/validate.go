package formapi

import (
	"strings"

	"github.com/coldsmirk/go-collections"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/formapi"
	"github.com/coldsmirk/vef-framework-go/internal/apidesc"
)

var allowedReferenceRoots = collections.NewHashSetFrom("$user", "$applicant", "$globals", "$node")

type paramKey struct {
	in   string
	name string
}

// normalizeEntry trims surrounding whitespace from string fields, defaults
// blank version to api.VersionV1, normalizes option mapping, and clears empty
// parameter slices so persisted rows stay canonical.
func normalizeEntry(entry *Entry) {
	entry.Resource = strings.TrimSpace(entry.Resource)
	entry.Action = strings.TrimSpace(entry.Action)
	entry.Version = normalizeVersion(entry.Version)
	entry.Label = strings.TrimSpace(entry.Label)
	entry.Description = strings.TrimSpace(entry.Description)
	entry.GroupName = strings.TrimSpace(entry.GroupName)
	entry.Mapping = entry.Mapping.Normalize()

	if len(entry.Params) == 0 {
		entry.Params = nil

		return
	}

	normalized := make([]ParamConfig, len(entry.Params))
	for i, param := range entry.Params {
		param.In = strings.TrimSpace(param.In)
		param.Name = strings.TrimSpace(param.Name)
		param.Label = strings.TrimSpace(param.Label)
		param.Description = strings.TrimSpace(param.Description)

		if param.DefaultValue != nil {
			dv := *param.DefaultValue

			dv.Kind = formapi.DynamicValueKind(strings.TrimSpace(string(dv.Kind)))
			switch dv.Kind {
			case formapi.DynamicValueLiteral:
				dv.Path = ""
				dv.Source = ""
			case formapi.DynamicValueReference:
				dv.Value = nil
				dv.Path = strings.TrimSpace(dv.Path)
				dv.Source = ""
			case formapi.DynamicValueExpression:
				dv.Value = nil
				dv.Path = ""
				dv.Source = strings.TrimSpace(dv.Source)
			}

			param.DefaultValue = &dv
		}

		normalized[i] = param
	}

	entry.Params = normalized
}

// validateEntry normalizes entry and validates it against the live API
// descriptor catalog before persistence.
func validateEntry(catalog *apidesc.Catalog, entry *Entry) error {
	normalizeEntry(entry)

	if entry.Label == "" {
		return ErrLabelRequired
	}

	op := lookupOperation(catalog, entry.Resource, entry.Action, entry.Version)
	if op == nil {
		return ErrOperationNotFound
	}

	if op.Kind != api.KindRPC.String() {
		return ErrOperationNotRPC
	}

	if !op.ReadOnly {
		return ErrOperationNotReadOnly
	}

	if err := validateEntryParams(catalog, op, entry.Params); err != nil {
		return err
	}

	return validateEntryMapping(catalog, op, entry.Mapping)
}

func validateEntryParams(catalog *apidesc.Catalog, op *apidesc.Operation, params []ParamConfig) error {
	if len(params) == 0 {
		return nil
	}

	paramsInfo := resolveChannelInfo(catalog, channelParams, op.Params)
	metaInfo := resolveChannelInfo(catalog, channelMeta, op.Meta)
	seen := collections.NewHashSet[paramKey]()

	for _, param := range params {
		channel, ok := selectChannel(param.In, paramsInfo, metaInfo)
		if !ok {
			return errParamChannelInvalid(param.In)
		}

		if param.Name == "" {
			return ErrParamNameRequired
		}

		key := paramKey{in: param.In, name: param.Name}
		if seen.Contains(key) {
			return errParamDuplicate(param.In, param.Name)
		}

		seen.Add(key)

		if !channel.open {
			if _, exists := channel.byName[param.Name]; !exists {
				return errParamNotFound(param.In, param.Name)
			}
		}

		if param.DefaultValue != nil {
			if err := validateDefaultValue(param.Name, *param.DefaultValue); err != nil {
				return err
			}
		}
	}

	return nil
}

func validateDefaultValue(paramName string, dv formapi.DynamicValue) error {
	if !dv.Kind.IsValid() {
		return errDefaultValueKindInvalid(paramName, string(dv.Kind))
	}

	switch dv.Kind {
	case formapi.DynamicValueLiteral:
		return nil

	case formapi.DynamicValueReference:
		if !isValidContextReferencePath(dv.Path) {
			return errDefaultValueReferenceInvalid(paramName, dv.Path)
		}

		return nil

	case formapi.DynamicValueExpression:
		if strings.TrimSpace(dv.Source) == "" {
			return errDefaultValueExpressionEmpty(paramName)
		}

		return nil

	default:
		return errDefaultValueKindInvalid(paramName, string(dv.Kind))
	}
}

// isValidContextReferencePath accepts only dot-separated context paths rooted
// at $user, $applicant, $globals, or $node with at least one non-empty member
// segment. Form-local roots ($form, $vars, $steps) and bare keys are rejected
// because catalog defaults are form-independent.
func isValidContextReferencePath(path string) bool {
	if path == "" {
		return false
	}

	segments := strings.Split(path, ".")
	if len(segments) < 2 || !allowedReferenceRoots.Contains(segments[0]) {
		return false
	}

	for _, seg := range segments[1:] {
		if seg == "" || strings.TrimSpace(seg) != seg {
			return false
		}
	}

	return true
}

func validateEntryMapping(catalog *apidesc.Catalog, op *apidesc.Operation, mapping *formapi.OptionMapping) error {
	if mapping == nil || op.Result == nil {
		return nil
	}

	fieldSets := deriveRecordFieldSets(catalog, op.Result)
	if fieldSets.open {
		return nil
	}

	scalarBindings := []struct {
		field string
		key   string
	}{
		{"labelKey", mapping.LabelKey},
		{"valueKey", mapping.ValueKey},
		{"disabledKey", mapping.DisabledKey},
		{"descriptionKey", mapping.DescriptionKey},
		{"parentKey", mapping.ParentKey},
	}

	for _, binding := range scalarBindings {
		if binding.key != "" && !fieldSets.scalarKeys.Contains(binding.key) {
			return errMappingKeyNotFound(binding.field, binding.key)
		}
	}

	if mapping.ChildrenKey != "" && !fieldSets.arrayKeys.Contains(mapping.ChildrenKey) {
		return errMappingKeyNotFound("childrenKey", mapping.ChildrenKey)
	}

	return nil
}
