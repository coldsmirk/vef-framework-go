package engine

import (
	"context"
	"fmt"

	"github.com/coldsmirk/go-collections"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/behavior"
	"github.com/coldsmirk/vef-framework-go/internal/approval/shared"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
	"github.com/coldsmirk/vef-framework-go/timex"
)

// Audit reasons stamped on engine-initiated decisions. User-facing text
// follows the framework's default language, matching the timeout scanner's
// system-action opinions.
const (
	autoPassReasonExecutionType       = "节点执行类型为自动通过"
	autoRejectReasonExecutionType     = "节点执行类型为自动拒绝"
	autoPassReasonEmptyAssignee       = "无审批人，按节点配置自动通过"
	autoRejectReasonEmptyAssignee     = "无审批人，按节点配置自动拒绝"
	autoPassReasonConsecutiveApprover = "审批人在上一节点已通过，自动通过"
	excludeReasonSameApplicant        = "审批人与发起人相同，按节点配置回避"
	cancelReasonEntryNodePassed       = "节点已通过，剩余任务无需处理"
	autoPassReasonQuorum              = "审批人无法满足同意人员的来源要求，按节点配置自动通过"
	autoRejectReasonQuorum            = "审批人无法满足同意人员的来源要求，按节点配置自动拒绝"
	transferReasonQuorum              = "审批人无法满足同意人员的来源要求，按节点配置转交处理"
)

// AutoPassReasonSameApplicant is exported (unlike its siblings above) because
// the sequential queue-advance path in the service layer stamps the same
// reason when it auto-passes the applicant's seat as the queue reaches it.
const AutoPassReasonSameApplicant = "审批人与发起人相同，按节点配置自动通过"

// resolveAutoExecution short-circuits task nodes whose ExecutionType decides
// the outcome without human input. It returns nil for a node people decide.
func resolveAutoExecution(ctx context.Context, pc *ProcessContext) (*ProcessResult, error) {
	switch pc.Node.ExecutionType {
	case approval.ExecutionAutoPass:
		return nodeAutoPassResult(ctx, pc, autoPassReasonExecutionType)
	case approval.ExecutionAutoReject:
		return nodeAutoRejectResult(ctx, pc, autoRejectReasonExecutionType)
	default:
		return nil, nil
	}
}

// nodeAutoPassResult builds the standard "advance without tasks" result for
// automatic passes (execution type, empty assignee, same applicant), pairing
// the advance with its audit event and system action log.
func nodeAutoPassResult(ctx context.Context, pc *ProcessContext, reason string) (*ProcessResult, error) {
	if err := recordSystemActionLog(ctx, pc, nil, reason); err != nil {
		return nil, err
	}

	return &ProcessResult{
		Action: NodeActionContinue,
		Events: []approval.DomainEvent{
			approval.NewNodeAutoPassedEvent(pc.Instance, pc.Node, reason),
		},
	}, nil
}

// nodeAutoRejectResult builds the standard "reject without tasks" result for
// automatic rejections (execution type, empty assignee). The system action log
// carries the reason; handleProcessResult publishes the completion event.
func nodeAutoRejectResult(ctx context.Context, pc *ProcessContext, reason string) (*ProcessResult, error) {
	if err := recordSystemActionLog(ctx, pc, nil, reason); err != nil {
		return nil, err
	}

	return &ProcessResult{
		Action:      NodeActionComplete,
		FinalStatus: new(approval.InstanceRejected),
	}, nil
}

// recordSystemActionLog records a system-operated ActionLog entry for an
// engine decision. task pins the entry to a specific task for task-scoped
// decisions (e.g. a consecutive-approver auto-pass); node-scoped decisions
// pass nil.
func recordSystemActionLog(ctx context.Context, pc *ProcessContext, task *approval.Task, reason string) error {
	entry := shared.SystemOperator.NewActionLog(pc.Instance.ID, approval.ActionExecute)
	entry.NodeID = new(pc.Node.ID)
	entry.Opinion = new(reason)

	if task != nil {
		entry.TaskID = new(task.ID)
	}

	return behavior.RecordActionLogs(ctx, pc.DB, entry)
}

