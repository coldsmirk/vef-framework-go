package approval

import (
	"encoding/json"

	"github.com/coldsmirk/vef-framework-go/calendar"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/decimal"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/timex"
)

// NewActionLog creates an ActionLog with the operator fields pre-filled from
// the acting user.
func (u UserInfo) NewActionLog(instanceID string, action ActionType) *ActionLog {
	return &ActionLog{
		InstanceID:             instanceID,
		Action:                 action,
		OperatorID:             u.ID,
		OperatorName:           u.Name,
		OperatorDepartmentID:   u.DepartmentID,
		OperatorDepartmentName: u.DepartmentName,
	}
}

// ── Flow Definition ─────────────────────────────────────────────────────────

// Flow represents a flow definition.
type Flow struct {
	orm.BaseModel `bun:"table:apv_flow,alias:af"`
	orm.FullAuditedModel

	// TenantID is the tenant that owns and manages the definition. It never
	// changes after creation.
	TenantID string `json:"tenantId" bun:"tenant_id"`
	// IsShared offers the flow to every tenant beside its own flows: any
	// tenant starts it like one of its own, and a flow of that tenant with the
	// same Code takes its place there. A shared flow's Code is unique among the
	// shared flows of every tenant, so a code names one flow per tenant. It is
	// fixed at creation.
	IsShared    bool    `json:"isShared" bun:"is_shared"`
	CategoryID  string  `json:"categoryId" bun:"category_id"`
	Code        string  `json:"code" bun:"code"`
	Name        string  `json:"name" bun:"name"`
	Icon        *string `json:"icon" bun:"icon,nullzero"`
	Description *string `json:"description" bun:"description,nullzero"`
	// Labels are host-owned selection metadata (e.g. which app a flow belongs
	// to, mobile availability). The framework stores them verbatim and offers
	// equality filtering in the flow list queries; it never interprets values.
	// Keys are restricted at save time to a JSON-path-safe charset — see
	// validateFlowLabels.
	Labels                 map[string]string    `json:"labels,omitempty" bun:"labels,type:jsonb,nullzero"`
	AdminUserIDs           []string             `json:"adminUserIds" bun:"admin_user_ids,type:jsonb"`
	IsAllInitiationAllowed bool                 `json:"isAllInitiationAllowed" bun:"is_all_initiation_allowed"`
	InstanceTitleTemplate  string               `json:"instanceTitleTemplate" bun:"instance_title_template"`
	IsActive               bool                 `json:"isActive" bun:"is_active"`
	CurrentVersion         int                  `json:"currentVersion" bun:"current_version"`
	InitiationWindow       *calendar.WindowRule `json:"initiationWindow,omitempty" bun:"initiation_window,type:jsonb,nullzero"`
	// BusinessKind is the kind the flow serves, nil for a form flow. Once set it
	// never changes: it is chosen at creation, or assigned once to a flow without
	// one (approval/flow.assign_business_kind). A single-flow kind's flow takes the
	// kind's code, and the kind's descriptor — not the flow — declares its
	// business binding.
	BusinessKind *BusinessKind `json:"businessKind,omitempty" bun:"business_kind,nullzero"`
	VoidPolicy   VoidPolicy    `json:"voidPolicy" bun:"void_policy,notnull,default:'disabled'"`
	VoidFlowCode *string       `json:"voidFlowCode,omitempty" bun:"void_flow_code,nullzero"`
}

// FlowCategory represents a category for grouping flows.
type FlowCategory struct {
	orm.BaseModel `bun:"table:apv_flow_category,alias:afc"`
	orm.FullAuditedModel

	// TenantID is the tenant that owns the category. A category holds only
	// flows and child categories of its own tenant — a shared flow sits under a
	// category of the tenant that owns it — and its tenant never changes.
	TenantID  string         `json:"tenantId" bun:"tenant_id"`
	Code      string         `json:"code" bun:"code"`
	Name      string         `json:"name" bun:"name"`
	Icon      *string        `json:"icon" bun:"icon,nullzero"`
	ParentID  *string        `json:"parentId" bun:"parent_id,nullzero"`
	SortOrder int            `json:"sortOrder" bun:"sort_order"`
	IsActive  bool           `json:"isActive" bun:"is_active"`
	Remark    *string        `json:"remark" bun:"remark,nullzero"`
	Children  []FlowCategory `json:"children,omitempty" bun:"-"`
}

