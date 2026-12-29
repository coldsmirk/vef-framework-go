package command_test

import (
	"context"
	"strings"

	"github.com/stretchr/testify/suite"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/binding"
	"github.com/coldsmirk/vef-framework-go/internal/approval/command"
	"github.com/coldsmirk/vef-framework-go/internal/approval/query"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/internal/eventtest"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/security"
	"github.com/coldsmirk/vef-framework-go/timex"
)

func init() {
	registry.Add(func(env *testx.DBEnv) suite.TestingSuite {
		return &GroupQuorumTestSuite{ctx: env.Ctx, db: env.DB}
	})
}

// DepartmentUserResolver knows a user's department from their ID: "surgery-1"
// works in surgery, and an ID without a dash in none.
type DepartmentUserResolver struct{}

func (DepartmentUserResolver) ResolveUsers(_ context.Context, userIDs []string) (map[string]approval.UserInfo, error) {
	infos := make(map[string]approval.UserInfo, len(userIDs))
	for _, id := range userIDs {
		info := approval.UserInfo{ID: id, Name: "Name " + id}
		if department, _, ok := strings.Cut(id, "-"); ok {
			info.DepartmentID = new(department)
			info.DepartmentName = new("Dept " + department)
		}

		infos[id] = info
	}

	return infos, nil
}

// GroupQuorumTestSuite drives a group quorum end to end: who may complete a
// node, what happens to a node its approvers cannot complete, and how every way
// of changing the approvers keeps the quorum within reach.
type GroupQuorumTestSuite struct {
	suite.Suite

	ctx       context.Context
	db        orm.DB
	handovers scopedHandovers

	start    cqrs.Handler[command.StartInstanceCmd, *approval.Instance]
	approve  cqrs.Handler[command.ApproveTaskCmd, cqrs.Unit]
	reject   cqrs.Handler[command.RejectTaskCmd, cqrs.Unit]
	transfer cqrs.Handler[command.TransferTaskCmd, cqrs.Unit]
	reassign cqrs.Handler[command.ReassignTaskCmd, cqrs.Unit]
	add      cqrs.Handler[command.AddAssigneeCmd, cqrs.Unit]
	remove   cqrs.Handler[command.RemoveAssigneeCmd, cqrs.Unit]
	handover cqrs.Handler[command.ApplyHandoversCmd, *approval.HandoverReport]
}

// quorumFlowDef builds start → approval → end, one assignee rule per approver
// list, with configure completing the approval node.
func quorumFlowDef(configure func(*approval.ApprovalNodeData), rules ...[]string) approval.FlowDefinition {
	data := approval.ApprovalNodeData{Name: "Expert review", ApprovalMethod: approval.ApprovalParallel}
	for i, ids := range rules {
		data.Assignees = append(data.Assignees, approval.AssigneeDefinition{Kind: approval.AssigneeUser, IDs: ids, SortOrder: i + 1})
	}

	configure(&data)

	return approval.FlowDefinition{
		Nodes: []approval.NodeDefinition{
			{ID: "start-1", Kind: approval.NodeStart, Data: mustMarshal(approval.StartNodeData{Name: "Start"})},
			{ID: "approval-1", Kind: approval.NodeApproval, Data: mustMarshal(data)},
			{ID: "end-1", Kind: approval.NodeEnd, Data: mustMarshal(approval.EndNodeData{Name: "End"})},
		},
		Edges: []approval.EdgeDefinition{
			{ID: "edge-1", Source: "start-1", Target: "approval-1"},
			{ID: "edge-2", Source: "approval-1", Target: "end-1"},
		},
	}
}

// twoDepartments asks for two approvals from two different departments.
func twoDepartments(data *approval.ApprovalNodeData) {
	data.PassRule = approval.PassFixedCount
	data.PassCount = 2
	data.GroupQuorum = &approval.GroupQuorum{GroupBy: approval.GroupingDepartment, GroupRule: approval.GroupRuleFixedCount, GroupCount: 2}
}

// everyDepartment asks for an approval from every department taking part.
func everyDepartment(data *approval.ApprovalNodeData) {
	data.PassRule = approval.PassAny
	data.GroupQuorum = &approval.GroupQuorum{GroupBy: approval.GroupingDepartment, GroupRule: approval.GroupRuleAll}
}

