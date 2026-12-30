package service

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/shared"
)

// validateNodeConfig validates the parsed node data of a single node. It is
// the semantic counterpart to the structural checks in ValidateFlowDefinition:
// every enum must be a defined value (omitted fields are fine — ApplyTo
// resolves them to defaults at deploy) and every action that depends on a
// companion field must have that field populated. Anything the engine could
// not execute is rejected here, at deploy time, instead of stalling a running
// instance.
func (s *FlowDefinitionService) validateNodeConfig(nodeID string, data approval.NodeData) error {
	switch typed := data.(type) {
	case *approval.ApprovalNodeData:
		return s.validateApprovalNodeData(nodeID, typed)
	case *approval.HandleNodeData:
		return s.validateHandleNodeData(nodeID, typed)
	case *approval.CCNodeData:
		return s.validateCCDefinitions(nodeID, typed.CCs)
	case *approval.ConditionNodeData:
		return validateConditionBranches(nodeID, typed.Branches)
	default:
		return nil
	}
}

// validateHandleNodeData applies the shared task-node checks plus the
// handle-specific restriction: a handle node performs work, it is not a
// decision point, so none of its execution type, timeout action and
// empty-assignee action may reject the whole instance. The designer offers the
// same narrowed sets.
func (s *FlowDefinitionService) validateHandleNodeData(nodeID string, data *approval.HandleNodeData) error {
	if err := s.validateTaskNodeData(nodeID, &data.TaskNodeData); err != nil {
		return err
	}

	if data.ExecutionType == approval.ExecutionAutoReject {
		return fmt.Errorf("%w: node %q", errHandleExecutionAutoReject, nodeID)
	}

	if data.TimeoutAction == approval.TimeoutActionAutoReject {
		return fmt.Errorf("%w: node %q", errHandleTimeoutAutoReject, nodeID)
	}

	if data.EmptyAssigneeAction == approval.EmptyAssigneeAutoReject {
		return fmt.Errorf("%w: node %q", errHandleEmptyAutoReject, nodeID)
	}

	return nil
}

func (s *FlowDefinitionService) validateApprovalNodeData(nodeID string, data *approval.ApprovalNodeData) error {
	if err := s.validateTaskNodeData(nodeID, &data.TaskNodeData); err != nil {
		return err
	}

	if data.ApprovalMethod != "" && !data.ApprovalMethod.IsValid() {
		return fmt.Errorf("%w: %q in node %q", errInvalidApprovalMethod, data.ApprovalMethod, nodeID)
	}

	// A sequential node runs no rules of its own (see ApplyTo), so what
	// its data still holds from having been parallel is not judged either.
	sequential := cmp.Or(data.ApprovalMethod, approval.DefaultApprovalMethod) == approval.ApprovalSequential
	if !sequential {
		if err := s.validateDecisionRules(nodeID, data); err != nil {
			return err
		}
	}

	if data.SameApplicantAction != "" && !data.SameApplicantAction.IsValid() {
		return fmt.Errorf("%w: %q in node %q", errInvalidSameApplicantAction, data.SameApplicantAction, nodeID)
	}

	if data.ConsecutiveApproverAction != "" && !data.ConsecutiveApproverAction.IsValid() {
		return fmt.Errorf("%w: %q in node %q", errInvalidConsecutiveAction, data.ConsecutiveApproverAction, nodeID)
	}

	if data.RollbackType != "" && !data.RollbackType.IsValid() {
		return fmt.Errorf("%w: %q in node %q", errInvalidRollbackType, data.RollbackType, nodeID)
	}

	if data.RollbackType == approval.RollbackSpecified && len(data.RollbackTargetKeys) == 0 {
		return fmt.Errorf("%w: node %q", errRollbackTargetsRequired, nodeID)
	}

	if data.RollbackDataStrategy != "" && !data.RollbackDataStrategy.IsValid() {
		return fmt.Errorf("%w: %q in node %q", errInvalidRollbackStrategy, data.RollbackDataStrategy, nodeID)
	}

	for _, addType := range data.AddAssigneeTypes {
		if !addType.IsValid() {
			return fmt.Errorf("%w: %q in node %q", errInvalidAddAssigneeType, addType, nodeID)
		}
	}

	// A sequential node advances its queue one task at a time, so a
	// "parallel" addition has nothing to join — reject the configuration at
	// deploy instead of letting every add attempt fail at runtime.
	if sequential && slices.Contains(data.AddAssigneeTypes, approval.AddAssigneeParallel) {
		return fmt.Errorf("%w: node %q", errSequentialParallelAdd, nodeID)
	}

	return nil
}

