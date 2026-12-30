package timeout_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/stretchr/testify/suite"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/cache"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/approval/engine"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
	"github.com/coldsmirk/vef-framework-go/internal/approval/strategy"
	"github.com/coldsmirk/vef-framework-go/internal/approval/timeout"
	"github.com/coldsmirk/vef-framework-go/internal/eventtest"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/timex"
)

// mustAssigneeComposite and mustCCComposite build the framework's own resolver
// vocabularies for a test engine. Registration is static, so a failure here is
// a programming error rather than a test condition.
func mustAssigneeComposite() *strategy.CompositeAssigneeResolver {
	composite, err := strategy.NewCompositeAssigneeResolver(strategy.BuiltinAssigneeResolvers(nil), nil)
	if err != nil {
		panic(err)
	}

	return composite
}

func mustCCComposite() *strategy.CompositeCCResolver {
	composite, err := strategy.NewCompositeCCResolver(strategy.BuiltinCCResolvers(nil), nil)
	if err != nil {
		panic(err)
	}

	return composite
}

func init() {
	registry.Add(func(env *testx.DBEnv) suite.TestingSuite {
		return &ScannerTestSuite{ctx: env.Ctx, db: env.DB}
	})
}

// ScannerTestSuite tests timeout scanner behavior.
type ScannerTestSuite struct {
	suite.Suite

	ctx     context.Context
	db      orm.DB
	bus     *eventtest.FakeBus
	scanner *timeout.Scanner
	taskSvc *service.TaskService
	nodeSvc *service.NodeService
	cfg     *config.ApprovalConfig
	seq     int
}

// QuietMarkRecordingUserResolver is a host UserInfoResolver that records the
// ORM quiet-SQL-log mark carried by the context the framework handed it.
type QuietMarkRecordingUserResolver struct {
	quietMarks []bool
}

func (r *QuietMarkRecordingUserResolver) ResolveUsers(ctx context.Context, userIDs []string) (map[string]approval.UserInfo, error) {
	r.quietMarks = append(r.quietMarks, orm.IsQuietSQLLog(ctx))

	infos := make(map[string]approval.UserInfo, len(userIDs))
	for _, id := range userIDs {
		infos[id] = approval.UserInfo{ID: id, Name: id}
	}

	return infos, nil
}

func (s *ScannerTestSuite) SetupSuite() {
	passRules := []approval.PassRuleStrategy{
		strategy.NewAllPassStrategy(),
		strategy.NewAnyPassStrategy(),
		strategy.NewRatioPassStrategy(),
	}
	registry := strategy.NewStrategyRegistry(passRules, nil, mustAssigneeComposite(), mustCCComposite(), nil, nil)
	s.bus = eventtest.NewFakeBus()
	eng := engine.NewFlowEngine(registry, []engine.NodeProcessor{
		engine.NewStartProcessor(),
		engine.NewEndProcessor(),
		engine.NewConditionProcessor(),
		engine.NewApprovalProcessor(nil),
		engine.NewHandleProcessor(nil),
		engine.NewCCProcessor(mustCCComposite()),
	}, s.bus, nil, nil, engine.NewFlowCache(s.db, cache.NewMemory[*engine.CompiledFlow]()), nil)
	taskSvc := service.NewTaskService()
	nodeSvc := service.NewNodeService(eng, s.bus, taskSvc, nil, mustCCComposite(), nil)

	cfg := new(config.ApprovalConfig)
	cfg.ApplyDefaults()

	s.taskSvc = taskSvc
	s.nodeSvc = nodeSvc
	s.cfg = cfg
	s.scanner = timeout.NewScanner(s.db, s.bus, taskSvc, nodeSvc, nil, cfg, nil)
}

func (s *ScannerTestSuite) TearDownTest() {
	deleteAll(s.ctx, s.db,
		(*approval.ActionLog)(nil),
		(*approval.CCRecord)(nil),
		(*approval.Task)(nil),
		(*approval.Instance)(nil),
		(*approval.FlowEdge)(nil),
		(*approval.FlowNodeAssignee)(nil),
		(*approval.FlowNode)(nil),
		(*approval.FlowVersion)(nil),
		(*approval.Flow)(nil),
		(*approval.FlowCategory)(nil),
	)
	s.bus.Reset()
}

func deleteAll(ctx context.Context, db orm.DB, models ...any) {
	for _, model := range models {
		_, _ = db.NewDelete().
			Model(model).
			Where(func(cb orm.ConditionBuilder) { cb.IsNotNull("id") }).
			Exec(ctx)
	}
}

func isSQLite(ctx context.Context, db orm.DB) bool {
	var version string

	return db.NewRaw("SELECT sqlite_version()").Scan(ctx, &version) == nil
}

func (s *ScannerTestSuite) nextCode(prefix string) string {
	s.seq++

	return fmt.Sprintf("%s-%03d", prefix, s.seq)
}

func (s *ScannerTestSuite) createTimeoutScenario(timeoutAction approval.TimeoutAction) (*approval.Instance, *approval.Task) {
	return s.createTimeoutScenarioWithTaskStatus(timeoutAction, approval.TaskPending)
}

