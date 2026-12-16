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
		return &CreateFlowTestSuite{
			ctx: env.Ctx,
			db:  env.DB,
		}
	})
}

// CreateFlowTestSuite tests the CreateFlowHandler.
type CreateFlowTestSuite struct {
	suite.Suite

	ctx         context.Context
	db          orm.DB
	handler     *command.CreateFlowHandler
	categoryIDs map[string]string
}

// categoryOf returns a category owned by tenantID, inserting it on first use:
// a flow is only ever created under a category of its own tenant.
func (s *CreateFlowTestSuite) categoryOf(tenantID string) string {
	if id, ok := s.categoryIDs[tenantID]; ok {
		return id
	}

	category := &approval.FlowCategory{TenantID: tenantID, Code: "test-" + tenantID, Name: "Test Category"}
	_, err := s.db.NewInsert().Model(category).Exec(s.ctx)
	s.Require().NoError(err, "Should insert a category of tenant %s", tenantID)

	s.categoryIDs[tenantID] = category.ID

	return category.ID
}

func (s *CreateFlowTestSuite) SetupSuite() {
	category := &approval.FlowCategory{
		TenantID: "default",
		Code:     "test",
		Name:     "Test Category",
	}
	_, err := s.db.NewInsert().Model(category).Exec(s.ctx)
	s.Require().NoError(err, "Should insert test category")

	s.categoryIDs = map[string]string{approval.DefaultTenantID: category.ID}
	s.handler = command.NewCreateFlowHandler(s.db, mustInitiatorComposite(nil), testRegistry(StubBusinessHandler{}), nil)
}

func (s *CreateFlowTestSuite) TearDownSuite() {
	_, err := s.db.NewDelete().
		Model((*approval.FlowCategory)(nil)).
		Where(func(cb orm.ConditionBuilder) {
			cb.IsNotNull("id")
		}).
		Exec(s.ctx)
	s.Require().NoError(err, "Should clean flow categories")
}

func (s *CreateFlowTestSuite) TearDownTest() {
	deleteAll(s.ctx, s.db, (*approval.FlowInitiator)(nil), (*approval.Flow)(nil))
}

func (s *CreateFlowTestSuite) TestCreateFlowSuccess() {
	cmd := command.CreateFlowCmd{
		TenantID:               "tenant-1",
		Code:                   "leave",
		Name:                   "Leave Approval",
		CategoryID:             s.categoryOf("tenant-1"),
		IsAllInitiationAllowed: true,
		InstanceTitleTemplate:  "{{.applicantName}}'s leave request",
	}

	result, err := s.handler.Handle(s.ctx, cmd)
	s.Require().NoError(err, "Should create flow without error")
	s.Require().NotNil(result, "Should return created flow")

	s.Assert().NotEmpty(result.ID, "Should generate flow ID")
	s.Assert().Equal("tenant-1", result.TenantID, "Should set TenantID")
	s.Assert().Equal("leave", result.Code, "Should set Code")
	s.Assert().Equal("Leave Approval", result.Name, "Should set Name")
	s.Assert().Equal(cmd.CategoryID, result.CategoryID, "Should set CategoryID")
	s.Assert().Nil(result.BusinessKind, "Form flow has no business kind")
	s.Assert().True(result.IsAllInitiationAllowed, "Should set IsAllInitiationAllowed")
	s.Assert().True(result.IsActive, "Should default IsActive to true")
	s.Assert().Equal(0, result.CurrentVersion, "Should default CurrentVersion to 0")

	// Verify DB record
	var flow approval.Flow

	flow.ID = result.ID

	err = s.db.NewSelect().
		Model(&flow).
		WherePK().
		Scan(s.ctx)
	s.Require().NoError(err, "Should find flow in DB")
	s.Assert().Equal("leave", flow.Code, "DB record should have correct Code")
}