// FlowVersion represents a versioned snapshot of a flow definition.
type FlowVersion struct {
	orm.BaseModel `bun:"table:apv_flow_version,alias:afv"`
	orm.FullAuditedModel

	FlowID      string          `json:"flowId" bun:"flow_id"`
	Version     int             `json:"version" bun:"version"`
	Status      VersionStatus   `json:"status" bun:"status"`
	Description *string         `json:"description" bun:"description,nullzero"`
	FlowSchema  *FlowDefinition `json:"flowSchema" bun:"flow_schema,type:jsonb,nullzero"`
	// FormSchema is the host-owned form designer document, stored and returned
	// as semantically equal JSON: the jsonb column normalizes formatting and
	// key order, while numeric precision is preserved end-to-end. The
	// framework never interprets it (see FormSchemaParser).
	FormSchema json.RawMessage `json:"formSchema" bun:"form_schema,type:jsonb,nullzero"`
	// FormFields is the flat field list derived from FormSchema at deploy —
	// the only form shape the framework itself consumes.
	FormFields  []FormFieldDefinition `json:"formFields" bun:"form_fields,type:jsonb,nullzero"`
	PublishedAt *timex.DateTime       `json:"publishedAt" bun:"published_at,nullzero"`
	PublishedBy *string               `json:"publishedBy" bun:"published_by,nullzero"`
	// BusinessBinding freezes the kind's declared binding
	// (BusinessKindDescriptor.Binding) when the version is deployed, so a
	// running instance keeps writing back the way it started even after the
	// declaration changes.
	BusinessBinding *BusinessBindingConfig `json:"businessBinding,omitempty" bun:"business_binding,type:jsonb,nullzero"`
	BusinessKind    *BusinessKind          `json:"businessKind,omitempty" bun:"business_kind,nullzero"`
	// FormMigration is how this version's form data derives from its base
	// version's, captured at deploy. Nil for a version deployed while its flow
	// had no table storage.
	FormMigration *FormMigration `json:"formMigration,omitempty" bun:"form_migration,type:jsonb,nullzero"`
}

// FormStorage turns table storage on for a flow: a flow that has one keeps its
// form data in projection tables beside apv_instance.form_data, which stays
// the source of truth every read path uses. The tables are the structured,
// queryable copy for reports — apv_form_<TableName> for the main table and
// apv_form_<TableName>__<field> for each detail-table field — and always hold
// every instance of the flow projected into the structure of VersionID: its own
// fields, and those of earlier versions it no longer has, whose columns stay
// (see FormMigration.Dropped). A flow without one stores form data in
// apv_instance.form_data alone.
type FormStorage struct {
	orm.BaseModel `bun:"table:apv_form_storage,alias:afst"`
	orm.FullAuditedModel

	FlowID string `json:"flowId" bun:"flow_id"`
	// TableName is the name the projection tables derive from, fixed for as
	// long as table storage is on.
	TableName string `json:"tableName" bun:"table_name"`
	// VersionID is the version whose structure the tables mirror; nil until
	// they are built, which a flow's first publish does.
	VersionID *string `json:"versionId" bun:"version_id,nullzero"`
	// LayoutRevision is the revision of the rules the tables were derived by.
	// The framework keeps it, so tables an earlier release built are written
	// as they are until the next publish or rebuild aligns them.
	LayoutRevision int `json:"-" bun:"layout_revision"`
	// IsStale reports that the tables already have VersionID's structure but
	// not every existing instance has been projected into it yet.
	IsStale bool `json:"isStale" bun:"is_stale"`
}