func (s *ScannerTestSuite) createTimeoutScenarioWithTaskStatus(
	timeoutAction approval.TimeoutAction,
	taskStatus approval.TaskStatus,
) (*approval.Instance, *approval.Task) {
	category := &approval.FlowCategory{
		TenantID: "default",
		Code:     s.nextCode("timeout-cat"),
		Name:     "Timeout Category",
	}
	_, err := s.db.NewInsert().Model(category).Exec(s.ctx)
	s.Require().NoError(err, "Should insert timeout test category")

	flow := &approval.Flow{
		TenantID:               "default",
		CategoryID:             category.ID,
		Code:                   s.nextCode("timeout-flow"),
		Name:                   "Timeout Flow",
		InstanceTitleTemplate:  "Timeout Instance",
		IsAllInitiationAllowed: true,
		IsActive:               true,
		CurrentVersion:         1,
	}
	_, err = s.db.NewInsert().Model(flow).Exec(s.ctx)
	s.Require().NoError(err, "Should insert timeout test flow")

	version := &approval.FlowVersion{
		FlowID:  flow.ID,
		Version: 1,
		Status:  approval.VersionPublished,
	}
	_, err = s.db.NewInsert().Model(version).Exec(s.ctx)
	s.Require().NoError(err, "Should insert timeout test flow version")

	startNode := &approval.FlowNode{
		FlowVersionID: version.ID,
		Key:           s.nextCode("start"),
		Kind:          approval.NodeStart,
		Name:          "Start",
	}
	_, err = s.db.NewInsert().Model(startNode).Exec(s.ctx)
	s.Require().NoError(err, "Should insert start node")

	approvalNode := &approval.FlowNode{
		FlowVersionID: version.ID,
		Key:           s.nextCode("approval"),
		Kind:          approval.NodeApproval,
		Name:          "Approval",
		PassRule:      approval.PassAll,
		TimeoutAction: timeoutAction,
	}
	_, err = s.db.NewInsert().Model(approvalNode).Exec(s.ctx)
	s.Require().NoError(err, "Should insert approval node")

	endNode := &approval.FlowNode{
		FlowVersionID: version.ID,
		Key:           s.nextCode("end"),
		Kind:          approval.NodeEnd,
		Name:          "End",
	}
	_, err = s.db.NewInsert().Model(endNode).Exec(s.ctx)
	s.Require().NoError(err, "Should insert end node")

	_, err = s.db.NewInsert().Model(&approval.FlowEdge{
		FlowVersionID: version.ID,
		Key:           s.nextCode("edge"),
		SourceNodeID:  startNode.ID,
		SourceNodeKey: startNode.Key,
		TargetNodeID:  approvalNode.ID,
		TargetNodeKey: approvalNode.Key,
	}).Exec(s.ctx)
	s.Require().NoError(err, "Should insert start-to-approval edge")

	_, err = s.db.NewInsert().Model(&approval.FlowEdge{
		FlowVersionID: version.ID,
		Key:           s.nextCode("edge"),
		SourceNodeID:  approvalNode.ID,
		SourceNodeKey: approvalNode.Key,
		TargetNodeID:  endNode.ID,
		TargetNodeKey: endNode.Key,
	}).Exec(s.ctx)
	s.Require().NoError(err, "Should insert approval-to-end edge")

	instance := &approval.Instance{
		TenantID:      "default",
		FlowID:        flow.ID,
		FlowVersionID: version.ID,
		Title:         "Timeout Instance",
		InstanceNo:    s.nextCode("TIMEOUT-INS"),
		ApplicantID:   "applicant-1",
		Status:        approval.InstanceRunning,
		CurrentNodeID: &approvalNode.ID,
	}
	_, err = s.db.NewInsert().Model(instance).Exec(s.ctx)
	s.Require().NoError(err, "Should insert running instance")

	visit := s.insertActiveVisit(instance.ID, approvalNode.ID)

	deadline := timex.Now().AddHours(-1)
	task := &approval.Task{
		TenantID:   "default",
		InstanceID: instance.ID,
		NodeID:     approvalNode.ID,
		VisitID:    visit.ID,
		AssigneeID: "approver-1",
		Status:     taskStatus,
		Deadline:   &deadline,
	}
	_, err = s.db.NewInsert().Model(task).Exec(s.ctx)
	s.Require().NoError(err, "Should insert timed-out task")

	return instance, task
}

// insertActiveVisit records the open visit the timed-out node is executing in;
// scanner-driven completion evaluates and concludes it like any other path.
func (s *ScannerTestSuite) insertActiveVisit(instanceID, nodeID string) *approval.NodeVisit {
	visit := &approval.NodeVisit{
		TenantID:   "default",
		InstanceID: instanceID,
		NodeID:     nodeID,
		Sequence:   1,
		Status:     approval.NodeVisitActive,
	}
	_, err := s.db.NewInsert().Model(visit).Exec(s.ctx)
	s.Require().NoError(err, "Should insert node visit")

	return visit
}

