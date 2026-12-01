package formapi

import (
	"github.com/coldsmirk/vef-framework-go/i18n"
	"github.com/coldsmirk/vef-framework-go/result"
)

// Response codes for form API catalog errors (2900-2999).
const (
	ErrCodeOperationNotFound    = 2900
	ErrCodeOperationNotRPC      = 2901
	ErrCodeOperationNotReadOnly = 2902
	ErrCodeAlreadyExists        = 2903
	ErrCodeLabelRequired        = 2904
	ErrCodeParamChannelInvalid  = 2905
	ErrCodeParamNameRequired    = 2906
	ErrCodeParamNotFound        = 2907
	ErrCodeParamDuplicate       = 2908
	ErrCodeDefaultValueInvalid  = 2909
	ErrCodeMappingKeyNotFound   = 2910
)

var (
	// ErrOperationNotFound reports that the referenced resource/action/version
	// is not registered in the API engine.
	ErrOperationNotFound = result.Err(
		i18n.T("form_api_operation_not_found"),
		result.WithCode(ErrCodeOperationNotFound),
	)
	// ErrOperationNotRPC reports that a non-RPC (e.g. REST) operation cannot be
	// added to the form API catalog.
	ErrOperationNotRPC = result.Err(
		i18n.T("form_api_operation_not_rpc"),
		result.WithCode(ErrCodeOperationNotRPC),
	)
	// ErrOperationNotReadOnly reports that an operation without ReadOnly: true
	// cannot be exposed to form previews or linkage sequences.
	ErrOperationNotReadOnly = result.Err(
		i18n.T("form_api_operation_not_read_only"),
		result.WithCode(ErrCodeOperationNotReadOnly),
	)
	// ErrAlreadyExists reports a duplicate (resource, action, version) entry.
	ErrAlreadyExists = result.Err(
		i18n.T("form_api_already_exists"),
		result.WithCode(ErrCodeAlreadyExists),
	)
	// ErrLabelRequired reports an empty or whitespace-only display label.
	ErrLabelRequired = result.Err(
		i18n.T("form_api_label_required"),
		result.WithCode(ErrCodeLabelRequired),
	)
	// ErrParamNameRequired reports a parameter entry with an empty name.
	ErrParamNameRequired = result.Err(
		i18n.T("form_api_param_name_required"),
		result.WithCode(ErrCodeParamNameRequired),
	)
)

func errParamChannelInvalid(channel string) result.Error {
	return result.Err(
		i18n.T("form_api_param_channel_invalid", map[string]any{"channel": channel}),
		result.WithCode(ErrCodeParamChannelInvalid),
	)
}

func errParamNotFound(channel, name string) result.Error {
	return result.Err(
		i18n.T("form_api_param_not_found", map[string]any{"channel": channel, "name": name}),
		result.WithCode(ErrCodeParamNotFound),
	)
}

func errParamDuplicate(channel, name string) result.Error {
	return result.Err(
		i18n.T("form_api_param_duplicate", map[string]any{"channel": channel, "name": name}),
		result.WithCode(ErrCodeParamDuplicate),
	)
}

func errDefaultValueKindInvalid(name, kind string) result.Error {
	return result.Err(
		i18n.T("form_api_default_value_kind_invalid", map[string]any{"name": name, "kind": kind}),
		result.WithCode(ErrCodeDefaultValueInvalid),
	)
}

func errDefaultValueReferenceInvalid(name, path string) result.Error {
	return result.Err(
		i18n.T("form_api_default_value_reference_invalid", map[string]any{"name": name, "path": path}),
		result.WithCode(ErrCodeDefaultValueInvalid),
	)
}

func errDefaultValueExpressionEmpty(name string) result.Error {
	return result.Err(
		i18n.T("form_api_default_value_expression_empty", map[string]any{"name": name}),
		result.WithCode(ErrCodeDefaultValueInvalid),
	)
}

func errMappingKeyNotFound(field, key string) result.Error {
	return result.Err(
		i18n.T("form_api_mapping_key_not_found", map[string]any{"field": field, "key": key}),
		result.WithCode(ErrCodeMappingKeyNotFound),
	)
}