// saveFormSnapshot persists a snapshot of the form data at the current node.
func saveFormSnapshot(ctx context.Context, pc *ProcessContext) error {
	if _, err := pc.DB.NewInsert().
		Model(&approval.FormSnapshot{
			InstanceID: pc.Instance.ID,
			NodeID:     pc.Node.ID,
			FormData:   pc.FormData.ToMap(),
		}).
		Exec(ctx); err != nil {
		return fmt.Errorf("save form snapshot: %w", err)
	}

	return nil
}

// resolveNodeAssignees maps configured seats through the shared actor pipeline.
// On a node with a group quorum the seats are grouped before the pipeline, so
// each counts for its original assignee's groups whoever ends up in it; the
// groups the rules named are returned beside the seats.
func resolveNodeAssignees(ctx context.Context, pc *ProcessContext) ([]approval.ResolvedAssignee, []approval.ApproverGroup, error) {
	rules, err := loadAssigneeRules(ctx, pc)
	if err != nil {
		return nil, nil, err
	}

	base := pc.NodeResolveContext()

	seats, err := pc.Registry.Assignees().ResolveAll(ctx, rules, base)
	if err != nil {
		return nil, nil, err
	}

	if err := completeDepartments(ctx, pc.UserResolver, seats); err != nil {
		return nil, nil, err
	}

	var groups []approval.ApproverGroup

	if pc.Node.GroupQuorum != nil {
		groups, err = groupSeats(ctx, pc.Registry.Groupings(), base, rules, seats)
		if err != nil {
			return nil, nil, err
		}
	}

	actors, err := pc.actors().Actors(ctx, pc.DB, seats, pc.UserResolver)

	return actors, groups, err
}

// completeDepartments fills in the department of every seat whose assignee rule
// resolved to a bare person. UserInfoResolver is where a host states whom it
// knows in which department, so a person is recorded, and grouped, the same way
// whichever rule brought them in.
func completeDepartments(ctx context.Context, users approval.UserInfoResolver, seats []approval.ResolvedAssignee) error {
	var ids []string

	for _, seat := range seats {
		if seat.User.DepartmentID == nil {
			ids = append(ids, seat.User.ID)
		}
	}

	infos, err := shared.ResolveUserInfoMap(ctx, users, shared.NormalizeUniqueIDs(ids))
	if err != nil {
		return fmt.Errorf("resolve assignee departments: %w", err)
	}

	for i := range seats {
		if user := &seats[i].User; user.DepartmentID == nil {
			info := infos[user.ID]
			user.DepartmentID, user.DepartmentName = info.DepartmentID, info.DepartmentName
		}
	}

	return nil
}

// loadAssigneeRules loads the node's assignee configs in designer order.
func loadAssigneeRules(ctx context.Context, pc *ProcessContext) ([]approval.FlowNodeAssignee, error) {
	var rules []approval.FlowNodeAssignee

	if err := pc.DB.NewSelect().
		Model(&rules).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("node_id", pc.Node.ID)
		}).
		OrderBy("sort_order").
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("load node assignees: %w", err)
	}

	return rules, nil
}

// deduplicateAssignees keeps one seat per receiving user, the first, which
// goes on counting for the rules and groups of the seats folded into it.
func deduplicateAssignees(assignees []approval.ResolvedAssignee) []approval.ResolvedAssignee {
	position := make(map[string]int, len(assignees))
	result := make([]approval.ResolvedAssignee, 0, len(assignees))

	for _, a := range assignees {
		if a.User.ID == "" {
			continue
		}

		if i, ok := position[a.User.ID]; ok {
			result[i].RuleIDs = mergeRuleIDs(result[i].RuleIDs, a.RuleIDs...)
			result[i].Groups = mergeGroups(result[i].Groups, a.Groups...)

			continue
		}

		position[a.User.ID] = len(result)
		result = append(result, a)
	}

	return result
}

