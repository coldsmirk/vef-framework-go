package engine_test

import (
	"context"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/engine"
	"github.com/coldsmirk/vef-framework-go/internal/approval/shared"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/timex"
)

func init() {
	registry.Add(func(env *testx.DBEnv) suite.TestingSuite {
		return &ApprovalProcessorTestSuite{
			Ctx: env.Ctx,
			DB:  env.DB,
		}
	})
}

// ApprovalProcessorTestSuite tests ApprovalProcessor with a real database.
type ApprovalProcessorTestSuite struct {
	suite.Suite
	ProcessorTestBase

	processor *engine.ApprovalProcessor
}

func (s *ApprovalProcessorTestSuite) SetupSuite() {
	s.InitRegistry()
	s.processor = engine.NewApprovalProcessor(nil)
	s.InitFKChain(s.T(), "approval-test", approval.NodeApproval, "Approval")
}

func (s *ApprovalProcessorTestSuite) TearDownTest() {
	s.CleanTransientData(s.T())
}

// --- Tests ---

func (s *ApprovalProcessorTestSuite) TestNodeKind() {
	s.Assert().Equal(approval.NodeApproval, s.processor.NodeKind(), "Should return NodeApproval kind")
}

func (s *ApprovalProcessorTestSuite) TestProcessWithAssignees() {
	instance := s.NewInstance(s.T(), "applicant-1")
	s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2"})

	pc := s.NewProcessContext(s.T(), instance, s.NewNode())

	result, err := s.processor.Process(s.Ctx, pc)
	s.Require().NoError(err, "Should process without error")
	s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait for approval tasks")

	tasks := s.QueryTasks(s.T(), instance.ID)
	s.Require().Len(tasks, 2, "Should create 2 tasks")

	assigneeIDs := make([]string, len(tasks))
	for i, task := range tasks {
		assigneeIDs[i] = task.AssigneeID
		s.Assert().Equal(instance.ID, task.InstanceID, "Task should reference instance")
		s.Assert().Equal(s.NodeID, task.NodeID, "Task should reference node")
		s.Assert().Equal(approval.TaskPending, task.Status, "Task should be pending")
	}

	s.Assert().ElementsMatch([]string{"user-1", "user-2"}, assigneeIDs, "Should create tasks for all assignees")
}

func (s *ApprovalProcessorTestSuite) TestProcessSequentialApproval() {
	instance := s.NewInstance(s.T(), "applicant-1")
	s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2", "user-3"})

	pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
		n.ApprovalMethod = approval.ApprovalSequential
	}))

	result, err := s.processor.Process(s.Ctx, pc)
	s.Require().NoError(err, "Should process without error")
	s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait for sequential approval")

	tasks := s.QueryTasks(s.T(), instance.ID)
	s.Require().Len(tasks, 3, "Should create 3 tasks")

	s.Assert().Equal(approval.TaskPending, tasks[0].Status, "First task should be pending")
	s.Assert().Equal(1, tasks[0].SortOrder, "First task should have sort order 1")

	s.Assert().Equal(approval.TaskWaiting, tasks[1].Status, "Second task should be waiting")
	s.Assert().Equal(2, tasks[1].SortOrder, "Second task should have sort order 2")

	s.Assert().Equal(approval.TaskWaiting, tasks[2].Status, "Third task should be waiting")
	s.Assert().Equal(3, tasks[2].SortOrder, "Third task should have sort order 3")
}

func (s *ApprovalProcessorTestSuite) TestProcessSequentialApprovalShouldStartTimeoutOnPendingOnly() {
	instance := s.NewInstance(s.T(), "applicant-1")
	s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2", "user-3"})

	pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
		n.ApprovalMethod = approval.ApprovalSequential
		n.TimeoutHours = 24
	}))

	result, err := s.processor.Process(s.Ctx, pc)
	s.Require().NoError(err, "Should process sequential approval without error")
	s.Assert().Equal(engine.NodeActionWait, result.Action, "Sequential approval should wait for user actions")

	tasks := s.QueryTasks(s.T(), instance.ID)
	s.Require().Len(tasks, 3, "Should create three sequential approval tasks")

	s.Require().NotNil(tasks[0].Deadline, "First pending task should have deadline set immediately")
	// Timezone-agnostic: CreatedAt and Deadline live on the same row and pass through the
	// same driver Scan path, so any timezone drift cancels out. With TimeoutHours=24 the
	// deadline must sit at least 23h past CreatedAt.
	s.Assert().True(
		tasks[0].Deadline.Unwrap().After(tasks[0].CreatedAt.AddHours(23).Unwrap()),
		"First task deadline should be close to creation time plus timeout hours",
	)
	s.Assert().Nil(tasks[1].Deadline, "Waiting tasks should not start timeout before activation")
	s.Assert().Nil(tasks[2].Deadline, "Waiting tasks should not start timeout before activation")
}

