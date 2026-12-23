package resource

import (
	"context"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/command"
	"github.com/coldsmirk/vef-framework-go/internal/approval/query"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
	"github.com/coldsmirk/vef-framework-go/security"
)

// resolveOperator builds a UserInfo from the authenticated principal.
func resolveOperator(ctx context.Context, resolver approval.PrincipalDepartmentResolver, principal *security.Principal) (approval.UserInfo, error) {
	departmentID, departmentName, err := resolver.Resolve(ctx, principal)
	if err != nil {
		return approval.UserInfo{}, fmt.Errorf("resolve operator department: %w", err)
	}

	return approval.UserInfo{
		ID:             principal.ID,
		Name:           principal.Name,
		DepartmentID:   departmentID,
		DepartmentName: departmentName,
	}, nil
}

// resolveCaller bundles tenant authority from the principal. Resource
// handlers thread the result into commands and queries, where it gates
// cross-tenant access (Authorize / Allows / TenantScopeFilter).
func resolveCaller(ctx context.Context, resolver approval.PrincipalTenantResolver, principal *security.Principal) (approval.CallerContext, error) {
	tenantID, err := resolver.Resolve(ctx, principal)
	if err != nil {
		return approval.CallerContext{}, fmt.Errorf("resolve caller tenant: %w", err)
	}

	return approval.CallerContext{
		TenantID:     tenantID,
		IsSuperAdmin: approval.IsSuperAdmin(principal),
	}, nil
}

type resolvedActor struct {
	Operator approval.UserInfo
	Caller   approval.CallerContext
}

// resolveActor walks the principal once and returns both the operator
// identity (for audit logging) and the caller's tenant authority. Resource
// handlers that hit a command always need both, so threading them together
// avoids two near-identical pairs of resolve / nil-check / wrap-error per
// endpoint. Returning the resolved values by value keeps the call site a
// single assignment — `actor, err := resolveActor(...)` — which is the
// shape most handlers want.
func resolveActor(
	ctx context.Context,
	deptResolver approval.PrincipalDepartmentResolver,
	tenantResolver approval.PrincipalTenantResolver,
	principal *security.Principal,
) (resolvedActor, error) {
	operator, err := resolveOperator(ctx, deptResolver, principal)
	if err != nil {
		return resolvedActor{}, err
	}

	caller, err := resolveCaller(ctx, tenantResolver, principal)
	if err != nil {
		return resolvedActor{}, err
	}

	return resolvedActor{Operator: operator, Caller: caller}, nil
}

// InstanceResource handles the instance lifecycle and task actions. It is
// the HTTP adapter over approval.Service: each handler resolves the actor
// from the principal, then hands the request-scoped db (the handler param
// carries the operator for audit columns) and the translated input to the
// service, so a request and a host's programmatic call run one code path.
type InstanceResource struct {
	api.Resource

	svc approval.Service
	// bus serves queries only; every write goes through svc.
	bus                cqrs.Bus
	departmentResolver approval.PrincipalDepartmentResolver
	tenantResolver     approval.PrincipalTenantResolver
	globalsResolver    approval.InstanceGlobalsResolver
}