// FlowNode represents a node within a flow version.
type FlowNode struct {
	orm.BaseModel `bun:"table:apv_flow_node,alias:afn"`
	orm.FullAuditedModel

	FlowVersionID             string                    `json:"flowVersionId" bun:"flow_version_id"`
	Key                       string                    `json:"key" bun:"key"`
	Kind                      NodeKind                  `json:"kind" bun:"kind"`
	Name                      string                    `json:"name" bun:"name"`
	Description               *string                   `json:"description" bun:"description,nullzero"`
	ExecutionType             ExecutionType             `json:"executionType" bun:"execution_type"`
	ApprovalMethod            ApprovalMethod            `json:"approvalMethod" bun:"approval_method"`
	PassRule                  PassRule                  `json:"passRule" bun:"pass_rule"`
	PassRatio                 decimal.Decimal           `json:"passRatio" bun:"pass_ratio,type:numeric(5,2)"`
	PassCount                 int                       `json:"passCount" bun:"pass_count"`
	GroupQuorum               *GroupQuorum              `json:"groupQuorum,omitempty" bun:"group_quorum,type:jsonb,nullzero"`
	RejectRule                RejectRule                `json:"rejectRule" bun:"reject_rule"`
	EmptyAssigneeAction       EmptyAssigneeAction       `json:"emptyAssigneeAction" bun:"empty_assignee_action"`
	FallbackUserIDs           []string                  `json:"fallbackUserIds" bun:"fallback_user_ids,type:jsonb"`
	AdminUserIDs              []string                  `json:"adminUserIds" bun:"admin_user_ids,type:jsonb"`
	SameApplicantAction       SameApplicantAction       `json:"sameApplicantAction" bun:"same_applicant_action"`
	IsRollbackAllowed         bool                      `json:"isRollbackAllowed" bun:"is_rollback_allowed"`
	RollbackType              RollbackType              `json:"rollbackType" bun:"rollback_type"`
	RollbackDataStrategy      RollbackDataStrategy      `json:"rollbackDataStrategy" bun:"rollback_data_strategy"`
	RollbackTargetKeys        []string                  `json:"rollbackTargetKeys" bun:"rollback_target_keys,type:jsonb,nullzero"`
	IsAddAssigneeAllowed      bool                      `json:"isAddAssigneeAllowed" bun:"is_add_assignee_allowed"`
	AddAssigneeTypes          []AddAssigneeType         `json:"addAssigneeTypes" bun:"add_assignee_types,type:jsonb"`
	IsRemoveAssigneeAllowed   bool                      `json:"isRemoveAssigneeAllowed" bun:"is_remove_assignee_allowed"`
	FieldPermissions          map[string]Permission     `json:"fieldPermissions" bun:"field_permissions,type:jsonb"`
	IsManualCCAllowed         bool                      `json:"isManualCcAllowed" bun:"is_manual_cc_allowed"`
	IsTransferAllowed         bool                      `json:"isTransferAllowed" bun:"is_transfer_allowed"`
	IsOpinionRequired         bool                      `json:"isOpinionRequired" bun:"is_opinion_required"`
	TimeoutHours              int                       `json:"timeoutHours" bun:"timeout_hours"`
	TimeoutAction             TimeoutAction             `json:"timeoutAction" bun:"timeout_action"`
	TimeoutNotifyBeforeHours  int                       `json:"timeoutNotifyBeforeHours" bun:"timeout_notify_before_hours"`
	UrgeCooldownMinutes       int                       `json:"urgeCooldownMinutes" bun:"urge_cooldown_minutes"`
	ConsecutiveApproverAction ConsecutiveApproverAction `json:"consecutiveApproverAction" bun:"consecutive_approver_action"`
	IsReadConfirmRequired     bool                      `json:"isReadConfirmRequired" bun:"is_read_confirm_required"`
	Branches                  []ConditionBranch         `json:"branches" bun:"branches,type:jsonb,nullzero"`
}

// FlowEdge represents a directed edge between two flow nodes.
type FlowEdge struct {
	orm.BaseModel `bun:"table:apv_flow_edge,alias:afe"`
	orm.Model

	FlowVersionID string  `json:"flowVersionId" bun:"flow_version_id"`
	Key           string  `json:"key" bun:"key,nullzero"`
	SourceNodeID  string  `json:"sourceNodeId" bun:"source_node_id"`
	SourceNodeKey string  `json:"sourceNodeKey" bun:"source_node_key"`
	TargetNodeID  string  `json:"targetNodeId" bun:"target_node_id"`
	TargetNodeKey string  `json:"targetNodeKey" bun:"target_node_key"`
	SourceHandle  *string `json:"sourceHandle" bun:"source_handle,nullzero"`
}