// validateDecisionRules validates what decides a parallel node: the pass rule
// with its threshold and the group quorum beside it, and the reject rule.
func (s *FlowDefinitionService) validateDecisionRules(nodeID string, data *approval.ApprovalNodeData) error {
	if data.PassRule != "" && !data.PassRule.IsValid() {
		return fmt.Errorf("%w: %q in node %q", errInvalidPassRule, data.PassRule, nodeID)
	}

	if err := validatePassThreshold(nodeID, data); err != nil {
		return err
	}

	if data.RejectRule != "" && !data.RejectRule.IsValid() {
		return fmt.Errorf("%w: %q in node %q", errInvalidRejectRule, data.RejectRule, nodeID)
	}

	return s.validateGroupQuorum(nodeID, data.GroupQuorum)
}

// validateGroupQuorum accepts exactly the registered groupings and requires the
// thresholds the quorum reads. An omitted MinPerGroup resolves to its default.
// Whether the approvers can form that many groups is unknown here, since they
// resolve at run time; a node entered without enough of them falls to its
// EmptyAssigneeAction.
func (s *FlowDefinitionService) validateGroupQuorum(nodeID string, quorum *approval.GroupQuorum) error {
	if quorum == nil {
		return nil
	}

	if _, ok := s.groupingKinds[quorum.GroupBy]; !ok {
		return fmt.Errorf("%w: %q in node %q", errInvalidGroupingKind, quorum.GroupBy, nodeID)
	}

	if !quorum.GroupRule.IsValid() {
		return fmt.Errorf("%w: %q in node %q", errInvalidGroupRule, quorum.GroupRule, nodeID)
	}

	if quorum.GroupRule == approval.GroupRuleFixedCount && quorum.GroupCount <= 0 {
		return fmt.Errorf("%w: got %d in node %q", errGroupCountOutOfRange, quorum.GroupCount, nodeID)
	}

	if quorum.MinPerGroup < 0 {
		return fmt.Errorf("%w: got %d in node %q", errMinPerGroupOutOfRange, quorum.MinPerGroup, nodeID)
	}

	return nil
}

// validatePassThreshold requires an explicit, in-range threshold for a pass
// rule that reads one: a percentage in (0, 100] for ratio — the single storage
// convention, consumed verbatim by the engine — and a positive count for
// fixed_count. Zero is rejected rather than defaulted: a node without a
// threshold would otherwise pass on the first evaluation regardless of votes.
// A count above the resolved assignee count is valid; the engine caps it.
func validatePassThreshold(nodeID string, data *approval.ApprovalNodeData) error {
	switch data.PassRule {
	case approval.PassRatio:
		if ratio := data.PassRatio.InexactFloat64(); ratio <= 0 || ratio > 100 {
			return fmt.Errorf("%w: got %v in node %q", errPassRatioOutOfRange, data.PassRatio, nodeID)
		}

	case approval.PassFixedCount:
		if data.PassCount <= 0 {
			return fmt.Errorf("%w: got %d in node %q", errPassCountOutOfRange, data.PassCount, nodeID)
		}
	}

	return nil
}