// NewInstanceResource creates a new instance resource.
func NewInstanceResource(
	svc approval.Service,
	bus cqrs.Bus,
	departmentResolver approval.PrincipalDepartmentResolver,
	tenantResolver approval.PrincipalTenantResolver,
	globalsResolver approval.InstanceGlobalsResolver,
) api.Resource {
	return &InstanceResource{
		svc:                svc,
		bus:                bus,
		departmentResolver: departmentResolver,
		tenantResolver:     tenantResolver,
		globalsResolver:    globalsResolver,
		Resource: api.NewRPCResource(
			"approval/instance",
			api.WithOperations(
				// Who may follow an instance depends on the instance, so the
				// handler decides it and no permission stands in front.
				api.OperationSpec{Action: "get_progress"},
				// Submission and the per-task decision are the two highest-value
				// state changes — keep audit on so framework-level IP/UA/RequestID
				// land beside the business action_log.
				//
				// process_task deliberately bundles approve/reject/transfer/
				// rollback/handle under one permission: per-action RBAC would
				// fragment what is semantically "act on my task", and the
				// designer's node-level toggles (IsTransferAllowed,
				// IsRollbackAllowed, …) already govern which actions a node
				// offers at runtime.
				api.OperationSpec{Action: "start", RequiredPermission: "approval.instance.start", EnableAudit: true},
				api.OperationSpec{Action: "process_task", RequiredPermission: "approval.task.process", EnableAudit: true},
				api.OperationSpec{Action: "withdraw", RequiredPermission: "approval.instance.withdraw", EnableAudit: true},
				api.OperationSpec{Action: "resubmit", RequiredPermission: "approval.instance.resubmit", EnableAudit: true},
				api.OperationSpec{Action: "save_annotation", RequiredPermission: "approval.annotation.write"},
				api.OperationSpec{Action: "delete_annotation", RequiredPermission: "approval.annotation.write"},
				api.OperationSpec{Action: "add_cc", RequiredPermission: "approval.instance.cc", EnableAudit: true},
				// mark_cc_read is a self-service read receipt — low impact, no audit.
				api.OperationSpec{Action: "mark_cc_read", RequiredPermission: "approval.instance.cc"},
				api.OperationSpec{Action: "add_assignee", RequiredPermission: "approval.task.add_assignee", EnableAudit: true},
				api.OperationSpec{Action: "remove_assignee", RequiredPermission: "approval.task.remove_assignee", EnableAudit: true},
				// urge_task additionally rate-limited to deter notification
				// flooding even when the per-task cooldown is satisfied.
				api.OperationSpec{
					Action:             "urge_task",
					RequiredPermission: "approval.task.urge",
					RateLimit:          &api.RateLimitConfig{Max: 10, Period: time.Minute},
				},
			),
		),
	}
}

// GetProgressParams names the instance to follow.
type GetProgressParams struct {
	api.P

	InstanceID string `json:"instanceId" validate:"required"`
}

// GetProgress returns the course of an instance to its participants and to
// whoever its business kind lets see the record behind it.
func (r *InstanceResource) GetProgress(ctx fiber.Ctx, principal *security.Principal, params GetProgressParams) error {
	caller, err := resolveCaller(ctx.Context(), r.tenantResolver, principal)
	if err != nil {
		return err
	}

	progress, err := cqrs.Send[query.GetInstanceProgressQuery, *approval.InstanceProgress](ctx.Context(), r.bus, query.GetInstanceProgressQuery{
		InstanceID: params.InstanceID,
		Principal:  principal,
		Caller:     caller,
	})
	if err != nil {
		return err
	}

	return result.Ok(progress).Response(ctx)
}

// StartParams contains the parameters for starting a new instance.
type StartParams struct {
	api.P

	FlowCode       string         `json:"flowCode" validate:"required"`
	BusinessRef    *string        `json:"businessRef" validate:"omitempty,max=512"`
	FormData       map[string]any `json:"formData"`
	IdempotencyKey string         `json:"idempotencyKey" validate:"max=128"`
}

// Start creates a new flow instance in the tenant the caller acts in, from that
// tenant's own flows or the shared ones.
func (r *InstanceResource) Start(ctx fiber.Ctx, db orm.DB, principal *security.Principal, params StartParams, raw api.Params) error {
	actor, err := resolveActor(ctx.Context(), r.departmentResolver, r.tenantResolver, principal)
	if err != nil {
		return err
	}

	// Globals participate in condition routing, so they are resolved
	// server-side from the principal — never accepted from the request body,
	// where an applicant could forge them to steer the flow.
	resolveGlobals := func(ctx context.Context) (map[string]any, error) {
		globals, err := r.globalsResolver.Resolve(ctx, principal, params.FlowCode)
		if err != nil {
			return nil, fmt.Errorf("resolve instance globals: %w", err)
		}

		return globals, nil
	}

	var globals map[string]any
	if params.IdempotencyKey == "" {
		globals, err = resolveGlobals(ctx.Context())
		if err != nil {
			return err
		}
	}

	submissionCtx := command.WithRPCSubmission(ctx.Context(), params.IdempotencyKey, raw["formData"], resolveGlobals)

	instance, err := r.svc.StartInstance(submissionCtx, db, approval.StartInstanceInput{
		IdempotencyKey: params.IdempotencyKey,
		FlowCode:       params.FlowCode,
		Applicant:      actor.Operator,
		BusinessRef:    params.BusinessRef,
		FormData:       params.FormData,
		Globals:        globals,
		Caller:         actor.Caller,
	})
	if err != nil {
		return err
	}

	return result.Ok(instance).Response(ctx)
}