// FlowNodeAssignee represents a node assignee configuration.
type FlowNodeAssignee struct {
	orm.BaseModel `bun:"table:apv_flow_node_assignee,alias:afna"`
	orm.Model

	NodeID    string       `json:"nodeId" bun:"node_id"`
	Kind      AssigneeKind `json:"kind" bun:"kind"`
	IDs       []string     `json:"ids" bun:"ids,type:jsonb"`
	FormField *string      `json:"formField" bun:"form_field,nullzero"`
	SortOrder int          `json:"sortOrder" bun:"sort_order"`
}

// FlowNodeCC represents a node CC configuration.
type FlowNodeCC struct {
	orm.BaseModel `bun:"table:apv_flow_node_cc,alias:afnc"`
	orm.Model

	NodeID    string   `json:"nodeId" bun:"node_id"`
	Kind      CCKind   `json:"kind" bun:"kind"`
	IDs       []string `json:"ids" bun:"ids,type:jsonb"`
	FormField *string  `json:"formField" bun:"form_field,nullzero"`
	Timing    CCTiming `json:"timing" bun:"timing"`
}

// FlowInitiator represents a flow initiator configuration.
type FlowInitiator struct {
	orm.BaseModel `bun:"table:apv_flow_initiator,alias:afi"`
	orm.Model

	FlowID string        `json:"flowId" bun:"flow_id"`
	Kind   InitiatorKind `json:"kind" bun:"kind"`
	IDs    []string      `json:"ids" bun:"ids,type:jsonb"`
}

// ── Instance & Task ─────────────────────────────────────────────────────────

// Instance represents a flow instance.
type Instance struct {
	orm.BaseModel `bun:"table:apv_instance,alias:ai"`
	orm.FullAuditedModel

	// TenantID is the tenant the instance runs in — the applicant's. It equals
	// the flow's tenant for a flow started in the tenant that owns it; for a
	// shared flow started elsewhere it is the starting tenant, never the
	// flow's, so tasks, visits, projections and events belong to the tenant
	// the work is done in.
	TenantID string `json:"tenantId" bun:"tenant_id"`
	FlowID   string `json:"flowId" bun:"flow_id"`
	// FlowCode snapshots the flow's business code at instance creation, like
	// the applicant fields. Flow codes are immutable (update_flow never
	// touches code), so the snapshot cannot drift; carrying it here lets
	// every event and projection self-describe without joining apv_flow.
	FlowCode                string          `json:"flowCode" bun:"flow_code"`
	FlowVersionID           string          `json:"flowVersionId" bun:"flow_version_id"`
	Title                   string          `json:"title" bun:"title"`
	InstanceNo              string          `json:"instanceNo" bun:"instance_no"`
	ApplicantID             string          `json:"applicantId" bun:"applicant_id"`
	ApplicantName           string          `json:"applicantName" bun:"applicant_name"`
	ApplicantDepartmentID   *string         `json:"applicantDepartmentId" bun:"applicant_department_id,nullzero"`
	ApplicantDepartmentName *string         `json:"applicantDepartmentName" bun:"applicant_department_name,nullzero"`
	Status                  InstanceStatus  `json:"status" bun:"status"`
	CurrentNodeID           *string         `json:"currentNodeId" bun:"current_node_id,nullzero"`
	FinishedAt              *timex.DateTime `json:"finishedAt" bun:"finished_at,nullzero"`
	// BusinessRef is the opaque reference to the bound business record. The
	// engine only parses the default single-key / composite-JSON shapes — hosts
	// remain free to choose another shape (business number, encoded tuple, …)
	// by registering BusinessRefResolver.
	BusinessRef *string        `json:"businessRef" bun:"business_ref,nullzero"`
	FormData    map[string]any `json:"formData" bun:"form_data,type:jsonb,nullzero"`
	// Globals is the host-supplied global-variable snapshot taken at instance
	// start (tenant attributes, applicant roles, business limits, …). Condition
	// evaluation resolves field subjects and expression bindings against it, so
	// routing stays deterministic across re-evaluation — like the applicant
	// department, it reflects the world at initiation, not live state.
	Globals map[string]any `json:"globals" bun:"globals,type:jsonb,nullzero"`
	// BusinessProjectionID identifies the durable target state claimed at
	// instance start. Every later transition writes through that state so flow
	// edits and stale workers cannot redirect or overwrite the binding.
	BusinessProjectionID *string       `json:"businessProjectionId,omitempty" bun:"business_projection_id,nullzero"`
	BusinessKind         *BusinessKind `json:"businessKind,omitempty" bun:"business_kind,nullzero"`
}

