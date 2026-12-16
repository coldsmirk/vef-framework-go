package command_test

import (
	"context"

	"github.com/stretchr/testify/suite"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/command"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/orm"
)

func init() {
	registry.Add(func(env *testx.DBEnv) suite.TestingSuite {
		return &AssignFlowBusinessKindTestSuite{
			ctx: env.Ctx,
			db:  env.DB,
		}
	})
}

// AssignFlowBusinessKindTestSuite tests the AssignFlowBusinessKindHandler.
type AssignFlowBusinessKindTestSuite struct {
	suite.Suite

	ctx        context.Context
	db         orm.DB
	handler    *command.AssignFlowBusinessKindHandler
	categoryID string
}

func (s *AssignFlowBusinessKindTestSuite) SetupSuite() {
	category := &approval.FlowCategory{TenantID: "default", Code: "test-assign-kind", Name: "Assign Kind"}
	_, err := s.db.NewInsert().Model(category).Exec(s.ctx)
	s.Require().NoError(err, "Should insert test category")
	s.categoryID = category.ID

	registry, err := business.NewRegistry([]approval.BusinessHandler{
		StubBusinessHandler{},
		StubBusinessHandler{descriptor: approval.BusinessKindDescriptor{Kind: "leave", Label: "Leave", FlowCode: "leave_approval"}},
	}, func(approval.BusinessKindDescriptor) error { return nil })
	s.Require().NoError(err, "Should build the registry")

	s.handler = command.NewAssignFlowBusinessKindHandler(s.db, registry)
}

func (s *AssignFlowBusinessKindTestSuite) TearDownTest() {
	deleteAll(s.ctx, s.db, (*approval.Flow)(nil))
}

func (s *AssignFlowBusinessKindTestSuite) TearDownSuite() {
	deleteAll(s.ctx, s.db, (*approval.Flow)(nil), (*approval.FlowCategory)(nil))
}

func (s *AssignFlowBusinessKindTestSuite) insertFlow(code string, kind *approval.BusinessKind, policy approval.VoidPolicy) string {
	flow := &approval.Flow{
		TenantID:               "tenant-1",
		CategoryID:             s.categoryID,
		Code:                   code,
		Name:                   code,
		BusinessKind:           kind,
		IsAllInitiationAllowed: true,
		InstanceTitleTemplate:  "Template",
		VoidPolicy:             policy,
		IsActive:               true,
	}
	_, err := s.db.NewInsert().Model(flow).Exec(s.ctx)
	s.Require().NoError(err, "Should insert flow %s", code)

	return flow.ID
}

func (s *AssignFlowBusinessKindTestSuite) storedKind(flowID string) *approval.BusinessKind {
	flow := approval.Flow{ID: flowID}
	s.Require().NoError(s.db.NewSelect().Model(&flow).WherePK().Scan(s.ctx), "Should reload the flow")

	return flow.BusinessKind
}

func (s *AssignFlowBusinessKindTestSuite) TestAssign() {
	s.Run("KindlessFlowTakesTheKind", func() {
		flowID := s.insertFlow("order-legacy", nil, approval.VoidDisabled)

		flow, err := s.handler.Handle(s.ctx, command.AssignFlowBusinessKindCmd{FlowID: flowID, BusinessKind: "order"})
		s.Require().NoError(err, "A flow without a kind should take one")
		s.Assert().Equal(new(approval.BusinessKind("order")), flow.BusinessKind, "The returned flow should carry the kind")
		s.Assert().Equal(new(approval.BusinessKind("order")), s.storedKind(flowID), "The kind should be stored")

		_, err = s.handler.Handle(s.ctx, command.AssignFlowBusinessKindCmd{FlowID: flowID, BusinessKind: "order"})
		s.Assert().NoError(err, "Assigning the same kind again should be a no-op, so an interrupted migration can rerun")
	})

	s.Run("SingleFlowKindUnderItsCode", func() {
		flowID := s.insertFlow("leave_approval", nil, approval.VoidDisabled)

		_, err := s.handler.Handle(s.ctx, command.AssignFlowBusinessKindCmd{FlowID: flowID, BusinessKind: "leave"})
		s.Require().NoError(err, "A flow under the code its kind declares should take the kind")
		s.Assert().Equal(new(approval.BusinessKind("leave")), s.storedKind(flowID), "The kind should be stored")
	})
}

func (s *AssignFlowBusinessKindTestSuite) TestRefuse() {
	s.Run("AnotherKind", func() {
		flowID := s.insertFlow("order-flow", new(approval.BusinessKind("order")), approval.VoidDisabled)

		_, err := s.handler.Handle(s.ctx, command.AssignFlowBusinessKindCmd{FlowID: flowID, BusinessKind: "leave"})
		s.Assert().ErrorIs(err, approval.ErrBusinessKindFixed("order"), "A flow's kind must never change once set")
		s.Assert().Equal(new(approval.BusinessKind("order")), s.storedKind(flowID), "The stored kind should be untouched")
	})

	s.Run("UnregisteredKind", func() {
		flowID := s.insertFlow("unknown-kind", nil, approval.VoidDisabled)

		_, err := s.handler.Handle(s.ctx, command.AssignFlowBusinessKindCmd{FlowID: flowID, BusinessKind: "missing"})
		s.Assert().ErrorIs(err, approval.ErrBusinessKindNotRegistered, "A kind no handler serves must be refused")
		s.Assert().Nil(s.storedKind(flowID), "The flow should stay without a kind")
	})

	s.Run("CodeTheKindDoesNotDeclare", func() {
		flowID := s.insertFlow("leave-other", nil, approval.VoidDisabled)

		_, err := s.handler.Handle(s.ctx, command.AssignFlowBusinessKindCmd{FlowID: flowID, BusinessKind: "leave"})
		s.Assert().ErrorIs(err, approval.ErrFlowCodeMismatch("leave", "leave_approval"),
			"Business code starts a single-flow kind by its declared code, so a flow under another one must be refused")
	})

	s.Run("CodeAnotherKindReserves", func() {
		flowID := s.insertFlow("leave_approval", nil, approval.VoidDisabled)

		_, err := s.handler.Handle(s.ctx, command.AssignFlowBusinessKindCmd{FlowID: flowID, BusinessKind: "order"})
		s.Assert().ErrorIs(err, approval.ErrFlowCodeReserved("leave_approval", "leave"),
			"A code a single-flow kind declares must not go to another kind's flow")
	})

	s.Run("VoidPolicyTheKindCannotHonor", func() {
		flowID := s.insertFlow("order-void", nil, approval.VoidDirect)

		_, err := s.handler.Handle(s.ctx, command.AssignFlowBusinessKindCmd{FlowID: flowID, BusinessKind: "order"})
		s.Assert().ErrorIs(err, approval.ErrVoidPolicyInvalid, "Voiding a kind needs its voider, so a flow allowing it must not take a kind without one")
		s.Assert().Nil(s.storedKind(flowID), "The flow should stay without a kind")
	})

	s.Run("MissingFlow", func() {
		_, err := s.handler.Handle(s.ctx, command.AssignFlowBusinessKindCmd{FlowID: "missing", BusinessKind: "order"})
		s.Assert().ErrorIs(err, approval.ErrFlowNotFound, "A missing flow should be reported as such")
	})
}
