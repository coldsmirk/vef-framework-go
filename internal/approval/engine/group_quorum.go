package engine

import (
	"context"
	"fmt"
	"slices"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/strategy"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// groupTally counts the votes of one approver group.
type groupTally struct {
	approval.ApproverGroup

	approved int
	pending  int
}

// quorumTally counts a node's votes per approver group, in the order the
// groups first appear. A group stays listed once it took part, even after its
// last member left the node: an all-groups quorum still needs it.
type quorumTally struct {
	groups []groupTally
}

func (t *quorumTally) add(groups []approval.ApproverGroup, approved, pending int) {
	for _, group := range groups {
		i := slices.IndexFunc(t.groups, func(g groupTally) bool { return g.Key == group.Key })
		if i < 0 {
			i = len(t.groups)
			t.groups = append(t.groups, groupTally{ApproverGroup: group})
		}

		t.groups[i].approved += approved
		t.groups[i].pending += pending
	}
}

// evaluate decides the quorum over the tally: passed once the approvals given
// meet it, rejected once even everyone undecided approving could not.
func (t *quorumTally) evaluate(quorum *approval.GroupQuorum) approval.PassRuleResult {
	if quorumMet(quorum, t.groups, func(g groupTally) int { return g.approved }) {
		return approval.PassRulePassed
	}

	if !quorumMet(quorum, t.groups, func(g groupTally) int { return g.approved + g.pending }) {
		return approval.PassRuleRejected
	}

	return approval.PassRulePending
}

// quorumMet reports whether enough groups are represented, votes giving the
// approvals each group is credited with. Without any group nothing can be
// represented, so an all-groups quorum is not met by there being none.
func quorumMet(quorum *approval.GroupQuorum, groups []groupTally, votes func(groupTally) int) bool {
	represented := 0

	for _, group := range groups {
		if votes(group) >= quorum.MinPerGroup {
			represented++
		}
	}

	if quorum.GroupRule == approval.GroupRuleAll {
		return len(groups) > 0 && represented == len(groups)
	}

	return represented >= quorum.GroupCount
}

// tallyTasks counts the tasks of one node visit.
func tallyTasks(tasks []approval.Task) *quorumTally {
	tally := new(quorumTally)

	for i := range tasks {
		switch tasks[i].Status {
		case approval.TaskApproved, approval.TaskHandled:
			tally.add(tasks[i].ApproverGroups, 1, 0)
		case approval.TaskPending, approval.TaskWaiting:
			tally.add(tasks[i].ApproverGroups, 0, 1)
		default:
			tally.add(tasks[i].ApproverGroups, 0, 0)
		}
	}

	return tally
}

// activeQuorum returns the quorum a node visit is held to, nil when none
// applies. Beyond a node that configures none, that is a visit no assignee rule
// seated anyone in: an EmptyAssigneeAction called people in to decide in place
// of the configured approvers, and nobody they involve has a rule either.
func activeQuorum(node *approval.FlowNode, tasks []approval.Task) *approval.GroupQuorum {
	if node.GroupQuorum == nil {
		return nil
	}

	if !slices.ContainsFunc(tasks, func(task approval.Task) bool { return len(task.AssigneeRuleIDs) > 0 }) {
		return nil
	}

	return node.GroupQuorum
}

// evaluateGroupQuorum decides the node's group quorum over the tasks of one
// visit. A visit held to none has nothing left to meet, so it passes.
func evaluateGroupQuorum(node *approval.FlowNode, tasks []approval.Task) approval.PassRuleResult {
	quorum := activeQuorum(node, tasks)
	if quorum == nil {
		return approval.PassRulePassed
	}

	return tallyTasks(tasks).evaluate(quorum)
}

// IsGroupQuorumReachable reports whether the tasks of one node visit can still
// meet the node's group quorum, or already do.
func IsGroupQuorumReachable(node *approval.FlowNode, tasks []approval.Task) bool {
	return evaluateGroupQuorum(node, tasks) != approval.PassRuleRejected
}

// GroupQuorumProgress projects how far the tasks of one node visit have met the
// node's group quorum, nil when the visit is held to none. With no tasks — a
// node not reached yet — it states the quorum alone.
func GroupQuorumProgress(node *approval.FlowNode, tasks []approval.Task, groupings *strategy.CompositeGroupingResolver) *approval.GroupQuorumProgress {
	quorum := node.GroupQuorum
	if len(tasks) > 0 {
		quorum = activeQuorum(node, tasks)
	}

	if quorum == nil {
		return nil
	}

	tally := tallyTasks(tasks)
	progress := &approval.GroupQuorumProgress{
		GroupQuorum:  *quorum,
		GroupByLabel: groupings.Label(quorum.GroupBy),
		Groups:       make([]approval.ApproverGroupProgress, len(tally.groups)),
	}

	names := make(map[string]int, len(tally.groups))
	for _, group := range tally.groups {
		names[group.Name]++
	}

	numbered := make(map[string]int)

	for i, group := range tally.groups {
		progress.Groups[i] = approval.ApproverGroupProgress{
			ApproverGroup: group.ApproverGroup,
			ApprovedCount: group.approved,
			PendingCount:  group.pending,
			IsMet:         group.approved >= quorum.MinPerGroup,
		}

		// Two rules of one kind, or two departments of one name, are told
		// apart by their order.
		if names[group.Name] > 1 {
			numbered[group.Name]++
			progress.Groups[i].Name = fmt.Sprintf("%s %d", group.Name, numbered[group.Name])
		}
	}

	return progress
}

// quorumReachableBy reports whether the node's group quorum could be met were
// every resolved seat to approve. Participating are the groups the assignee
// rules named, which a rule that resolved to nobody can add an empty one to.
func quorumReachableBy(node *approval.FlowNode, participating []approval.ApproverGroup, seats []approval.ResolvedAssignee) bool {
	if node.GroupQuorum == nil {
		return true
	}

	tally := new(quorumTally)
	tally.add(participating, 0, 0)

	for _, seat := range seats {
		tally.add(seat.Groups, 0, 1)
	}

	return tally.evaluate(node.GroupQuorum) != approval.PassRuleRejected
}

// groupSeats records on each seat the groups it counts for under the node's
// group quorum, and returns every group the rules named, one nobody belongs to
// included. Seats carry the rule they came from.
func groupSeats(
	ctx context.Context,
	groupings *strategy.CompositeGroupingResolver,
	base *approval.NodeResolveContext,
	rules []approval.FlowNodeAssignee,
	seats []approval.ResolvedAssignee,
) ([]approval.ApproverGroup, error) {
	var participating []approval.ApproverGroup

	for _, rule := range rules {
		var users []approval.UserInfo

		for _, seat := range seats {
			if slices.Contains(seat.RuleIDs, rule.ID) {
				users = append(users, seat.User)
			}
		}

		groups, err := groupings.Resolve(ctx, base.Node.GroupQuorum.GroupBy, &approval.GroupingContext{
			NodeResolveContext: *base,
			Rule:               rule,
			Users:              users,
		})
		if err != nil {
			return nil, err
		}

		for _, group := range groups {
			participating = append(participating, group.ApproverGroup)

			for i := range seats {
				if slices.Contains(seats[i].RuleIDs, rule.ID) && slices.Contains(group.UserIDs, seats[i].User.ID) {
					seats[i].Groups = mergeGroups(seats[i].Groups, group.ApproverGroup)
				}
			}
		}
	}

	return participating, nil
}

// ResolveSeatGroups returns the groups user counts for on taking over or
// joining a seat the given assignee rules brought in. It is empty for a node
// without a group quorum and for a seat no rule brought in.
func ResolveSeatGroups(
	ctx context.Context,
	db orm.DB,
	groupings *strategy.CompositeGroupingResolver,
	base *approval.NodeResolveContext,
	ruleIDs []string,
	user approval.UserInfo,
) ([]approval.ApproverGroup, error) {
	if base.Node.GroupQuorum == nil || len(ruleIDs) == 0 {
		return nil, nil
	}

	var rules []approval.FlowNodeAssignee
	if err := db.NewSelect().
		Model(&rules).
		Where(func(cb orm.ConditionBuilder) {
			cb.In("id", ruleIDs)
		}).
		OrderBy("sort_order").
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("load seat assignee rules: %w", err)
	}

	seats := []approval.ResolvedAssignee{{User: user, RuleIDs: ruleIDs}}
	if _, err := groupSeats(ctx, groupings, base, rules, seats); err != nil {
		return nil, err
	}

	return seats[0].Groups, nil
}

// MergeSeat folds the attribution of a seat into the one its holder keeps, so
// that seat goes on counting for everything both stood for.
func MergeSeat(kept, folded *approval.Task) {
	kept.AssigneeRuleIDs = mergeRuleIDs(kept.AssigneeRuleIDs, folded.AssigneeRuleIDs...)
	kept.ApproverGroups = mergeGroups(kept.ApproverGroups, folded.ApproverGroups...)
}

func mergeRuleIDs(ids []string, added ...string) []string {
	merged := slices.Clone(ids)

	for _, id := range added {
		if !slices.Contains(merged, id) {
			merged = append(merged, id)
		}
	}

	return merged
}

func mergeGroups(groups []approval.ApproverGroup, added ...approval.ApproverGroup) []approval.ApproverGroup {
	merged := slices.Clone(groups)

	for _, group := range added {
		if !slices.ContainsFunc(merged, func(g approval.ApproverGroup) bool { return g.Key == group.Key }) {
			merged = append(merged, group)
		}
	}

	return merged
}