// BusinessProjection stores the latest desired business-table state for one
// bound record. One row represents one physical target; OwnerInstanceID and
// AppliedOwnerInstanceID fence stale instances when a later approval takes
// ownership.
type BusinessProjection struct {
	orm.BaseModel `bun:"table:apv_business_projection,alias:abp"`
	orm.FullAuditedModel

	TenantID               string                            `json:"tenantId" bun:"tenant_id"`
	FlowID                 string                            `json:"flowId" bun:"flow_id"`
	FlowVersionID          string                            `json:"flowVersionId" bun:"flow_version_id"`
	OwnerInstanceID        string                            `json:"ownerInstanceId" bun:"owner_instance_id"`
	AppliedOwnerInstanceID *string                           `json:"appliedOwnerInstanceId,omitempty" bun:"applied_owner_instance_id,nullzero"`
	TargetHash             string                            `json:"targetHash" bun:"target_hash"`
	Consistency            config.ApprovalBindingConsistency `json:"consistency" bun:"consistency"`
	Binding                *BusinessBindingConfig            `json:"binding" bun:"binding,type:jsonb"`
	RecordKey              json.RawMessage                   `json:"recordKey" bun:"record_key,type:jsonb"`
	DesiredStatus          InstanceStatus                    `json:"desiredStatus" bun:"desired_status"`
	DesiredStartedAt       timex.DateTime                    `json:"desiredStartedAt" bun:"desired_started_at"`
	DesiredFinishedAt      *timex.DateTime                   `json:"desiredFinishedAt,omitempty" bun:"desired_finished_at,nullzero"`
	DesiredRevision        int64                             `json:"desiredRevision" bun:"desired_revision"`
	AppliedRevision        int64                             `json:"appliedRevision" bun:"applied_revision"`
	Status                 BindingProjectionStatus           `json:"status" bun:"status"`
	AttemptCount           int                               `json:"attemptCount" bun:"attempt_count"`
	NextAttemptAt          *timex.DateTime                   `json:"nextAttemptAt,omitempty" bun:"next_attempt_at,nullzero"`
	LeaseUntil             *timex.DateTime                   `json:"leaseUntil,omitempty" bun:"lease_until,nullzero"`
	LastError              *string                           `json:"lastError,omitempty" bun:"last_error,nullzero"`
	AppliedAt              *timex.DateTime                   `json:"appliedAt,omitempty" bun:"applied_at,nullzero"`
}

// Applicant returns the applicant as a person snapshot.
func (i *Instance) Applicant() UserInfo {
	return UserInfo{
		ID:             i.ApplicantID,
		Name:           i.ApplicantName,
		DepartmentID:   i.ApplicantDepartmentID,
		DepartmentName: i.ApplicantDepartmentName,
	}
}

