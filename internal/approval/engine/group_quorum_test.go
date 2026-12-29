package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/strategy"
)

// ruleTask builds a task an assignee rule brought in, counting for the groups.
func ruleTask(status approval.TaskStatus, groups ...string) approval.Task {
	task := approval.Task{Status: status, AssigneeRuleIDs: []string{"rule"}}
	for _, key := range groups {
		task.ApproverGroups = append(task.ApproverGroups, approval.ApproverGroup{Key: key, Name: key})
	}

	return task
}

func quorumNode(rule approval.GroupRule, count, perGroup int) *approval.FlowNode {
	return &approval.FlowNode{
		PassRule:    approval.PassAny,
		GroupQuorum: &approval.GroupQuorum{GroupBy: approval.GroupingDepartment, GroupRule: rule, GroupCount: count, MinPerGroup: perGroup},
	}
}

// TestEvaluateGroupQuorum tests the quorum over the states a visit can be in.
func TestEvaluateGroupQuorum(t *testing.T) {
	const (
		approved    = approval.TaskApproved
		pending     = approval.TaskPending
		waiting     = approval.TaskWaiting
		rejected    = approval.TaskRejected
		transferred = approval.TaskTransferred
		removed     = approval.TaskRemoved
	)

	tests := []struct {
		name     string
		node     *approval.FlowNode
		tasks    []approval.Task
		expected approval.PassRuleResult
	}{
		{"NoQuorum", &approval.FlowNode{}, []approval.Task{ruleTask(rejected, "a")}, approval.PassRulePassed},
		{
			"TwoGroupsApproved",
			quorumNode(approval.GroupRuleFixedCount, 2, 1),
			[]approval.Task{ruleTask(approved, "a"), ruleTask(pending, "a"), ruleTask(approved, "b")},
			approval.PassRulePassed,
		},
		{
			"SameGroupTwiceIsOneGroup",
			quorumNode(approval.GroupRuleFixedCount, 2, 1),
			[]approval.Task{ruleTask(approved, "a"), ruleTask(approved, "a"), ruleTask(pending, "b")},
			approval.PassRulePending,
		},
		{"QueuedSeatStillCounts", quorumNode(approval.GroupRuleFixedCount, 2, 1), []approval.Task{ruleTask(approved, "a"), ruleTask(waiting, "b")}, approval.PassRulePending},
		{
			"SecondGroupLost",
			quorumNode(approval.GroupRuleFixedCount, 2, 1),
			[]approval.Task{ruleTask(approved, "a"), ruleTask(pending, "a"), ruleTask(rejected, "b")},
			approval.PassRuleRejected,
		},
		{"ApproverWithoutGroupRepresentsNone", quorumNode(approval.GroupRuleFixedCount, 2, 1), []approval.Task{ruleTask(approved, "a"), ruleTask(approved)}, approval.PassRuleRejected},
		{"OneApprovalInSeveralGroups", quorumNode(approval.GroupRuleFixedCount, 2, 1), []approval.Task{ruleTask(approved, "a", "b")}, approval.PassRulePassed},
		{"PerGroupThresholdPending", quorumNode(approval.GroupRuleFixedCount, 1, 2), []approval.Task{ruleTask(approved, "a"), ruleTask(pending, "a")}, approval.PassRulePending},
		{"PerGroupThresholdMet", quorumNode(approval.GroupRuleFixedCount, 1, 2), []approval.Task{ruleTask(approved, "a"), ruleTask(approved, "a")}, approval.PassRulePassed},
		{"AllGroupsPending", quorumNode(approval.GroupRuleAll, 0, 1), []approval.Task{ruleTask(approved, "a"), ruleTask(pending, "b"), ruleTask(approved, "c")}, approval.PassRulePending},
		{"AllGroupsApproved", quorumNode(approval.GroupRuleAll, 0, 1), []approval.Task{ruleTask(approved, "a"), ruleTask(approved, "b")}, approval.PassRulePassed},
		{"AllGroupsStillNeedsOneThatLeft", quorumNode(approval.GroupRuleAll, 0, 1), []approval.Task{ruleTask(approved, "a"), ruleTask(removed, "b")}, approval.PassRuleRejected},
		{"AllGroupsWithoutAnyGroup", quorumNode(approval.GroupRuleAll, 0, 1), []approval.Task{ruleTask(approved)}, approval.PassRuleRejected},
		{
			"TransferredSeatCountsWhereItWent",
			quorumNode(approval.GroupRuleFixedCount, 2, 1),
			[]approval.Task{ruleTask(approved, "a"), ruleTask(transferred, "b"), ruleTask(pending, "c")},
			approval.PassRulePending,
		},
		{"StandInsDecideInstead", quorumNode(approval.GroupRuleFixedCount, 2, 1), []approval.Task{{Status: approved}}, approval.PassRulePassed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, evaluateGroupQuorum(tt.node, tt.tasks), "The quorum should evaluate as expected")
			assert.Equal(t, tt.expected != approval.PassRuleRejected, IsGroupQuorumReachable(tt.node, tt.tasks), "Reachability should agree with the evaluation")
		})
	}
}