func (s *ApprovalProcessorTestSuite) TestProcessSetsTaskDeadlineFromTimeoutHours() {
	instance := s.NewInstance(s.T(), "applicant-1")
	s.InsertAssigneeConfig(s.T(), []string{"user-1"})

	pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
		n.TimeoutHours = 24
	}))

	result, err := s.processor.Process(s.Ctx, pc)
	s.Require().NoError(err, "Should process without error")
	s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait for approval tasks")

	tasks := s.QueryTasks(s.T(), instance.ID)
	s.Require().Len(tasks, 1, "Should create exactly one task")
	s.Require().NotNil(tasks[0].Deadline, "Task deadline should be set from node timeout")

	// Timezone-agnostic: compare deadline to the same row's CreatedAt (same Scan path) —
	// drift cancels out. TimeoutHours=24, so deadline must be at least 23h past CreatedAt.
	s.Assert().True(
		tasks[0].Deadline.Unwrap().After(tasks[0].CreatedAt.AddHours(23).Unwrap()),
		"Task deadline should be near creation time plus timeout hours",
	)
}

func (s *ApprovalProcessorTestSuite) TestProcessEmptyAssignee() {
	s.Run("AutoPass", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "applicant-1")

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.EmptyAssigneeAction = approval.EmptyAssigneeAutoPass
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionContinue, result.Action, "Should auto-pass when no assignees and EmptyAssigneeAutoPass")

		tasks := s.QueryTasks(s.T(), instance.ID)
		s.Assert().Empty(tasks, "Should not create any tasks")
	})

	s.Run("AutoReject", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "applicant-1")

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.EmptyAssigneeAction = approval.EmptyAssigneeAutoReject
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionComplete, result.Action, "Should complete the instance when no assignees and EmptyAssigneeAutoReject")
		s.Require().NotNil(result.FinalStatus, "Completing should name the final status")
		s.Assert().Equal(approval.InstanceRejected, *result.FinalStatus, "Should reject the instance")

		s.Assert().Empty(s.QueryTasks(s.T(), instance.ID), "Should not create any tasks")
	})

	s.Run("TransferApplicant", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "applicant-1")

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.EmptyAssigneeAction = approval.EmptyAssigneeTransferApplicant
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait when transferred to applicant")

		tasks := s.QueryTasks(s.T(), instance.ID)
		s.Require().Len(tasks, 1, "Should create one task for applicant")
		s.Assert().Equal("applicant-1", tasks[0].AssigneeID, "Task should be assigned to applicant")
	})

	s.Run("TransferSpecified", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "applicant-1")

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.EmptyAssigneeAction = approval.EmptyAssigneeTransferSpecified
			n.FallbackUserIDs = []string{"fallback-user-1"}
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait when transferred to specified user")

		tasks := s.QueryTasks(s.T(), instance.ID)
		s.Require().Len(tasks, 1, "Should create one task for fallback user")
		s.Assert().Equal("fallback-user-1", tasks[0].AssigneeID, "Task should be assigned to fallback user")
	})

	s.Run("TransferAdmin", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "applicant-1")

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.EmptyAssigneeAction = approval.EmptyAssigneeTransferAdmin
			n.AdminUserIDs = []string{"admin-1", "admin-2"}
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait when transferred to admin")

		tasks := s.QueryTasks(s.T(), instance.ID)
		s.Require().Len(tasks, 2, "Should create tasks for all admins")
		assigneeIDs := []string{tasks[0].AssigneeID, tasks[1].AssigneeID}
		s.Assert().ElementsMatch([]string{"admin-1", "admin-2"}, assigneeIDs, "Tasks should be assigned to admins")
	})

	s.Run("TransferSuperiorNilService", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "applicant-1")

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.EmptyAssigneeAction = approval.EmptyAssigneeTransferSuperior
		}))

		_, err := s.processor.Process(s.Ctx, pc)
		s.Require().ErrorIs(err, engine.ErrAssigneeServiceNotConfigured, "Should return ErrAssigneeServiceNotConfigured when assignee service is nil")
	})

	s.Run("DefaultAction", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "applicant-1")

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.EmptyAssigneeAction = "unknown_action"
		}))

		_, err := s.processor.Process(s.Ctx, pc)
		s.Require().ErrorIs(err, approval.ErrNoAssignee, "Should return ErrNoAssignee for unknown empty handler action")
	})
}