// Task represents an approval task.
type Task struct {
	orm.BaseModel `bun:"table:apv_task,alias:at"`
	orm.FullAuditedModel

	TenantID                  string           `json:"tenantId" bun:"tenant_id"`
	InstanceID                string           `json:"instanceId" bun:"instance_id"`
	NodeID                    string           `json:"nodeId" bun:"node_id"`
	VisitID                   string           `json:"visitId" bun:"visit_id"`
	AssigneeID                string           `json:"assigneeId" bun:"assignee_id"`
	AssigneeName              string           `json:"assigneeName" bun:"assignee_name"`
	AssigneeDepartmentID      *string          `json:"assigneeDepartmentId" bun:"assignee_department_id,nullzero"`
	AssigneeDepartmentName    *string          `json:"assigneeDepartmentName" bun:"assignee_department_name,nullzero"`
	DelegatorID               *string          `json:"delegatorId" bun:"delegator_id,nullzero"`
	DelegatorName             *string          `json:"delegatorName" bun:"delegator_name,nullzero"`
	DelegatorDepartmentID     *string          `json:"delegatorDepartmentId" bun:"delegator_department_id,nullzero"`
	DelegatorDepartmentName   *string          `json:"delegatorDepartmentName" bun:"delegator_department_name,nullzero"`
	SortOrder                 int              `json:"sortOrder" bun:"sort_order"`
	Status                    TaskStatus       `json:"status" bun:"status"`
	ReadAt                    *timex.DateTime  `json:"readAt" bun:"read_at,nullzero"`
	ParentTaskID              *string          `json:"parentTaskId" bun:"parent_task_id,nullzero"`
	AddAssigneeType           *AddAssigneeType `json:"addAssigneeType" bun:"add_assignee_type,nullzero"`
	Deadline                  *timex.DateTime  `json:"deadline" bun:"deadline,nullzero"`
	IsTimeout                 bool             `json:"isTimeout" bun:"is_timeout"`
	IsPreWarningSent          bool             `json:"isPreWarningSent" bun:"is_pre_warning_sent"`
	FinishedAt                *timex.DateTime  `json:"finishedAt" bun:"finished_at,nullzero"`
	PredecessorID             *string          `json:"predecessorId" bun:"predecessor_id,nullzero"`
	PredecessorName           *string          `json:"predecessorName" bun:"predecessor_name,nullzero"`
	PredecessorDepartmentID   *string          `json:"predecessorDepartmentId" bun:"predecessor_department_id,nullzero"`
	PredecessorDepartmentName *string          `json:"predecessorDepartmentName" bun:"predecessor_department_name,nullzero"`
	HandoverReason            *string          `json:"handoverReason,omitempty" bun:"handover_reason,nullzero"`
	// AssigneeRuleIDs are the node's assignee rules the task takes part under.
	// Someone who takes over or joins a seat inherits them. Empty on the tasks
	// of the people an EmptyAssigneeAction called in, who decide in place of
	// the configured approvers.
	AssigneeRuleIDs []string `json:"assigneeRuleIds,omitempty" bun:"assignee_rule_ids,type:jsonb,nullzero"`
	// ApproverGroups are the groups the task's approval counts for under the
	// node's GroupQuorum, recorded when the task is created.
	ApproverGroups []ApproverGroup `json:"approverGroups,omitempty" bun:"approver_groups,type:jsonb,nullzero"`
}

// Assignee returns the task assignee as a person snapshot.
func (t *Task) Assignee() UserInfo {
	return UserInfo{
		ID:             t.AssigneeID,
		Name:           t.AssigneeName,
		DepartmentID:   t.AssigneeDepartmentID,
		DepartmentName: t.AssigneeDepartmentName,
	}
}

// Delegator returns the delegator as a person snapshot, or nil when the
// task did not arrive via delegation.
func (t *Task) Delegator() *UserInfo {
	if t.DelegatorID == nil {
		return nil
	}

	info := UserInfo{
		ID:             *t.DelegatorID,
		DepartmentID:   t.DelegatorDepartmentID,
		DepartmentName: t.DelegatorDepartmentName,
	}

	if t.DelegatorName != nil {
		info.Name = *t.DelegatorName
	}

	return &info
}

// Predecessor returns the predecessor as a person snapshot, or nil when the
// task did not arrive via handover.
func (t *Task) Predecessor() *UserInfo {
	if t.PredecessorID == nil {
		return nil
	}

	info := UserInfo{
		ID:             *t.PredecessorID,
		DepartmentID:   t.PredecessorDepartmentID,
		DepartmentName: t.PredecessorDepartmentName,
	}

	if t.PredecessorName != nil {
		info.Name = *t.PredecessorName
	}

	return &info
}

// NodeVisit records one traversal of a flow node by an instance: the engine
// inserts an active row when it enters a node and stamps the outcome
// (passed / rejected / returned / canceled) plus FinishedAt when the node
// concludes. Sequence is the per-instance step number, so ordering visits by
// it reconstructs the exact path the instance took — the authoritative source
// for the instance timeline and flow-graph progress projections. A node
// re-entered after a rollback gets a fresh visit row.
type NodeVisit struct {
	orm.BaseModel `bun:"table:apv_node_visit,alias:anv"`
	orm.CreationAuditedModel

	TenantID   string          `json:"tenantId" bun:"tenant_id"`
	InstanceID string          `json:"instanceId" bun:"instance_id"`
	NodeID     string          `json:"nodeId" bun:"node_id"`
	Sequence   int             `json:"sequence" bun:"sequence"`
	Status     NodeVisitStatus `json:"status" bun:"status"`
	FinishedAt *timex.DateTime `json:"finishedAt" bun:"finished_at,nullzero"`
}