// Passed transit nodes preserve consecutive approval. A new start or any
// unsuccessful visit breaks the chain, even if an earlier approver voted.
func findPreviousApprovalApprovers(ctx context.Context, db orm.DB, current *approval.NodeVisit) (collections.Set[string], error) {
	var previous struct {
		ID     string
		Status approval.NodeVisitStatus
		Kind   approval.NodeKind
	}

	err := db.NewSelect().
		Model((*approval.NodeVisit)(nil)).
		Select("id", "status", "afn.kind").
		Join((*approval.FlowNode)(nil), func(cb orm.ConditionBuilder) {
			cb.EqualsColumn("afn.id", "anv.node_id")
		}).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("instance_id", current.InstanceID).
				LessThan("sequence", current.Sequence).
				NotEquals("status", approval.NodeVisitActive).
				Group(func(cb orm.ConditionBuilder) {
					cb.NotEquals("status", approval.NodeVisitPassed).
						OrIn("afn.kind", []approval.NodeKind{approval.NodeApproval, approval.NodeStart})
				})
		}).
		OrderByDesc("sequence").
		Limit(1).
		Scan(ctx, &previous)
	if err != nil && !result.IsRecordNotFound(err) {
		return nil, fmt.Errorf("find previous approval visit: %w", err)
	}

	if previous.Kind != approval.NodeApproval || previous.Status != approval.NodeVisitPassed {
		return collections.NewHashSet[string](), nil
	}

	var approvedAssigneeIDs []string

	if err := db.NewSelect().
		Model((*approval.Task)(nil)).
		Select("assignee_id").
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("visit_id", previous.ID).
				Equals("status", approval.TaskApproved)
		}).
		Scan(ctx, &approvedAssigneeIDs); err != nil {
		return nil, fmt.Errorf("find approved assignees in previous visit: %w", err)
	}

	return collections.NewHashSetFrom(approvedAssigneeIDs...), nil
}

// applyDelegation resolves delegation chains for each assignee, replacing
// delegators with delegatees. A delegated entry keeps the original assignee as
// Delegator so the task can attribute both parties.
func (r *ActorResolution) applyDelegation(
	ctx context.Context,
	db orm.DB,
	flowID string,
	assignees []approval.ResolvedAssignee,
	userResolver approval.UserInfoResolver,
) ([]approval.ResolvedAssignee, error) {
	categoryID, err := loadFlowCategoryID(ctx, db, flowID)
	if err != nil {
		return nil, err
	}

	delegateeByIndex := make([]string, len(assignees))

	var delegateeIDs []string

	for i, assignee := range assignees {
		delegateeID, _, err := r.resolveDelegationChain(ctx, db, assignee.User.ID, flowID, categoryID)
		if err != nil {
			return nil, err
		}

		delegateeByIndex[i] = delegateeID

		if delegateeID != assignee.User.ID {
			delegateeIDs = append(delegateeIDs, delegateeID)
		}
	}

	delegateeInfos, err := shared.ResolveUserInfoMap(ctx, userResolver, delegateeIDs)
	if err != nil {
		return nil, fmt.Errorf("resolve delegatee info: %w", err)
	}

	result := make([]approval.ResolvedAssignee, len(assignees))

	for i, assignee := range assignees {
		delegateeID := delegateeByIndex[i]
		if delegateeID != assignee.User.ID {
			delegatee := delegateeInfos[delegateeID]
			delegatee.ID = delegateeID
			delegator := assignee.User
			assignee.User = delegatee
			assignee.Delegator = &delegator
		}

		result[i] = assignee
	}

	return result, nil
}

