package command_test

import (
	"context"

	"github.com/stretchr/testify/suite"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/command"
	"github.com/coldsmirk/vef-framework-go/internal/approval/shared"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/orm"
)

func init() {
	registry.Add(func(env *testx.DBEnv) suite.TestingSuite {
		return &UpdateFlowTestSuite{
			ctx: env.Ctx,
			db:  env.DB,
		}
	})
}

// UpdateFlowTestSuite tests the UpdateFlowHandler.
type UpdateFlowTestSuite struct {
	suite.Suite

	ctx        context.Context
	db         orm.DB
	handler    *command.UpdateFlowHandler
	categoryID string
	flowID     string
}

func (s *UpdateFlowTestSuite) SetupSuite() {
	category := &approval.FlowCategory{
		TenantID: "default",
		Code:     "test-update",
		Name:     "Test Update Category",
	}
	_, err := s.db.NewInsert().Model(category).Exec(s.ctx)
	s.Require().NoError(err, "Should insert test category")
	s.categoryID = category.ID

	flow := &approval.Flow{
		TenantID:               "tenant-1",
		CategoryID:             s.categoryID,
		Code:                   "original-flow",
		Name:                   "Original Flow",
		IsAllInitiationAllowed: false,
		InstanceTitleTemplate:  "Original Template",
		IsActive:               true,
	}
	_, err = s.db.NewInsert().Model(flow).Exec(s.ctx)
	s.Require().NoError(err, "Should insert test flow")
	s.flowID = flow.ID

	initiator := &approval.FlowInitiator{
		FlowID: s.flowID,
		Kind:   approval.InitiatorUser,
		IDs:    []string{"user-old"},
	}
	_, err = s.db.NewInsert().Model(initiator).Exec(s.ctx)
	s.Require().NoError(err, "Should insert test initiator")

	s.handler = command.NewUpdateFlowHandler(s.db, mustInitiatorComposite(nil), testRegistry(StubBusinessHandler{}), nil)
}

func (s *UpdateFlowTestSuite) TearDownTest() {
	// Reset flow to original state and remove test initiators.
	_, _ = s.db.NewUpdate().
		Model((*approval.Flow)(nil)).
		Set("name", "Original Flow").
		Set("icon", nil).
		Set("description", nil).
		Set("labels", nil).
		Set("admin_user_ids", nil).
		Set("is_all_initiation_allowed", false).
		Set("instance_title_template", "Original Template").
		Set("business_kind", nil).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.flowID) }).
		Exec(s.ctx)
	_, _ = s.db.NewDelete().
		Model((*approval.FlowInitiator)(nil)).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("flow_id", s.flowID) }).
		Exec(s.ctx)
	// Re-insert original initiator.
	_, _ = s.db.NewInsert().Model(&approval.FlowInitiator{
		FlowID: s.flowID,
		Kind:   approval.InitiatorUser,
		IDs:    []string{"user-old"},
	}).Exec(s.ctx)
}

func (s *UpdateFlowTestSuite) TearDownSuite() {
	deleteAll(s.ctx, s.db, (*approval.FlowInitiator)(nil), (*approval.Flow)(nil), (*approval.FlowCategory)(nil))
}

func (s *UpdateFlowTestSuite) TestUpdateFlowSuccess() {
	icon := "new-icon"
	desc := "Updated description"

	cmd := command.UpdateFlowCmd{
		FlowID:                 s.flowID,
		Name:                   "Updated Flow",
		Icon:                   &icon,
		Description:            &desc,
		AdminUserIDs:           []string{"admin-1", "admin-2"},
		IsAllInitiationAllowed: false,
		InstanceTitleTemplate:  "Updated Template",
		Initiators: []shared.CreateFlowInitiatorCmd{
			{Kind: approval.InitiatorRole, IDs: []string{"role-new"}},
		},
	}

	result, err := s.handler.Handle(s.ctx, cmd)
	s.Require().NoError(err, "Should update flow without error")
	s.Require().NotNil(result, "Should return updated flow")

	s.Assert().Equal("Updated Flow", result.Name, "Should update Name")
	s.Assert().Equal(&icon, result.Icon, "Should update Icon")
	s.Assert().Equal(&desc, result.Description, "Should update Description")
	s.Assert().Equal([]string{"admin-1", "admin-2"}, result.AdminUserIDs, "Should update AdminUserIDs")
	s.Assert().False(result.IsAllInitiationAllowed,
		"A flow carrying initiator rules must stay restricted — the two are mutually exclusive")
	s.Assert().Equal("Updated Template", result.InstanceTitleTemplate, "Should update InstanceTitleTemplate")

	var initiators []approval.FlowInitiator

	err = s.db.NewSelect().
		Model(&initiators).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_id", s.flowID)
		}).
		Scan(s.ctx)
	s.Require().NoError(err, "Should query initiators")
	s.Require().Len(initiators, 1, "Should have one initiator after update")
	s.Assert().Equal(approval.InitiatorRole, initiators[0].Kind, "Should update initiator kind")
	s.Assert().Equal([]string{"role-new"}, initiators[0].IDs, "Should update initiator IDs")
}