func (s *ApprovalProcessorTestSuite) TestProcessSameApplicant() {
	s.Run("AutoPass", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "user-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.SameApplicantAction = approval.SameApplicantAutoPass
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionContinue, result.Action, "Should auto-pass when same applicant")

		tasks := s.QueryTasks(s.T(), instance.ID)
		s.Assert().Empty(tasks, "Should not create tasks when auto-passing")
	})

	s.Run("SelfApprove", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "user-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.SameApplicantAction = approval.SameApplicantSelfApprove
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait for self-approval")

		tasks := s.QueryTasks(s.T(), instance.ID)
		s.Require().Len(tasks, 1, "Should create one task for self-approval")
		s.Assert().Equal("user-1", tasks[0].AssigneeID, "Task should be assigned to applicant")
	})

	s.Run("NotSameApplicant", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "applicant-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.SameApplicantAction = approval.SameApplicantAutoPass
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait when assignees differ from applicant")

		tasks := s.QueryTasks(s.T(), instance.ID)
		s.Assert().Len(tasks, 2, "Should create tasks normally when assignees differ")
	})

	s.Run("TransferSuperiorNilService", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "user-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.SameApplicantAction = approval.SameApplicantTransferSuperior
		}))

		_, err := s.processor.Process(s.Ctx, pc)
		s.Require().ErrorIs(err, engine.ErrAssigneeServiceNotConfigured, "Should return ErrAssigneeServiceNotConfigured when assignee service is nil")
	})

	s.Run("DefaultAction", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "user-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.SameApplicantAction = "unknown_action"
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error for unknown same-applicant action")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Should default to creating tasks")

		tasks := s.QueryTasks(s.T(), instance.ID)
		s.Require().Len(tasks, 1, "Should create task for applicant in default branch")
		s.Assert().Equal("user-1", tasks[0].AssigneeID, "Task should be assigned to applicant")
	})
}

// TestProcessSameApplicantMixed covers the per-seat policy over assignee sets
// where the applicant is one approver among others.
func (s *ApprovalProcessorTestSuite) TestProcessSameApplicantMixed() {
	s.Run("AutoPassAnyRuleCompletesNode", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "user-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.SameApplicantAction = approval.SameApplicantAutoPass
			n.PassRule = approval.PassAny
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionContinue, result.Action, "Applicant's auto-pass should satisfy the any rule and conclude the node")

		tasks := s.QueryTasks(s.T(), instance.ID)
		s.Require().Len(tasks, 2, "Should create a task per seat")

		byAssignee := tasksByAssignee(tasks)
		s.Assert().Equal(approval.TaskApproved, byAssignee["user-1"].Status, "Applicant's task should be auto-approved")
		s.Assert().Equal(approval.TaskCanceled, byAssignee["user-2"].Status, "Other seat should be canceled once the rule is satisfied")

		var approvedEvents, canceledEvents, activationEvents int

		for _, evt := range result.Events {
			switch e := evt.(type) {
			case *approval.TaskApprovedEvent:
				approvedEvents++

				s.Assert().Equal(shared.SystemOperator.ID, e.Operator.ID, "Auto-pass should be recorded as a system decision")
			case *approval.TaskCanceledEvent:
				canceledEvents++
			case *approval.TaskActivatedEvent:
				activationEvents++
			}
		}

		s.Assert().Equal(1, approvedEvents, "Should emit one system approval for the applicant's seat")
		s.Assert().Equal(1, canceledEvents, "Should emit one cancellation for the superseded seat")
		s.Assert().Zero(activationEvents, "No assignee ever had to act, so no activation may survive")
	})

	s.Run("AutoPassAllRuleWaitsForOthers", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "user-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.SameApplicantAction = approval.SameApplicantAutoPass
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "All rule should still wait for the remaining approver")

		byAssignee := tasksByAssignee(s.QueryTasks(s.T(), instance.ID))
		s.Assert().Equal(approval.TaskApproved, byAssignee["user-1"].Status, "Applicant's task should be auto-approved")
		s.Assert().Equal(approval.TaskPending, byAssignee["user-2"].Status, "Other seat should stay pending")
	})

	s.Run("AutoPassSequentialQueueHead", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "user-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.SameApplicantAction = approval.SameApplicantAutoPass
			n.ApprovalMethod = approval.ApprovalSequential
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Queue should advance to the next approver and wait")

		byAssignee := tasksByAssignee(s.QueryTasks(s.T(), instance.ID))
		s.Assert().Equal(approval.TaskApproved, byAssignee["user-1"].Status, "Applicant's queue head should be auto-approved")
		s.Assert().Equal(approval.TaskPending, byAssignee["user-2"].Status, "Next seat should be promoted to pending")
	})

	s.Run("ExcludeRemovesApplicantSeat", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "user-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.SameApplicantAction = approval.SameApplicantExclude
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Remaining approver should decide the node")

		tasks := s.QueryTasks(s.T(), instance.ID)
		s.Require().Len(tasks, 1, "Recusal should leave only the other seat")
		s.Assert().Equal("user-2", tasks[0].AssigneeID, "Task should belong to the non-applicant approver")
	})

	s.Run("ExcludeSoleSeatFallsBackToEmptyAssignee", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "user-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.SameApplicantAction = approval.SameApplicantExclude
			n.EmptyAssigneeAction = approval.EmptyAssigneeAutoPass
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionContinue, result.Action, "Emptied seat set should consult EmptyAssigneeAction")

		s.Assert().Empty(s.QueryTasks(s.T(), instance.ID), "Recusal into auto-pass should create no tasks")
	})

	s.Run("ExcludeSoleSeatIntoAutoReject", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "user-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.SameApplicantAction = approval.SameApplicantExclude
			n.EmptyAssigneeAction = approval.EmptyAssigneeAutoReject
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionComplete, result.Action, "A recused sole approver leaves nobody to decide")
		s.Require().NotNil(result.FinalStatus, "Completing should name the final status")
		s.Assert().Equal(approval.InstanceRejected, *result.FinalStatus, "The emptied seat set should follow EmptyAssigneeAction")
	})

	s.Run("TransferSuperiorReplacesApplicantSeat", func() {
		defer s.CleanTransientData(s.T())

		mockSvc := new(engine.MockAssigneeService)
		mockSvc.On("GetSuperior", mock.Anything, "user-1").Return(&approval.UserInfo{ID: "superior-1", Name: "Superior"}, nil)
		processor := engine.NewApprovalProcessor(mockSvc)

		instance := s.NewInstance(s.T(), "user-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.SameApplicantAction = approval.SameApplicantTransferSuperior
		}))

		result, err := processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Replaced seats should wait like any approver set")

		byAssignee := tasksByAssignee(s.QueryTasks(s.T(), instance.ID))
		s.Require().Len(byAssignee, 2, "Should keep two seats after replacement")
		s.Assert().Contains(byAssignee, "superior-1", "Applicant's seat should be handed to the superior")
		s.Assert().Contains(byAssignee, "user-2", "Other seat should be untouched")
		s.Assert().NotContains(byAssignee, "user-1", "Applicant should hold no seat after the transfer")
	})
}

