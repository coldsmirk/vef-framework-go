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
	"github.com/coldsmirk/vef-framework-go/internal/approval/storage"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/timex"
)

// RollbackTaskCmd rolls back a task to a previous node.
type RollbackTaskCmd struct {
	cqrs.BaseCommand
	approval.RollbackTaskInput
}

// RollbackTaskHandler handles the RollbackTaskCmd command.
type RollbackTaskHandler struct {
	db            orm.DB
	taskSvc       *service.TaskService
	instanceSvc   *service.InstanceService
	validationSvc *service.ValidationService
	engine        *engine.FlowEngine
	formStorage   *storage.Projector
}

// NewRollbackTaskHandler creates a new RollbackTaskHandler. formStorage refreshes
// the table-mode physical projection after a rollback rewrites form data; it may
// be nil in test fixtures that do not exercise table-mode storage.
func NewRollbackTaskHandler(
	db orm.DB,
	taskSvc *service.TaskService,
	instanceSvc *service.InstanceService,
	validationSvc *service.ValidationService,
	eng *engine.FlowEngine,
	formStorage *storage.Projector,
) *RollbackTaskHandler {
	return &RollbackTaskHandler{
		db:            db,
		taskSvc:       taskSvc,
		instanceSvc:   instanceSvc,
		validationSvc: validationSvc,
		engine:        eng,
		formStorage:   formStorage,
	}
}

func (h *RollbackTaskHandler) Handle(ctx context.Context, cmd RollbackTaskCmd) (cqrs.Unit, error) {
	db := contextx.DB(ctx, h.db)

	action := &approval.TaskActionContext{Action: approval.ActionRollback, Operator: cmd.Operator, Opinion: cmd.Opinion, FormData: cmd.FormData}

	tc, err := h.taskSvc.PrepareDecision(ctx, db, cmd.TaskID, cmd.Caller, action, h.validationSvc, func(ac *approval.TaskActionContext) error {
		if !ac.Node.IsRollbackAllowed {
			return approval.ErrRollbackNotAllowed
		}

		targetNodeID := strings.TrimSpace(cmd.TargetNodeID)
		if targetNodeID == "" {
			return approval.ErrInvalidRollbackTarget
		}

		if err := h.validationSvc.ValidateRollbackTarget(ctx, db, ac.Instance, ac.Node, targetNodeID); err != nil {
			return err
		}

		ac.TargetNodeID = targetNodeID

		return nil
	})
	if err != nil {
		return cqrs.Unit{}, err
	}

	instance, task, node := tc.Instance, tc.Task, tc.Node
	targetNodeID := action.TargetNodeID

	if err := h.taskSvc.FinishTask(ctx, db, task, approval.TaskRolledBack); err != nil {
		return cqrs.Unit{}, err
	}

	canceledEvents, err := h.taskSvc.CancelRemainingTasks(ctx, db, instance, node, "节点被回退，剩余任务取消")
	if err != nil {
		return cqrs.Unit{}, err
	}

	// The node the flow is leaving concludes as "returned"; re-entering the
	// target below (ProcessNode, or a later resubmit for start targets) begins
	// a fresh visit.
	if err := engine.ConcludeActiveNodeVisit(ctx, db, instance.ID, node.ID, approval.NodeVisitReturned); err != nil {
		return cqrs.Unit{}, err
	}

	// Resolve form data per the node's rollback data strategy (keep / clear).
	if instance.BusinessKind == nil {
		if err := h.instanceSvc.ApplyRollbackFormData(ctx, db, instance, targetNodeID, node.RollbackDataStrategy); err != nil {
			return cqrs.Unit{}, err
		}
	}

	instance.CurrentNodeID = new(targetNodeID)

	var targetNode approval.FlowNode

	targetNode.ID = targetNodeID

	if err := db.NewSelect().
		Model(&targetNode).
		WherePK().
		Scan(ctx); err != nil {
		return cqrs.Unit{}, fmt.Errorf("find target node: %w", err)
	}

	var opinion *string
	if cmd.Opinion != "" {
		opinion = &cmd.Opinion
	}

	events := canceledEvents

	// Logged before the engine re-enters the target, which logs its own
	// decisions as it goes.
	actionLog := h.taskSvc.BuildActionLog(
		instance.ID,
		task,
		cmd.Operator,
		approval.ActionRollback,
		service.ActionLogParams{
			Opinion:          cmd.Opinion,
			RollbackToNodeID: targetNodeID,
			Attachments:      cmd.Attachments,
		},
	)
	behavior.ActionLogCollectorFromContext(ctx).Add(actionLog)

	if targetNode.Kind == approval.NodeStart {
		// Return to initiator: pause instance as returned. State machine
		// transition persists form_data / current_node_id / finished_at
		// in the same UPDATE.
		now := timex.Now()
		instance.FinishedAt = &now

		if err := h.instanceSvc.Transition(
			ctx, db, instance, approval.InstanceReturned,
			"form_data", "current_node_id", "finished_at",
		); err != nil {
			return cqrs.Unit{}, err
		}

		events = append(events,
			approval.NewInstanceReturnedEvent(instance, node, &targetNode, cmd.Operator, opinion),
		)
	} else {
		// Rollback to intermediate node: status stays running but
		// form_data / current_node_id need to be persisted before the
		// engine processes the target. ProcessNode handles any further
		// state transitions through ApplyInstanceTransition.
		if _, err := db.NewUpdate().
			Model(instance).
			Select("form_data", "current_node_id").
			WherePK().
			Exec(ctx); err != nil {
			return cqrs.Unit{}, fmt.Errorf("update instance: %w", err)
		}

		if err := h.engine.ProcessNode(ctx, db, instance, &targetNode); err != nil {
			return cqrs.Unit{}, fmt.Errorf("process rollback target node: %w", err)
		}

		events = append(events,
			approval.NewInstanceRolledBackEvent(instance, node, &targetNode, cmd.Operator, opinion),
		)
	}

	// Keep the table-mode physical projection in lockstep with the rolled-back
	// form data — the node's rollback strategy may have cleared or retained
	// fields, and either way the projection must match. JSON mode is a no-op.
	if h.formStorage != nil {
		if err := h.formStorage.SyncInstanceProjection(ctx, db, instance); err != nil {
			return cqrs.Unit{}, fmt.Errorf("sync form projection: %w", err)
		}
	}

	behavior.EventCollectorFromContext(ctx).Add(events...)

	return cqrs.Unit{}, nil
}