// FormSnapshot represents a form snapshot for rollback strategies.
type FormSnapshot struct {
	orm.BaseModel `bun:"table:apv_form_snapshot,alias:afs"`
	orm.Model
	orm.CreationTrackedModel

	InstanceID string         `json:"instanceId" bun:"instance_id"`
	NodeID     string         `json:"nodeId" bun:"node_id"`
	FormData   map[string]any `json:"formData" bun:"form_data,type:jsonb"`
}

// ── Records & Logs ──────────────────────────────────────────────────────────

// ActionLog represents an action log entry. Person lists (added / removed
// assignees, CC recipients) are stored as UserInfo arrays so each person
// carries id, name, and the department snapshotted at action time — no
// parallel-array zipping.
type ActionLog struct {
	orm.BaseModel `bun:"table:apv_action_log,alias:aal"`
	orm.Model
	orm.CreationTrackedModel

	InstanceID               string           `json:"instanceId" bun:"instance_id"`
	NodeID                   *string          `json:"nodeId" bun:"node_id,nullzero"`
	TaskID                   *string          `json:"taskId" bun:"task_id,nullzero"`
	Action                   ActionType       `json:"action" bun:"action"`
	OperatorID               string           `json:"operatorId" bun:"operator_id"`
	OperatorName             string           `json:"operatorName" bun:"operator_name"`
	OperatorDepartmentID     *string          `json:"operatorDepartmentId" bun:"operator_department_id,nullzero"`
	OperatorDepartmentName   *string          `json:"operatorDepartmentName" bun:"operator_department_name,nullzero"`
	IPAddress                *string          `json:"ipAddress" bun:"ip_address,nullzero"`
	UserAgent                *string          `json:"userAgent" bun:"user_agent,nullzero"`
	Opinion                  *string          `json:"opinion" bun:"opinion,nullzero"`
	TransferToID             *string          `json:"transferToId" bun:"transfer_to_id,nullzero"`
	TransferToName           *string          `json:"transferToName" bun:"transfer_to_name,nullzero"`
	TransferToDepartmentID   *string          `json:"transferToDepartmentId" bun:"transfer_to_department_id,nullzero"`
	TransferToDepartmentName *string          `json:"transferToDepartmentName" bun:"transfer_to_department_name,nullzero"`
	RollbackToNodeID         *string          `json:"rollbackToNodeId" bun:"rollback_to_node_id,nullzero"`
	AddAssigneeType          *AddAssigneeType `json:"addAssigneeType" bun:"add_assignee_type,nullzero"`
	AddedAssignees           []UserInfo       `json:"addedAssignees" bun:"added_assignees,type:jsonb"`
	RemovedAssignees         []UserInfo       `json:"removedAssignees" bun:"removed_assignees,type:jsonb"`
	CCUsers                  []UserInfo       `json:"ccUsers" bun:"cc_users,type:jsonb"`
	Attachments              []string         `json:"attachments" bun:"attachments,type:jsonb,nullzero"`
	Meta                     map[string]any   `json:"meta" bun:"meta,type:jsonb,nullzero"`
}

// Operator returns the operator as a person snapshot.
func (l *ActionLog) Operator() UserInfo {
	return UserInfo{
		ID:             l.OperatorID,
		Name:           l.OperatorName,
		DepartmentID:   l.OperatorDepartmentID,
		DepartmentName: l.OperatorDepartmentName,
	}
}

// TransferTo returns the transfer recipient as a person snapshot, or nil
// when the action carried no transfer target.
func (l *ActionLog) TransferTo() *UserInfo {
	if l.TransferToID == nil {
		return nil
	}

	info := UserInfo{
		ID:             *l.TransferToID,
		DepartmentID:   l.TransferToDepartmentID,
		DepartmentName: l.TransferToDepartmentName,
	}

	if l.TransferToName != nil {
		info.Name = *l.TransferToName
	}

	return &info
}