// tasksByAssignee indexes tasks by assignee ID for status assertions.
func tasksByAssignee(tasks []approval.Task) map[string]approval.Task {
	byAssignee := make(map[string]approval.Task, len(tasks))
	for _, task := range tasks {
		byAssignee[task.AssigneeID] = task
	}

	return byAssignee
}

func (s *ApprovalProcessorTestSuite) TestProcessFormSnapshot() {
	instance := s.NewInstance(s.T(), "applicant-1")
	instance.FormData = map[string]any{"amount": float64(1000)}
	_, err := s.DB.NewUpdate().Model(instance).Select("form_data").WherePK().Exec(s.Ctx)
	s.Require().NoError(err, "Should update instance form data")

	s.InsertAssigneeConfig(s.T(), []string{"user-1"})

	pc := s.NewProcessContext(s.T(), instance, s.NewNode())

	_, err = s.processor.Process(s.Ctx, pc)
	s.Require().NoError(err, "Should process without error")

	snapshots := s.QueryFormSnapshots(s.T(), instance.ID)
	s.Require().Len(snapshots, 1, "Should create one form snapshot")
	s.Assert().Equal(instance.ID, snapshots[0].InstanceID, "Snapshot should reference instance")
	s.Assert().Equal(s.NodeID, snapshots[0].NodeID, "Snapshot should reference node")
}

func (s *ApprovalProcessorTestSuite) TestProcessDeduplication() {
	instance := s.NewInstance(s.T(), "applicant-1")
	s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-1", "user-2"})

	pc := s.NewProcessContext(s.T(), instance, s.NewNode())

	result, err := s.processor.Process(s.Ctx, pc)
	s.Require().NoError(err, "Should process without error")
	s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait for approval")

	tasks := s.QueryTasks(s.T(), instance.ID)
	s.Require().Len(tasks, 2, "Should create 2 tasks after deduplication")

	assigneeIDs := make([]string, len(tasks))
	for i, task := range tasks {
		assigneeIDs[i] = task.AssigneeID
	}

	s.Assert().ElementsMatch([]string{"user-1", "user-2"}, assigneeIDs, "Should deduplicate assignees")
}

