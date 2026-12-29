package approval

import (
	"github.com/coldsmirk/vef-framework-go/i18n"
	"github.com/coldsmirk/vef-framework-go/result"
)

// Response codes for approval-domain API errors (40xxx range).
// 400xx: flow definition; 401xx: instance; 402xx: task; 403xx: assignee
// resolution; 404xx: form data; 406xx: urge; 407xx: access / admin.
//
// The React side keys messages by code, so a retired code is never reassigned.
const (
	ErrCodeFlowNotFound              = 40001
	ErrCodeFlowNotActive             = 40002
	ErrCodeNoPublishedVersion        = 40003
	ErrCodeVersionNotDraft           = 40004
	ErrCodeInvalidFlowDesign         = 40005
	ErrCodeFlowCodeExists            = 40006
	ErrCodeVersionNotFound           = 40007
	ErrCodeInvalidBusinessIdentifier = 40008
	ErrCodeInvalidTitleTemplate      = 40009
	ErrCodeInvalidFormDesign         = 40010
	ErrCodeBindingIncomplete         = 40011
	// 40012 is retired with the flow binding mode.
	ErrCodeInvalidInitiatorKind = 40013
	// 40014 is retired (former version storage mode) and 40015 is retired
	// (former flow-binding lock); do not reassign them.
	ErrCodeBindingColumnsConflict = 40016
	// 40017 is retired with the flow binding mode; do not reassign it.
	ErrCodeBindingSchemaInvalid        = 40018
	ErrCodeBindingKeyNotUnique         = 40019
	ErrCodeBindingStatusMappingInvalid = 40020
	ErrCodeInvalidFlowLabel            = 40021
	ErrCodeInitiatorsNotAllowed        = 40022
	ErrCodeInitiatorsRequired          = 40023
	// 40024 is retired (former shared-flow people rule); do not reassign it.
	ErrCodeCategoryNotFound          = 40025
	ErrCodeSharedFlowCodeExists      = 40026
	ErrCodeInitiationWindowClosed    = 40027
	ErrCodeUserHandedOver            = 40028
	ErrCodeBusinessKindNotRegistered = 40029
	ErrCodeBusinessKindRequired      = 40030
	ErrCodeAnnotationNotFound        = 40031
	ErrCodeAnnotationNotEditable     = 40032
	ErrCodeAnnotationAnchorInvalid   = 40033
	ErrCodeAnnotationAudienceInvalid = 40034
	ErrCodeAnnotationNotAllowed      = 40035

	ErrCodeVoidNotAllowed      = 40036
	ErrCodeInstanceNotVoidable = 40037
	ErrCodeVoidBlocked         = 40038
	ErrCodeVoidRequestPending  = 40039
	ErrCodeVoidPolicyInvalid   = 40040
	ErrCodeIdempotencyConflict = 40041

	// 40042 and 40045 are retired with the version storage mode; do not
	// reassign them.
	ErrCodeFormTableNameInvalid      = 40043
	ErrCodeFormTableNameTaken        = 40044
	ErrCodeFormMigrationRuleRequired = 40046
	ErrCodeFormMigrationInvalid      = 40047
	ErrCodeFormMigrationStale        = 40048
	ErrCodeFormTableNotApplicable    = 40049
	ErrCodeFlowCodeMismatch          = 40050
	ErrCodeFlowCodeReserved          = 40051
	ErrCodeFlowCodeRequired          = 40052
	ErrCodeBusinessKindFixed         = 40053
	ErrCodeFormTableEnabled          = 40054
	ErrCodeFormTableNotEnabled       = 40055

	ErrCodeInstanceNotFound          = 40101
	ErrCodeInstanceCompleted         = 40102
	ErrCodeNotAllowedInitiate        = 40103
	ErrCodeWithdrawNotAllowed        = 40104
	ErrCodeResubmitNotAllowed        = 40105
	ErrCodeInvalidInstanceTransition = 40106
	ErrCodeBusinessRefRequired       = 40107
	ErrCodeBindingTargetBusy         = 40108
	ErrCodeInvalidBusinessRef        = 40109
	ErrCodeBindingProjectionNotFound = 40110

	ErrCodeTaskNotFound             = 40201
	ErrCodeTaskNotPending           = 40202
	ErrCodeNotAssignee              = 40203
	ErrCodeInvalidTaskTransition    = 40204
	ErrCodeRollbackNotAllowed       = 40205
	ErrCodeAddAssigneeNotAllowed    = 40206
	ErrCodeTransferNotAllowed       = 40207
	ErrCodeOpinionRequired          = 40208
	ErrCodeManualCcNotAllowed       = 40209
	ErrCodeRemoveAssigneeNotAllowed = 40210
	ErrCodeInvalidAddAssigneeType   = 40211
	ErrCodeNotApplicant             = 40212
	ErrCodeInvalidRollbackTarget    = 40213
	ErrCodeLastAssigneeRemoval      = 40214
	ErrCodeInvalidTransferTarget    = 40215
	ErrCodeNoUsersSpecified         = 40216
	ErrCodeGroupQuorumUnreachable   = 40217

	ErrCodeNoAssignee            = 40301
	ErrCodeAssigneeResolveFailed = 40302

	ErrCodeFormValidationFailed = 40401

	ErrCodeUrgeCooldown = 40601

	ErrCodeAccessDenied        = 40701
	ErrCodeTerminateNotAllowed = 40702
	ErrCodeCrossTenantAccess   = 40703
)

