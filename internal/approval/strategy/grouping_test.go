package strategy

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
)

// StubGroupingResolver registers an arbitrary descriptor and answers with fixed
// groups.
type StubGroupingResolver struct {
	descriptor approval.KindDescriptor[approval.GroupingKind]
	groups     []approval.ApproverGroupMembers
}

func (r *StubGroupingResolver) Describe() approval.KindDescriptor[approval.GroupingKind] {
	return r.descriptor
}

func (r *StubGroupingResolver) Resolve(context.Context, *approval.GroupingContext) ([]approval.ApproverGroupMembers, error) {
	return r.groups, nil
}

func stubGrouping(kind approval.GroupingKind, selection approval.SelectionMode, groups ...approval.ApproverGroupMembers) *StubGroupingResolver {
	return &StubGroupingResolver{
		descriptor: approval.KindDescriptor[approval.GroupingKind]{Kind: kind, Label: string(kind), Selection: selection},
		groups:     groups,
	}
}

func members(key, name string, userIDs ...string) approval.ApproverGroupMembers {
	return approval.ApproverGroupMembers{Key: key, Name: name, UserIDs: userIDs}
}

// TestDepartmentGroupingResolver tests grouping by department.
func TestDepartmentGroupingResolver(t *testing.T) {
	groups, err := NewDepartmentGroupingResolver().Resolve(context.Background(), &approval.GroupingContext{Users: []approval.UserInfo{
		{ID: "u1", DepartmentID: new("d1"), DepartmentName: new("Surgery")},
		{ID: "u2", DepartmentID: new("d2"), DepartmentName: new("Medicine")},
		{ID: "u3", DepartmentID: new("d1"), DepartmentName: new("Surgery")},
		{ID: "u4"},
		{ID: "u5", DepartmentID: new(" ")},
	}})
	require.NoError(t, err, "Should group by department")
	assert.Equal(t, []approval.ApproverGroupMembers{
		members("d1", "Surgery", "u1", "u3"),
		members("d2", "Medicine", "u2"),
	}, groups, "Everyone with a department should join its group, and nobody else any")
}

// TestAssigneeRuleGroupingResolver tests that each rule is a group of its own.
func TestAssigneeRuleGroupingResolver(t *testing.T) {
	assignees, err := NewCompositeAssigneeResolver(BuiltinAssigneeResolvers(nil), nil)
	require.NoError(t, err, "Should build the assignee composite")

	resolver := NewAssigneeRuleGroupingResolver(assignees)
	label, _ := assignees.Describe(approval.AssigneeRole)

	t.Run("NamedByTheKind", func(t *testing.T) {
		groups, err := resolver.Resolve(context.Background(), &approval.GroupingContext{
			Rule:  approval.FlowNodeAssignee{ID: "rule-1", Kind: approval.AssigneeRole},
			Users: []approval.UserInfo{{ID: "u1"}, {ID: "u2"}},
		})
		require.NoError(t, err, "Should group by rule")
		assert.Equal(t, []approval.ApproverGroupMembers{members("rule-1", label.Label, "u1", "u2")}, groups, "The rule should group everyone it brought in")
	})

	t.Run("RuleWithoutAnyoneStillTakesPart", func(t *testing.T) {
		groups, err := resolver.Resolve(context.Background(), &approval.GroupingContext{
			Rule: approval.FlowNodeAssignee{ID: "rule-1", Kind: approval.AssigneeRole},
		})
		require.NoError(t, err, "Should group by rule")
		require.Len(t, groups, 1, "A rule that resolved to nobody should still be a group")
		assert.Empty(t, groups[0].UserIDs, "Its group should have no members")
	})
}

// TestCompositeGroupingResolver tests registration and the checks on a
// resolver's answer.
func TestCompositeGroupingResolver(t *testing.T) {
	ctx := context.Background()

	t.Run("HostGroupingJoinsTheBuiltins", func(t *testing.T) {
		composite, err := NewCompositeGroupingResolver(BuiltinGroupingResolvers(nil), []approval.GroupingResolver{
			stubGrouping("specialty", approval.SelectionNone, members("cardiology", "", "u1")),
		})
		require.NoError(t, err, "Should build the composite")
		require.Len(t, composite.Descriptors(), len(expectedGroupingKinds)+1, "The host grouping should be offered beside the built-ins")
		assert.Equal(t, "specialty", composite.Label("specialty"), "The label should be the resolver's")
		assert.Equal(t, "retired", composite.Label("retired"), "A grouping no longer registered should read as its kind")

		groups, err := composite.Resolve(ctx, "specialty", &approval.GroupingContext{})
		require.NoError(t, err, "Should run the host grouping")
		assert.Equal(t, "cardiology", groups[0].Name, "An unnamed group should be named by its key")
	})

	t.Run("SelectionRefused", func(t *testing.T) {
		_, err := NewCompositeGroupingResolver(BuiltinGroupingResolvers(nil), []approval.GroupingResolver{stubGrouping("specialty", approval.SelectionCustom)})
		require.ErrorIs(t, err, errGroupingSelection, "A grouping that asks for designer input should fail at boot")
	})

	t.Run("KeylessGroupRefused", func(t *testing.T) {
		composite, err := NewCompositeGroupingResolver(nil, []approval.GroupingResolver{stubGrouping("specialty", approval.SelectionNone, members(" ", "Cardiology", "u1"))})
		require.NoError(t, err, "Should build the composite")

		_, err = composite.Resolve(ctx, "specialty", &approval.GroupingContext{})
		require.ErrorIs(t, err, errGroupKeyEmpty, "Votes cannot be told apart by a group without a key")
	})

	t.Run("UnregisteredKind", func(t *testing.T) {
		composite, err := NewCompositeGroupingResolver(BuiltinGroupingResolvers(nil), nil)
		require.NoError(t, err, "Should build the composite")

		_, err = composite.Resolve(ctx, "specialty", &approval.GroupingContext{})
		require.ErrorIs(t, err, ErrGroupingResolverNotFound, "An unregistered grouping should fail loudly")
	})
}