func (s *ApprovalProcessorTestSuite) TestProcessShouldIgnoreEmptyAssigneeIDs() {
	instance := s.NewInstance(s.T(), "applicant-1")
	s.InsertAssigneeConfig(s.T(), []string{"", "user-1", "", "user-1"})

	pc := s.NewProcessContext(s.T(), instance, s.NewNode())

	result, err := s.processor.Process(s.Ctx, pc)
	s.Require().NoError(err, "Should process assignee config with empty user IDs")
	s.Assert().Equal(engine.NodeActionWait, result.Action, "Should still wait when at least one non-empty assignee exists")

	tasks := s.QueryTasks(s.T(), instance.ID)
	s.Require().Len(tasks, 1, "Should only create tasks for non-empty unique assignee IDs")
	s.Assert().Equal("user-1", tasks[0].AssigneeID, "Task assignee should be the non-empty resolved user ID")
}

func (s *ApprovalProcessorTestSuite) TestProcessMultipleAssigneeConfigs() {
	instance := s.NewInstance(s.T(), "applicant-1")

	cfg1 := &approval.FlowNodeAssignee{
		NodeID:    s.NodeID,
		Kind:      approval.AssigneeUser,
		IDs:       []string{"user-1"},
		SortOrder: 1,
	}
	_, err := s.DB.NewInsert().Model(cfg1).Exec(s.Ctx)
	s.Require().NoError(err, "Should insert first assignee config")

	cfg2 := &approval.FlowNodeAssignee{
		NodeID:    s.NodeID,
		Kind:      approval.AssigneeUser,
		IDs:       []string{"user-2", "user-3"},
		SortOrder: 2,
	}
	_, err = s.DB.NewInsert().Model(cfg2).Exec(s.Ctx)
	s.Require().NoError(err, "Should insert second assignee config")

	pc := s.NewProcessContext(s.T(), instance, s.NewNode())

	result, err := s.processor.Process(s.Ctx, pc)
	s.Require().NoError(err, "Should process without error")
	s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait for approval")

	tasks := s.QueryTasks(s.T(), instance.ID)
	s.Require().Len(tasks, 3, "Should create tasks from all assignee configs")

	assigneeIDs := make([]string, len(tasks))
	for i, task := range tasks {
		assigneeIDs[i] = task.AssigneeID
	}

	s.Assert().ElementsMatch([]string{"user-1", "user-2", "user-3"}, assigneeIDs, "Should resolve assignees from all configs")
}