func (s *GroupQuorumTestSuite) SetupSuite() {
	s.handovers = scopedHandovers{}
	users := DepartmentUserResolver{}
	eng := buildTestEngineWithUsers(s.db, nil, users)
	taskSvc, nodeSvc, validSvc := buildTestServices(eng)
	bus := eventtest.NewFakeBus()

	s.start = wrapWithBusAndDB(s.db, bus, command.NewStartInstanceHandler(
		s.db, eng, &MockInstanceNoGenerator{}, validSvc, nil,
		binding.NewProjector(binding.NewIdentityResolver(), binding.NewWriter(), nil), nil,
	))
	s.approve = wrapWithBusAndDB(s.db, bus, command.NewApproveTaskHandler(s.db, taskSvc, nodeSvc, validSvc, nil))
	s.reject = wrapWithBusAndDB(s.db, bus, command.NewRejectTaskHandler(s.db, taskSvc, nodeSvc, validSvc, nil))
	s.transfer = wrapWithBusAndDB(s.db, bus, command.NewTransferTaskHandler(s.db, taskSvc, validSvc, users, nil, nil))
	s.reassign = wrapWithBusAndDB(s.db, bus, command.NewReassignTaskHandler(s.db, taskSvc, users, nil))
	s.add = wrapWithBusAndDB(s.db, bus, command.NewAddAssigneeHandler(s.db, taskSvc, users, nil))
	s.remove = wrapWithBusAndDB(s.db, bus, command.NewRemoveAssigneeHandler(s.db, taskSvc, nodeSvc, eng))
	s.handover = wrapWithBusAndDB(s.db, bus, command.NewApplyHandoversHandler(s.db, s.handovers, users, nodeSvc, bus))
}

func (s *GroupQuorumTestSuite) TearDownTest() {
	cleanAllApprovalData(s.ctx, s.db)
	clear(s.handovers)
}

// open deploys the design and starts an instance of it.
func (s *GroupQuorumTestSuite) open(configure func(*approval.ApprovalNodeData), rules ...[]string) *approval.Instance {
	deployAndPublishFlow(s.T(), s.ctx, s.db, "quorum", quorumFlowDef(configure, rules...))

	instance, err := s.start.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:  "quorum-flow",
		Applicant: approval.UserInfo{ID: "applicant", Name: "Applicant"},
		FormData:  map[string]any{},
		Caller:    approval.SystemCaller,
	})
	s.Require().NoError(err, "Instance should start")

	return instance
}

func (s *GroupQuorumTestSuite) requireStatus(instance *approval.Instance, expected approval.InstanceStatus, reason string) {
	fresh := approval.Instance{ID: instance.ID}
	s.Require().NoError(s.db.NewSelect().Model(&fresh).WherePK().Scan(s.ctx), "Instance should reload")
	s.Require().Equal(expected, fresh.Status, reason)
}

// activeTask returns the assignee's undecided task.
func (s *GroupQuorumTestSuite) activeTask(instance *approval.Instance, assigneeID string) *approval.Task {
	var task approval.Task
	s.Require().NoError(s.db.NewSelect().Model(&task).Where(func(cb orm.ConditionBuilder) {
		cb.Equals("instance_id", instance.ID).
			Equals("assignee_id", assigneeID).
			In("status", []approval.TaskStatus{approval.TaskPending, approval.TaskWaiting})
	}).Scan(s.ctx), "%s should hold an undecided task", assigneeID)

	return &task
}

func (*GroupQuorumTestSuite) groupKeys(task *approval.Task) []string {
	keys := make([]string, len(task.ApproverGroups))
	for i, group := range task.ApproverGroups {
		keys[i] = group.Key
	}

	return keys
}

func person(id string) approval.UserInfo { return approval.UserInfo{ID: id, Name: id} }

func (s *GroupQuorumTestSuite) approveAs(instance *approval.Instance, ids ...string) {
	for _, id := range ids {
		_, err := s.approve.Handle(s.ctx, command.ApproveTaskCmd{TaskID: s.activeTask(instance, id).ID, Operator: person(id), Caller: approval.SystemCaller})
		s.Require().NoError(err, "%s should approve", id)
	}
}

func (s *GroupQuorumTestSuite) rejectAs(instance *approval.Instance, ids ...string) {
	for _, id := range ids {
		_, err := s.reject.Handle(s.ctx, command.RejectTaskCmd{TaskID: s.activeTask(instance, id).ID, Operator: person(id), Caller: approval.SystemCaller})
		s.Require().NoError(err, "%s should reject", id)
	}
}