func (s *UpdateFlowTestSuite) TestUpdateFlowLabels() {
	reload := func() approval.Flow {
		var stored approval.Flow

		stored.ID = s.flowID
		err := s.db.NewSelect().Model(&stored).WherePK().Scan(s.ctx)
		s.Require().NoError(err, "Should reload flow")

		return stored
	}

	baseCmd := func() command.UpdateFlowCmd {
		return command.UpdateFlowCmd{
			IsAllInitiationAllowed: true,
			FlowID:                 s.flowID,
			Name:                   "Original Flow",
			InstanceTitleTemplate:  "Original Template",
		}
	}

	s.Run("ReplacesLabels", func() {
		cmd := baseCmd()
		cmd.Labels = map[string]string{"app": "crm"}
		_, err := s.handler.Handle(s.ctx, cmd)
		s.Require().NoError(err, "Should update flow with labels")
		s.Assert().Equal(map[string]string{"app": "crm"}, reload().Labels, "Labels should be persisted")

		cmd = baseCmd()
		cmd.Labels = map[string]string{"app": "erp", "mobile": "true"}
		_, err = s.handler.Handle(s.ctx, cmd)
		s.Require().NoError(err, "Should update flow again")
		s.Assert().Equal(map[string]string{"app": "erp", "mobile": "true"}, reload().Labels,
			"Update should fully replace the previous label set, not merge into it")
	})

	s.Run("OmittedLabelsClear", func() {
		_, err := s.handler.Handle(s.ctx, baseCmd())
		s.Require().NoError(err, "Should update flow without labels")
		s.Assert().Empty(reload().Labels, "Update is full-replace: omitting labels clears the stored set")
	})

	s.Run("RejectsInvalidLabelKey", func() {
		cmd := baseCmd()
		cmd.Labels = map[string]string{"app.id": "crm"}
		_, err := s.handler.Handle(s.ctx, cmd)
		s.Require().ErrorIs(err, approval.ErrInvalidFlowLabel,
			"A dotted label key must be rejected at save time — it would silently escape the label filter")
	})
}

func (s *UpdateFlowTestSuite) TestUpdateFlowNotFound() {
	cmd := command.UpdateFlowCmd{
		FlowID:                 "non-existent-flow-id",
		Name:                   "Updated Flow",
		IsAllInitiationAllowed: true,
		InstanceTitleTemplate:  "Template",
	}

	_, err := s.handler.Handle(s.ctx, cmd)
	s.Require().Error(err, "Should return error for non-existent flow")
	s.Assert().ErrorIs(err, approval.ErrFlowNotFound, "Should return ErrFlowNotFound")
}