func (s *ApprovalProcessorTestSuite) TestConsecutiveApproverAutoPass() {
	s.Run("AutoPassMatchingApprovers", func() {
		defer s.CleanTransientData(s.T())

		prevNodeID := s.InsertPreviousApprovalNode(s.T(), "prev-approval")
		instance := s.NewInstance(s.T(), "applicant-1")
		s.InsertApprovedTasks(s.T(), instance.ID, prevNodeID, []string{"user-1", "user-2"})
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2", "user-3"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.ConsecutiveApproverAction = approval.ConsecutiveApproverAutoPass
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait because user-3 still needs approval")

		tasks := s.QueryTasks(s.T(), instance.ID)
		// Filter tasks for current node only
		var currentNodeTasks []approval.Task
		for _, t := range tasks {
			if t.NodeID == s.NodeID {
				currentNodeTasks = append(currentNodeTasks, t)
			}
		}

		s.Require().Len(currentNodeTasks, 3, "Should create 3 tasks")

		approvedCount := 0

		pendingCount := 0
		for _, t := range currentNodeTasks {
			switch t.Status {
			case approval.TaskApproved:
				approvedCount++

				s.Assert().NotNil(t.FinishedAt, "Auto-passed task should have FinishedAt set")
			case approval.TaskPending:
				pendingCount++
			}
		}

		s.Assert().Equal(2, approvedCount, "Should auto-pass 2 matching approvers")
		s.Assert().Equal(1, pendingCount, "Should leave 1 task pending")
	})

	s.Run("NoneActionNoAutoPass", func() {
		defer s.CleanTransientData(s.T())

		prevNodeID := s.InsertPreviousApprovalNode(s.T(), "prev-approval-none")
		instance := s.NewInstance(s.T(), "applicant-1")
		s.InsertApprovedTasks(s.T(), instance.ID, prevNodeID, []string{"user-1"})
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.ConsecutiveApproverAction = approval.ConsecutiveApproverNone
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait for manual approval")

		tasks := s.QueryTasks(s.T(), instance.ID)

		var currentNodeTasks []approval.Task
		for _, t := range tasks {
			if t.NodeID == s.NodeID {
				currentNodeTasks = append(currentNodeTasks, t)
			}
		}

		s.Require().Len(currentNodeTasks, 2, "Should create 2 tasks")

		for _, t := range currentNodeTasks {
			s.Assert().Equal(approval.TaskPending, t.Status, "All tasks should be pending with none action")
		}
	})

	s.Run("PreviousApproverRejected", func() {
		defer s.CleanTransientData(s.T())

		prevNodeID := s.InsertPreviousApprovalNode(s.T(), "prev-approval-reject")
		instance := s.NewInstance(s.T(), "applicant-1")
		s.InsertRejectedTasks(s.T(), instance.ID, prevNodeID, []string{"user-1"})
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.ConsecutiveApproverAction = approval.ConsecutiveApproverAutoPass
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait for manual approval")

		tasks := s.QueryTasks(s.T(), instance.ID)

		var currentNodeTasks []approval.Task
		for _, t := range tasks {
			if t.NodeID == s.NodeID {
				currentNodeTasks = append(currentNodeTasks, t)
			}
		}

		for _, t := range currentNodeTasks {
			s.Assert().Equal(approval.TaskPending, t.Status, "No auto-pass when previous approver rejected")
		}
	})

	s.Run("NoPreviousApprovalNode", func() {
		defer s.CleanTransientData(s.T())

		instance := s.NewInstance(s.T(), "applicant-1")
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.ConsecutiveApproverAction = approval.ConsecutiveApproverAutoPass
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait when no previous approval node")

		tasks := s.QueryTasks(s.T(), instance.ID)
		for _, t := range tasks {
			s.Assert().Equal(approval.TaskPending, t.Status, "All tasks should be pending with no previous node")
		}
	})

	s.Run("AllAutoPassedNodeContinues", func() {
		defer s.CleanTransientData(s.T())

		prevNodeID := s.InsertPreviousApprovalNode(s.T(), "prev-approval-all")
		instance := s.NewInstance(s.T(), "applicant-1")
		s.InsertApprovedTasks(s.T(), instance.ID, prevNodeID, []string{"user-1", "user-2"})
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.ConsecutiveApproverAction = approval.ConsecutiveApproverAutoPass
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionContinue, result.Action, "Should continue when all tasks are auto-passed")
	})

	s.Run("SequentialAutoPassChain", func() {
		defer s.CleanTransientData(s.T())

		prevNodeID := s.InsertPreviousApprovalNode(s.T(), "prev-approval-seq")
		instance := s.NewInstance(s.T(), "applicant-1")
		s.InsertApprovedTasks(s.T(), instance.ID, prevNodeID, []string{"user-1", "user-2"})
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2", "user-3"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.ApprovalMethod = approval.ApprovalSequential
			n.ConsecutiveApproverAction = approval.ConsecutiveApproverAutoPass
			n.TimeoutHours = 24
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionWait, result.Action, "Should wait because user-3 still needs approval")

		tasks := s.QueryTasks(s.T(), instance.ID)

		var currentNodeTasks []approval.Task
		for _, t := range tasks {
			if t.NodeID == s.NodeID {
				currentNodeTasks = append(currentNodeTasks, t)
			}
		}

		s.Require().Len(currentNodeTasks, 3, "Should create 3 sequential tasks")

		// user-1 (sort_order=1): auto-passed
		s.Assert().Equal(approval.TaskApproved, currentNodeTasks[0].Status, "First task should be auto-passed")
		// user-2 (sort_order=2): activated then auto-passed
		s.Assert().Equal(approval.TaskApproved, currentNodeTasks[1].Status, "Second task should be auto-passed")
		// user-3 (sort_order=3): activated to pending
		s.Assert().Equal(approval.TaskPending, currentNodeTasks[2].Status, "Third task should be activated to pending")
		s.Require().NotNil(currentNodeTasks[2].Deadline, "Activated pending task should start timeout from activation")

		// user-2 was promoted by the cascade and cleared by the same pass, so it
		// never needed its assignee to act; only user-3 is left holding work and
		// may be announced as actionable.
		var activated []*approval.TaskActivatedEvent

		for _, evt := range result.Events {
			if a, ok := evt.(*approval.TaskActivatedEvent); ok {
				activated = append(activated, a)
			}
		}

		s.Require().Len(activated, 1, "Only the approver left with work should be announced")
		s.Assert().Equal("user-3", activated[0].Assignee.ID,
			"The remaining pending approver is the one announced")
	})

	s.Run("SequentialAllAutoPassedContinues", func() {
		defer s.CleanTransientData(s.T())

		prevNodeID := s.InsertPreviousApprovalNode(s.T(), "prev-approval-seq-all")
		instance := s.NewInstance(s.T(), "applicant-1")
		s.InsertApprovedTasks(s.T(), instance.ID, prevNodeID, []string{"user-1", "user-2"})
		s.InsertAssigneeConfig(s.T(), []string{"user-1", "user-2"})

		pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
			n.ApprovalMethod = approval.ApprovalSequential
			n.ConsecutiveApproverAction = approval.ConsecutiveApproverAutoPass
		}))

		result, err := s.processor.Process(s.Ctx, pc)
		s.Require().NoError(err, "Should process without error")
		s.Assert().Equal(engine.NodeActionContinue, result.Action, "Should continue when all sequential tasks are auto-passed")
	})
}

