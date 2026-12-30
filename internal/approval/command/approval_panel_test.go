package command_test

import (
	"context"

	"github.com/stretchr/testify/suite"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/binding"
	"github.com/coldsmirk/vef-framework-go/internal/approval/command"
	"github.com/coldsmirk/vef-framework-go/internal/approval/engine"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/internal/eventtest"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// ApprovalPanelSuite is the base of the suites deciding one parallel approval
// node end to end: it deploys a design, opens an instance of it, and lets the
// node's approvers decide.
type ApprovalPanelSuite struct {
	suite.Suite

	ctx context.Context
	db  orm.DB

	start   cqrs.Handler[command.StartInstanceCmd, *approval.Instance]
	approve cqrs.Handler[command.ApproveTaskCmd, cqrs.Unit]
	reject  cqrs.Handler[command.RejectTaskCmd, cqrs.Unit]
}

// panelFlowDef builds start → approval → end, one assignee rule per approver
// list, with configure completing the approval node.
func panelFlowDef(configure func(*approval.ApprovalNodeData), rules ...[]string) approval.FlowDefinition {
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

func (s *ApprovalPanelSuite) setupPanel(
	eng *engine.FlowEngine,
	taskSvc *service.TaskService,
	nodeSvc *service.NodeService,
	validSvc *service.ValidationService,
	bus *eventtest.FakeBus,
) {
	s.start = wrapWithBusAndDB(s.db, bus, command.NewStartInstanceHandler(
		s.db, eng, &MockInstanceNoGenerator{}, validSvc, nil,
		binding.NewProjector(binding.NewIdentityResolver(), binding.NewWriter(), nil), nil,
	))
	s.approve = wrapWithBusAndDB(s.db, bus, command.NewApproveTaskHandler(s.db, taskSvc, nodeSvc, validSvc, nil))
	s.reject = wrapWithBusAndDB(s.db, bus, command.NewRejectTaskHandler(s.db, taskSvc, nodeSvc, validSvc, nil))
}

// open deploys the design and starts an instance of it.
func (s *ApprovalPanelSuite) open(configure func(*approval.ApprovalNodeData), rules ...[]string) *approval.Instance {
	deployAndPublishFlow(s.T(), s.ctx, s.db, "panel", panelFlowDef(configure, rules...))

	instance, err := s.start.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:  "panel-flow",
		Applicant: approval.UserInfo{ID: "applicant", Name: "Applicant"},
		FormData:  map[string]any{},
		Caller:    approval.SystemCaller,
	})
	s.Require().NoError(err, "Instance should start")

	return instance
}

func (s *ApprovalPanelSuite) requireStatus(instance *approval.Instance, expected approval.InstanceStatus, reason string) {
	fresh := approval.Instance{ID: instance.ID}
	s.Require().NoError(s.db.NewSelect().Model(&fresh).WherePK().Scan(s.ctx), "Instance should reload")
	s.Require().Equal(expected, fresh.Status, reason)
}

// activeTask returns the assignee's undecided task.
func (s *ApprovalPanelSuite) activeTask(instance *approval.Instance, assigneeID string) *approval.Task {
	var task approval.Task
	s.Require().NoError(s.db.NewSelect().Model(&task).Where(func(cb orm.ConditionBuilder) {
		cb.Equals("instance_id", instance.ID).
			Equals("assignee_id", assigneeID).
			In("status", []approval.TaskStatus{approval.TaskPending, approval.TaskWaiting})
	}).Scan(s.ctx), "%s should hold an undecided task", assigneeID)

	return &task
}

func person(id string) approval.UserInfo { return approval.UserInfo{ID: id, Name: id} }

func (s *ApprovalPanelSuite) approveAs(instance *approval.Instance, ids ...string) {
	for _, id := range ids {
		_, err := s.approve.Handle(s.ctx, command.ApproveTaskCmd{TaskID: s.activeTask(instance, id).ID, Operator: person(id), Caller: approval.SystemCaller})
		s.Require().NoError(err, "%s should approve", id)
	}
}

func (s *ApprovalPanelSuite) rejectAs(instance *approval.Instance, ids ...string) {
	for _, id := range ids {
		_, err := s.reject.Handle(s.ctx, command.RejectTaskCmd{TaskID: s.activeTask(instance, id).ID, Operator: person(id), Caller: approval.SystemCaller})
		s.Require().NoError(err, "%s should reject", id)
	}
}