// TestQuorumBesidePassRule tests that a node passes only once both its pass
// rule and its quorum hold.
func TestQuorumBesidePassRule(t *testing.T) {
	registry := strategy.NewStrategyRegistry([]approval.PassRuleStrategy{strategy.NewAnyPassStrategy(), strategy.NewFixedCountPassStrategy()}, nil, nil, nil, nil, nil)

	evaluate := func(node *approval.FlowNode, tasks ...approval.Task) approval.PassRuleResult {
		result, err := evaluatePassRule(registry, node, tasks)
		require.NoError(t, err, "The node should evaluate")

		return result
	}

	node := quorumNode(approval.GroupRuleFixedCount, 2, 1)
	node.PassRule, node.PassCount = approval.PassFixedCount, 3

	assert.Equal(t, approval.PassRulePending,
		evaluate(node, ruleTask(approval.TaskApproved, "a"), ruleTask(approval.TaskApproved, "b"), ruleTask(approval.TaskPending, "a")),
		"A met quorum should not pass a node still short of approvals")
	assert.Equal(t, approval.PassRulePending,
		evaluate(node, ruleTask(approval.TaskApproved, "a"), ruleTask(approval.TaskApproved, "a"), ruleTask(approval.TaskApproved, "a"), ruleTask(approval.TaskPending, "b")),
		"Enough approvals should not pass a node still short of groups")
	assert.Equal(t, approval.PassRulePassed,
		evaluate(node, ruleTask(approval.TaskApproved, "a"), ruleTask(approval.TaskApproved, "a"), ruleTask(approval.TaskApproved, "b"), ruleTask(approval.TaskPending, "b")),
		"The node should pass once both hold")
	assert.Equal(t, approval.PassRuleRejected,
		evaluate(node, ruleTask(approval.TaskApproved, "a"), ruleTask(approval.TaskApproved, "a"), ruleTask(approval.TaskApproved, "a"), ruleTask(approval.TaskRejected, "b")),
		"The node should reject once the quorum is out of reach, however many approved")
	assert.Equal(t, approval.PassRuleRejected,
		evaluate(node, ruleTask(approval.TaskRemoved, "a"), ruleTask(approval.TaskRemoved, "b")),
		"A node nobody is left on should not pass over an unmet quorum")
}

// TestQuorumReachableBy tests the check made before a node opens.
func TestQuorumReachableBy(t *testing.T) {
	seat := func(keys ...string) approval.ResolvedAssignee {
		var resolved approval.ResolvedAssignee
		for _, key := range keys {
			resolved.Groups = append(resolved.Groups, approval.ApproverGroup{Key: key})
		}

		return resolved
	}

	two := quorumNode(approval.GroupRuleFixedCount, 2, 1)

	assert.True(t, quorumReachableBy(&approval.FlowNode{}, nil, nil), "A node without a quorum should always open")
	assert.True(t, quorumReachableBy(two, nil, []approval.ResolvedAssignee{seat("a"), seat("b")}), "Two departments can meet a quorum of two")
	assert.False(t, quorumReachableBy(two, nil, []approval.ResolvedAssignee{seat("a"), seat("a"), seat()}), "One department cannot")

	all := quorumNode(approval.GroupRuleAll, 0, 1)
	assert.False(t, quorumReachableBy(all, []approval.ApproverGroup{{Key: "a"}, {Key: "b"}}, []approval.ResolvedAssignee{seat("a")}),
		"A group nobody belongs to should keep an all-groups quorum out of reach")
	assert.True(t, quorumReachableBy(all, []approval.ApproverGroup{{Key: "a"}, {Key: "b"}}, []approval.ResolvedAssignee{seat("a", "b")}),
		"One seat may stand for every group")
}

// TestGroupQuorumProgress tests the projection the detail views show.
func TestGroupQuorumProgress(t *testing.T) {
	node := quorumNode(approval.GroupRuleFixedCount, 2, 1)

	t.Run("CountsPerGroup", func(t *testing.T) {
		progress := GroupQuorumProgress(node, []approval.Task{
			ruleTask(approval.TaskApproved, "a"), ruleTask(approval.TaskPending, "a"), ruleTask(approval.TaskPending, "b"),
		}, nil)
		require.NotNil(t, progress, "A visit held to the quorum should report it")
		assert.Equal(t, *node.GroupQuorum, progress.GroupQuorum, "The quorum itself should be stated")
		assert.Equal(t, []approval.ApproverGroupProgress{
			{Key: "a", Name: "a", ApprovedCount: 1, PendingCount: 1, IsMet: true},
			{Key: "b", Name: "b", PendingCount: 1},
		}, progress.Groups, "Each group should report its own votes")
	})

	t.Run("SameNameIsNumbered", func(t *testing.T) {
		tasks := []approval.Task{
			{AssigneeRuleIDs: []string{"r1"}, ApproverGroups: []approval.ApproverGroup{{Key: "r1", Name: "Experts"}}},
			{AssigneeRuleIDs: []string{"r2"}, ApproverGroups: []approval.ApproverGroup{{Key: "r2", Name: "Experts"}}},
		}
		progress := GroupQuorumProgress(node, tasks, nil)
		require.Len(t, progress.Groups, 2, "Both groups should be listed")
		assert.Equal(t, "Experts 1", progress.Groups[0].Name, "Groups sharing a name should be told apart")
		assert.Equal(t, "Experts 2", progress.Groups[1].Name, "Groups sharing a name should be told apart")
	})

	t.Run("NotReachedYet", func(t *testing.T) {
		progress := GroupQuorumProgress(node, nil, nil)
		require.NotNil(t, progress, "A node ahead should state what it will require")
		assert.Empty(t, progress.Groups, "Nobody has taken part yet")
	})

	t.Run("StandIns", func(t *testing.T) {
		assert.Nil(t, GroupQuorumProgress(node, []approval.Task{{Status: approval.TaskPending}}, nil), "A visit decided by stand-ins is held to no quorum")
	})
}
