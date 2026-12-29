package strategy

import (
	"context"
	"fmt"
	"strings"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/i18n"
)

// NewDepartmentGroupingResolver creates a new DepartmentGroupingResolver.
func NewDepartmentGroupingResolver() approval.GroupingResolver {
	return new(DepartmentGroupingResolver)
}

// DepartmentGroupingResolver groups approvers by the department on their person
// snapshot. Someone without one belongs to no group.
type DepartmentGroupingResolver struct{}

func (*DepartmentGroupingResolver) Describe() approval.KindDescriptor[approval.GroupingKind] {
	return approval.KindDescriptor[approval.GroupingKind]{
		Kind:      approval.GroupingDepartment,
		Label:     i18n.T("approval_grouping_kind_department"),
		Selection: approval.SelectionNone,
	}
}

func (*DepartmentGroupingResolver) Resolve(_ context.Context, gc *approval.GroupingContext) ([]approval.ApproverGroupMembers, error) {
	groups := make([]approval.ApproverGroupMembers, 0, len(gc.Users))
	position := make(map[string]int, len(gc.Users))

	for _, user := range gc.Users {
		if user.DepartmentID == nil || strings.TrimSpace(*user.DepartmentID) == "" {
			continue
		}

		key := *user.DepartmentID

		i, ok := position[key]
		if !ok {
			i = len(groups)
			position[key] = i
			group := approval.ApproverGroup{Key: key}

			if user.DepartmentName != nil {
				group.Name = *user.DepartmentName
			}

			groups = append(groups, approval.ApproverGroupMembers{ApproverGroup: group})
		}

		groups[i].UserIDs = append(groups[i].UserIDs, user.ID)
	}

	return groups, nil
}

// NewAssigneeRuleGroupingResolver creates a new AssigneeRuleGroupingResolver.
// Assignees supplies the kind labels its groups are named by.
func NewAssigneeRuleGroupingResolver(assignees *CompositeAssigneeResolver) approval.GroupingResolver {
	return &AssigneeRuleGroupingResolver{assignees: assignees}
}

// AssigneeRuleGroupingResolver makes every assignee rule of the node a group of
// its own, one that resolved to nobody included, so "a director and an expert
// must both agree" is one rule each and all groups.
type AssigneeRuleGroupingResolver struct {
	assignees *CompositeAssigneeResolver
}

func (*AssigneeRuleGroupingResolver) Describe() approval.KindDescriptor[approval.GroupingKind] {
	return approval.KindDescriptor[approval.GroupingKind]{
		Kind:      approval.GroupingAssigneeRule,
		Label:     i18n.T("approval_grouping_kind_assignee_rule"),
		Selection: approval.SelectionNone,
	}
}

func (r *AssigneeRuleGroupingResolver) Resolve(_ context.Context, gc *approval.GroupingContext) ([]approval.ApproverGroupMembers, error) {
	group := approval.ApproverGroupMembers{Key: gc.Rule.ID, Name: string(gc.Rule.Kind)}

	if r.assignees != nil {
		if descriptor, ok := r.assignees.Describe(gc.Rule.Kind); ok {
			group.Name = descriptor.Label
		}
	}

	for _, user := range gc.Users {
		group.UserIDs = append(group.UserIDs, user.ID)
	}

	return []approval.ApproverGroupMembers{group}, nil
}

// CompositeGroupingResolver dispatches a node's grouping to the resolver
// registered for its kind, over one set that is at once the designer's options,
// the kinds a deploy accepts, and the kinds the engine can run.
type CompositeGroupingResolver struct {
	ordered   []approval.GroupingResolver
	resolvers map[approval.GroupingKind]approval.GroupingResolver
}

// NewCompositeGroupingResolver merges host-registered resolvers onto the
// built-ins, with the override semantics of the assignee composite. A grouping
// that asks the designer for input is refused: the quorum has nowhere to keep
// it.
func NewCompositeGroupingResolver(builtins, hosts []approval.GroupingResolver) (*CompositeGroupingResolver, error) {
	ordered, index, err := overlayKinds(builtins, hosts)
	if err != nil {
		return nil, err
	}

	for _, resolver := range ordered {
		if descriptor := resolver.Describe(); descriptor.Selection != approval.SelectionNone {
			return nil, fmt.Errorf("%w: %q for grouping %s", errGroupingSelection, descriptor.Selection, descriptor.Kind)
		}
	}

	return &CompositeGroupingResolver{ordered: ordered, resolvers: index}, nil
}

// Descriptors returns the registered kinds in designer order.
func (c *CompositeGroupingResolver) Descriptors() []approval.KindDescriptor[approval.GroupingKind] {
	return describeAll(c.ordered)
}

// Label returns the display label of a kind, the kind itself when nothing is
// registered for it — a flow deployed while a host still had that grouping.
func (c *CompositeGroupingResolver) Label(kind approval.GroupingKind) string {
	if c != nil {
		if resolver, ok := c.resolvers[kind]; ok {
			return resolver.Describe().Label
		}
	}

	return string(kind)
}

// Resolve divides gc.Users by the given kind. A group the resolver leaves
// unnamed is named by its key, and one without a key is a fault of the
// resolver: votes could not be told apart by it.
func (c *CompositeGroupingResolver) Resolve(ctx context.Context, kind approval.GroupingKind, gc *approval.GroupingContext) ([]approval.ApproverGroupMembers, error) {
	resolver, ok := c.resolvers[kind]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrGroupingResolverNotFound, kind)
	}

	groups, err := resolver.Resolve(ctx, gc)
	if err != nil {
		return nil, fmt.Errorf("composite grouping resolver %q: %w", kind, err)
	}

	for i := range groups {
		if strings.TrimSpace(groups[i].Key) == "" {
			return nil, fmt.Errorf("%w: grouping %s", errGroupKeyEmpty, kind)
		}

		if groups[i].Name == "" {
			groups[i].Name = groups[i].Key
		}
	}

	return groups, nil
}