func (s *ScannerTestSuite) TestAutoPassTimeoutShouldAdvanceFlow() {
	instance, task := s.createTimeoutScenario(approval.TimeoutActionAutoPass)
	draft := &approval.Annotation{
		InstanceID: instance.ID,
		TenantID:   instance.TenantID,
		NodeID:     task.NodeID,
		TaskID:     &task.ID,
		VisitID:    &task.VisitID,
		Author:     task.Assignee(),
		Status:     approval.AnnotationDraft,
		Audience:   approval.AnnotationAudience{Scope: approval.AudienceParticipants},
		Content:    "Unfinished review",
	}
	_, err := s.db.NewInsert().Model(draft).Exec(s.ctx)
	s.Require().NoError(err, "Should persist the task owner's draft")

	s.scanner.ScanTimeouts(s.ctx)
	s.Require().NoError(s.db.NewSelect().Model(draft).WherePK().Scan(s.ctx), "Should reload the timed-out draft")
	s.Equal(approval.AnnotationDiscarded, draft.Status, "An automatic approval cannot publish the human draft")

	var updatedTask approval.Task

	updatedTask.ID = task.ID
	s.Require().NoError(
		s.db.NewSelect().Model(&updatedTask).WherePK().Scan(s.ctx),
		"Should load updated timed-out task",
	)
	s.Assert().Equal(approval.TaskApproved, updatedTask.Status, "Timed-out task should be auto-approved")

	var updatedInstance approval.Instance

	updatedInstance.ID = instance.ID
	s.Require().NoError(
		s.db.NewSelect().Model(&updatedInstance).WherePK().Scan(s.ctx),
		"Should load updated instance after auto-pass",
	)
	s.Assert().Equal(approval.InstanceApproved, updatedInstance.Status, "Instance should advance to approved after timeout auto-pass")
}

// TestAutoPassTimeoutIntoNodeWithoutApprover covers the engine's decisions made
// outside the CQRS pipeline: the detail views read their reason from the action
// log, so it must be there although no collector buffers it.
func (s *ScannerTestSuite) TestAutoPassTimeoutIntoNodeWithoutApprover() {
	instance, _ := s.createTimeoutScenario(approval.TimeoutActionAutoPass)

	next := &approval.FlowNode{
		FlowVersionID:       instance.FlowVersionID,
		Key:                 s.nextCode("approval"),
		Kind:                approval.NodeApproval,
		Name:                "Second Approval",
		PassRule:            approval.PassAll,
		EmptyAssigneeAction: approval.EmptyAssigneeAutoReject,
	}
	_, err := s.db.NewInsert().Model(next).Exec(s.ctx)
	s.Require().NoError(err, "Should insert the node without an approver")

	_, err = s.db.NewUpdate().Model((*approval.FlowEdge)(nil)).
		Set("target_node_id", next.ID).
		Set("target_node_key", next.Key).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("source_node_id", *instance.CurrentNodeID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should route the timed-out node into it")

	s.scanner.ScanTimeouts(s.ctx)

	s.Require().NoError(s.db.NewSelect().Model(instance).WherePK().Scan(s.ctx), "Instance should reload")
	s.Assert().Equal(approval.InstanceRejected, instance.Status, "A node without an approver should reject the instance")

	var logs []approval.ActionLog
	s.Require().NoError(s.db.NewSelect().Model(&logs).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("instance_id", instance.ID) }).
		OrderBy("created_at", "id").
		Scan(s.ctx), "Should load the action logs")
	s.Require().Len(logs, 2, "Both system decisions should be logged")
	s.Assert().Equal(approval.ActionApprove, logs[0].Action, "The timeout approval came first")
	s.Assert().Equal(approval.ActionExecute, logs[1].Action, "The rejection followed")
	s.Require().NotNil(logs[1].NodeID, "The rejection should name its node")
	s.Assert().Equal(next.ID, *logs[1].NodeID, "The rejection belongs to the node without an approver")
	s.Require().NotNil(logs[1].Opinion, "The rejection should carry its reason")
	s.Assert().Equal("无审批人，按节点配置自动拒绝", *logs[1].Opinion, "The reason should name the missing approver")
}

func (s *ScannerTestSuite) TestAutoPassTimeoutOnHandleNodeShouldFinishAsHandled() {
	instance, task := s.createTimeoutScenario(approval.TimeoutActionAutoPass)

	// Re-kind the task node to handle: a timed-out handle task must finish
	// with the same semantics a human completion would produce — "handled",
	// a task.handled event, and a handle action log — never "approved".
	_, err := s.db.NewUpdate().
		Model((*approval.FlowNode)(nil)).
		Set("kind", approval.NodeHandle).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(task.NodeID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should re-kind task node to handle")

	s.scanner.ScanTimeouts(s.ctx)

	var updatedTask approval.Task

	updatedTask.ID = task.ID
	s.Require().NoError(
		s.db.NewSelect().Model(&updatedTask).WherePK().Scan(s.ctx),
		"Should load updated timed-out task",
	)
	s.Assert().Equal(approval.TaskHandled, updatedTask.Status, "Timed-out handle task should finish as handled")

	var updatedInstance approval.Instance

	updatedInstance.ID = instance.ID
	s.Require().NoError(
		s.db.NewSelect().Model(&updatedInstance).WherePK().Scan(s.ctx),
		"Should load updated instance after auto-handle",
	)
	s.Assert().Equal(approval.InstanceApproved, updatedInstance.Status, "Instance should advance after timeout auto-handle")

	handledEvents := s.bus.CapturedByType(approval.EventTypeTaskHandled)
	s.Require().Len(handledEvents, 1, "Should publish exactly one task.handled event")
	s.Assert().Empty(s.bus.CapturedByType(approval.EventTypeTaskApproved), "Should not publish task.approved for a handle task")

	var logs []approval.ActionLog
	s.Require().NoError(s.db.NewSelect().Model(&logs).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("instance_id", instance.ID) }).
		Scan(s.ctx), "Should load action logs")
	s.Require().Len(logs, 1, "Should insert one system action log")
	s.Assert().Equal(approval.ActionHandle, logs[0].Action, "System action should be handle, not approve")
}