// ProcessTaskParams contains the parameters for processing a task.
type ProcessTaskParams struct {
	api.P

	TaskID       string         `json:"taskId" validate:"required"`
	Action       string         `json:"action" validate:"required,oneof=approve reject transfer rollback handle"`
	Opinion      string         `json:"opinion" validate:"max=2000"`
	FormData     map[string]any `json:"formData"`
	Attachments  []string       `json:"attachments" validate:"max=20,dive,max=512"`
	TransferToID string         `json:"transferToId"`
	TargetNodeID string         `json:"targetNodeId"`
}

// processTaskAction is the typed key for the ProcessTask dispatch table.
type processTaskAction string

// processTaskActions enumerates the actions ProcessTaskParams.Action accepts
// and must stay in lockstep with the `oneof=...` tag on that field — the
// stringified keys here are the single source of truth and are asserted to
// match the tag by TestProcessTaskActionsCoverOneofTag. approve and handle
// share the same command (a handle node finishes the same way an approval
// does, the difference is in the node's execution semantics, not the API).
const (
	actionApprove  processTaskAction = "approve"
	actionHandle   processTaskAction = "handle"
	actionReject   processTaskAction = "reject"
	actionTransfer processTaskAction = "transfer"
	actionRollback processTaskAction = "rollback"
)

// processTaskDispatch maps each task action to the command it sends. Using a
// map keyed by a typed constant makes the action set a single compile-time
// source of truth: a missing action surfaces as an absent key (caught by the
// coverage test) rather than a dead runtime default arm.
var processTaskDispatch = map[processTaskAction]func(context.Context, approval.Service, orm.DB, resolvedActor, ProcessTaskParams) error{
	actionApprove: sendApprove,
	actionHandle:  sendApprove,
	actionReject: func(ctx context.Context, svc approval.Service, db orm.DB, actor resolvedActor, params ProcessTaskParams) error {
		return svc.RejectTask(ctx, db, approval.RejectTaskInput{
			TaskID:      params.TaskID,
			Operator:    actor.Operator,
			Opinion:     params.Opinion,
			FormData:    params.FormData,
			Attachments: params.Attachments,
			Caller:      actor.Caller,
		})
	},
	actionTransfer: func(ctx context.Context, svc approval.Service, db orm.DB, actor resolvedActor, params ProcessTaskParams) error {
		return svc.TransferTask(ctx, db, approval.TransferTaskInput{
			TaskID:       params.TaskID,
			Operator:     actor.Operator,
			Opinion:      params.Opinion,
			FormData:     params.FormData,
			TransferToID: params.TransferToID,
			Attachments:  params.Attachments,
			Caller:       actor.Caller,
		})
	},
	actionRollback: func(ctx context.Context, svc approval.Service, db orm.DB, actor resolvedActor, params ProcessTaskParams) error {
		return svc.RollbackTask(ctx, db, approval.RollbackTaskInput{
			TaskID:       params.TaskID,
			Operator:     actor.Operator,
			Opinion:      params.Opinion,
			FormData:     params.FormData,
			TargetNodeID: params.TargetNodeID,
			Attachments:  params.Attachments,
			Caller:       actor.Caller,
		})
	},
}