// CCRecord represents a CC notification record.
type CCRecord struct {
	orm.BaseModel `bun:"table:apv_cc_record,alias:acr"`
	orm.Model
	orm.CreationTrackedModel

	InstanceID string  `json:"instanceId" bun:"instance_id"`
	NodeID     *string `json:"nodeId" bun:"node_id,nullzero"`
	// VisitID scopes the record to one node traversal: a rollback redo gets
	// its own notification and read-confirm cycle instead of being silently
	// satisfied by a prior round's records. Nil only for instance-level
	// records that are not anchored to a node.
	VisitID              *string         `json:"visitId" bun:"visit_id,nullzero"`
	TaskID               *string         `json:"taskId" bun:"task_id,nullzero"`
	CCUserID             string          `json:"ccUserId" bun:"cc_user_id"`
	CCUserName           string          `json:"ccUserName" bun:"cc_user_name"`
	CCUserDepartmentID   *string         `json:"ccUserDepartmentId" bun:"cc_user_department_id,nullzero"`
	CCUserDepartmentName *string         `json:"ccUserDepartmentName" bun:"cc_user_department_name,nullzero"`
	IsManual             bool            `json:"isManual" bun:"is_manual"`
	ReadAt               *timex.DateTime `json:"readAt" bun:"read_at,nullzero"`
}

// Recipient returns the record as a timeline CC recipient: the person snapshot
// plus the read receipt.
func (r *CCRecord) Recipient() CCRecipient {
	return CCRecipient{
		User: UserInfo{
			ID:             r.CCUserID,
			Name:           r.CCUserName,
			DepartmentID:   r.CCUserDepartmentID,
			DepartmentName: r.CCUserDepartmentName,
		},
		ReadAt: r.ReadAt,
	}
}

// Delegation represents an approval delegation.
type Delegation struct {
	orm.BaseModel `bun:"table:apv_delegation,alias:ad"`
	orm.FullAuditedModel

	DelegatorID    string         `json:"delegatorId" bun:"delegator_id"`
	DelegateeID    string         `json:"delegateeId" bun:"delegatee_id"`
	FlowCategoryID *string        `json:"flowCategoryId" bun:"flow_category_id,nullzero"`
	FlowID         *string        `json:"flowId" bun:"flow_id,nullzero"`
	StartsAt       timex.DateTime `json:"startsAt" bun:"starts_at"`
	EndsAt         timex.DateTime `json:"endsAt" bun:"ends_at"`
	IsActive       bool           `json:"isActive" bun:"is_active"`
	Reason         *string        `json:"reason" bun:"reason,nullzero"`
}

// UrgeRecord represents an urge/reminder record.
type UrgeRecord struct {
	orm.BaseModel `bun:"table:apv_urge_record,alias:aur"`
	orm.Model
	orm.CreationTrackedModel

	InstanceID               string  `json:"instanceId" bun:"instance_id"`
	NodeID                   string  `json:"nodeId" bun:"node_id"`
	TaskID                   *string `json:"taskId" bun:"task_id,nullzero"`
	UrgerID                  string  `json:"urgerId" bun:"urger_id"`
	UrgerName                string  `json:"urgerName" bun:"urger_name"`
	UrgerDepartmentID        *string `json:"urgerDepartmentId" bun:"urger_department_id,nullzero"`
	UrgerDepartmentName      *string `json:"urgerDepartmentName" bun:"urger_department_name,nullzero"`
	TargetUserID             string  `json:"targetUserId" bun:"target_user_id"`
	TargetUserName           string  `json:"targetUserName" bun:"target_user_name"`
	TargetUserDepartmentID   *string `json:"targetUserDepartmentId" bun:"target_user_department_id,nullzero"`
	TargetUserDepartmentName *string `json:"targetUserDepartmentName" bun:"target_user_department_name,nullzero"`
	Message                  string  `json:"message" bun:"message"`
}

// Urger returns the urging user as a person snapshot.
func (r *UrgeRecord) Urger() UserInfo {
	return UserInfo{
		ID:             r.UrgerID,
		Name:           r.UrgerName,
		DepartmentID:   r.UrgerDepartmentID,
		DepartmentName: r.UrgerDepartmentName,
	}
}

// Target returns the urged assignee as a person snapshot.
func (r *UrgeRecord) Target() UserInfo {
	return UserInfo{
		ID:             r.TargetUserID,
		Name:           r.TargetUserName,
		DepartmentID:   r.TargetUserDepartmentID,
		DepartmentName: r.TargetUserDepartmentName,
	}
}