// buildTask creates a base task from the process context with the given
// assignee, snapshotting both parties' identity and department, bound to the
// node visit that created it — every task belongs to exactly one visit.
func buildTask(pc *ProcessContext, assignee approval.ResolvedAssignee, deadline *timex.DateTime) *approval.Task {
	task := &approval.Task{
		TenantID:        pc.Instance.TenantID,
		InstanceID:      pc.Instance.ID,
		NodeID:          pc.Node.ID,
		VisitID:         pc.Visit.ID,
		SortOrder:       0,
		Status:          approval.TaskPending,
		Deadline:        deadline,
		AssigneeRuleIDs: assignee.RuleIDs,
		ApproverGroups:  assignee.Groups,
	}

	AssignTask(task, assignee)

	return task
}

// taskInsertedEvents returns the events describing a just-inserted task row:
// always the TaskCreatedEvent reporting the row's physical creation, followed
// by a TaskActivatedEvent when the task is actionable straight away. A
// sequential node's queued tasks are inserted as TaskWaiting and get their
// activation event later, when the queue reaches them.
func taskInsertedEvents(pc *ProcessContext, task *approval.Task) []approval.DomainEvent {
	events := []approval.DomainEvent{approval.NewTaskCreatedEvent(pc.Instance, task, pc.Node)}

	if task.Status == approval.TaskPending {
		events = append(events, approval.NewTaskActivatedEvent(
			pc.Instance, task, pc.Node, approval.TaskActivationAssigned,
		))
	}

	return events
}

// suppressActivationsForClearedTasks drops activation events for tasks that no
// longer await their assignee, judged by the tasks' final in-memory state. It
// exists for the consecutive-approver cascade, where promoting the next queued
// task and clearing it can both happen while the loop runs: the promotion is
// real, but nobody was ever asked to act on it.
func suppressActivationsForClearedTasks(events []approval.DomainEvent, tasks []approval.Task) []approval.DomainEvent {
	if len(events) == 0 {
		return events
	}

	cleared := collections.NewHashSet[string]()

	for i := range tasks {
		if tasks[i].Status != approval.TaskPending {
			cleared.Add(tasks[i].ID)
		}
	}

	if cleared.IsEmpty() {
		return events
	}

	kept := make([]approval.DomainEvent, 0, len(events))

	for _, evt := range events {
		if a, ok := evt.(*approval.TaskActivatedEvent); ok && cleared.Contains(a.TaskID) {
			continue
		}

		kept = append(kept, evt)
	}

	return kept
}

// taskCreatedEventsFor returns the events for a batch of just-inserted tasks,
// preserving input order.
func taskCreatedEventsFor(pc *ProcessContext, tasks []*approval.Task) []approval.DomainEvent {
	events := make([]approval.DomainEvent, 0, len(tasks)*2)
	for _, t := range tasks {
		events = append(events, taskInsertedEvents(pc, t)...)
	}

	return events
}

// createTasksForUsers creates pending tasks for a list of user IDs with sortOrder=0.
// User names are resolved via pc.UserResolver. Returns a Wait result whose
// Events field carries one TaskCreatedEvent per inserted task, or
// approval.ErrNoAssignee if the list is empty.
func createTasksForUsers(ctx context.Context, pc *ProcessContext, userIDs []string) (*ProcessResult, error) {
	normalizedIDs := shared.NormalizeUniqueIDs(userIDs)
	if len(normalizedIDs) == 0 {
		return nil, approval.ErrNoAssignee
	}

	infos, err := shared.ResolveUserInfoMap(ctx, pc.UserResolver, normalizedIDs)
	if err != nil {
		return nil, fmt.Errorf("resolve user info: %w", err)
	}

	actors, err := pc.actors().Actors(ctx, pc.DB, Seats(normalizedIDs, infos), pc.UserResolver)
	if err != nil {
		return nil, err
	}

	if len(actors) == 0 {
		return nil, approval.ErrNoAssignee
	}

	events, err := createTasksWithDelegation(ctx, pc, actors)
	if err != nil {
		return nil, err
	}

	return &ProcessResult{Action: NodeActionWait, Events: events}, nil
}