// Outward-facing error sentinels. Messages are resolved through i18n at
// package init time using the language selected by VEF_I18N_LANGUAGE.
//
// These are sentinel values — callers use errors.Is to recognize them, which
// result.Error implements by comparing Code, so the values must remain
// stable. They are public because Service returns them to host code, which
// must be able to tell "flow not active" from "not allowed to initiate"
// without comparing numeric codes. Switching i18n language at runtime (e.g.
// via i18n.SetLanguage in tests) will not update these frozen messages; new
// translations only take effect on process restart.
var (
	ErrFlowNotFound       = result.Err(i18n.T("approval_flow_not_found"), result.WithCode(ErrCodeFlowNotFound))
	ErrFlowNotActive      = result.Err(i18n.T("approval_flow_not_active"), result.WithCode(ErrCodeFlowNotActive))
	ErrNoPublishedVersion = result.Err(i18n.T("approval_no_published_version"), result.WithCode(ErrCodeNoPublishedVersion))
	ErrVersionNotDraft    = result.Err(i18n.T("approval_version_not_draft"), result.WithCode(ErrCodeVersionNotDraft))
	ErrInvalidFlowDesign  = result.Err(i18n.T("approval_invalid_flow_design"), result.WithCode(ErrCodeInvalidFlowDesign))
	ErrFlowCodeExists     = result.Err(i18n.T("approval_flow_code_exists"), result.WithCode(ErrCodeFlowCodeExists))
	ErrVersionNotFound    = result.Err(i18n.T("approval_version_not_found"), result.WithCode(ErrCodeVersionNotFound))
	// ErrInvalidBusinessIdentifier rejects dynamic business table / column
	// names that do not match the SQL-identifier policy enforced by
	// ValidateBusinessIdentifier, which returns it directly. Flow CRUD
	// validation surfaces it to operators; the write-back re-checks the same
	// rule as defense-in-depth.
	ErrInvalidBusinessIdentifier = result.Err(
		i18n.T("approval_invalid_business_identifier"),
		result.WithCode(ErrCodeInvalidBusinessIdentifier),
	)
	// ErrInvalidTitleTemplate rejects an instance title template that does
	// not parse as a Go text/template at flow create / update time, so a
	// broken template cannot silently break every subsequent submission.
	ErrInvalidTitleTemplate = result.Err(i18n.T("approval_invalid_title_template"), result.WithCode(ErrCodeInvalidTitleTemplate))
	// ErrInvalidFlowLabel rejects a flow label whose key would silently break
	// the label equality filter or whose value blows past the storage bound,
	// at flow create / update time.
	ErrInvalidFlowLabel = result.Err(i18n.T("approval_invalid_flow_label"), result.WithCode(ErrCodeInvalidFlowLabel))
	// ErrInvalidFormDesign rejects a structurally broken form schema at
	// deploy time (duplicate keys, unknown field kind, uncompilable
	// validation pattern) so configuration faults never surface as data
	// errors to the applicant.
	ErrInvalidFormDesign = result.Err(i18n.T("approval_invalid_form_design"), result.WithCode(ErrCodeInvalidFormDesign))
	// ErrBindingIncomplete rejects a business binding missing its table,
	// key columns, status column, or instance-ID fencing column at save time.
	ErrBindingIncomplete = result.Err(i18n.T("approval_binding_incomplete"), result.WithCode(ErrCodeBindingIncomplete))

	// ErrInvalidInitiatorKind rejects an out-of-enum initiator kind at save
	// time — an unknown value would silently never match any user.
	ErrInvalidInitiatorKind = result.Err(i18n.T("approval_invalid_initiator_kind"), result.WithCode(ErrCodeInvalidInitiatorKind))

	// ErrInitiatorsNotAllowed rejects saving initiator rules on a flow open to
	// everyone. The two settings are mutually exclusive: initiation permission
	// short-circuits on isAllInitiationAllowed and never consults the rules, so
	// storing them would show a restriction in the admin UI that does not hold.
	ErrInitiatorsNotAllowed = result.Err(i18n.T("approval_initiators_not_allowed"), result.WithCode(ErrCodeInitiatorsNotAllowed))

	// ErrInitiatorsRequired rejects a restricted flow that names nobody who may
	// start it — no rules at all, or a rule selecting nothing, which matches no
	// applicant and leaves the flow just as unstartable. It also keeps an empty
	// initiator list unambiguous: it means exactly "open to everyone", so one
	// query answers who may start a flow.
	ErrInitiatorsRequired = result.Err(i18n.T("approval_initiators_required"), result.WithCode(ErrCodeInitiatorsRequired))
	// ErrCategoryNotFound rejects placing a flow or a category under a category
	// that does not exist or belongs to another tenant. A flow and its category,
	// and a category and its parent, always share a tenant — a shared flow sits
	// under a category of the tenant that owns it.
	ErrCategoryNotFound          = result.Err(i18n.T("approval_category_not_found"), result.WithCode(ErrCodeCategoryNotFound))
	ErrBusinessKindNotRegistered = result.Err(i18n.T("approval_business_kind_not_registered"), result.WithCode(ErrCodeBusinessKindNotRegistered))
	ErrVoidNotAllowed            = result.Err(i18n.T("approval_void_not_allowed"), result.WithCode(ErrCodeVoidNotAllowed))
	ErrInstanceNotVoidable       = result.Err(i18n.T("approval_instance_not_voidable"), result.WithCode(ErrCodeInstanceNotVoidable))
	ErrVoidBlocked               = result.Err(i18n.T("approval_void_blocked"), result.WithCode(ErrCodeVoidBlocked))
	ErrVoidRequestPending        = result.Err(i18n.T("approval_void_request_pending"), result.WithCode(ErrCodeVoidRequestPending))
	ErrIdempotencyConflict       = result.Err(i18n.T("approval_idempotency_conflict"), result.WithCode(ErrCodeIdempotencyConflict))
	ErrVoidPolicyInvalid         = result.Err(i18n.T("approval_void_policy_invalid"), result.WithCode(ErrCodeVoidPolicyInvalid))
	ErrAnnotationNotFound        = result.Err(i18n.T("approval_annotation_not_found"), result.WithCode(ErrCodeAnnotationNotFound))
	ErrAnnotationNotEditable     = result.Err(i18n.T("approval_annotation_not_editable"), result.WithCode(ErrCodeAnnotationNotEditable))
	ErrAnnotationAnchorInvalid   = result.Err(i18n.T("approval_annotation_anchor_invalid"), result.WithCode(ErrCodeAnnotationAnchorInvalid))
	ErrAnnotationAudienceInvalid = result.Err(i18n.T("approval_annotation_audience_invalid"), result.WithCode(ErrCodeAnnotationAudienceInvalid))
	ErrAnnotationNotAllowed      = result.Err(i18n.T("approval_annotation_not_allowed"), result.WithCode(ErrCodeAnnotationNotAllowed))
	ErrBusinessKindRequired      = result.Err(i18n.T("approval_business_kind_required"), result.WithCode(ErrCodeBusinessKindRequired))
	ErrUserHandedOver            = result.Err(i18n.T("approval_user_handed_over"), result.WithCode(ErrCodeUserHandedOver))
	ErrInitiationWindowClosed    = result.Err(i18n.T("approval_initiation_window_closed"), result.WithCode(ErrCodeInitiationWindowClosed))
	// ErrSharedFlowCodeExists rejects creating a shared flow whose code another
	// shared flow already holds, in whichever tenant. Every tenant is offered
	// every shared flow, so two with one code would leave a code naming two
	// flows in a tenant that defines neither.
	ErrSharedFlowCodeExists = result.Err(i18n.T("approval_shared_flow_code_exists"), result.WithCode(ErrCodeSharedFlowCodeExists))
	// ErrFlowCodeRequired rejects a flow without a code whose kind declares
	// none to take.
	ErrFlowCodeRequired = result.Err(i18n.T("approval_flow_code_required"), result.WithCode(ErrCodeFlowCodeRequired))
	// ErrFormTableNameInvalid rejects a storage table name that is not lowercase
	// words joined by single underscores within the length limit.
	ErrFormTableNameInvalid = result.Err(i18n.T("approval_form_table_name_invalid"), result.WithCode(ErrCodeFormTableNameInvalid))
	// ErrFormTableNameTaken rejects a storage table name another flow holds or
	// whose physical table already exists in the database.
	ErrFormTableNameTaken = result.Err(i18n.T("approval_form_table_name_taken"), result.WithCode(ErrCodeFormTableNameTaken))
	// ErrFormTableEnabled rejects turning table storage on for a flow that
	// already has it.
	ErrFormTableEnabled = result.Err(i18n.T("approval_form_table_enabled"), result.WithCode(ErrCodeFormTableEnabled))
	// ErrFormTableNotEnabled rejects rebuilding or turning off the table storage
	// of a flow that has none.
	ErrFormTableNotEnabled = result.Err(i18n.T("approval_form_table_not_enabled"), result.WithCode(ErrCodeFormTableNotEnabled))
	// ErrFormTableNotApplicable rejects table storage on a business flow, whose
	// data the business tables hold: turning it on for one, or giving a business
	// kind to a flow that has it.
	ErrFormTableNotApplicable = result.Err(i18n.T("approval_form_table_not_applicable"), result.WithCode(ErrCodeFormTableNotApplicable))
	// ErrFormMigrationRuleRequired rejects deploying to a flow with table
	// storage a design that changes a field's column type incompatibly without
	// a conversion expression for it.
	ErrFormMigrationRuleRequired = result.Err(
		i18n.T("approval_form_migration_rule_required"),
		result.WithCode(ErrCodeFormMigrationRuleRequired),
	)
	// ErrFormMigrationInvalid rejects a malformed conversion rule: an unknown
	// target or source, a source of another shape, an expression that does not
	// compile, or a default the target column cannot hold.
	ErrFormMigrationInvalid = result.Err(i18n.T("approval_form_migration_invalid"), result.WithCode(ErrCodeFormMigrationInvalid))
	// ErrFormMigrationStale rejects publishing a version whose conversion rules
	// were written against a version that is no longer the published one, or
	// that was saved before its flow had table storage and so has none; saving
	// the design again writes them against the published version.
	ErrFormMigrationStale = result.Err(i18n.T("approval_form_migration_stale"), result.WithCode(ErrCodeFormMigrationStale))
	// ErrBindingColumnsConflict rejects duplicate key/write-back columns, which
	// could otherwise mutate the lookup key or assign one column twice.
	ErrBindingColumnsConflict = result.Err(i18n.T("approval_binding_columns_conflict"), result.WithCode(ErrCodeBindingColumnsConflict))
	// ErrBindingKeyNotUnique rejects key columns that are not backed by one
	// complete, non-null primary or unique key.
	ErrBindingKeyNotUnique = result.Err(i18n.T("approval_binding_key_not_unique"), result.WithCode(ErrCodeBindingKeyNotUnique))
	// ErrBindingStatusMappingInvalid rejects unknown approval statuses and blank
	// target values in a business status mapping.
	ErrBindingStatusMappingInvalid = result.Err(
		i18n.T("approval_binding_status_mapping_invalid"),
		result.WithCode(ErrCodeBindingStatusMappingInvalid),
	)

	ErrInstanceNotFound          = result.Err(i18n.T("approval_instance_not_found"), result.WithCode(ErrCodeInstanceNotFound))
	ErrInstanceCompleted         = result.Err(i18n.T("approval_instance_completed"), result.WithCode(ErrCodeInstanceCompleted))
	ErrNotAllowedInitiate        = result.Err(i18n.T("approval_not_allowed_initiate"), result.WithCode(ErrCodeNotAllowedInitiate))
	ErrWithdrawNotAllowed        = result.Err(i18n.T("approval_withdraw_not_allowed"), result.WithCode(ErrCodeWithdrawNotAllowed))
	ErrResubmitNotAllowed        = result.Err(i18n.T("approval_resubmit_not_allowed"), result.WithCode(ErrCodeResubmitNotAllowed))
	ErrInvalidInstanceTransition = result.Err(i18n.T("approval_invalid_instance_transition"), result.WithCode(ErrCodeInvalidInstanceTransition))
	ErrBusinessRefRequired       = result.Err(i18n.T("approval_business_ref_required"), result.WithCode(ErrCodeBusinessRefRequired))
	ErrBindingTargetBusy         = result.Err(i18n.T("approval_binding_target_busy"), result.WithCode(ErrCodeBindingTargetBusy))
	ErrInvalidBusinessRef        = result.Err(i18n.T("approval_invalid_business_ref"), result.WithCode(ErrCodeInvalidBusinessRef))
	ErrBindingProjectionNotFound = result.Err(
		i18n.T("approval_binding_projection_not_found"),
		result.WithCode(ErrCodeBindingProjectionNotFound),
	)

	ErrTaskNotFound             = result.Err(i18n.T("approval_task_not_found"), result.WithCode(ErrCodeTaskNotFound))
	ErrTaskNotPending           = result.Err(i18n.T("approval_task_not_pending"), result.WithCode(ErrCodeTaskNotPending))
	ErrNotAssignee              = result.Err(i18n.T("approval_not_assignee"), result.WithCode(ErrCodeNotAssignee))
	ErrInvalidTaskTransition    = result.Err(i18n.T("approval_invalid_task_transition"), result.WithCode(ErrCodeInvalidTaskTransition))
	ErrRollbackNotAllowed       = result.Err(i18n.T("approval_rollback_not_allowed"), result.WithCode(ErrCodeRollbackNotAllowed))
	ErrAddAssigneeNotAllowed    = result.Err(i18n.T("approval_add_assignee_not_allowed"), result.WithCode(ErrCodeAddAssigneeNotAllowed))
	ErrTransferNotAllowed       = result.Err(i18n.T("approval_transfer_not_allowed"), result.WithCode(ErrCodeTransferNotAllowed))
	ErrOpinionRequired          = result.Err(i18n.T("approval_opinion_required"), result.WithCode(ErrCodeOpinionRequired))
	ErrManualCcNotAllowed       = result.Err(i18n.T("approval_manual_cc_not_allowed"), result.WithCode(ErrCodeManualCcNotAllowed))
	ErrRemoveAssigneeNotAllowed = result.Err(i18n.T("approval_remove_assignee_not_allowed"), result.WithCode(ErrCodeRemoveAssigneeNotAllowed))
	ErrInvalidAddAssigneeType   = result.Err(i18n.T("approval_invalid_add_assignee_type"), result.WithCode(ErrCodeInvalidAddAssigneeType))
	ErrNotApplicant             = result.Err(i18n.T("approval_not_applicant"), result.WithCode(ErrCodeNotApplicant))
	ErrInvalidRollbackTarget    = result.Err(i18n.T("approval_invalid_rollback_target"), result.WithCode(ErrCodeInvalidRollbackTarget))
	ErrLastAssigneeRemoval      = result.Err(i18n.T("approval_last_assignee_removal"), result.WithCode(ErrCodeLastAssigneeRemoval))
	ErrInvalidTransferTarget    = result.Err(i18n.T("approval_invalid_transfer_target"), result.WithCode(ErrCodeInvalidTransferTarget))
	// ErrGroupQuorumUnreachable refuses a change of approvers after which the
	// node's GroupQuorum could no longer be met.
	ErrGroupQuorumUnreachable = result.Err(i18n.T("approval_group_quorum_unreachable"), result.WithCode(ErrCodeGroupQuorumUnreachable))
	ErrNoUsersSpecified       = result.Err(i18n.T("approval_no_users_specified"), result.WithCode(ErrCodeNoUsersSpecified))

	ErrNoAssignee            = result.Err(i18n.T("approval_no_assignee"), result.WithCode(ErrCodeNoAssignee))
	ErrAssigneeResolveFailed = result.Err(i18n.T("approval_assignee_resolve_failed"), result.WithCode(ErrCodeAssigneeResolveFailed))

	ErrFormValidationFailed = result.Err(i18n.T("approval_form_validation_failed"), result.WithCode(ErrCodeFormValidationFailed))
	// ErrFormDataTooLarge rejects submissions whose JSON-encoded form data
	// would exceed vef.approval.form_data_max_bytes. Stops malicious clients
	// from blowing up the JSONB column or driving the runtime into OOM via
	// deeply nested or massive maps.
	ErrFormDataTooLarge = result.Err(
		i18n.T("approval_form_data_too_large"),
		result.WithCode(ErrCodeFormValidationFailed),
	)

	ErrAccessDenied = result.Err(i18n.T("approval_access_denied"), result.WithCode(ErrCodeAccessDenied))
	// ErrTerminateNotAllowed rejects force-closing an instance whose status
	// has no terminate transition on the instance state machine (already in
	// a final status).
	ErrTerminateNotAllowed = result.Err(i18n.T("approval_terminate_not_allowed"), result.WithCode(ErrCodeTerminateNotAllowed))
	// ErrCrossTenantAccess is what CallerContext answers when a caller without
	// authority over a tenant — one belonging to another tenant or to none —
	// acts on that tenant's data. Lookups of a
	// single entity usually translate it into their not-found error, so a
	// probing caller cannot tell an entity of another tenant from a missing
	// one; lists and writes surface it as is.
	ErrCrossTenantAccess = result.Err(i18n.T("approval_cross_tenant_access"), result.WithCode(ErrCodeCrossTenantAccess))
)