func (s *CreateFlowTestSuite) TestCreateFlowLabels() {
	s.Run("PersistsLabels", func() {
		cmd := command.CreateFlowCmd{
			IsAllInitiationAllowed: true,
			TenantID:               "tenant-1",
			Code:                   "labeled",
			Name:                   "Labeled Flow",
			CategoryID:             s.categoryOf("tenant-1"),
			InstanceTitleTemplate:  "Test",
			Labels:                 map[string]string{"app": "crm", "mobile": "true"},
		}

		created, err := s.handler.Handle(s.ctx, cmd)
		s.Require().NoError(err, "Should create labeled flow without error")

		// Reload to prove the labels survive the jsonb round trip, not just
		// the in-memory echo of the command.
		var stored approval.Flow

		stored.ID = created.ID
		err = s.db.NewSelect().Model(&stored).WherePK().Scan(s.ctx)
		s.Require().NoError(err, "Should reload created flow")
		s.Assert().Equal(map[string]string{"app": "crm", "mobile": "true"}, stored.Labels,
			"Labels should round-trip through storage")
	})

	s.Run("RejectsInvalidLabelKey", func() {
		cmd := command.CreateFlowCmd{
			IsAllInitiationAllowed: true,
			TenantID:               "tenant-1",
			Code:                   "bad-label",
			Name:                   "Bad Label Flow",
			CategoryID:             s.categoryOf("tenant-1"),
			InstanceTitleTemplate:  "Test",
			Labels:                 map[string]string{"app.id": "crm"},
		}

		_, err := s.handler.Handle(s.ctx, cmd)
		s.Require().ErrorIs(err, approval.ErrInvalidFlowLabel,
			"A dotted label key must be rejected at save time — it would silently escape the label filter")
	})
}

// TestCreateFlowCategoryTenancy pins a flow to a category of its own tenant —
// a shared flow too, under a category of the tenant that owns it — and gives a
// missing or foreign category the same answer.
func (s *CreateFlowTestSuite) TestCreateFlowCategoryTenancy() {
	baseCmd := func(tenantID, code, categoryID string) command.CreateFlowCmd {
		return command.CreateFlowCmd{
			IsAllInitiationAllowed: true,
			TenantID:               tenantID,
			Code:                   code,
			Name:                   "Category Tenancy Flow",
			CategoryID:             categoryID,
			InstanceTitleTemplate:  "Title",
		}
	}

	s.Run("RejectsMissingCategory", func() {
		_, err := s.handler.Handle(s.ctx, baseCmd("tenant-1", "cat-missing", "no-such-category"))
		s.Require().ErrorIs(err, approval.ErrCategoryNotFound, "A missing category must be rejected cleanly")
	})

	s.Run("RejectsCategoryOfAnotherTenant", func() {
		_, err := s.handler.Handle(s.ctx, baseCmd("tenant-1", "cat-foreign", s.categoryOf("tenant-other")))
		s.Require().ErrorIs(err, approval.ErrCategoryNotFound,
			"A category of another tenant must look exactly like a missing one")
	})

	s.Run("RejectsSharedFlowUnderCategoryOfAnotherTenant", func() {
		cmd := baseCmd("tenant-1", "cat-shared-foreign", s.categoryOf("tenant-other"))
		cmd.IsShared = true

		_, err := s.handler.Handle(s.ctx, cmd)
		s.Require().ErrorIs(err, approval.ErrCategoryNotFound,
			"Sharing a flow does not let it sit under another tenant's category")
	})

	s.Run("AcceptsSharedFlowUnderCategoryOfItsTenant", func() {
		cmd := baseCmd("tenant-3", "cat-shared", s.categoryOf("tenant-3"))
		cmd.IsShared = true

		created, err := s.handler.Handle(s.ctx, cmd)
		s.Require().NoError(err, "A shared flow should be created under a category of the tenant owning it")
		s.Assert().Equal("tenant-3", created.TenantID, "A shared flow is owned by the tenant the request names")
		s.Assert().True(created.IsShared, "The flow should be stamped shared")
	})

	s.Run("CreatesInTheRequestedTenant", func() {
		created, err := s.handler.Handle(s.ctx, baseCmd("tenant-2", "cat-requested", s.categoryOf("tenant-2")))
		s.Require().NoError(err, "A flow should be created in the tenant the request names")
		s.Assert().Equal("tenant-2", created.TenantID, "The flow should be stamped with the requested tenant")
	})
}

// TestCreateSharedFlowCode keeps a shared flow's code unique among the shared
// flows of every tenant, while a tenant flow may still take a shared code to
// replace that shared flow within its tenant.
func (s *CreateFlowTestSuite) TestCreateSharedFlowCode() {
	cmd := func(tenantID string, isShared bool) command.CreateFlowCmd {
		return command.CreateFlowCmd{
			IsAllInitiationAllowed: true,
			TenantID:               tenantID,
			IsShared:               isShared,
			Code:                   "shared-code",
			Name:                   "Shared Code Flow",
			CategoryID:             s.categoryOf(tenantID),
			InstanceTitleTemplate:  "Title",
		}
	}

	_, err := s.handler.Handle(s.ctx, cmd("tenant-share-a", true))
	s.Require().NoError(err, "The first shared flow should take the code")

	s.Run("RejectsSecondSharedFlowOfTheCode", func() {
		_, err := s.handler.Handle(s.ctx, cmd("tenant-share-b", true))
		s.Require().ErrorIs(err, approval.ErrSharedFlowCodeExists,
			"Another tenant's shared flow of the code would make the code name two flows")
	})

	s.Run("AcceptsTenantFlowReplacingTheSharedOne", func() {
		_, err := s.handler.Handle(s.ctx, cmd("tenant-share-c", false))
		s.Require().NoError(err, "A tenant flow may take a shared code to replace the shared flow in its tenant")
	})
}