func (s *FlowDefinitionService) validateTaskNodeData(nodeID string, data *approval.TaskNodeData) error {
	if data.ExecutionType != "" && !data.ExecutionType.IsValid() {
		return fmt.Errorf("%w: %q in node %q", errInvalidExecutionType, data.ExecutionType, nodeID)
	}

	if data.EmptyAssigneeAction != "" && !data.EmptyAssigneeAction.IsValid() {
		return fmt.Errorf("%w: %q in node %q", errInvalidEmptyAssigneeAction, data.EmptyAssigneeAction, nodeID)
	}

	if data.EmptyAssigneeAction == approval.EmptyAssigneeTransferSpecified && len(data.FallbackUserIDs) == 0 {
		return fmt.Errorf("%w: node %q", errFallbackUsersRequired, nodeID)
	}

	if data.EmptyAssigneeAction == approval.EmptyAssigneeTransferAdmin && len(data.AdminUserIDs) == 0 {
		return fmt.Errorf("%w: node %q", errAdminUsersRequired, nodeID)
	}

	if data.TimeoutAction != "" && !data.TimeoutAction.IsValid() {
		return fmt.Errorf("%w: %q in node %q", errInvalidTimeoutAction, data.TimeoutAction, nodeID)
	}

	// Without node admins a timeout escalation would only ever degrade to a
	// timeout notice. A node without a deadline never times out, so the
	// action is inert there and needs nothing.
	if data.TimeoutHours > 0 && data.TimeoutAction == approval.TimeoutActionTransferAdmin && len(data.AdminUserIDs) == 0 {
		return fmt.Errorf("%w: node %q", errTimeoutAdminUsersRequired, nodeID)
	}

	if err := s.validateAssigneeDefinitions(nodeID, data.Assignees); err != nil {
		return err
	}

	return s.validateCCDefinitions(nodeID, data.CCs)
}

// validateAssigneeDefinitions accepts exactly the assignee kinds with a
// registered resolver and enforces the input each kind declares. Both rules
// come from the resolver's descriptor rather than from a switch here, which is
// what lets a host register "the applicant's head nurse" (needing no input) or
// an expert panel (needing IDs) and have its flows validated correctly.
func (s *FlowDefinitionService) validateAssigneeDefinitions(nodeID string, assignees []approval.AssigneeDefinition) error {
	for _, assignee := range assignees {
		switch shared.CheckKindRule(assignee.Kind, assignee.IDs, assignee.FormField, s.assigneeKinds) {
		case shared.KindRuleUnknownKind:
			return fmt.Errorf("%w: %q in node %q", errInvalidAssigneeKind, assignee.Kind, nodeID)
		case shared.KindRuleIDsRequired:
			return fmt.Errorf("%w: %q in node %q", errAssigneeIDsRequired, assignee.Kind, nodeID)
		case shared.KindRuleFormFieldRequired:
			return fmt.Errorf("%w: node %q", errAssigneeFormFieldRequired, nodeID)
		case shared.KindRuleOK:
		}
	}

	return nil
}

// validateCCDefinitions mirrors validateAssigneeDefinitions over the CC
// vocabulary. Timing stays a closed enum: it is the engine's own schedule for
// firing a rule, not something a resolver participates in.
func (s *FlowDefinitionService) validateCCDefinitions(nodeID string, ccs []approval.CCDefinition) error {
	for _, cc := range ccs {
		switch shared.CheckKindRule(cc.Kind, cc.IDs, cc.FormField, s.ccKinds) {
		case shared.KindRuleUnknownKind:
			return fmt.Errorf("%w: %q in node %q", errInvalidCCKind, cc.Kind, nodeID)
		case shared.KindRuleIDsRequired:
			return fmt.Errorf("%w: %q in node %q", errCCIDsRequired, cc.Kind, nodeID)
		case shared.KindRuleFormFieldRequired:
			return fmt.Errorf("%w: node %q", errCCFormFieldRequired, nodeID)
		case shared.KindRuleOK:
		}

		if cc.Timing != "" && !cc.Timing.IsValid() {
			return fmt.Errorf("%w: %q in node %q", errInvalidCCTiming, cc.Timing, nodeID)
		}
	}

	return nil
}

