package shared

// Message IDs for the approval module's i18n keys.
// Only constants referenced cross-file (template params, factory errors,
// or mapping tables) are defined here — they template dynamic errors built
// inside the module. Single-use sentinel keys are inlined directly at their
// result.Err definition in the public approval/api_errors.go, which is also
// where the ErrCode* constants live so hosts can match Service errors.
const (
	// Initiation window errors. {{.next}} is the next opening in the rule's timezone.
	ErrMessageInitiationWindowClosed = "approval_initiation_window_closed"

	// Explicit handover picks. {{.user}} identifies the rejected user and
	// {{.successor}} names their successor when one exists.
	ErrMessageUserHandedOver = "approval_user_handed_over"

	// Void errors. {{.blockers}} lists the reasons a reversal cannot proceed.
	ErrMessageVoidBlocked = "approval_void_blocked"

	// Urge errors. Template parameters:
	//   {{.minutes}} — cooldown window in minutes
	ErrMessageUrgeTooFrequent = "approval_urge_too_frequent"

	// Assignee resolution errors. Template parameters:
	//   {{.field}} — form field key the assignee IDs were read from
	//   {{.ids}}   — the IDs the host's UserInfoResolver did not know
	ErrMessageFormFieldAssigneeUnresolved = "approval_form_field_assignee_unresolved"

	// Form field validation errors. Template parameters:
	//   {{.field}} — field label or key
	//   {{.min}}   — minimum length / value
	//   {{.max}}   — maximum length / value
	ErrMessageFormFieldNotDefined            = "approval_form_field_not_defined"
	ErrMessageFormFieldRequired              = "approval_form_field_required"
	ErrMessageFormFieldMustBeString          = "approval_form_field_must_be_string"
	ErrMessageFormFieldMustBeNumber          = "approval_form_field_must_be_number"
	ErrMessageFormFieldMustBeBoolean         = "approval_form_field_must_be_boolean"
	ErrMessageFormFieldMustBeChecked         = "approval_form_field_must_be_checked"
	ErrMessageFormFieldMustBeInteger         = "approval_form_field_must_be_integer"
	ErrMessageFormFieldMinLength             = "approval_form_field_min_length"
	ErrMessageFormFieldMaxLength             = "approval_form_field_max_length"
	ErrMessageFormFieldInvalidValidation     = "approval_form_field_invalid_validation"
	ErrMessageFormFieldPatternMismatch       = "approval_form_field_pattern_mismatch"
	ErrMessageFormFieldMinValue              = "approval_form_field_min_value"
	ErrMessageFormFieldMaxValue              = "approval_form_field_max_value"
	ErrMessageFormFieldEmpty                 = "approval_form_field_empty"
	ErrMessageFormFieldInvalidFileItem       = "approval_form_field_invalid_file_item"
	ErrMessageFormFieldMustBeFile            = "approval_form_field_must_be_file"
	ErrMessageFormFieldInvalidValue          = "approval_form_field_invalid_value"
	ErrMessageFormFieldMustBeRowList         = "approval_form_field_must_be_row_list"
	ErrMessageFormFieldMustBeRowObject       = "approval_form_field_must_be_row_object"
	ErrMessageFormFieldMinRows               = "approval_form_field_min_rows"
	ErrMessageFormFieldMaxRows               = "approval_form_field_max_rows"
	ErrMessageFormFieldTableCell             = "approval_form_field_table_cell"
	ErrMessageFormFieldFixedRowsMismatch     = "approval_form_field_fixed_rows_mismatch"
	ErrMessageFormFieldInvalidRowItem        = "approval_form_field_invalid_row_item"
	ErrMessageFormFieldFixedRowItemMismatch  = "approval_form_field_fixed_row_item_mismatch"
	ErrMessageFormFieldDuplicateRowItem      = "approval_form_field_duplicate_row_item"
	ErrMessageFormFieldInvalidRowGroup       = "approval_form_field_invalid_row_group"
	ErrMessageFormFieldFixedRowGroupMismatch = "approval_form_field_fixed_row_group_mismatch"
	ErrMessageFormFieldFixedRowGroupOrder    = "approval_form_field_fixed_row_group_order"
	ErrMessageFormFieldInvalidDate           = "approval_form_field_invalid_date"
	ErrMessageFormFieldInvalidDatetime       = "approval_form_field_invalid_datetime"
	ErrMessageFormFieldMustBeDateRange       = "approval_form_field_must_be_date_range"
	ErrMessageFormFieldInvalidDateRange      = "approval_form_field_invalid_date_range"
)