func (s *ScannerTestSuite) TestAutoRejectTimeoutShouldCompleteFlowAsRejected() {
	instance, task := s.createTimeoutScenario(approval.TimeoutActionAutoReject)

	s.scanner.ScanTimeouts(s.ctx)

	var updatedTask approval.Task

	updatedTask.ID = task.ID
	s.Require().NoError(
		s.db.NewSelect().Model(&updatedTask).WherePK().Scan(s.ctx),
		"Should load updated timed-out task",
	)
	s.Assert().Equal(approval.TaskRejected, updatedTask.Status, "Timed-out task should be auto-rejected")

	var updatedInstance approval.Instance

	updatedInstance.ID = instance.ID
	s.Require().NoError(
		s.db.NewSelect().Model(&updatedInstance).WherePK().Scan(s.ctx),
		"Should load updated instance after auto-reject",
	)
	s.Assert().Equal(approval.InstanceRejected, updatedInstance.Status, "Instance should become rejected after timeout auto-reject")
}

func (s *ScannerTestSuite) TestAutoRejectTimeoutCountsAsTheFirstRejection() {
	instance, task := s.createTimeoutScenario(approval.TimeoutActionAutoReject)

	_, err := s.db.NewUpdate().
		Model((*approval.FlowNode)(nil)).
		Set("pass_rule", approval.PassAny).
		Set("reject_rule", approval.RejectAny).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(task.NodeID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should let the first decision decide the node")

	colleague := &approval.Task{
		TenantID: task.TenantID, InstanceID: instance.ID, NodeID: task.NodeID, VisitID: task.VisitID,
		AssigneeID: "approver-2", Status: approval.TaskPending,
	}
	_, err = s.db.NewInsert().Model(colleague).Exec(s.ctx)
	s.Require().NoError(err, "Should seat a colleague without a deadline")

	s.scanner.ScanTimeouts(s.ctx)

	s.Require().NoError(s.db.NewSelect().Model(instance).WherePK().Scan(s.ctx), "Instance should reload")
	s.Assert().Equal(approval.InstanceRejected, instance.Status, "One automatic rejection should reject the instance")

	s.Require().NoError(s.db.NewSelect().Model(colleague).WherePK().Scan(s.ctx), "The colleague's task should reload")
	s.Assert().Equal(approval.TaskCanceled, colleague.Status, "The colleague should have nothing left to decide")
}

type adminHandover map[string]approval.Handover

func (m adminHandover) ResolveHandovers(context.Context, *approval.HandoverContext, []string) (map[string]approval.Handover, error) {
	return m, nil
}

func (s *ScannerTestSuite) TestTransferAdminAfterHandover() {
	_, task := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionTransferAdmin, approval.TaskPending)
	s.setNodeAdmins(task.NodeID, "admin", "retired", "already")
	scanner := timeout.NewScanner(
		s.db,
		s.bus,
		s.taskSvc,
		s.nodeSvc,
		nil,
		s.cfg,
		adminHandover{
			"admin":   {Successor: &approval.UserInfo{ID: "replacement", Name: "New Admin"}, Reason: "Changed role"},
			"retired": {},
			"already": {Successor: &approval.UserInfo{ID: task.AssigneeID}},
		},
	)
	scanner.ScanTimeouts(s.ctx)
	replacement := s.taskByAssignee(task.InstanceID, "replacement")
	s.Equal(new("admin"), replacement.PredecessorID, "Eligible administrator should keep original seat attribution")
	s.Equal(task.VisitID, replacement.VisitID, "Replacement should stay in original visit")
	s.Len(s.bus.CapturedByType(approval.EventTypeTaskTransferred), 1, "Departed and occupied administrator seats must be skipped")
}

func (s *ScannerTestSuite) TestTransferAdminTimeoutShouldAlignCreatedTasksWithTransferEventsAndLogs() {
	_, task := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionTransferAdmin, approval.TaskPending)

	_, err := s.db.NewUpdate().
		Model((*approval.FlowNode)(nil)).
		Set("admin_user_ids", []string{"admin-1", "admin-2"}).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(task.NodeID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should configure node admin users for timeout transfer")

	s.scanner.ScanTimeouts(s.ctx)

	var tasks []approval.Task
	s.Require().NoError(
		s.db.NewSelect().
			Model(&tasks).
			Where(func(cb orm.ConditionBuilder) { cb.Equals("instance_id", task.InstanceID) }).
			Scan(s.ctx),
		"Should load tasks after timeout transfer",
	)
	s.Require().Len(tasks, 3, "Timeout transfer to two admins should keep original task and create two admin tasks")

	adminPending := make([]string, 0, 2)

	var original approval.Task
	for i := range tasks {
		if tasks[i].ID == task.ID {
			original = tasks[i]

			continue
		}

		if tasks[i].Status == approval.TaskPending {
			adminPending = append(adminPending, tasks[i].AssigneeID)
		}
	}

	s.Assert().Equal(approval.TaskTransferred, original.Status, "Original timed-out task should become transferred")
	s.Assert().True(original.IsTimeout, "Original timed-out task should be marked as timeout")
	s.Assert().ElementsMatch([]string{"admin-1", "admin-2"}, adminPending, "Pending tasks should be created for all node admins")

	s.Assert().Len(
		s.bus.CapturedByType("approval.task.transferred"),
		2,
		"Should emit one transfer event per created admin task",
	)
	s.Assert().Len(
		s.bus.CapturedByType("approval.task.created"),
		2,
		"Should emit one task-created event per admin task",
	)

	// Each admin now holds actionable work, so each must be announced — this is
	// the event a to-do notification subscribes to.
	activated := s.bus.CapturedByType(approval.EventTypeTaskActivated)
	s.Require().Len(activated, 2, "Should announce one activation per admin task")

	activatedAdmins := make([]string, 0, len(activated))

	for _, evt := range activated {
		a, ok := evt.(*approval.TaskActivatedEvent)
		s.Require().True(ok, "Captured event should be *TaskActivatedEvent")
		s.Assert().Equal(approval.TaskActivationTransferred, a.Reason,
			"An auto-transferred task is activated by the transfer")

		activatedAdmins = append(activatedAdmins, a.Assignee.ID)
	}

	s.Assert().ElementsMatch([]string{"admin-1", "admin-2"}, activatedAdmins,
		"Each admin receiving a task should be announced by name")

	var logs []approval.ActionLog
	s.Require().NoError(
		s.db.NewSelect().
			Model(&logs).
			Where(func(cb orm.ConditionBuilder) {
				cb.Equals("instance_id", task.InstanceID).
					Equals("action", approval.ActionTransfer)
			}).
			Scan(s.ctx),
		"Should load transfer action logs after timeout transfer",
	)
	s.Require().Len(logs, 2, "Should record one transfer action log per created admin task")

	transferTargets := make([]string, 0, 2)
	for i := range logs {
		s.Require().NotNil(logs[i].TransferToID, "Transfer action log should record transfer target")
		transferTargets = append(transferTargets, *logs[i].TransferToID)
	}

	s.Assert().ElementsMatch([]string{"admin-1", "admin-2"}, transferTargets, "Transfer action logs should match all admin transfer targets")
}