func (s *GroupQuorumTestSuite) TestTwoOfDifferentDepartments() {
	panel := []string{"surgery-1", "surgery-2", "medicine-1", "medicine-2"}

	s.Run("PassesAcrossDepartments", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(twoDepartments, panel)
		task := s.activeTask(instance, "surgery-1")
		s.Require().Equal([]approval.ApproverGroup{{Key: "surgery", Name: "Dept surgery"}}, task.ApproverGroups, "The department should be recorded on the task")
		s.Require().Len(task.AssigneeRuleIDs, 1, "The task should name the rule it came from")

		s.approveAs(instance, "surgery-1", "surgery-2")
		s.requireStatus(instance, approval.InstanceRunning, "Two approvals from one department should not be enough")

		s.approveAs(instance, "medicine-2")
		s.requireStatus(instance, approval.InstanceApproved, "An approval from a second department should pass the node")
	})

	s.Run("RejectsOnceADepartmentIsLost", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(twoDepartments, panel)
		s.rejectAs(instance, "medicine-1")
		s.requireStatus(instance, approval.InstanceRunning, "The other colleague can still approve")

		s.rejectAs(instance, "medicine-2")
		s.requireStatus(instance, approval.InstanceRejected, "Surgery alone cannot meet the quorum any more")
	})
}

func (s *GroupQuorumTestSuite) TestEveryRuleMustAgree() {
	// Holding a seat under both rules satisfies both, whichever is listed first.
	instance := s.open(func(data *approval.ApprovalNodeData) {
		data.PassRule = approval.PassAny
		data.GroupQuorum = &approval.GroupQuorum{GroupBy: approval.GroupingAssigneeRule, GroupRule: approval.GroupRuleAll}
	}, []string{"director", "expert"}, []string{"director"})

	s.Require().Len(s.activeTask(instance, "director").ApproverGroups, 2, "The director should count for both rules")

	s.approveAs(instance, "expert")
	s.requireStatus(instance, approval.InstanceRunning, "The second rule has not agreed yet")

	s.approveAs(instance, "director")
	s.requireStatus(instance, approval.InstanceApproved, "Both rules agreed")
}

func (s *GroupQuorumTestSuite) TestUnreachableAtEntry() {
	oneDepartment := []string{"surgery-1", "surgery-2", "nobody"}

	reason := func(instance *approval.Instance) string {
		var log approval.ActionLog
		s.Require().NoError(s.db.NewSelect().Model(&log).Where(func(cb orm.ConditionBuilder) {
			cb.Equals("instance_id", instance.ID).Equals("action", approval.ActionExecute)
		}).Scan(s.ctx), "The decision should be on record")

		return *log.Opinion
	}

	s.Run("RejectsByDefault", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(twoDepartments, oneDepartment)
		s.requireStatus(instance, approval.InstanceRejected, "One department cannot meet a quorum of two")
		s.Require().Contains(reason(instance), "来源要求", "The record should say why")
	})

	s.Run("StandInDecidesAlone", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(func(data *approval.ApprovalNodeData) {
			twoDepartments(data)
			data.EmptyAssigneeAction = approval.EmptyAssigneeTransferAdmin
			data.AdminUserIDs = []string{"office-1"}
		}, oneDepartment)
		s.requireStatus(instance, approval.InstanceRunning, "The administrator should be asked")
		s.Require().Contains(reason(instance), "来源要求", "The record should say why the administrator was")

		s.approveAs(instance, "office-1")
		s.requireStatus(instance, approval.InstanceApproved, "The administrator decides in place of the departments")
	})

	s.Run("ApplicantSeatAloneDoesNotPass", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(func(data *approval.ApprovalNodeData) {
			twoDepartments(data)
			data.SameApplicantAction = approval.SameApplicantAutoPass
		}, []string{"applicant"})
		s.requireStatus(instance, approval.InstanceRejected, "The same-applicant policy should not pass a node over its quorum")
	})

	s.Run("RuleWithoutAnyone", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(func(data *approval.ApprovalNodeData) {
			data.SameApplicantAction = approval.SameApplicantExclude
			data.GroupQuorum = &approval.GroupQuorum{GroupBy: approval.GroupingAssigneeRule, GroupRule: approval.GroupRuleAll}
		}, []string{"expert"}, []string{"applicant"})
		s.requireStatus(instance, approval.InstanceRejected, "A rule left with nobody can never agree")
	})
}

