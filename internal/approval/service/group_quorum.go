package service

import (
	"context"
	"fmt"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/engine"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// SeatGroups returns the groups user counts for on taking over or joining the
// seat task holds, under the assignee rules that seat was brought in by.
func (s *TaskService) SeatGroups(
	ctx context.Context,
	db orm.DB,
	instance *approval.Instance,
	node *approval.FlowNode,
	task *approval.Task,
	user approval.UserInfo,
	users approval.UserInfoResolver,
) ([]approval.ApproverGroup, error) {
	return engine.ResolveSeatGroups(ctx, db, s.groupings, &approval.NodeResolveContext{
		Instance:     instance,
		Node:         node,
		FormData:     approval.NewFormData(instance.FormData),
		UserResolver: users,
	}, task.AssigneeRuleIDs, user)
}

// EnsureGroupQuorumReachable refuses a change of approvers after which the
// node's group quorum could no longer be met: the node could then only reject,
// though no approver decided so. Change receives the visit's tasks and returns
// them as the change would leave them. It is a no-op on a node without a quorum.
func EnsureGroupQuorumReachable(
	ctx context.Context,
	db orm.DB,
	node *approval.FlowNode,
	visitID string,
	change func(tasks []approval.Task) []approval.Task,
) error {
	if node.GroupQuorum == nil {
		return nil
	}

	var tasks []approval.Task
	if err := db.NewSelect().
		Model(&tasks).
		Select("id", "status", "assignee_rule_ids", "approver_groups").
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("visit_id", visitID)
		}).
		OrderBy("sort_order", "id").
		Scan(ctx); err != nil {
		return fmt.Errorf("query visit tasks: %w", err)
	}

	if !engine.IsGroupQuorumReachable(node, change(tasks)) {
		return approval.ErrGroupQuorumUnreachable
	}

	return nil
}

// ReplaceSeat returns the change of handing the seat of taskID to someone
// counting for the given groups, for EnsureGroupQuorumReachable. The seat left
// behind keeps its own groups on the visit without anyone in them, as the
// transferred task does.
func ReplaceSeat(taskID string, groups []approval.ApproverGroup) func([]approval.Task) []approval.Task {
	return func(tasks []approval.Task) []approval.Task {
		for i := range tasks {
			if tasks[i].ID != taskID {
				continue
			}

			successor := tasks[i]
			successor.ApproverGroups = groups
			tasks[i].Status = approval.TaskTransferred

			return append(tasks, successor)
		}

		return tasks
	}
}