// handleEmptyAssignee handles the case when no assignees are resolved.
// The behavior depends on the node's EmptyAssigneeAction configuration.
func handleEmptyAssignee(ctx context.Context, pc *ProcessContext, assigneeService approval.AssigneeService) (*ProcessResult, error) {
	switch pc.Node.EmptyAssigneeAction {
	case approval.EmptyAssigneeAutoPass:
		return nodeAutoPassResult(ctx, pc, autoPassReasonEmptyAssignee)
	case approval.EmptyAssigneeAutoReject:
		return nodeAutoRejectResult(ctx, pc, autoRejectReasonEmptyAssignee)
	default:
		return callInStandIns(ctx, pc, assigneeService)
	}
}

// handleUnreachableQuorum settles a node whose resolved approvers could not
// meet its group quorum were they all to approve. They cannot decide it any
// more than nobody could, so the node's EmptyAssigneeAction applies, with the
// cause on record: the approvers do exist, and a node decided without them
// would otherwise read as a fault.
func handleUnreachableQuorum(ctx context.Context, pc *ProcessContext, assigneeService approval.AssigneeService) (*ProcessResult, error) {
	switch pc.Node.EmptyAssigneeAction {
	case approval.EmptyAssigneeAutoPass:
		return nodeAutoPassResult(ctx, pc, autoPassReasonQuorum)
	case approval.EmptyAssigneeAutoReject:
		return nodeAutoRejectResult(ctx, pc, autoRejectReasonQuorum)
	default:
		if err := recordSystemActionLog(ctx, pc, nil, transferReasonQuorum); err != nil {
			return nil, err
		}

		return callInStandIns(ctx, pc, assigneeService)
	}
}

// callInStandIns opens the node to the people its EmptyAssigneeAction names.
// Their tasks carry no assignee rule, which is what frees the visit from the
// node's group quorum: they decide in place of the groups.
func callInStandIns(ctx context.Context, pc *ProcessContext, assigneeService approval.AssigneeService) (*ProcessResult, error) {
	switch pc.Node.EmptyAssigneeAction {
	case approval.EmptyAssigneeTransferAdmin:
		return createTasksForUsers(ctx, pc, pc.Node.AdminUserIDs)

	case approval.EmptyAssigneeTransferApplicant:
		return createTasksForUsers(ctx, pc, []string{pc.Instance.ApplicantID})

	case approval.EmptyAssigneeTransferSpecified:
		return createTasksForUsers(ctx, pc, pc.Node.FallbackUserIDs)

	case approval.EmptyAssigneeTransferSuperior:
		superiorInfo, err := getSuperior(ctx, assigneeService, pc.Instance.ApplicantID)
		if err != nil {
			return nil, err
		}

		if superiorInfo == nil || superiorInfo.ID == "" {
			return nil, approval.ErrNoAssignee
		}

		return createTasksForUsers(ctx, pc, []string{superiorInfo.ID})

	default:
		return nil, approval.ErrNoAssignee
	}
}

// createTasksWithDelegation creates tasks for resolved assignees, snapshotting
// the delegator (id, name, department) when applicable. Returns one
// TaskCreatedEvent per inserted task in input order so the caller can attach
// them to ProcessResult.Events alongside any node-level events.
func createTasksWithDelegation(ctx context.Context, pc *ProcessContext, assignees []approval.ResolvedAssignee) ([]approval.DomainEvent, error) {
	deadline := computeDeadline(pc.Node)

	tasks := make([]*approval.Task, len(assignees))
	for i, assignee := range assignees {
		tasks[i] = buildTask(pc, assignee, deadline)
	}

	if _, err := pc.DB.NewInsert().Model(&tasks).Exec(ctx); err != nil {
		return nil, fmt.Errorf("create tasks: %w", err)
	}

	return taskCreatedEventsFor(pc, tasks), nil
}