func (s *ApprovalProcessorTestSuite) TestPreviousVisitOutcomes() {
	for _, tc := range []struct {
		name       string
		nodeKind   approval.NodeKind
		status     approval.NodeVisitStatus
		wantAction engine.NodeAction
	}{
		{"Rejected", approval.NodeApproval, approval.NodeVisitRejected, engine.NodeActionWait},
		{"Canceled", approval.NodeApproval, approval.NodeVisitCanceled, engine.NodeActionWait},
		{"PassedWithoutSeats", approval.NodeApproval, approval.NodeVisitPassed, engine.NodeActionWait},
		{"InterveningHandle", approval.NodeHandle, approval.NodeVisitPassed, engine.NodeActionContinue},
		{"InterveningCC", approval.NodeCC, approval.NodeVisitPassed, engine.NodeActionContinue},
		{"InterveningStart", approval.NodeStart, approval.NodeVisitPassed, engine.NodeActionWait},
		{"CanceledCC", approval.NodeCC, approval.NodeVisitCanceled, engine.NodeActionWait},
	} {
		s.Run(tc.name, func() {
			defer s.CleanTransientData(s.T())

			instance := s.NewInstance(s.T(), "applicant")
			first := s.InsertPreviousApprovalNode(s.T(), "first-"+tc.name)
			s.InsertApprovedTasks(s.T(), instance.ID, first, []string{"x"})
			second := &approval.FlowNode{FlowVersionID: s.FlowVersionID, Key: "second-" + tc.name, Kind: tc.nodeKind, Name: tc.name}
			_, err := s.DB.NewInsert().Model(second).Exec(s.Ctx)
			s.Require().NoError(err, "Should insert the intervening node")

			visit := s.EnsureVisit(s.T(), instance.ID, second.ID, tc.status)
			if tc.nodeKind == approval.NodeApproval && tc.status != approval.NodeVisitPassed {
				_, err = s.DB.NewInsert().Model(&approval.Task{
					TenantID: instance.TenantID, InstanceID: instance.ID, NodeID: second.ID, VisitID: visit.ID,
					AssigneeID: "x", Status: approval.TaskApproved,
				}).Exec(s.Ctx)
				s.Require().NoError(err, "A peer may have approved before the visit ended")
			}

			s.InsertAssigneeConfig(s.T(), []string{"x"})
			pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
				n.ConsecutiveApproverAction = approval.ConsecutiveApproverAutoPass
			}))
			result, err := s.processor.Process(s.Ctx, pc)
			s.Require().NoError(err, "Should look up the previous approval visit")
			s.Equal(tc.wantAction, result.Action, "Only the most recent concluded approval visit can supply a vote")
		})
	}
}

func (s *ApprovalProcessorTestSuite) TestDBError() {
	instance := s.NewInstance(s.T(), "applicant-1")
	s.InsertAssigneeConfig(s.T(), []string{"user-1"})

	canceledCtx, cancel := context.WithCancel(s.Ctx)
	cancel()

	pc := &engine.ProcessContext{
		DB:       s.DB,
		Instance: instance,
		Node:     s.NewNode(),
		FormData: approval.NewFormData(nil),
		Registry: s.Registry,
	}

	_, err := s.processor.Process(canceledCtx, pc)
	s.Require().Error(err, "Should return error when context is canceled")
}