func sendApprove(ctx context.Context, svc approval.Service, db orm.DB, actor resolvedActor, params ProcessTaskParams) error {
	return svc.ApproveTask(ctx, db, approval.ApproveTaskInput{
		TaskID:      params.TaskID,
		Operator:    actor.Operator,
		Opinion:     params.Opinion,
		FormData:    params.FormData,
		Attachments: params.Attachments,
		Caller:      actor.Caller,
	})
}

// ProcessTask handles task actions (approve/reject/transfer/rollback/handle).
func (r *InstanceResource) ProcessTask(ctx fiber.Ctx, db orm.DB, principal *security.Principal, params ProcessTaskParams) error {
	actor, err := resolveActor(ctx.Context(), r.departmentResolver, r.tenantResolver, principal)
	if err != nil {
		return err
	}

	// The oneof validator on ProcessTaskParams.Action runs before this handler
	// (and TestProcessTaskActionsCoverOneofTag pins the table to that tag), so a
	// miss is unreachable on the validated HTTP/RPC path. Guard it anyway so a
	// direct or validation-bypassing caller fails fast with a clear message
	// instead of a bare nil-func panic.
	dispatch, ok := processTaskDispatch[processTaskAction(params.Action)]
	if !ok {
		panic(fmt.Sprintf("approval: ProcessTask dispatched on unknown action %q (oneof validation bypassed)", params.Action))
	}

	if err := dispatch(ctx.Context(), r.svc, db, actor, params); err != nil {
		return err
	}

	return result.Ok().Response(ctx)
}

// WithdrawParams contains the parameters for withdrawing an instance.
type WithdrawParams struct {
	api.P

	InstanceID string `json:"instanceId" validate:"required"`
	Reason     string `json:"reason" validate:"max=2000"`
}

// Withdraw withdraws an instance.
func (r *InstanceResource) Withdraw(ctx fiber.Ctx, db orm.DB, principal *security.Principal, params WithdrawParams) error {
	actor, err := resolveActor(ctx.Context(), r.departmentResolver, r.tenantResolver, principal)
	if err != nil {
		return err
	}

	if err := r.svc.WithdrawInstance(ctx.Context(), db, approval.WithdrawInstanceInput{
		InstanceID: params.InstanceID,
		Operator:   actor.Operator,
		Reason:     params.Reason,
		Caller:     actor.Caller,
	}); err != nil {
		return err
	}

	return result.Ok().Response(ctx)
}

// ResubmitParams contains the parameters for resubmitting a returned instance.
type ResubmitParams struct {
	api.P

	InstanceID     string         `json:"instanceId" validate:"required"`
	FormData       map[string]any `json:"formData"`
	IdempotencyKey string         `json:"idempotencyKey" validate:"max=128"`
}

// Resubmit resubmits a returned instance.
func (r *InstanceResource) Resubmit(ctx fiber.Ctx, db orm.DB, principal *security.Principal, params ResubmitParams, raw api.Params) error {
	actor, err := resolveActor(ctx.Context(), r.departmentResolver, r.tenantResolver, principal)
	if err != nil {
		return err
	}

	submissionCtx := command.WithRPCSubmission(ctx.Context(), params.IdempotencyKey, raw["formData"], nil)
	if err := r.svc.ResubmitInstance(submissionCtx, db, approval.ResubmitInstanceInput{
		IdempotencyKey: params.IdempotencyKey,
		InstanceID:     params.InstanceID,
		Operator:       actor.Operator,
		FormData:       params.FormData,
		Caller:         actor.Caller,
	}); err != nil {
		return err
	}

	return result.Ok().Response(ctx)
}

// AddCCParams contains the parameters for adding CC records.
type AddCCParams struct {
	api.P

	InstanceID string   `json:"instanceId" validate:"required"`
	CCUserIDs  []string `json:"ccUserIds" validate:"required,min=1,max=50"`
}

