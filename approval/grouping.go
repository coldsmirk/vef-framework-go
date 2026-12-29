package approval

import "context"

// GroupingKind names a way of dividing a node's approvers into groups. The
// vocabulary is open: the deployable kinds are exactly those with a registered
// GroupingResolver, so a host adds one — a specialty, internal against
// external experts — by registering a resolver rather than by extending this
// list.
type GroupingKind string

const (
	// GroupingDepartment groups approvers by their department.
	GroupingDepartment GroupingKind = "department"
	// GroupingAssigneeRule groups approvers by the assignee rule of the node
	// that brought them in, one group per configured rule.
	GroupingAssigneeRule GroupingKind = "assignee_rule"
)

// GroupRule decides how many groups a GroupQuorum needs.
type GroupRule string

const (
	// GroupRuleAll needs every group taking part in the node.
	GroupRuleAll GroupRule = "all"
	// GroupRuleFixedCount needs a fixed number of groups, whichever they are.
	GroupRuleFixedCount GroupRule = "fixed_count"
)

// IsValid reports whether the group rule is one of the defined values.
func (r GroupRule) IsValid() bool {
	return r == GroupRuleAll || r == GroupRuleFixedCount
}

// GroupQuorum is where a parallel approval node's approvals must come from. It
// stands beside the pass rule, which decides how many are needed, and the node
// passes only once both hold: a fixed count of two with a quorum of two
// departments needs two people of different departments.
//
// Like the pass rule it is out of reach, and the node rejects, once even the
// approval of everyone still undecided could not meet it.
type GroupQuorum struct {
	// GroupBy is the registered grouping the approvers are divided by.
	GroupBy GroupingKind `json:"groupBy"`
	// GroupRule decides how many groups must be represented.
	GroupRule GroupRule `json:"groupRule"`
	// GroupCount is the fixed_count rule's threshold, a positive number of
	// groups. A node whose approvers form fewer groups cannot meet it: unlike
	// PassCount, it is not capped by who takes part.
	GroupCount int `json:"groupCount,omitempty"`
	// MinPerGroup is how many approvals represent a group, one when omitted.
	MinPerGroup int `json:"minPerGroup,omitempty"`
}

// ApproverGroup is one group of a node's approvers.
type ApproverGroup struct {
	// Key identifies the group within its grouping.
	Key string `json:"key"`
	// Name is the group's display name.
	Name string `json:"name"`
}

// ApproverGroupMembers is one group together with the people belonging to it.
type ApproverGroupMembers struct {
	ApproverGroup

	// UserIDs are the members among the users asked about. An empty list
	// states that the group takes part in the node and has nobody, which an
	// all-groups quorum can then not meet.
	UserIDs []string
}

// GroupingContext is what a GroupingResolver divides: the node-level runtime
// snapshot, one assignee rule, and the people it accounts for.
type GroupingContext struct {
	NodeResolveContext

	// Rule is the assignee rule the users take part under: the one that
	// resolved to them, or, for someone who takes over or joins a seat by
	// transfer, reassignment or an added assignee, the rule of that seat.
	Rule FlowNodeAssignee
	// Users are the people to divide, their departments filled in where the
	// host's UserInfoResolver knows them.
	Users []UserInfo
}

// GroupingResolver divides a node's approvers into the groups a GroupQuorum
// counts. The framework registers the built-in kinds and hosts add their own
// with vef.ProvideApprovalGroupingResolver; a host resolver whose kind matches
// a built-in replaces it.
//
// The groups are recorded on each task as it is created, so a later change to
// the host's data never moves a vote from one group to another.
type GroupingResolver interface {
	// Describe returns the kind this resolver handles and the label the
	// designer shows for it. A grouping takes no input of its own, so its
	// Selection must be SelectionNone.
	Describe() KindDescriptor[GroupingKind]
	// Resolve returns the groups of gc.Users. A user left out belongs to no
	// group and represents none, while still counting toward the pass rule; a
	// user may belong to several, and their approval then counts in each.
	Resolve(ctx context.Context, gc *GroupingContext) ([]ApproverGroupMembers, error)
}