func (s *ScannerTestSuite) TestTransferAdminTimeoutShouldStartDeadlineForNewAdminTasks() {
	_, task := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionTransferAdmin, approval.TaskPending)

	_, err := s.db.NewUpdate().
		Model((*approval.FlowNode)(nil)).
		Set("admin_user_ids", []string{"admin-deadline"}).
		Set("timeout_hours", 4).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(task.NodeID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should configure node admin users and timeout hours for transfer deadline test")

	s.scanner.ScanTimeouts(s.ctx)

	var adminTasks []approval.Task
	s.Require().NoError(
		s.db.NewSelect().
			Model(&adminTasks).
			Where(func(cb orm.ConditionBuilder) {
				cb.Equals("instance_id", task.InstanceID).
					Equals("assignee_id", "admin-deadline").
					Equals("status", approval.TaskPending)
			}).
			Scan(s.ctx),
		"Should query admin pending tasks created by timeout transfer",
	)
	s.Require().Len(adminTasks, 1, "Timeout transfer should create one pending admin task")
	s.Require().NotNil(adminTasks[0].Deadline, "Transferred pending admin task should start timeout deadline")
	// Timezone-agnostic: CreatedAt and Deadline come from the same row via the same driver
	// Scan path, so any timezone drift cancels out. TimeoutHours=4, so the admin task's
	// deadline must sit at least 3h past CreatedAt.
	s.Assert().True(
		adminTasks[0].Deadline.Unwrap().After(adminTasks[0].CreatedAt.AddHours(3).Unwrap()),
		"Transferred pending admin task deadline should be computed from transfer time",
	)
}

// TestTransferAdminKeepsTheSeat pins that an administrator answers for the
// approver who did not act: their approval counts for that seat's groups under
// the node's group quorum, not for their own.
func (s *ScannerTestSuite) TestTransferAdminKeepsTheSeat() {
	_, task := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionTransferAdmin, approval.TaskPending)
	task.AssigneeRuleIDs = []string{"rule-1"}
	task.ApproverGroups = []approval.ApproverGroup{{Key: "surgery", Name: "Surgery"}}
	_, err := s.db.NewUpdate().Model(task).Select("assignee_rule_ids", "approver_groups").WherePK().Exec(s.ctx)
	s.Require().NoError(err, "Should seed the seat's groups")

	_, err = s.db.NewUpdate().
		Model((*approval.FlowNode)(nil)).
		Set("admin_user_ids", []string{"admin-seat"}).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(task.NodeID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should configure the node administrator")

	s.scanner.ScanTimeouts(s.ctx)

	var replacements []approval.Task
	s.Require().NoError(s.db.NewSelect().Model(&replacements).Where(func(cb orm.ConditionBuilder) {
		cb.Equals("instance_id", task.InstanceID).NotEquals("id", task.ID)
	}).Scan(s.ctx), "Should load the administrators' tasks")
	s.Require().NotEmpty(replacements, "The timeout should hand the task to the administrators")

	for _, replacement := range replacements {
		s.Equal(task.AssigneeRuleIDs, replacement.AssigneeRuleIDs, "The seat should keep its assignee rules")
		s.Equal(task.ApproverGroups, replacement.ApproverGroups, "The seat should keep its groups")
	}
}