func (s *CreateFlowTestSuite) TestCreateFlowDuplicateCode() {
	cmd := command.CreateFlowCmd{
		IsAllInitiationAllowed: true,
		TenantID:               "tenant-dup",
		Code:                   "unique-code",
		Name:                   "First Flow",
		CategoryID:             s.categoryOf("tenant-dup"),
		InstanceTitleTemplate:  "Title Template",
	}

	_, err := s.handler.Handle(s.ctx, cmd)
	s.Require().NoError(err, "Should create first flow")

	// Same tenant + code → should fail
	cmd.Name = "Second Flow"
	_, err = s.handler.Handle(s.ctx, cmd)
	s.Require().Error(err, "Should reject duplicate code")
	s.Assert().ErrorIs(err, approval.ErrFlowCodeExists, "Should return ErrFlowCodeExists")
}

func (s *CreateFlowTestSuite) TestCreateFlowWithInitiators() {
	cmd := command.CreateFlowCmd{
		TenantID:              "tenant-init",
		Code:                  "with-initiators",
		Name:                  "Flow With Initiators",
		CategoryID:            s.categoryOf("tenant-init"),
		InstanceTitleTemplate: "Template",
		Initiators: []shared.CreateFlowInitiatorCmd{
			{Kind: approval.InitiatorUser, IDs: []string{"user-1", "user-2"}},
			{Kind: approval.InitiatorRole, IDs: []string{"role-admin"}},
		},
	}

	result, err := s.handler.Handle(s.ctx, cmd)
	s.Require().NoError(err, "Should create flow with initiators")

	// Verify initiators in DB
	var initiators []approval.FlowInitiator

	err = s.db.NewSelect().
		Model(&initiators).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_id", result.ID)
		}).
		OrderBy("kind").
		Scan(s.ctx)
	s.Require().NoError(err, "Should query initiators")
	s.Require().Len(initiators, 2, "Should insert two initiators")

	s.Assert().Equal(approval.InitiatorRole, initiators[0].Kind, "Should set first initiator kind")
	s.Assert().Equal([]string{"role-admin"}, initiators[0].IDs, "Should set first initiator IDs")
	s.Assert().Equal(approval.InitiatorUser, initiators[1].Kind, "Should set second initiator kind")
	s.Assert().Equal([]string{"user-1", "user-2"}, initiators[1].IDs, "Should set second initiator IDs")
}

// TestCreateFlowCode pins how a flow gets its code: a single-flow kind's flow
// takes the code the kind declares, and that code belongs to the kind alone.
func (s *CreateFlowTestSuite) TestCreateFlowCode() {
	leave := approval.BusinessKind("leave")
	handler := command.NewCreateFlowHandler(s.db, mustInitiatorComposite(nil), testRegistry(StubBusinessHandler{
		descriptor: approval.BusinessKindDescriptor{Kind: leave, Label: "Leave", FlowCode: "leave_approval"},
	}), nil)
	cmd := func(tenant, code string, kind *approval.BusinessKind) command.CreateFlowCmd {
		return command.CreateFlowCmd{
			IsAllInitiationAllowed: true,
			TenantID:               tenant,
			Code:                   code,
			Name:                   "Leave",
			CategoryID:             s.categoryOf(tenant),
			BusinessKind:           kind,
			InstanceTitleTemplate:  "Title",
		}
	}

	s.Run("SingleFlowKindTakesDeclaredCode", func() {
		flow, err := handler.Handle(s.ctx, cmd("tenant-code-derived", "", &leave))
		s.Require().NoError(err, "A single-flow kind's flow needs no code of its own")
		s.Assert().Equal("leave_approval", flow.Code, "The flow should take the kind's declared code")
	})

	s.Run("SingleFlowKindAcceptsItsCode", func() {
		flow, err := handler.Handle(s.ctx, cmd("tenant-code-repeated", "leave_approval", &leave))
		s.Require().NoError(err, "Repeating the declared code is accepted")
		s.Assert().Equal("leave_approval", flow.Code, "The flow should keep the declared code")
	})

	s.Run("SingleFlowKindRejectsOtherCode", func() {
		_, err := handler.Handle(s.ctx, cmd("tenant-code-other", "my_leave", &leave))
		s.Assert().ErrorIs(err, approval.ErrFlowCodeMismatch(leave, "leave_approval"), "Business code starts the kind by its declared code only")
	})

	s.Run("DeclaredCodeIsReserved", func() {
		_, err := handler.Handle(s.ctx, cmd("tenant-code-reserved", "leave_approval", nil))
		s.Assert().ErrorIs(err, approval.ErrFlowCodeReserved("leave_approval", leave), "A form flow must not take a kind's code")
	})

	s.Run("RequiresCodeWhenKindDeclaresNone", func() {
		for _, code := range []string{"", "  "} {
			_, err := handler.Handle(s.ctx, cmd("tenant-code-missing", code, nil))
			s.Assert().ErrorIs(err, approval.ErrFlowCodeRequired, "A form flow needs a code: %q", code)
		}
	})

	s.Run("RejectsUnknownKind", func() {
		_, err := handler.Handle(s.ctx, cmd("tenant-code-unknown", "x", new(approval.BusinessKind("unknown"))))
		s.Assert().ErrorIs(err, approval.ErrBusinessKindNotRegistered, "A flow cannot serve an unregistered kind")
	})
}

