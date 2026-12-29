package command

import (
	"context"
	"fmt"
	"strings"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/contextx"
	"github.com/coldsmirk/vef-framework-go/internal/approval/behavior"
	"github.com/coldsmirk/vef-framework-go/internal/approval/engine"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
	"github.com/coldsmirk/vef-framework-go/internal/approval/shared"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// ReassignTaskCmd reassigns a pending task to a different user (admin operation).
type ReassignTaskCmd struct {
	cqrs.BaseCommand
	approval.ReassignTaskInput
}

// ReassignTaskHandler handles the ReassignTaskCmd command.
type ReassignTaskHandler struct {
	handovers    approval.HandoverResolver
	db           orm.DB
	taskSvc      *service.TaskService
	userResolver approval.UserInfoResolver
}

// NewReassignTaskHandler creates a new ReassignTaskHandler.
func NewReassignTaskHandler(
	db orm.DB,
	taskSvc *service.TaskService,
	userResolver approval.UserInfoResolver, handovers approval.HandoverResolver,
) *ReassignTaskHandler {
	return &ReassignTaskHandler{handovers: handovers, db: db, taskSvc: taskSvc, userResolver: userResolver}
}

func (h *ReassignTaskHandler) Handle(ctx context.Context, cmd ReassignTaskCmd) (cqrs.Unit, error) {
	db := contextx.DB(ctx, h.db)

	// Load instance (ForUpdate) then task (ForUpdate), matching the lock order
	// used by all sibling task-mutating handlers (approve_task, transfer_task,
	// remove_assignee, etc.) via LoadTaskContextForNodeOperation. Holding the
	// instance lock serializes concurrent reassigns that target the same node,
	// so the duplicate-assignee check below runs atomically.
	tc, err := h.taskSvc.LoadTaskContextForNodeOperation(ctx, db, cmd.TaskID, service.TaskContextLoadOptions{
		RequireTaskPending: true,
		Caller:             cmd.Caller,
	})
	if err != nil {
		return cqrs.Unit{}, err
	}

	instance, task, node := tc.Instance, tc.Task, tc.Node

	newAssigneeID := strings.TrimSpace(cmd.NewAssigneeID)
	if newAssigneeID == "" || newAssigneeID == task.AssigneeID {
		return cqrs.Unit{}, approval.ErrInvalidTransferTarget
	}

	if err := engine.NewActorResolution(instance, node, h.handovers).CheckPicks(ctx, []string{newAssigneeID}, h.userResolver); err != nil {
		return cqrs.Unit{}, err
	}

	duplicate, err := hasActiveTaskForAssignee(ctx, db, task.InstanceID, task.NodeID, newAssigneeID)
	if err != nil {
		return cqrs.Unit{}, fmt.Errorf("query reassignment target active task: %w", err)
	}

	if duplicate {
		return cqrs.Unit{}, approval.ErrInvalidTransferTarget
	}

	oldAssignee := task.Assignee()
	newAssignee := shared.ResolveUserInfo(ctx, h.userResolver, newAssigneeID)

	groups, err := h.taskSvc.SeatGroups(ctx, db, instance, node, task, newAssignee, h.userResolver)
	if err != nil {
		return cqrs.Unit{}, err
	}

	if err := service.EnsureGroupQuorumReachable(ctx, db, node, task.VisitID, service.ReplaceSeat(task.ID, groups)); err != nil {
		return cqrs.Unit{}, err
	}

	// The task stays Pending throughout — only its owner changed, and with them
	// the groups its approval counts for.
	task.AssigneeID = newAssignee.ID
	task.AssigneeName = newAssignee.Name
	task.AssigneeDepartmentID = newAssignee.DepartmentID
	task.AssigneeDepartmentName = newAssignee.DepartmentName
	task.ApproverGroups = groups

	if _, err := db.NewUpdate().
		Model(task).
		Select("assignee_id", "assignee_name", "assignee_department_id", "assignee_department_name", "approver_groups").
		WherePK().
		Exec(ctx); err != nil {
		return cqrs.Unit{}, fmt.Errorf("update task assignee: %w", err)
	}

	if err := h.taskSvc.DiscardTaskDrafts(ctx, db, task.ID); err != nil {
		return cqrs.Unit{}, err
	}

	actionLog := cmd.Operator.NewActionLog(task.InstanceID, approval.ActionReassign)
	actionLog.TaskID = &task.ID
	actionLog.NodeID = &task.NodeID
	actionLog.TransferToID = new(newAssignee.ID)
	actionLog.TransferToName = new(newAssignee.Name)
	actionLog.TransferToDepartmentID = newAssignee.DepartmentID
	actionLog.TransferToDepartmentName = newAssignee.DepartmentName

	if cmd.Reason != "" {
		actionLog.Opinion = &cmd.Reason
	}

	behavior.ActionLogCollectorFromContext(ctx).Add(actionLog)

	behavior.EventCollectorFromContext(ctx).Add(
		approval.NewTaskReassignedEvent(instance, task, node, oldAssignee, newAssignee, cmd.Reason),
		approval.NewTaskActivatedEvent(instance, task, node, approval.TaskActivationReassigned),
	)

	return cqrs.Unit{}, nil
}

// hasActiveTaskForAssignee reports whether the given assignee already has a
// pending or waiting task on the specified node of an instance.  Used by both
// transfer_task and reassign_task to enforce the "one active task per assignee
// per node" invariant under the instance-level lock.
func hasActiveTaskForAssignee(ctx context.Context, db orm.DB, instanceID, nodeID, assigneeID string) (bool, error) {
	count, err := db.NewSelect().
		Model((*approval.Task)(nil)).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("instance_id", instanceID).
				Equals("node_id", nodeID).
				Equals("assignee_id", assigneeID).
				In("status", []approval.TaskStatus{approval.TaskPending, approval.TaskWaiting})
		}).
		Count(ctx)
	if err != nil {
		return false, err
	}

	return count > 0, nil
}
