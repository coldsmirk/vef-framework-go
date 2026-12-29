package strategy

import "errors"

var (
	// Assignee resolver and aggregator errors.
	ErrAssigneeServiceNil        = errors.New("assignee service is nil")
	ErrApplicantIDEmpty          = errors.New("applicant ID is empty")
	ErrAggregatorNotFound        = errors.New("aggregator not found")
	errBuiltinAggregatorMissing  = errors.New("built-in aggregate kind has no registered aggregator")
	ErrAssigneeResolverNotFound  = errors.New("assignee resolver not found")
	ErrCCResolverNotFound        = errors.New("cc resolver not found")
	ErrInitiatorResolverNotFound = errors.New("initiator resolver not found")
	ErrGroupingResolverNotFound  = errors.New("grouping resolver not found")
	errGroupKeyEmpty             = errors.New("grouping resolver returned a group without a key")

	// Registry lookup errors.
	ErrPassRuleNotFound           = errors.New("pass rule strategy not found")
	ErrConditionEvaluatorNotFound = errors.New("condition evaluator not found")

	// Condition evaluation errors.
	ErrExpressionReturnedNonBool = errors.New("expression returned non-bool type")
	ErrUnsupportedOperator       = errors.New("unsupported condition operator")
	ErrIncomparableValues        = errors.New("condition values are not comparable")

	// Registration errors. Surface during boot when a registered resolver
	// cannot be indexed at all.
	errNilResolver           = errors.New("nil resolver registered")
	errInvalidKindDescriptor = errors.New("invalid kind descriptor")
	errDuplicateHostKind     = errors.New("two host resolvers registered for the same kind")
	errGroupingSelection     = errors.New("a grouping takes no designer input, so its selection must be none")

	// Registry validation errors. Surface during boot when the framework
	// strategy module is missing one of the built-in enum values.
	errBuiltinPassRuleMissing  = errors.New("no PassRuleStrategy registered for built-in PassRule")
	errBuiltinAssigneeMissing  = errors.New("no AssigneeResolver registered for built-in AssigneeKind")
	errBuiltinCCMissing        = errors.New("no CCResolver registered for built-in CCKind")
	errBuiltinInitiatorMissing = errors.New("no InitiatorResolver registered for built-in InitiatorKind")
	errBuiltinGroupingMissing  = errors.New("no GroupingResolver registered for built-in GroupingKind")
	errBuiltinEvaluatorMissing = errors.New("no ConditionEvaluator registered for built-in ConditionKind")
)