// getSuperior retrieves the superior user info. Returns ErrAssigneeServiceNotConfigured if assigneeService is nil.
func getSuperior(ctx context.Context, assigneeService approval.AssigneeService, userID string) (*approval.UserInfo, error) {
	if assigneeService == nil {
		return nil, ErrAssigneeServiceNotConfigured
	}

	return assigneeService.GetSuperior(ctx, userID)
}

// computeDeadline returns a deadline based on the node's TimeoutHours configuration.
// Returns nil if TimeoutHours is not set.
func computeDeadline(node *approval.FlowNode) *timex.DateTime {
	if node == nil {
		return nil
	}

	return shared.ComputeTaskDeadline(node.TimeoutHours)
}

// loadFlowCategoryID loads the category ID for a flow.
func loadFlowCategoryID(ctx context.Context, db orm.DB, flowID string) (string, error) {
	var flow approval.Flow

	flow.ID = flowID

	if err := db.NewSelect().
		Model(&flow).
		Select("category_id").
		WherePK().
		Scan(ctx); err != nil {
		return "", fmt.Errorf("load flow category: %w", err)
	}

	return flow.CategoryID, nil
}

// resolveDelegationChain resolves a delegation chain A->B->C with cycle detection.
// Matching priority: flow-specific > category-specific > global (by created_at DESC).
func (r *ActorResolution) resolveDelegationChain(ctx context.Context, db orm.DB, userID, flowID, flowCategoryID string) (delegateeID, originalUserID string, err error) {
	const maxDepth = 10

	var (
		currentID  = userID
		originalID = userID
		visited    = collections.NewHashSetFrom(userID)
		now        = timex.Now()
	)

	for range maxDepth {
		var delegations []approval.Delegation

		if err := db.NewSelect().
			Model(&delegations).
			Select("delegatee_id", "starts_at", "ends_at", "flow_category_id", "flow_id").
			Where(func(cb orm.ConditionBuilder) {
				cb.Equals("delegator_id", currentID).
					IsTrue("is_active")
			}).
			OrderByDesc("created_at").
			Limit(100).
			Scan(ctx); err != nil {
			return "", "", fmt.Errorf("load delegations for user %s: %w", currentID, err)
		}

		if len(delegations) == 0 {
			break
		}

		matched := matchDelegation(delegations, now, flowID, flowCategoryID)
		if matched == nil {
			break
		}

		nextID := matched.DelegateeID
		if visited.Contains(nextID) {
			break
		}

		if err := r.load(ctx, []string{nextID}); err != nil {
			return "", "", err
		}

		if r.records[nextID] != nil {
			break
		}

		visited.Add(nextID)
		currentID = nextID
	}

	if currentID == originalID {
		return currentID, "", nil
	}

	return currentID, originalID, nil
}

// matchDelegation finds the best matching delegation with priority:
// flow-specific > category-specific > global.
func matchDelegation(delegations []approval.Delegation, now timex.DateTime, flowID, flowCategoryID string) *approval.Delegation {
	var categoryMatch, globalMatch *approval.Delegation

	for i := range delegations {
		d := &delegations[i]

		if !d.StartsAt.IsZero() && now.Before(d.StartsAt) {
			continue
		}

		if !d.EndsAt.IsZero() && now.After(d.EndsAt) {
			continue
		}

		if d.FlowCategoryID != nil && *d.FlowCategoryID != flowCategoryID {
			continue
		}

		if d.FlowID != nil && *d.FlowID != flowID {
			continue
		}

		if d.FlowID != nil {
			return d
		}

		if d.FlowCategoryID != nil && categoryMatch == nil {
			categoryMatch = d
		}

		if d.FlowCategoryID == nil && globalMatch == nil {
			globalMatch = d
		}
	}

	if categoryMatch != nil {
		return categoryMatch
	}

	return globalMatch
}