// AddCC adds CC records for an instance.
func (r *InstanceResource) AddCC(ctx fiber.Ctx, db orm.DB, principal *security.Principal, params AddCCParams) error {
	actor, err := resolveActor(ctx.Context(), r.departmentResolver, r.tenantResolver, principal)
	if err != nil {
		return err
	}

	if err := r.svc.AddCC(ctx.Context(), db, approval.AddCCInput{
		InstanceID: params.InstanceID,
		CCUserIDs:  params.CCUserIDs,
		Operator:   actor.Operator,
		Caller:     actor.Caller,
	}); err != nil {
		return err
	}

	return result.Ok().Response(ctx)
}

// MarkCCReadParams contains the parameters for marking CC records as read.
type MarkCCReadParams struct {
	api.P

	InstanceID string `json:"instanceId" validate:"required"`
}

// MarkCCRead marks CC records as read for the user.
func (r *InstanceResource) MarkCCRead(ctx fiber.Ctx, db orm.DB, principal *security.Principal, params MarkCCReadParams) error {
	caller, err := resolveCaller(ctx.Context(), r.tenantResolver, principal)
	if err != nil {
		return err
	}

	if err := r.svc.MarkCCRead(ctx.Context(), db, approval.MarkCCReadInput{
		InstanceID: params.InstanceID,
		UserID:     principal.ID,
		Caller:     caller,
	}); err != nil {
		return err
	}

	return result.Ok().Response(ctx)
}

// AddAssigneeParams contains the parameters for adding assignees.
type AddAssigneeParams struct {
	api.P

	TaskID  string   `json:"taskId" validate:"required"`
	UserIDs []string `json:"userIds" validate:"required,min=1,max=50"`
	AddType string   `json:"addType" validate:"required,oneof=before after parallel"`
}

// AddAssignee dynamically adds assignees to a task.
func (r *InstanceResource) AddAssignee(ctx fiber.Ctx, db orm.DB, principal *security.Principal, params AddAssigneeParams) error {
	actor, err := resolveActor(ctx.Context(), r.departmentResolver, r.tenantResolver, principal)
	if err != nil {
		return err
	}

	if err := r.svc.AddAssignee(ctx.Context(), db, approval.AddAssigneeInput{
		TaskID:   params.TaskID,
		UserIDs:  params.UserIDs,
		AddType:  approval.AddAssigneeType(params.AddType),
		Operator: actor.Operator,
		Caller:   actor.Caller,
	}); err != nil {
		return err
	}

	return result.Ok().Response(ctx)
}

// RemoveAssigneeParams contains the parameters for removing an assignee.
type RemoveAssigneeParams struct {
	api.P

	TaskID string `json:"taskId" validate:"required"`
}

// RemoveAssignee removes an assignee by canceling their task.
func (r *InstanceResource) RemoveAssignee(ctx fiber.Ctx, db orm.DB, principal *security.Principal, params RemoveAssigneeParams) error {
	actor, err := resolveActor(ctx.Context(), r.departmentResolver, r.tenantResolver, principal)
	if err != nil {
		return err
	}

	if err := r.svc.RemoveAssignee(ctx.Context(), db, approval.RemoveAssigneeInput{
		TaskID:   params.TaskID,
		Operator: actor.Operator,
		Caller:   actor.Caller,
	}); err != nil {
		return err
	}

	return result.Ok().Response(ctx)
}

// UrgeTaskParams contains the parameters for urging a task.
type UrgeTaskParams struct {
	api.P

	TaskID  string `json:"taskId" validate:"required"`
	Message string `json:"message" validate:"max=500"`
}

// UrgeTask sends an urge notification for a pending task.
func (r *InstanceResource) UrgeTask(ctx fiber.Ctx, db orm.DB, principal *security.Principal, params UrgeTaskParams) error {
	caller, err := resolveCaller(ctx.Context(), r.tenantResolver, principal)
	if err != nil {
		return err
	}

	if err := r.svc.UrgeTask(ctx.Context(), db, approval.UrgeTaskInput{
		TaskID:  params.TaskID,
		UrgerID: principal.ID,
		Message: params.Message,
		Caller:  caller,
	}); err != nil {
		return err
	}

	return result.Ok().Response(ctx)
}