func (s *ApprovalProcessorTestSuite) TestHandoverPipeline() {
	d := &approval.Delegation{FlowID: &s.FlowID, DelegatorID: "successor", DelegateeID: "delegate", IsActive: true, StartsAt: timex.Now().AddHours(-2), EndsAt: timex.Now().AddHours(2)}
	_, err := s.DB.NewInsert().Model(d).Exec(s.Ctx)

	s.Require().NoError(err, "Should create successor's delegation")
	defer func() {
		_, err := s.DB.NewDelete().Model(d).WherePK().Exec(s.Ctx)
		s.Require().NoError(err, "Should clean delegation")
	}()

	for _, tc := range []struct {
		name              string
		seats             []string
		changes           handoverMap
		fallback          bool
		applicant         string
		want, predecessor string
	}{
		{"CollidingSeats", []string{"A", "B", "departed"}, handoverMap{"A": successor("successor"), "B": successor("successor"), "departed": {}}, false, "applicant", "delegate", "A"},
		{"DepartedDelegate", []string{"A"}, handoverMap{"A": successor("successor"), "delegate": successor("other")}, false, "applicant", "successor", "A"},
		{"FallbackGetsDelegation", []string{"departed"}, handoverMap{"departed": {}}, true, "applicant", "delegate", ""},
		{"SameApplicantAfterDelegation", []string{"A"}, handoverMap{"A": successor("successor")}, false, "delegate", "", ""},
	} {
		s.Run(tc.name, func() {
			defer s.CleanTransientData(s.T())

			instance := s.NewInstance(s.T(), tc.applicant)
			s.InsertAssigneeConfig(s.T(), tc.seats)
			pc := s.NewProcessContext(s.T(), instance, s.NewNode(func(n *approval.FlowNode) {
				n.SameApplicantAction = approval.SameApplicantAutoPass
				if tc.fallback {
					n.EmptyAssigneeAction = approval.EmptyAssigneeTransferSpecified
					n.FallbackUserIDs = []string{"successor"}
				}
			}))
			pc.HandoverResolver = tc.changes
			_, err := s.processor.Process(s.Ctx, pc)
			s.Require().NoError(err, "Should route the seats through handover and delegation")

			tasks := s.QueryTasks(s.T(), instance.ID)
			if tc.want == "" {
				s.Empty(tasks, "Final applicant should auto-pass")

				return
			}

			s.Require().Len(tasks, 1, "Should create exactly one task")
			task := tasks[0]
			s.Equal(tc.want, task.AssigneeID, "Should assign final actor")

			if tc.want == "delegate" {
				s.Equal(new("successor"), task.DelegatorID, "Should retain the successor's delegation")
			}

			if tc.predecessor != "" {
				s.Equal(new(tc.predecessor), task.PredecessorID, "Should attribute the first predecessor")
			}
		})
	}
}

func (s *ApprovalProcessorTestSuite) TestSuperiorSeatHandover() {
	for _, tc := range []struct {
		name                string
		seats               []string
		changes             handoverMap
		delegateToApplicant bool
		want, predecessor   string
	}{
		{"Successor", []string{"applicant"}, handoverMap{"boss": successor("new-boss")}, false, "new-boss", "boss"},
		{"Departure", []string{"applicant"}, handoverMap{"boss": {}}, false, "fallback", ""},
		{"SuccessorIsApplicant", []string{"applicant"}, handoverMap{"boss": successor("applicant")}, false, "fallback", ""},
		{"DelegateIsApplicant", []string{"applicant"}, handoverMap{}, true, "fallback", ""},
		{"ExistingSeatRetainsPredecessor", []string{"applicant", "peer"}, handoverMap{"boss": successor("new-boss"), "peer": successor("new-boss")}, false, "new-boss", "peer"},
	} {
		s.Run(tc.name, func() {
			defer s.CleanTransientData(s.T())

			mockSvc := new(engine.MockAssigneeService)
			mockSvc.On("GetSuperior", mock.Anything, "applicant").Return(&approval.UserInfo{ID: "boss"}, nil).Once()

			if tc.delegateToApplicant {
				d := &approval.Delegation{
					FlowID:      &s.FlowID,
					DelegatorID: "boss",
					DelegateeID: "applicant",
					IsActive:    true,
					StartsAt:    timex.Now().AddHours(-1),
					EndsAt:      timex.Now().AddHours(1),
				}
				_, err := s.DB.NewInsert().Model(d).Exec(s.Ctx)

				s.Require().NoError(err, "Should create superior delegation")
				defer func() {
					_, err := s.DB.NewDelete().Model(d).WherePK().Exec(s.Ctx)
					s.Require().NoError(err, "Should clean delegation")
				}()
			}

			inst := s.NewInstance(s.T(), "applicant")
			s.InsertAssigneeConfig(s.T(), tc.seats)
			pc := s.NewProcessContext(s.T(), inst, s.NewNode(func(n *approval.FlowNode) {
				n.SameApplicantAction = approval.SameApplicantTransferSuperior
				n.EmptyAssigneeAction = approval.EmptyAssigneeTransferSpecified
				n.FallbackUserIDs = []string{"fallback"}
			}))
			pc.HandoverResolver = tc.changes
			_, err := engine.NewApprovalProcessor(mockSvc).Process(s.Ctx, pc)
			s.Require().NoError(err, "Should apply superior policy once")
			tasks := s.QueryTasks(s.T(), inst.ID)
			s.Require().Len(tasks, 1, "Only the eligible seat should remain")
			s.Equal(tc.want, tasks[0].AssigneeID, "Should select eligible superior or fallback")

			if tc.predecessor != "" {
				s.Equal(new(tc.predecessor), tasks[0].PredecessorID, "Surviving seat keeps its predecessor")
			}

			mockSvc.AssertExpectations(s.T())
		})
	}
}