func (s *GroupQuorumTestSuite) TestDelegationCountsForTheDelegator() {
	now := timex.Now()
	delegation := &approval.Delegation{DelegatorID: "medicine-1", DelegateeID: "surgery-9", StartsAt: now.AddHours(-1), EndsAt: now.AddHours(1), IsActive: true}
	_, err := s.db.NewInsert().Model(delegation).Exec(s.ctx)
	s.Require().NoError(err, "Should seed the delegation")

	defer func() {
		_, err := s.db.NewDelete().Model(delegation).WherePK().Exec(s.ctx)
		s.Require().NoError(err, "Should clean the delegation")
	}()

	instance := s.open(twoDepartments, []string{"surgery-1", "medicine-1"})
	s.Require().Equal([]string{"medicine"}, s.groupKeys(s.activeTask(instance, "surgery-9")), "The delegate should vote for the delegator's department")

	s.approveAs(instance, "surgery-1", "surgery-9")
	s.requireStatus(instance, approval.InstanceApproved, "Both departments agreed")
}

func (s *GroupQuorumTestSuite) TestChangingApprovers() {
	transferTo := func(instance *approval.Instance, from, to string) error {
		_, err := s.transfer.Handle(s.ctx, command.TransferTaskCmd{TaskID: s.activeTask(instance, from).ID, TransferToID: to, Operator: person(from), Caller: approval.SystemCaller})

		return err
	}

	s.Run("Transfer", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(twoDepartments, []string{"surgery-1", "medicine-1"})
		s.Require().ErrorIs(transferTo(instance, "medicine-1", "surgery-2"), approval.ErrGroupQuorumUnreachable, "Handing the only other department's seat to surgery should be refused")

		s.Require().NoError(transferTo(instance, "medicine-1", "radiology-1"), "Handing it to a third department should be allowed")
		s.Require().Equal([]string{"radiology"}, s.groupKeys(s.activeTask(instance, "radiology-1")), "The new approver should count for their own department")

		s.approveAs(instance, "surgery-1", "radiology-1")
		s.requireStatus(instance, approval.InstanceApproved, "Two departments agreed")
	})

	s.Run("Reassign", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(twoDepartments, []string{"surgery-1", "medicine-1"})
		reassign := func(to string) error {
			_, err := s.reassign.Handle(
				s.ctx,
				command.ReassignTaskCmd{TaskID: s.activeTask(instance, "medicine-1").ID, NewAssigneeID: to, Operator: person("admin"), Caller: approval.SystemCaller},
			)

			return err
		}

		s.Require().ErrorIs(reassign("surgery-2"), approval.ErrGroupQuorumUnreachable, "Reassigning into the same department should be refused")
		s.Require().NoError(reassign("radiology-1"), "Reassigning to a third department should be allowed")

		task := s.activeTask(instance, "radiology-1")
		s.Require().Equal([]string{"radiology"}, s.groupKeys(task), "The new approver should count for their own department")
		s.Require().Equal("Name radiology-1", task.AssigneeName, "The task should name its new owner")
	})

	s.Run("Remove", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(twoDepartments, []string{"surgery-1", "surgery-2", "medicine-1"})
		remove := func(id string) error {
			_, err := s.remove.Handle(s.ctx, command.RemoveAssigneeCmd{TaskID: s.activeTask(instance, id).ID, Operator: person("surgery-1"), Caller: approval.SystemCaller})

			return err
		}

		s.Require().ErrorIs(remove("medicine-1"), approval.ErrGroupQuorumUnreachable, "Removing the only seat of a needed department should be refused")
		s.Require().NoError(remove("surgery-2"), "Removing one of two seats of a department should be allowed")
		s.requireStatus(instance, approval.InstanceRunning, "The node should stay open")
	})

	s.Run("Add", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(everyDepartment, []string{"surgery-1", "medicine-1"})
		_, err := s.add.Handle(s.ctx, command.AddAssigneeCmd{
			TaskID: s.activeTask(instance, "surgery-1").ID, UserIDs: []string{"radiology-1"}, AddType: approval.AddAssigneeParallel,
			Operator: person("surgery-1"), Caller: approval.SystemCaller,
		})
		s.Require().NoError(err, "Should add an approver")

		s.approveAs(instance, "surgery-1", "medicine-1")
		s.requireStatus(instance, approval.InstanceRunning, "The department that joined must agree too")

		s.approveAs(instance, "radiology-1")
		s.requireStatus(instance, approval.InstanceApproved, "Every department agreed")
	})

	s.Run("AddOutOfReach", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(func(data *approval.ApprovalNodeData) {
			everyDepartment(data)
			data.GroupQuorum.MinPerGroup = 2
		}, []string{"surgery-1", "surgery-2"})
		_, err := s.add.Handle(s.ctx, command.AddAssigneeCmd{
			TaskID: s.activeTask(instance, "surgery-1").ID, UserIDs: []string{"radiology-1"}, AddType: approval.AddAssigneeParallel,
			Operator: person("surgery-1"), Caller: approval.SystemCaller,
		})
		s.Require().ErrorIs(err, approval.ErrGroupQuorumUnreachable, "One person cannot represent a department that needs two")
	})
}