// ErrBindingTableMissing rejects a binding whose configured table does not
// exist in the primary database, naming the missing table. It carries
// ErrCodeBindingSchemaInvalid so errors.Is and the React code map still treat
// it as one class with the column variant.
func ErrBindingTableMissing(table string) result.Error {
	return result.Err(
		i18n.T("approval_binding_table_missing", map[string]any{"table": table}),
		result.WithCode(ErrCodeBindingSchemaInvalid),
	)
}

// ErrFlowCodeMismatch rejects a flow of a single-flow kind whose code is not
// the one the kind declares (BusinessKindDescriptor.FlowCode): business code
// starts the kind by that code, so a flow under another one is never reached.
func ErrFlowCodeMismatch(kind BusinessKind, code string) result.Error {
	return result.Err(
		i18n.T("approval_flow_code_mismatch", map[string]any{"kind": kind, "code": code}),
		result.WithCode(ErrCodeFlowCodeMismatch),
	)
}

// ErrFlowCodeReserved rejects a flow taking a code a single-flow kind declares
// when the flow is not of that kind: business code starting the kind would
// reach it instead of a flow its handler serves.
func ErrFlowCodeReserved(code string, kind BusinessKind) result.Error {
	return result.Err(
		i18n.T("approval_flow_code_reserved", map[string]any{"code": code, "kind": kind}),
		result.WithCode(ErrCodeFlowCodeReserved),
	)
}

// ErrBusinessKindFixed rejects giving a flow a business kind when it already
// serves another one: business code starts a kind by its flows, and their
// instances and write-back follow the kind, so a flow's kind never changes.
func ErrBusinessKindFixed(kind BusinessKind) result.Error {
	return result.Err(
		i18n.T("approval_business_kind_fixed", map[string]any{"kind": kind}),
		result.WithCode(ErrCodeBusinessKindFixed),
	)
}

// ErrBindingColumnMissing rejects a binding whose configured column does not
// exist in the primary database, naming the missing column. It shares
// ErrCodeBindingSchemaInvalid with the table variant.
func ErrBindingColumnMissing(column string) result.Error {
	return result.Err(
		i18n.T("approval_binding_column_missing", map[string]any{"column": column}),
		result.WithCode(ErrCodeBindingSchemaInvalid),
	)
}
