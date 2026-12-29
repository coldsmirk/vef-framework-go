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
	"github.com/coldsmirk/vef-framework-go/internal/approval/storage"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// TransferTaskCmd transfers a pending task to another user.
type TransferTaskCmd struct {
	cqrs.BaseCommand
	approval.TransferTaskInput
}

// TransferTaskHandler handles the TransferTaskCmd command.
type TransferTaskHandler struct {
	handovers     approval.HandoverResolver
	db            orm.DB
	taskSvc       *service.TaskService
	validationSvc *service.ValidationService
	userResolver  approval.UserInfoResolver
	formStorage   *storage.Projector
}

// NewTransferTaskHandler creates a new TransferTaskHandler. formStorage refreshes
// the table-mode physical projection after a transferring user edits form data; it may
// be nil in test fixtures that do not exercise table-mode storage.
func NewTransferTaskHandler(
	db orm.DB,
	taskSvc *service.TaskService,
	validationSvc *service.ValidationService,
	userResolver approval.UserInfoResolver,
	formStorage *storage.Projector, handovers approval.HandoverResolver,
) *TransferTaskHandler {
	return &TransferTaskHandler{
		handovers:     handovers,
		db:            db,
		taskSvc:       taskSvc,
		validationSvc: validationSvc,
		userResolver:  userResolver,
		formStorage:   formStorage,
	}
}

func (h *TransferTaskHandler) Handle(ctx context.Context, cmd TransferTaskCmd) (cqrs.Unit, error) {
	db := contextx.DB(ctx, h.db)

	action := &approval.TaskActionContext{Action: approval.ActionTransfer, Operator: cmd.Operator, Opinion: cmd.Opinion, FormData: cmd.FormData}

	var transferToGroups []approval.ApproverGroup

	tc, err := h.taskSvc.PrepareDecision(ctx, db, cmd.TaskID, cmd.Caller, action, h.validationSvc, func(ac *approval.TaskActionContext) error {
		if !ac.Node.IsTransferAllowed {
			return approval.ErrTransferNotAllowed
		}

		transferToID := strings.TrimSpace(cmd.TransferToID)
		if transferToID == "" || transferToID == ac.Task.AssigneeID {
			return approval.ErrInvalidTransferTarget
		}

		if err := engine.NewActorResolution(ac.Instance, ac.Node, h.handovers).CheckPicks(ctx, []string{transferToID}, h.userResolver); err != nil {
			return err
		}

		duplicate, err := hasActiveTaskForAssignee(ctx, db, ac.Instance.ID, ac.Task.NodeID, transferToID)
		if err != nil {
			return fmt.Errorf("query transfer target active task: %w", err)
		}

		if duplicate {
			return approval.ErrInvalidTransferTarget
		}

		ac.TransferTo = new(shared.ResolveUserInfo(ctx, h.userResolver, transferToID))

		transferToGroups, err = h.taskSvc.SeatGroups(ctx, db, ac.Instance, ac.Node, ac.Task, *ac.TransferTo, h.userResolver)
		if err != nil {
			return err
		}

		return service.EnsureGroupQuorumReachable(ctx, db, ac.Node, ac.Task.VisitID, service.ReplaceSeat(ac.Task.ID, transferToGroups))
	})
	if err != nil {
		return cqrs.Unit{}, err
	}

	instance, task, node := tc.Instance, tc.Task, tc.Node
	transferTo := *action.TransferTo

	if err := h.taskSvc.FinishTask(ctx, db, task, approval.TaskTransferred); err != nil {
		return cqrs.Unit{}, err
	}

	// The replacement stands in for the original in the add-assignee dependency
	// graph: it inherits the original's parent link (so transferring a "before"
	// child still reactivates its suspended parent once the new assignee acts)
	// and, below, adopts the original's active children (so transferring the
	// parent of "after" children does not orphan them). Without this a transfer
	// severs the parent/child link and reintroduces the parallel-node deadlock.
	// It also inherits the original's visit binding and assignee rules — the
	// replacement acts in the same traversal of the node, in the same seat —
	// while counting for the groups the new assignee belongs to.
	newTask := &approval.Task{
		TenantID:               instance.TenantID,
		InstanceID:             instance.ID,
		NodeID:                 task.NodeID,
		VisitID:                task.VisitID,
		AssigneeID:             transferTo.ID,
		AssigneeName:           transferTo.Name,
		AssigneeDepartmentID:   transferTo.DepartmentID,
		AssigneeDepartmentName: transferTo.DepartmentName,
		SortOrder:              task.SortOrder,
		Status:                 approval.TaskPending,
		Deadline:               task.Deadline,
		ParentTaskID:           task.ParentTaskID,
		AddAssigneeType:        task.AddAssigneeType,
		AssigneeRuleIDs:        task.AssigneeRuleIDs,
		ApproverGroups:         transferToGroups,
	}
	if _, err := db.NewInsert().Model(newTask).Exec(ctx); err != nil {
		return cqrs.Unit{}, fmt.Errorf("insert transfer task: %w", err)
	}

	if err := h.taskSvc.RepointAddAssigneeChildren(ctx, db, task.ID, newTask.ID, instance.ID); err != nil {
		return cqrs.Unit{}, err
	}

	// TaskTransferredEvent reports the act (and names the outgoing assignee, so
	// a subscriber can tell them their task moved on); TaskActivatedEvent is
	// what tells the recipient it is now their turn.
	events := []approval.DomainEvent{
		approval.NewTaskTransferredEvent(instance, task, node, cmd.Operator, transferTo, cmd.Opinion),
		approval.NewTaskCreatedEvent(instance, newTask, node),
		approval.NewTaskActivatedEvent(instance, newTask, node, approval.TaskActivationTransferred),
	}

	actionLog := h.taskSvc.BuildActionLog(
		instance.ID,
		task,
		cmd.Operator,
		approval.ActionTransfer,
		service.ActionLogParams{Opinion: cmd.Opinion, TransferTo: new(transferTo), Attachments: cmd.Attachments},
	)
	behavior.ActionLogCollectorFromContext(ctx).Add(actionLog)

	// Keep the table-mode physical projection in lockstep with the form_data
	// just written — a transferring user can edit the fields a node grants them, and
	// those edits must reach the projection too. JSON mode is a no-op.
	if h.formStorage != nil {
		if err := h.formStorage.SyncInstanceProjection(ctx, db, instance); err != nil {
			return cqrs.Unit{}, fmt.Errorf("sync form projection: %w", err)
		}
	}

	behavior.EventCollectorFromContext(ctx).Add(events...)

	return cqrs.Unit{}, nil
}