func (s *GroupQuorumTestSuite) TestHandover() {
	apply := func(from, to string) *approval.HandoverReport {
		s.handovers[from] = approval.Handover{Reason: "Changed role", Successor: new(person(to))}

		report, err := s.handover.Handle(s.ctx, command.ApplyHandoversCmd{UserIDs: []string{from}, Operator: person("hr"), Caller: approval.SystemCaller})
		s.Require().NoError(err, "Should apply the handover")

		return report
	}

	s.Run("SeatKeepsItsDepartment", func() {
		defer cleanAllApprovalData(s.ctx, s.db)
		defer clear(s.handovers)

		instance := s.open(twoDepartments, []string{"surgery-1", "medicine-1"})
		s.Require().Len(apply("medicine-1", "surgery-9").Transferred, 1, "The seat should move")
		s.Require().Equal([]string{"medicine"}, s.groupKeys(s.activeTask(instance, "surgery-9")), "The successor should vote for the seat's department")
	})

	s.Run("MergedSeatCountsForBoth", func() {
		defer cleanAllApprovalData(s.ctx, s.db)
		defer clear(s.handovers)

		instance := s.open(twoDepartments, []string{"surgery-1", "medicine-1"})
		s.Require().Len(apply("medicine-1", "surgery-1").Transferred, 1, "The seat should merge into the one the successor holds")
		s.Require().Equal([]string{"surgery", "medicine"}, s.groupKeys(s.activeTask(instance, "surgery-1")), "The remaining seat should count for both departments")
		s.requireStatus(instance, approval.InstanceRunning, "A handover should not decide the node")

		s.approveAs(instance, "surgery-1")
		s.requireStatus(instance, approval.InstanceApproved, "The successor speaks for both departments")
	})

	s.Run("MergeOutOfReachIsReported", func() {
		defer cleanAllApprovalData(s.ctx, s.db)
		defer clear(s.handovers)

		instance := s.open(func(data *approval.ApprovalNodeData) {
			data.GroupQuorum = &approval.GroupQuorum{GroupBy: approval.GroupingDepartment, GroupRule: approval.GroupRuleFixedCount, GroupCount: 1, MinPerGroup: 2}
		}, []string{"surgery-1", "surgery-2"})
		report := apply("surgery-2", "surgery-1")
		s.Require().Empty(report.Transferred, "Two seats that must both approve cannot become one")
		s.Require().Len(report.Unassigned, 1, "The seat left behind should be reported")
		s.requireStatus(instance, approval.InstanceRunning, "A change of staff should not reject the instance")
		s.activeTask(instance, "surgery-2")
	})
}

func (s *GroupQuorumTestSuite) TestDetailReportsProgress() {
	instance := s.open(twoDepartments, []string{"surgery-1", "medicine-1"})
	s.approveAs(instance, "surgery-1")

	detail, err := query.NewGetInstanceProgressHandler(s.db, nil, mustGroupingComposite()).
		Handle(s.ctx, query.GetInstanceProgressQuery{InstanceID: instance.ID, Principal: security.NewUser("medicine-1", "medicine-1"), Caller: approval.SystemCaller})
	s.Require().NoError(err, "Should load the progress")

	entry := detail.Timeline[len(detail.Timeline)-1]
	s.Require().NotNil(entry.GroupQuorum, "The timeline should report the quorum")
	s.Require().NotEmpty(entry.GroupQuorum.GroupByLabel, "The grouping should carry a label")
	s.Require().Equal([]approval.ApproverGroupProgress{
		{Key: "surgery", Name: "Dept surgery", ApprovedCount: 1, IsMet: true},
		{Key: "medicine", Name: "Dept medicine", PendingCount: 1},
	}, entry.GroupQuorum.Groups, "Each department should report its own progress")

	for _, participant := range entry.Participants {
		s.Require().Len(participant.Groups, 1, "Each participant should name the group they count for")
	}

	for _, node := range detail.FlowGraph.Nodes {
		if node.Kind == approval.NodeApproval {
			s.Require().Equal(entry.GroupQuorum, node.Data.GroupQuorum, "The flow graph should agree with the timeline")
		}
	}
}