// validateConditionBranches checks every branch condition is executable:
// known kind, and the kind-specific payload present (subject + whitelisted
// operator for field conditions, non-blank source for expression conditions).
// Expression syntax itself is not verified at deploy time — deploy only
// checks the source is non-blank — so a syntactically broken expression still
// surfaces at evaluation; this guard eliminates the structurally-empty cases.
//
// Non-default branches must also carry unique priorities: "first match wins"
// is only a meaningful contract when the evaluation order is total, so a tie
// is a design error rather than something to resolve arbitrarily at runtime.
//
// Structurally-empty conditions are rejected for the same reason: the engine
// treats an empty group list (or an empty group) as an unconditional match,
// which would silently shadow every lower-priority branch and the default.
func validateConditionBranches(nodeID string, branches []approval.ConditionBranch) error {
	seenPriorities := make(map[int]string, len(branches))

	for _, branch := range branches {
		if !branch.IsDefault {
			if prevID, dup := seenPriorities[branch.Priority]; dup {
				return fmt.Errorf("%w: priority %d shared by branches %q and %q in node %q",
					errDuplicateBranchPriority, branch.Priority, prevID, branch.ID, nodeID)
			}

			seenPriorities[branch.Priority] = branch.ID

			if len(branch.ConditionGroups) == 0 {
				return fmt.Errorf("%w: branch %q in node %q", errBranchConditionsRequired, branch.ID, nodeID)
			}
		}

		for _, group := range branch.ConditionGroups {
			if len(group.Conditions) == 0 {
				return fmt.Errorf("%w: branch %q in node %q", errConditionGroupEmpty, branch.ID, nodeID)
			}

			for _, cond := range group.Conditions {
				if err := validateCondition(nodeID, branch.ID, cond); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func validateCondition(nodeID, branchID string, cond approval.Condition) error {
	switch cond.Kind {
	case approval.ConditionField:
		if cond.Subject == "" {
			return fmt.Errorf("%w: branch %q in node %q", errConditionSubjectRequired, branchID, nodeID)
		}

		if !cond.Operator.IsValid() {
			return fmt.Errorf("%w: %q in branch %q of node %q", errInvalidConditionOperator, cond.Operator, branchID, nodeID)
		}

		return validateConditionAggregateShape(nodeID, branchID, cond)

	case approval.ConditionExpression:
		if cond.Aggregate != "" {
			return fmt.Errorf("%w: branch %q in node %q", errAggregateOnExpression, branchID, nodeID)
		}

		if strings.TrimSpace(cond.Expression) == "" {
			return fmt.Errorf("%w: branch %q in node %q", errConditionExprRequired, branchID, nodeID)
		}

		return nil

	default:
		return fmt.Errorf("%w: %q in branch %q of node %q", errInvalidConditionKind, cond.Kind, branchID, nodeID)
	}
}

// validateConditionAggregateShape checks the structural rules of an
// aggregate field condition: a numeric comparison operator (set membership
// and text operators are meaningless over a fold) and the column contract —
// row aggregates must not name a column, column aggregates must (derived
// from AggregateKind.FoldsColumn, so a new kind declares its shape once).
// Whether the kind is registered, the subject is a table field, and the
// column a numeric column all need service state or the form schema and are
// checked by ValidateConditionFields at deploy.
func validateConditionAggregateShape(nodeID, branchID string, cond approval.Condition) error {
	if cond.Aggregate == "" {
		return nil
	}

	// Whether the kind is REGISTERED is a service-level concern checked by
	// ValidateConditionFields against the boot-registered aggregator set
	// — a closed enum gate here would break host-supplied aggregates.
	switch cond.Operator {
	case approval.OperatorEquals, approval.OperatorNotEquals,
		approval.OperatorGreater, approval.OperatorGreaterOrEq,
		approval.OperatorLess, approval.OperatorLessOrEq:
	default:
		return fmt.Errorf("%w: %q in branch %q of node %q", errAggregateOperator, cond.Operator, branchID, nodeID)
	}

	if !cond.Aggregate.FoldsColumn() {
		if cond.Column != "" {
			return fmt.Errorf("%w: branch %q in node %q", errAggregateColumnForbidden, branchID, nodeID)
		}

		return nil
	}

	if cond.Column == "" {
		return fmt.Errorf("%w: branch %q in node %q", errAggregateColumnRequired, branchID, nodeID)
	}

	return nil
}