func (s *ScannerTestSuite) TestScanTimeoutsShouldLockInstanceBeforeTask() {
	if isSQLite(s.ctx, s.db) {
		s.T().Skip("SQLite does not support row-level FOR UPDATE lock semantics required by this test")
	}

	instance, task := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionNotify, approval.TaskPending)

	taskLocked := make(chan struct{})
	releaseTask := make(chan struct{})
	lockDone := make(chan error, 1)

	go func() {
		lockDone <- s.db.RunInTx(s.ctx, func(ctx context.Context, tx orm.DB) error {
			lockedTask := approval.Task{
				ID: task.ID,
			}
			if err := tx.NewSelect().
				Model(&lockedTask).
				WherePK().
				ForUpdate().
				Scan(ctx); err != nil {
				return err
			}

			close(taskLocked)
			<-releaseTask

			return nil
		})
	}()

	<-taskLocked

	scanDone := make(chan struct{})
	go func() {
		s.scanner.ScanTimeouts(s.ctx)
		close(scanDone)
	}()

	instanceLockBlocked := false
	for range 20 {
		lockCtx, cancel := context.WithTimeout(s.ctx, 120*time.Millisecond)
		err := s.db.RunInTx(lockCtx, func(ctx context.Context, tx orm.DB) error {
			lockedInstance := approval.Instance{
				ID: instance.ID,
			}

			return tx.NewSelect().
				Model(&lockedInstance).
				WherePK().
				ForUpdate().
				Scan(ctx)
		})

		cancel()

		if err != nil {
			errText := strings.ToLower(err.Error())
			isLockWaitTimeout := errors.Is(err, context.DeadlineExceeded) ||
				strings.Contains(errText, "deadline") ||
				strings.Contains(errText, "timeout")
			s.Require().True(
				isLockWaitTimeout,
				"Lock probe should only fail due to lock wait timeout, got: %v",
				err,
			)

			instanceLockBlocked = true

			break
		}

		time.Sleep(30 * time.Millisecond)
	}

	s.Assert().True(
		instanceLockBlocked,
		"Timeout scanner should lock instance before waiting task lock to maintain global lock order",
	)

	close(releaseTask)

	s.Require().NoError(<-lockDone, "Task lock transaction should complete without error")

	select {
	case <-scanDone:
	case <-time.After(5 * time.Second):
		s.FailNow("Timeout scanner should complete after task lock is released")
	}
}

func (s *ScannerTestSuite) TestScanPreWarningsShouldSendWarningForPendingTasks() {
	_, task := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionNotify, approval.TaskPending)

	_, err := s.db.NewUpdate().
		Model((*approval.FlowNode)(nil)).
		Set("timeout_notify_before_hours", 2).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(task.NodeID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should configure node pre-warning window")

	// Use a clearly expired deadline to avoid DB/session timezone differences in date arithmetic.
	deadline := timex.Now().AddHours(-24)
	_, err = s.db.NewUpdate().
		Model((*approval.Task)(nil)).
		Set("deadline", deadline).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(task.ID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should configure pending task deadline for pre-warning range")

	s.scanner.ScanPreWarnings(s.ctx)

	var updatedTask approval.Task

	updatedTask.ID = task.ID
	s.Require().NoError(
		s.db.NewSelect().Model(&updatedTask).WherePK().Scan(s.ctx),
		"Should load task after pre-warning scan",
	)
	s.Assert().True(updatedTask.IsPreWarningSent, "Pending task should be marked as pre-warning sent")

	s.Assert().Len(
		s.bus.CapturedByType("approval.task.deadline_warning"),
		1,
		"Pending task in warning window should emit one warning event",
	)
}

func (s *ScannerTestSuite) TestScanTimeoutsShouldIgnoreWaitingTasks() {
	_, task := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionAutoReject, approval.TaskWaiting)

	s.scanner.ScanTimeouts(s.ctx)

	var updatedTask approval.Task

	updatedTask.ID = task.ID
	s.Require().NoError(
		s.db.NewSelect().Model(&updatedTask).WherePK().Scan(s.ctx),
		"Should load task after timeout scan",
	)
	s.Assert().Equal(approval.TaskWaiting, updatedTask.Status, "Waiting task should not be auto-processed by timeout scanner")
	s.Assert().False(updatedTask.IsTimeout, "Waiting task should not be marked as timeout")

	s.Assert().Empty(
		s.bus.Captured(),
		"Ignoring waiting task should not publish timeout events",
	)
}

