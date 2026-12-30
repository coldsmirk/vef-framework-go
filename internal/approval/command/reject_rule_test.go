package command_test

import (
	"github.com/stretchr/testify/suite"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/command"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/internal/eventtest"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/orm"
)

func init() {
	registry.Add(func(env *testx.DBEnv) suite.TestingSuite {
		return &RejectRuleTestSuite{ctx: env.Ctx, db: env.DB}
	})
}

// RejectRuleTestSuite drives the reject rule end to end: what one rejection
// does to a node under each pass rule, and to the approvers still undecided.
type RejectRuleTestSuite struct {
	ApprovalPanelSuite

	add cqrs.Handler[command.AddAssigneeCmd, cqrs.Unit]
}

// firstDecision lets whoever decides first decide the node.
func firstDecision(data *approval.ApprovalNodeData) {
	data.PassRule = approval.PassAny
	data.RejectRule = approval.RejectAny
}

func (s *RejectRuleTestSuite) SetupSuite() {
	users := DepartmentUserResolver{}
	eng := buildTestEngineWithUsers(s.db, nil, users)
	taskSvc, nodeSvc, validSvc := buildTestServices(eng)
	bus := eventtest.NewFakeBus()

	s.setupPanel(eng, taskSvc, nodeSvc, validSvc, bus)
	s.add = wrapWithBusAndDB(s.db, bus, command.NewAddAssigneeHandler(s.db, taskSvc, users, nil))
}

func (s *RejectRuleTestSuite) TearDownTest() {
	cleanAllApprovalData(s.ctx, s.db)
}

func (s *RejectRuleTestSuite) TestFirstDecisionDecides() {
	panel := []string{"surgery-1", "surgery-2", "medicine-1"}

	s.Run("Approval", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(firstDecision, panel)
		s.approveAs(instance, "surgery-2")
		s.requireStatus(instance, approval.InstanceApproved, "The first approval should pass the node")
	})

	s.Run("Rejection", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(firstDecision, panel)
		late := s.activeTask(instance, "surgery-1")

		s.rejectAs(instance, "surgery-2")
		s.requireStatus(instance, approval.InstanceRejected, "The first rejection should fail the node")

		s.Require().NoError(s.db.NewSelect().Model(late).WherePK().Scan(s.ctx), "The other task should reload")
		s.Require().Equal(approval.TaskCanceled, late.Status, "The others should have nothing left to decide")

		_, err := s.approve.Handle(s.ctx, command.ApproveTaskCmd{TaskID: late.ID, Operator: person("surgery-1"), Caller: approval.SystemCaller})
		s.Require().ErrorIs(err, approval.ErrInstanceCompleted, "A decision arriving after the first should be refused")
		s.requireStatus(instance, approval.InstanceRejected, "The first decision should stand")
	})

	s.Run("AddedApprover", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(firstDecision, panel)
		_, err := s.add.Handle(s.ctx, command.AddAssigneeCmd{
			TaskID: s.activeTask(instance, "surgery-1").ID, UserIDs: []string{"radiology-1"}, AddType: approval.AddAssigneeParallel,
			Operator: person("surgery-1"), Caller: approval.SystemCaller,
		})
		s.Require().NoError(err, "Should add an approver")

		s.rejectAs(instance, "radiology-1")
		s.requireStatus(instance, approval.InstanceRejected, "Someone added decides like everyone else")
	})
}

func (s *RejectRuleTestSuite) TestDefaultWaitsForTheRest() {
	instance := s.open(func(data *approval.ApprovalNodeData) { data.PassRule = approval.PassAny }, []string{"surgery-1", "surgery-2"})

	var node approval.FlowNode
	s.Require().NoError(s.db.NewSelect().Model(&node).Where(func(cb orm.ConditionBuilder) {
		cb.Equals("kind", approval.NodeApproval)
	}).Scan(s.ctx), "The approval node should load")
	s.Require().Equal(approval.RejectUnreachable, node.RejectRule, "A design that chooses no reject rule should deploy the default")

	s.rejectAs(instance, "surgery-1")
	s.requireStatus(instance, approval.InstanceRunning, "The other approver can still pass the node")

	s.approveAs(instance, "surgery-2")
	s.requireStatus(instance, approval.InstanceApproved, "One approval should pass the node over an earlier rejection")
}

func (s *RejectRuleTestSuite) TestRejectionOutweighsApprovals() {
	s.Run("FixedCount", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(func(data *approval.ApprovalNodeData) {
			data.PassRule = approval.PassFixedCount
			data.PassCount = 2
			data.RejectRule = approval.RejectAny
		}, []string{"surgery-1", "surgery-2", "medicine-1"})
		s.approveAs(instance, "surgery-1")
		s.requireStatus(instance, approval.InstanceRunning, "One of two approvals should keep the node open")

		s.rejectAs(instance, "medicine-1")
		s.requireStatus(instance, approval.InstanceRejected, "A rejection should fail the node though two could still approve")
	})

	s.Run("QuorumStillOpen", func() {
		defer cleanAllApprovalData(s.ctx, s.db)

		instance := s.open(func(data *approval.ApprovalNodeData) {
			firstDecision(data)
			data.GroupQuorum = &approval.GroupQuorum{GroupBy: approval.GroupingDepartment, GroupRule: approval.GroupRuleFixedCount, GroupCount: 2}
		}, []string{"surgery-1", "medicine-1", "medicine-2"})
		s.approveAs(instance, "surgery-1")
		s.requireStatus(instance, approval.InstanceRunning, "One department should not be enough")

		s.rejectAs(instance, "medicine-1")
		s.requireStatus(instance, approval.InstanceRejected, "A rejection should fail the node whatever the pass rule already has")
	})
}