// TestInitiatorPolicyIsExclusive pins the two initiation settings as mutually
// exclusive in both directions. Permission checking short-circuits on
// isAllInitiationAllowed and never reads the rules, so the pairing that used to
// be accepted — open to everyone WITH rules — displayed a restriction that did
// not hold; and a restricted flow with no rules could be started by nobody. The
// invariant also makes an empty initiator list mean exactly "open to everyone",
// which is what lets one query answer who may start a flow.
func (s *CreateFlowTestSuite) TestInitiatorPolicyIsExclusive() {
	baseCmd := func(code string) command.CreateFlowCmd {
		return command.CreateFlowCmd{
			TenantID:              "tenant-policy",
			Code:                  code,
			Name:                  "Initiator Policy Flow",
			CategoryID:            s.categoryOf("tenant-policy"),
			InstanceTitleTemplate: "Template",
		}
	}

	s.Run("RejectsInitiatorsOnAFlowOpenToEveryone", func() {
		cmd := baseCmd("policy-open-with-rules")
		cmd.IsAllInitiationAllowed = true
		cmd.Initiators = []shared.CreateFlowInitiatorCmd{
			{Kind: approval.InitiatorUser, IDs: []string{"user-1"}},
		}

		_, err := s.handler.Handle(s.ctx, cmd)
		s.Require().Error(err, "Rules on an open flow must be rejected")
		s.Assert().ErrorIs(err, approval.ErrInitiatorsNotAllowed,
			"The rejection must name the exclusivity rule")
	})

	s.Run("RejectsARestrictedFlowWithNoInitiators", func() {
		cmd := baseCmd("policy-restricted-empty")
		cmd.IsAllInitiationAllowed = false

		_, err := s.handler.Handle(s.ctx, cmd)
		s.Require().Error(err, "A restricted flow with no rules must be rejected")
		s.Assert().ErrorIs(err, approval.ErrInitiatorsRequired,
			"The rejection must name the missing rules")
	})

	// Rule count is not the invariant: a rule selecting nobody is matched
	// against no applicant, so it leaves the flow unstartable while making the
	// stored list look restricted. The wizard filters these out, so only a
	// direct API call can submit one.
	s.Run("RejectsARestrictedFlowWhoseRuleSelectsNobody", func() {
		cmd := baseCmd("policy-restricted-blank-rule")
		cmd.IsAllInitiationAllowed = false
		cmd.Initiators = []shared.CreateFlowInitiatorCmd{
			{Kind: approval.InitiatorUser, IDs: []string{}},
		}

		_, err := s.handler.Handle(s.ctx, cmd)
		s.Require().Error(err, "A rule selecting nobody must be rejected")
		s.Assert().ErrorIs(err, approval.ErrInitiatorsRequired,
			"An empty rule names nobody, so it fails the same requirement as no rules")
	})

	s.Run("AcceptsAFlowOpenToEveryoneWithoutInitiators", func() {
		cmd := baseCmd("policy-open-clean")
		cmd.IsAllInitiationAllowed = true

		_, err := s.handler.Handle(s.ctx, cmd)
		s.Require().NoError(err, "Open to everyone with no rules is the valid open shape")
	})

	s.Run("AcceptsARestrictedFlowWithInitiators", func() {
		cmd := baseCmd("policy-restricted-rules")
		cmd.IsAllInitiationAllowed = false
		cmd.Initiators = []shared.CreateFlowInitiatorCmd{
			{Kind: approval.InitiatorUser, IDs: []string{"user-1"}},
		}

		_, err := s.handler.Handle(s.ctx, cmd)
		s.Require().NoError(err, "Restricted with rules is the valid restricted shape")
	})
}