func (s *ScannerTestSuite) TestScanPreWarningsShouldBeIdempotent() {
	_, task := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionNotify, approval.TaskPending)

	_, err := s.db.NewUpdate().
		Model((*approval.FlowNode)(nil)).
		Set("timeout_notify_before_hours", 2).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(task.NodeID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should configure node pre-warning window")

	deadline := timex.Now().AddHours(-24)
	_, err = s.db.NewUpdate().
		Model((*approval.Task)(nil)).
		Set("deadline", deadline).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(task.ID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should configure task deadline for pre-warning range")

	s.scanner.ScanPreWarnings(s.ctx)
	s.scanner.ScanPreWarnings(s.ctx)

	s.Assert().Len(
		s.bus.CapturedByType("approval.task.deadline_warning"),
		1,
		"Idempotent pre-warning should emit only one event across two scans",
	)
}

func (s *ScannerTestSuite) TestScanPreWarningsShouldIgnoreWaitingTasks() {
	_, task := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionNotify, approval.TaskWaiting)

	_, err := s.db.NewUpdate().
		Model((*approval.FlowNode)(nil)).
		Set("timeout_notify_before_hours", 2).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(task.NodeID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should configure node pre-warning window")

	deadline := timex.Now().AddHours(1)
	_, err = s.db.NewUpdate().
		Model((*approval.Task)(nil)).
		Set("deadline", deadline).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(task.ID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should configure waiting task deadline for pre-warning range")

	s.scanner.ScanPreWarnings(s.ctx)

	var updatedTask approval.Task

	updatedTask.ID = task.ID
	s.Require().NoError(
		s.db.NewSelect().Model(&updatedTask).WherePK().Scan(s.ctx),
		"Should load task after pre-warning scan",
	)
	s.Assert().False(updatedTask.IsPreWarningSent, "Waiting task should not be marked as pre-warning sent")

	s.Assert().Empty(
		s.bus.CapturedByType("approval.task.deadline_warning"),
		"Ignoring waiting task should not emit warning events",
	)
}

func (s *ScannerTestSuite) makeNodeParallel(nodeID string) {
	_, err := s.db.NewUpdate().
		Model((*approval.FlowNode)(nil)).
		Set("approval_method", approval.ApprovalParallel).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(nodeID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should set node approval method to parallel")
}

func (s *ScannerTestSuite) setNodeAdmins(nodeID string, adminIDs ...string) {
	_, err := s.db.NewUpdate().
		Model((*approval.FlowNode)(nil)).
		Set("admin_user_ids", adminIDs).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(nodeID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should set node admin users")
}

func (s *ScannerTestSuite) taskByAssignee(instanceID, assigneeID string) approval.Task {
	var t approval.Task

	// Order by id (a sortable XID) so the lookup is deterministic even if a
	// scenario ever produces more than one task for the assignee.
	s.Require().NoError(
		s.db.NewSelect().Model(&t).
			Where(func(cb orm.ConditionBuilder) {
				cb.Equals("instance_id", instanceID).Equals("assignee_id", assigneeID)
			}).
			OrderBy("id").
			Limit(1).
			Scan(s.ctx),
		"Should load task for assignee "+assigneeID,
	)

	return t
}

// TestTransferAdminTimeoutShouldPreserveBeforeChildParentLink pins the scanner
// half of the transfer fix: auto-transferring a timed-out "before" add-assignee
// child must carry its parent link and sort order onto the admin replacement,
// or the suspended parent could never be reactivated (the parallel deadlock).
func (s *ScannerTestSuite) TestTransferAdminTimeoutShouldPreserveBeforeChildParentLink() {
	// approver-1 stands in as the suspended parent (Waiting, so it is not scanned).
	_, parent := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionTransferAdmin, approval.TaskWaiting)
	s.makeNodeParallel(parent.NodeID)
	s.setNodeAdmins(parent.NodeID, "admin-1")

	before := approval.AddAssigneeBefore
	parentID := parent.ID
	pastDeadline := timex.Now().AddHours(-1)
	child := &approval.Task{
		TenantID:        "default",
		InstanceID:      parent.InstanceID,
		NodeID:          parent.NodeID,
		VisitID:         parent.VisitID,
		AssigneeID:      "before-B",
		SortOrder:       7,
		Status:          approval.TaskPending,
		Deadline:        &pastDeadline,
		ParentTaskID:    &parentID,
		AddAssigneeType: &before,
	}
	_, err := s.db.NewInsert().Model(child).Exec(s.ctx)
	s.Require().NoError(err, "Should insert timed-out before-child")

	s.scanner.ScanTimeouts(s.ctx)

	admin := s.taskByAssignee(parent.InstanceID, "admin-1")
	s.Require().NotNil(admin.ParentTaskID, "Admin replacement must inherit the before-child's parent link")
	s.Assert().Equal(parent.ID, *admin.ParentTaskID, "Admin replacement must point at the same suspended parent")
	s.Require().NotNil(admin.AddAssigneeType, "Admin replacement must inherit the add-assignee type")
	s.Assert().Equal(approval.AddAssigneeBefore, *admin.AddAssigneeType, "Admin replacement must remain a before-child")
	s.Assert().Equal(7, admin.SortOrder, "Admin replacement must inherit the sort order, not reset it to 0")
}

// TestTransferAdminTimeoutShouldRepointAfterChildrenToStandIn pins the
// symmetric scanner case: when the parent of "after" children is auto-
// transferred, those children must be re-pointed onto the admin stand-in so
// they are not orphaned.
func (s *ScannerTestSuite) TestTransferAdminTimeoutShouldRepointAfterChildrenToStandIn() {
	_, parent := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionTransferAdmin, approval.TaskPending)
	s.makeNodeParallel(parent.NodeID)
	s.setNodeAdmins(parent.NodeID, "admin-1")

	after := approval.AddAssigneeAfter
	parentID := parent.ID
	child := &approval.Task{
		TenantID:        "default",
		InstanceID:      parent.InstanceID,
		NodeID:          parent.NodeID,
		VisitID:         parent.VisitID,
		AssigneeID:      "after-B",
		SortOrder:       7,
		Status:          approval.TaskWaiting,
		ParentTaskID:    &parentID,
		AddAssigneeType: &after,
	}
	_, err := s.db.NewInsert().Model(child).Exec(s.ctx)
	s.Require().NoError(err, "Should insert queued after-child")

	s.scanner.ScanTimeouts(s.ctx)

	admin := s.taskByAssignee(parent.InstanceID, "admin-1")

	var reloadedChild approval.Task

	reloadedChild.ID = child.ID
	s.Require().NoError(s.db.NewSelect().Model(&reloadedChild).WherePK().Scan(s.ctx), "Should reload after-child")
	s.Require().NotNil(reloadedChild.ParentTaskID, "After-child must keep a parent link")
	s.Assert().Equal(admin.ID, *reloadedChild.ParentTaskID, "After-child must be re-pointed onto the admin stand-in, not orphaned on the transferred parent")
}

// TestAutoPassTimeoutShouldActivateAfterChildOnParallelNode covers the scanner's
// parallel dependent-activation path: an auto-pass timeout on a parallel node
// must activate the queued after-child via ActivateDependentTasks.
func (s *ScannerTestSuite) TestAutoPassTimeoutShouldActivateAfterChildOnParallelNode() {
	// PassAll so the node stays running after the auto-pass (the parent approves
	// but the now-activated after-child has not), making the activation observable.
	_, parent := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionAutoPass, approval.TaskPending)
	s.makeNodeParallel(parent.NodeID)

	after := approval.AddAssigneeAfter
	parentID := parent.ID
	child := &approval.Task{
		TenantID:        "default",
		InstanceID:      parent.InstanceID,
		NodeID:          parent.NodeID,
		VisitID:         parent.VisitID,
		AssigneeID:      "after-B",
		SortOrder:       7,
		Status:          approval.TaskWaiting,
		ParentTaskID:    &parentID,
		AddAssigneeType: &after,
	}
	_, err := s.db.NewInsert().Model(child).Exec(s.ctx)
	s.Require().NoError(err, "Should insert queued after-child")

	s.scanner.ScanTimeouts(s.ctx)

	var reloadedChild approval.Task

	reloadedChild.ID = child.ID
	s.Require().NoError(s.db.NewSelect().Model(&reloadedChild).WherePK().Scan(s.ctx), "Should reload after-child")
	s.Assert().Equal(approval.TaskPending, reloadedChild.Status,
		"Auto-pass timeout on a parallel node must activate the queued after-child")

	var inst approval.Instance

	inst.ID = parent.InstanceID
	s.Require().NoError(s.db.NewSelect().Model(&inst).WherePK().Scan(s.ctx), "Should reload instance")
	s.Assert().Equal(approval.InstanceRunning, inst.Status, "PassAll node stays running until the activated after-child also acts")
}

// TestTransferAdminTimeoutRepointsAfterChildToFirstOfMultipleAdmins covers the
// multi-admin re-point branch: when a parent of an "after" child times out and is
// transferred to several admins, the after-child is re-pointed onto the FIRST
// admin stand-in (not orphaned on the transferred parent).
func (s *ScannerTestSuite) TestTransferAdminTimeoutRepointsAfterChildToFirstOfMultipleAdmins() {
	_, parent := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionTransferAdmin, approval.TaskPending)
	s.makeNodeParallel(parent.NodeID)
	s.setNodeAdmins(parent.NodeID, "admin-1", "admin-2")

	after := approval.AddAssigneeAfter
	parentID := parent.ID
	child := &approval.Task{
		TenantID:        "default",
		InstanceID:      parent.InstanceID,
		NodeID:          parent.NodeID,
		VisitID:         parent.VisitID,
		AssigneeID:      "after-B",
		SortOrder:       7,
		Status:          approval.TaskWaiting,
		ParentTaskID:    &parentID,
		AddAssigneeType: &after,
	}
	_, err := s.db.NewInsert().Model(child).Exec(s.ctx)
	s.Require().NoError(err, "Should insert queued after-child")

	s.scanner.ScanTimeouts(s.ctx)

	// Both admins get a distinct replacement; the after-child re-points onto the
	// first one created (admin-1, first in AdminUserIDs order).
	firstAdmin := s.taskByAssignee(parent.InstanceID, "admin-1")
	secondAdmin := s.taskByAssignee(parent.InstanceID, "admin-2")
	s.Require().NotEqual(firstAdmin.ID, secondAdmin.ID, "Both admins should get a distinct replacement task")

	var reloadedChild approval.Task

	reloadedChild.ID = child.ID
	s.Require().NoError(s.db.NewSelect().Model(&reloadedChild).WherePK().Scan(s.ctx), "Should reload after-child")
	s.Require().NotNil(reloadedChild.ParentTaskID, "After-child must not be orphaned")
	s.Assert().Equal(firstAdmin.ID, *reloadedChild.ParentTaskID, "After-child must re-point onto the first admin stand-in")
}

// TestTimeoutProcessingShouldClearTheQuietSQLLogMarkForHostCallbacks pins that
// the scanner's noise-reduction mark covers only its own polling query.
// Processing a timed-out task reaches host extension points — here the
// UserInfoResolver, further down the same call chain the assignee service and
// the instance lifecycle hooks — whose queries the application expects to see
// at their normal log level.
func (s *ScannerTestSuite) TestTimeoutProcessingShouldClearTheQuietSQLLogMarkForHostCallbacks() {
	_, task := s.createTimeoutScenarioWithTaskStatus(approval.TimeoutActionTransferAdmin, approval.TaskPending)
	s.setNodeAdmins(task.NodeID, "admin-1")

	resolver := new(QuietMarkRecordingUserResolver)
	scanner := timeout.NewScanner(s.db, s.bus, s.taskSvc, s.nodeSvc, resolver, s.cfg, nil)

	// A marked caller must not be able to smuggle the mark into host code
	// either, so the scan starts from an already-quiet context.
	scanner.ScanTimeouts(orm.WithQuietSQLLog(s.ctx))

	s.Require().Equal([]bool{false}, resolver.quietMarks,
		"The host user resolver must run without the quiet SQL-log mark")
}