func (s *UpdateFlowTestSuite) TestUpdateAllFields() {
	icon := "all-fields-icon"
	desc := "All fields description"

	cmd := command.UpdateFlowCmd{
		FlowID:                 s.flowID,
		Name:                   "All Fields Updated",
		Icon:                   &icon,
		Description:            &desc,
		AdminUserIDs:           []string{"admin-all"},
		IsAllInitiationAllowed: false,
		InstanceTitleTemplate:  "All Fields Template",
		Initiators: []shared.CreateFlowInitiatorCmd{
			{Kind: approval.InitiatorUser, IDs: []string{"user-all-1"}},
			{Kind: approval.InitiatorRole, IDs: []string{"role-all-1"}},
		},
	}

	result, err := s.handler.Handle(s.ctx, cmd)
	s.Require().NoError(err, "Should update all fields without error")

	s.Assert().Equal("All Fields Updated", result.Name, "Name should be updated")
	s.Assert().Equal(&icon, result.Icon, "Icon should be updated")
	s.Assert().Equal(&desc, result.Description, "Description should be updated")
	s.Assert().Equal([]string{"admin-all"}, result.AdminUserIDs, "AdminUserIDs should be updated")
	s.Assert().False(result.IsAllInitiationAllowed,
		"A flow carrying initiator rules must stay restricted — the two are mutually exclusive")
	s.Assert().Equal("All Fields Template", result.InstanceTitleTemplate, "InstanceTitleTemplate should be updated")

	var initiators []approval.FlowInitiator

	err = s.db.NewSelect().
		Model(&initiators).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_id", s.flowID)
		}).
		OrderBy("kind").
		Scan(s.ctx)
	s.Require().NoError(err, "Should query initiators")
	s.Require().Len(initiators, 2, "Should have two initiators")
}

// TestUpdateFlowKeepsBusinessKind pins the kind as fixed at creation, like the
// code: an update carries no kind, and saving leaves the stored one in place.
func (s *UpdateFlowTestSuite) TestUpdateFlowKeepsBusinessKind() {
	_, err := s.db.NewUpdate().Model((*approval.Flow)(nil)).Set("business_kind", "order").
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.flowID) }).Exec(s.ctx)
	s.Require().NoError(err, "Should make the flow a business flow")

	result, err := s.handler.Handle(s.ctx, command.UpdateFlowCmd{
		FlowID:                 s.flowID,
		Name:                   "Renamed Business Flow",
		IsAllInitiationAllowed: true,
		InstanceTitleTemplate:  "Template",
	})
	s.Require().NoError(err, "Should update a business flow")
	s.Assert().Equal(new(approval.BusinessKind("order")), result.BusinessKind, "The returned flow should keep its kind")

	var flow approval.Flow

	flow.ID = s.flowID
	s.Require().NoError(s.db.NewSelect().Model(&flow).WherePK().Scan(s.ctx), "Should reload the flow")
	s.Assert().Equal(new(approval.BusinessKind("order")), flow.BusinessKind, "The stored kind should be untouched")
}

// TestUpdateFlowRejectsBrokenIdentity pins that a flow saved before its kind
// declared a code — which business code can never start — cannot be saved
// again until it is replaced by a flow under the declared code.
func (s *UpdateFlowTestSuite) TestUpdateFlowRejectsBrokenIdentity() {
	leave := approval.BusinessKind("leave")
	handler := command.NewUpdateFlowHandler(s.db, mustInitiatorComposite(nil), testRegistry(StubBusinessHandler{
		descriptor: approval.BusinessKindDescriptor{Kind: leave, Label: "Leave", FlowCode: "leave_approval"},
	}), nil)

	_, err := s.db.NewUpdate().Model((*approval.Flow)(nil)).Set("business_kind", string(leave)).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.flowID) }).Exec(s.ctx)
	s.Require().NoError(err, "Should give the flow a single-flow kind under another code")

	_, err = handler.Handle(s.ctx, command.UpdateFlowCmd{
		FlowID:                 s.flowID,
		Name:                   "Leave",
		IsAllInitiationAllowed: true,
		InstanceTitleTemplate:  "Template",
	})
	s.Assert().ErrorIs(err, approval.ErrFlowCodeMismatch(leave, "leave_approval"), "A flow its kind's code does not name must not be saved again")
}

func (s *UpdateFlowTestSuite) TestUpdateFlowRejectsInvalidEnums() {
	// A restricted flow is what reaches the per-rule checks: rules alongside
	// open initiation are refused as incoherent before any kind is examined.
	s.Run("InitiatorKind", func() {
		_, err := s.handler.Handle(s.ctx, command.UpdateFlowCmd{
			FlowID:                s.flowID,
			Name:                  "Enum Guard Flow",
			InstanceTitleTemplate: "t",
			Initiators: []shared.CreateFlowInitiatorCmd{
				{Kind: "sideways", IDs: []string{"u1"}},
			},
		})
		s.Require().ErrorIs(err, approval.ErrInvalidInitiatorKind,
			"An initiator kind no resolver is registered for would silently never match and must be rejected")
	})
}
