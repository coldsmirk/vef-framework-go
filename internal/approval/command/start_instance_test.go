package command_test

import (
	"context"
	"fmt"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/contextx"
	"github.com/coldsmirk/vef-framework-go/internal/approval/binding"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/command"
	"github.com/coldsmirk/vef-framework-go/internal/approval/engine"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/internal/eventtest"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
	"github.com/coldsmirk/vef-framework-go/timex"
)

func init() {
	registry.Add(func(env *testx.DBEnv) suite.TestingSuite {
		return &StartInstanceTestSuite{ctx: env.Ctx, db: env.DB}
	})
}

// MockInstanceNoGenerator is a test implementation of InstanceNoGenerator. It
// records the tenant of every number it hands out.
type MockInstanceNoGenerator struct {
	counter int
	tenants []string
}

func (g *MockInstanceNoGenerator) Generate(_ context.Context, tenantID, _ string) (string, error) {
	g.counter++
	g.tenants = append(g.tenants, tenantID)

	return fmt.Sprintf("TEST-%d", g.counter), nil
}

type StubBusinessHandler struct {
	approval.BusinessHandler

	descriptor approval.BusinessKindDescriptor
	action     func(context.Context, orm.DB, *approval.TaskActionContext) (*approval.TaskActionOutcome, error)
	view       func(context.Context, orm.DB, *approval.ViewContext) (any, error)
	submit     func(context.Context, orm.DB, *approval.SubmissionContext) (*approval.Submission, error)
}

func (h StubBusinessHandler) Describe() approval.BusinessKindDescriptor {
	if h.descriptor.Kind != "" {
		return h.descriptor
	}

	return approval.BusinessKindDescriptor{Kind: "order", Label: "Order"}
}

func (h StubBusinessHandler) Submit(ctx context.Context, db orm.DB, sc *approval.SubmissionContext) (*approval.Submission, error) {
	if h.submit != nil {
		return h.submit(ctx, db, sc)
	}

	if sc.BusinessRef == nil {
		return nil, approval.ErrBusinessRefRequired
	}

	return &approval.Submission{BusinessRef: *sc.BusinessRef, FormData: sc.FormData}, nil
}

func (h StubBusinessHandler) OnTaskAction(ctx context.Context, db orm.DB, ac *approval.TaskActionContext) (*approval.TaskActionOutcome, error) {
	return h.action(ctx, db, ac)
}

func (h StubBusinessHandler) View(ctx context.Context, db orm.DB, vc *approval.ViewContext) (any, error) {
	return h.view(ctx, db, vc)
}

func testRegistry(h approval.BusinessHandler) *business.Registry {
	r, err := business.NewRegistry([]approval.BusinessHandler{h}, func(d approval.BusinessKindDescriptor) error {
		return service.NewFlowDefinitionService().ValidateFormFields(d.FormFields)
	})
	if err != nil {
		panic(err)
	}

	return r
}

// StartInstanceTestSuite tests the StartInstanceHandler.
type StartInstanceTestSuite struct {
	suite.Suite

	ctx       context.Context
	db        orm.DB
	handler   cqrs.Handler[command.StartInstanceCmd, *approval.Instance]
	fixture   *FlowFixture
	projector *binding.Projector
}

func (s *StartInstanceTestSuite) SetupSuite() {
	s.fixture = setupApprovalFlow(s.T(), s.ctx, s.db)

	eng := buildTestEngine(s.db)
	validSvc := service.NewValidationService(nil)
	s.projector = binding.NewProjector(binding.NewIdentityResolver(), binding.NewWriter(), nil)

	s.handler = wrapWithBusAndDB(
		s.db,
		eventtest.NewFakeBus(),
		command.NewStartInstanceHandler(s.db, eng, &MockInstanceNoGenerator{}, validSvc,
			testRegistry(StubBusinessHandler{}), s.projector, nil),
	)
}

func (s *StartInstanceTestSuite) TearDownTest() {
	cleanRuntimeData(s.ctx, s.db)
}

func (s *StartInstanceTestSuite) TearDownSuite() {
	cleanAllApprovalData(s.ctx, s.db)
}

func (s *StartInstanceTestSuite) TestStartSuccess() {
	applicant := approval.UserInfo{ID: "user-1", Name: "User One"}
	instance, err := s.handler.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:  "apv-cmd-test-flow",
		Applicant: applicant,
		FormData:  map[string]any{"reason": "test"},
		Caller:    approval.SystemCaller,
	})
	s.Require().NoError(err, "Should start instance without error")
	s.Require().NotNil(instance, "TestStartSuccess should return a non-nil value")

	s.Assert().Equal(approval.InstanceRunning, instance.Status, "Instance should be running")
	s.Assert().Equal("user-1", instance.ApplicantID, "Should set applicant ID")
	s.Assert().NotEmpty(instance.InstanceNo, "Should generate instance number")
	s.Assert().NotEmpty(instance.Title, "Should generate title")

	// Verify action log created
	var logs []approval.ActionLog
	s.Require().NoError(s.db.NewSelect().Model(&logs).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("instance_id", instance.ID) }).
		Scan(s.ctx), "TestStartSuccess should complete without error")
	s.Assert().GreaterOrEqual(len(logs), 1, "Should have at least 1 action log (submit)")
}

func (s *StartInstanceTestSuite) TestStartFlowNotFound() {
	applicant := approval.UserInfo{ID: "user-1", Name: "User One"}
	_, err := s.handler.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:  "non-existent-flow",
		Applicant: applicant,
		Caller:    approval.SystemCaller,
	})
	s.Require().Error(err, "TestStartFlowNotFound should return an error")
	s.Assert().ErrorIs(err, approval.ErrFlowNotFound, "Should return expected error")
}

func (s *StartInstanceTestSuite) TestStartFlowNotActive() {
	// Deactivate the flow
	_, err := s.db.NewUpdate().
		Model((*approval.Flow)(nil)).
		Set("is_active", false).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.fixture.FlowID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "TestStartFlowNotActive should complete without error")

	defer func() {
		_, _ = s.db.NewUpdate().
			Model((*approval.Flow)(nil)).
			Set("is_active", true).
			Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.fixture.FlowID) }).
			Exec(s.ctx)
	}()

	applicant := approval.UserInfo{ID: "user-1", Name: "User One"}
	_, err = s.handler.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:  "apv-cmd-test-flow",
		Applicant: applicant,
		Caller:    approval.SystemCaller,
	})
	s.Require().Error(err, "TestStartFlowNotActive should return an error")
	s.Assert().ErrorIs(err, approval.ErrFlowNotActive, "Should return expected error")
}

func (s *StartInstanceTestSuite) TestStartWithFormData() {
	setPublishedFormFields(s.T(), s.ctx, s.db, s.fixture.VersionID, []approval.FormFieldDefinition{
		{Key: "amount", Kind: approval.FieldNumber, Label: "Amount"},
		{Key: "description", Kind: approval.FieldTextarea, Label: "Description"},
	})
	defer setPublishedFormFields(s.T(), s.ctx, s.db, s.fixture.VersionID, nil)

	applicant := approval.UserInfo{ID: "user-2", Name: "User Two"}
	formData := map[string]any{
		"amount":      1000,
		"description": "Business trip",
	}
	instance, err := s.handler.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:  "apv-cmd-test-flow",
		Applicant: applicant,
		FormData:  formData,
		Caller:    approval.SystemCaller,
	})
	s.Require().NoError(err, "Should start instance with form data")
	s.Require().NotNil(instance, "TestStartWithFormData should return a non-nil value")
	s.Assert().NotNil(instance.FormData, "Should store form data")
}

// TestStartStoresUntouchedBooleanAsFalse pins the boolean contract at the
// write boundary: a switch nobody touched (absent or null) is stored as false,
// so a condition comparing it against false routes, and a required boolean
// must be checked rather than merely present.
func (s *StartInstanceTestSuite) TestStartStoresUntouchedBooleanAsFalse() {
	setPublishedFormFields(s.T(), s.ctx, s.db, s.fixture.VersionID, []approval.FormFieldDefinition{
		{Key: "urgent", Kind: approval.FieldBoolean, Label: "Urgent"},
		{Key: "followUp", Kind: approval.FieldBoolean, Label: "Follow-up"},
		{Key: "consent", Kind: approval.FieldBoolean, Label: "Consent", IsRequired: true},
	})
	defer setPublishedFormFields(s.T(), s.ctx, s.db, s.fixture.VersionID, nil)

	applicant := approval.UserInfo{ID: "user-3", Name: "User Three"}

	s.Run("UntouchedBecomesFalse", func() {
		instance, err := s.handler.Handle(s.ctx, command.StartInstanceCmd{
			FlowCode:  "apv-cmd-test-flow",
			Applicant: applicant,
			FormData:  map[string]any{"followUp": nil, "consent": true},
			Caller:    approval.SystemCaller,
		})
		s.Require().NoError(err, "Should start with an untouched boolean")

		var stored approval.Instance
		s.Require().NoError(s.db.NewSelect().Model(&stored).
			Where(func(cb orm.ConditionBuilder) { cb.PKEquals(instance.ID) }).
			Scan(s.ctx), "Should reload the started instance")
		s.Assert().Equal(false, stored.FormData["urgent"], "An absent boolean should be stored as false")
		s.Assert().Equal(false, stored.FormData["followUp"], "A null boolean should be stored as false")
		s.Assert().Equal(true, stored.FormData["consent"], "An answered boolean should be stored as given")
	})

	s.Run("RequiredMustBeChecked", func() {
		_, err := s.handler.Handle(s.ctx, command.StartInstanceCmd{
			FlowCode:  "apv-cmd-test-flow",
			Applicant: applicant,
			FormData:  map[string]any{"consent": false},
			Caller:    approval.SystemCaller,
		})

		var re result.Error
		s.Require().ErrorAs(err, &re, "An unchecked required boolean should fail validation")
		s.Assert().Equal(approval.ErrCodeFormValidationFailed, re.Code, "Should carry the form validation error code")
	})
}

// TestStartHonorsStartNodePermissions pins that the server, not the page,
// decides what an applicant submits: a field the start node keeps from them is
// neither required of them nor taken from them, and one it marks required must
// be filled even where the form leaves it optional.
func (s *StartInstanceTestSuite) TestStartHonorsStartNodePermissions() {
	setPublishedFormFields(s.T(), s.ctx, s.db, s.fixture.VersionID, []approval.FormFieldDefinition{
		{Key: "reason", Kind: approval.FieldInput, Label: "Reason"},
		{Key: "approvedAmount", Kind: approval.FieldNumber, Label: "Approved amount", IsRequired: true},
		{Key: "riskLevel", Kind: approval.FieldInput, Label: "Risk level", IsRequired: true},
	})
	setStartFieldPermissions(s.T(), s.ctx, s.db, s.fixture.VersionID, map[string]approval.Permission{
		"reason":         approval.PermissionRequired,
		"approvedAmount": approval.PermissionVisible,
		"riskLevel":      approval.PermissionHidden,
	})

	defer func() {
		setPublishedFormFields(s.T(), s.ctx, s.db, s.fixture.VersionID, nil)
		setStartFieldPermissions(s.T(), s.ctx, s.db, s.fixture.VersionID, nil)
	}()

	start := func(formData map[string]any) (*approval.Instance, error) {
		return s.handler.Handle(s.ctx, command.StartInstanceCmd{
			FlowCode:  "apv-cmd-test-flow",
			Applicant: approval.UserInfo{ID: "user-permissions", Name: "Applicant"},
			FormData:  formData,
			Caller:    approval.SystemCaller,
		})
	}

	s.Run("DropsWhatTheApplicantMayNotWrite", func() {
		instance, err := start(map[string]any{"reason": "Travel", "approvedAmount": 9999, "riskLevel": "low"})
		s.Require().NoError(err, "Fields kept from the applicant must not be required of them")

		var stored approval.Instance
		s.Require().NoError(s.db.NewSelect().Model(&stored).
			Where(func(cb orm.ConditionBuilder) { cb.PKEquals(instance.ID) }).
			Scan(s.ctx), "Should reload the started instance")
		s.Assert().Equal(map[string]any{"reason": "Travel"}, stored.FormData, "Only the writable field should be stored")
	})

	s.Run("EnforcesRequired", func() {
		_, err := start(map[string]any{"reason": " "})

		var re result.Error
		s.Require().ErrorAs(err, &re, "A field the start node requires must be filled")
		s.Assert().Equal(approval.ErrCodeFormValidationFailed, re.Code, "Should carry the form validation error code")
	})
}

func (s *StartInstanceTestSuite) TestStartShouldRenderTemplateWithCompatibleKeys() {
	defer func() {
		_, err := s.db.NewUpdate().
			Model((*approval.Flow)(nil)).
			Set("instance_title_template", "apv-cmd-test {{.instanceNo}}").
			Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.fixture.FlowID) }).
			Exec(s.ctx)
		s.Require().NoError(err, "Should restore default instance title template")
	}()

	_, err := s.db.NewUpdate().
		Model((*approval.Flow)(nil)).
		Set("instance_title_template", "{{.instanceNo}}-{{.applicantName}}-{{.flowCode}}-{{index .formData \"reason\"}}").
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.fixture.FlowID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should update instance title template")

	applicant := approval.UserInfo{ID: "user-template", Name: "Template User"}
	instance, err := s.handler.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:  "apv-cmd-test-flow",
		Applicant: applicant,
		FormData:  map[string]any{"reason": "Travel"},
		Caller:    approval.SystemCaller,
	})
	s.Require().NoError(err, "Should start instance with lowerCamel title template keys")
	// Build the expectation from the generated instance number: the mock
	// generator's counter is shared across the whole suite, so a hard-coded
	// "TEST-1" would couple this test to its alphabetical position.
	s.Assert().Equal(instance.InstanceNo+"-Template User-apv-cmd-test-flow-Travel", instance.Title, "Should render lowerCamel template keys consistently")
}

func (s *StartInstanceTestSuite) TestStartShouldRejectInvalidFormDataBySchema() {
	setPublishedFormFields(s.T(), s.ctx, s.db, s.fixture.VersionID, []approval.FormFieldDefinition{
		{Key: "reason", Kind: approval.FieldInput, Label: "Reason", IsRequired: true},
	})
	defer setPublishedFormFields(s.T(), s.ctx, s.db, s.fixture.VersionID, nil)

	_, err := s.handler.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:  "apv-cmd-test-flow",
		Applicant: approval.UserInfo{ID: "user-invalid", Name: "Invalid User"},
		FormData:  map[string]any{"unknown": "value"},
		Caller:    approval.SystemCaller,
	})
	s.Require().Error(err, "Should reject form data that violates form schema")

	var re result.Error
	require.ErrorAs(s.T(), err, &re, "Should return business error")
	s.Assert().Equal(approval.ErrCodeFormValidationFailed, re.Code, "Should return form validation error code")
}

// businessBindingForTable builds a complete business binding — full
// linkage-column set — targeting table.
func businessBindingForTable(table string) *approval.BusinessBindingConfig {
	instanceID, startedAt, finishedAt := "apv_instance_id", "apv_started_at", "apv_finished_at"

	return &approval.BusinessBindingConfig{
		TableName:        table,
		KeyColumns:       []string{"id"},
		StatusColumn:     "approval_status",
		InstanceIDColumn: &instanceID,
		StartedAtColumn:  &startedAt,
		FinishedAtColumn: &finishedAt,
	}
}

// flipFlowToBusinessBinding makes the fixture flow a business flow whose
// published version froze a binding to table, and returns a restore func for
// the form-flow baseline.
func (s *StartInstanceTestSuite) flipFlowToBusinessBinding(table string) func() {
	s.T().Helper()

	kind := approval.BusinessKind("order")
	_, err := s.db.NewUpdate().Model((*approval.Flow)(nil)).Set("business_kind", kind).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.fixture.FlowID) }).Exec(s.ctx)
	s.Require().NoError(err, "Should make the fixture flow a business flow")
	_, err = s.db.NewUpdate().
		Model((*approval.FlowVersion)(nil)).
		Set("business_kind", kind).Set("business_binding", businessBindingForTable(table)).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.fixture.VersionID) }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should freeze the binding into the published version")

	return func() {
		_, _ = s.db.NewUpdate().
			Model((*approval.Flow)(nil)).
			Set("business_kind", nil).
			Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.fixture.FlowID) }).
			Exec(s.ctx)
		_, _ = s.db.NewUpdate().
			Model((*approval.FlowVersion)(nil)).
			Set("business_kind", nil).Set("business_binding", nil).
			Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.fixture.VersionID) }).
			Exec(s.ctx)
	}
}

func (s *StartInstanceTestSuite) TestStartBusinessLinkageWriteBack() {
	_, err := s.db.NewRaw(`CREATE TABLE biz_start_order (
		id VARCHAR(64) PRIMARY KEY,
		approval_status VARCHAR(32),
		apv_instance_id VARCHAR(32),
		apv_started_at TIMESTAMP,
		apv_finished_at TIMESTAMP
	)`).Exec(s.ctx)
	s.Require().NoError(err, "Should create the business table")

	defer func() { _, _ = s.db.NewRaw(`DROP TABLE biz_start_order`).Exec(s.ctx) }()

	// The row carries leftovers from a previous approval round so the test can
	// prove the started projection overwrites and clears them.
	_, err = s.db.NewRaw(`INSERT INTO biz_start_order (id, approval_status, apv_instance_id, apv_finished_at)
		VALUES ('ord-1', 'rejected', 'inst-old', CURRENT_TIMESTAMP)`).Exec(s.ctx)
	s.Require().NoError(err, "Should seed the business row")

	restore := s.flipFlowToBusinessBinding("biz_start_order")
	defer restore()

	ref := "ord-1"
	instance, err := s.handler.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:    "apv-cmd-test-flow",
		Applicant:   approval.UserInfo{ID: "user-1", Name: "User One"},
		BusinessRef: &ref,
		Caller:      approval.SystemCaller,
	})
	s.Require().NoError(err, "Should start a business-bound instance")

	var (
		status, instanceID            string
		startedAtNull, finishedAtNull bool
	)

	s.Require().NoError(s.db.NewRaw(`SELECT approval_status, COALESCE(apv_instance_id, ''),
		apv_started_at IS NULL, apv_finished_at IS NULL
		FROM biz_start_order WHERE id = 'ord-1'`).
		Scan(s.ctx, &status, &instanceID, &startedAtNull, &finishedAtNull),
		"Should read back the business row")

	s.Assert().Equal("running", status, "Business status should flip to running at initiation")
	s.Assert().Equal(instance.ID, instanceID, "Business row should carry the new instance id")
	s.Assert().False(startedAtNull, "Business row should carry the start time")
	s.Assert().True(finishedAtNull, "The finish time left by the previous round should be cleared")
}

func (s *StartInstanceTestSuite) TestBusinessHandlerAllocatesReference() {
	_, err := s.db.NewRaw(`CREATE TABLE biz_provider_order (
		id VARCHAR(64) PRIMARY KEY,
		approval_status VARCHAR(32),
		apv_instance_id VARCHAR(32),
		apv_started_at TIMESTAMP,
		apv_finished_at TIMESTAMP
	)`).Exec(s.ctx)

	s.Require().NoError(err, "Should create the provider-backed business table")
	defer func() { _, _ = s.db.NewRaw(`DROP TABLE biz_provider_order`).Exec(s.ctx) }()

	_, err = s.db.NewRaw(`INSERT INTO biz_provider_order (id, approval_status)
		VALUES ('ord-provider', 'submitted')`).Exec(s.ctx)
	s.Require().NoError(err, "Should seed the provider-backed business row")

	restore := s.flipFlowToBusinessBinding("biz_provider_order")
	defer restore()

	handler := wrapWithBusAndDB(
		s.db,
		eventtest.NewFakeBus(),
		command.NewStartInstanceHandler(
			s.db,
			buildTestEngine(s.db),
			new(MockInstanceNoGenerator),
			service.NewValidationService(nil),
			testRegistry(StubBusinessHandler{submit: func(_ context.Context, _ orm.DB, sc *approval.SubmissionContext) (*approval.Submission, error) {
				s.NotEmpty(sc.InstanceID, "ID must be allocated before submission")

				return &approval.Submission{BusinessRef: "ord-provider"}, nil
			}}),
			s.projector,
			nil,
		),
	)

	blankRef := "   "
	instance, err := handler.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:    "apv-cmd-test-flow",
		Applicant:   approval.UserInfo{ID: "provider-user", Name: "Provider User"},
		BusinessRef: &blankRef,
		Caller:      approval.SystemCaller,
	})
	s.Require().NoError(err, "Provider should replace a whitespace-only business reference")
	s.Require().NotNil(instance.BusinessRef, "Provider reference should persist on the instance")
	s.Assert().Equal("ord-provider", *instance.BusinessRef,
		"Provider reference should replace the semantically empty caller value")

	var status, owner string
	s.Require().NoError(s.db.NewRaw(`SELECT approval_status, apv_instance_id
		FROM biz_provider_order WHERE id = 'ord-provider'`).Scan(s.ctx, &status, &owner),
		"Should read the provider-backed business row")
	s.Assert().Equal("running", status, "Provider-backed target should receive the running state")
	s.Assert().Equal(instance.ID, owner, "Provider-backed target should receive the instance fence")
}

func (s *StartInstanceTestSuite) TestStartRollsBackWhenLinkageWriteFails() {
	// The flow points at a table that does not exist, so the synchronous
	// started write-back fails inside the start transaction and the whole
	// initiation must roll back — no instance may survive.
	restore := s.flipFlowToBusinessBinding("biz_missing_table")
	defer restore()

	ref := "ord-x"
	err := s.db.RunInTx(s.ctx, func(txCtx context.Context, tx orm.DB) error {
		_, handleErr := s.handler.Handle(contextx.SetDB(txCtx, tx), command.StartInstanceCmd{
			FlowCode:    "apv-cmd-test-flow",
			Applicant:   approval.UserInfo{ID: "user-1", Name: "User One"},
			BusinessRef: &ref,
			Caller:      approval.SystemCaller,
		})

		return handleErr
	})
	s.Require().Error(err, "Start must fail when the linkage write-back fails")

	count, countErr := s.db.NewSelect().
		Model((*approval.Instance)(nil)).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("business_ref", "ord-x") }).
		Count(s.ctx)
	s.Require().NoError(countErr, "Should count instances after the failed start")
	s.Assert().Zero(count, "The rolled-back initiation must not leave an instance behind")
}

func (s *StartInstanceTestSuite) TestBusinessTargetOwnershipAndStaleInstanceFencing() {
	_, err := s.db.NewRaw(`CREATE TABLE biz_owned_order (
		id VARCHAR(64) PRIMARY KEY,
		approval_status VARCHAR(32),
		apv_instance_id VARCHAR(32),
		apv_started_at TIMESTAMP,
		apv_finished_at TIMESTAMP
	)`).Exec(s.ctx)

	s.Require().NoError(err, "Should create the ownership-fencing business table")
	defer func() { _, _ = s.db.NewRaw(`DROP TABLE biz_owned_order`).Exec(s.ctx) }()

	_, err = s.db.NewRaw(`INSERT INTO biz_owned_order (id, approval_status)
		VALUES ('ord-owned', 'submitted')`).Exec(s.ctx)
	s.Require().NoError(err, "Should seed the ownership-fencing business row")

	restore := s.flipFlowToBusinessBinding("biz_owned_order")
	defer restore()

	ref := "ord-owned"
	first, err := s.handler.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:    "apv-cmd-test-flow",
		Applicant:   approval.UserInfo{ID: "owner-1", Name: "Owner One"},
		BusinessRef: &ref,
		Caller:      approval.SystemCaller,
	})
	s.Require().NoError(err, "First approval should claim the business target")

	err = s.db.RunInTx(s.ctx, func(txCtx context.Context, tx orm.DB) error {
		_, startErr := s.handler.Handle(contextx.SetDB(txCtx, tx), command.StartInstanceCmd{
			FlowCode:    "apv-cmd-test-flow",
			Applicant:   approval.UserInfo{ID: "owner-2", Name: "Owner Two"},
			BusinessRef: &ref,
			Caller:      approval.SystemCaller,
		})

		return startErr
	})
	s.Require().ErrorIs(err, approval.ErrBindingTargetBusy,
		"A non-final owner should block another approval for the same business record")

	count, err := s.db.NewSelect().Model((*approval.Instance)(nil)).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("business_ref", ref) }).Count(s.ctx)
	s.Require().NoError(err, "Should count business-bound instances after the rejected claim")
	s.Assert().Equal(int64(1), count, "Rejected target claim should roll its instance back")

	finishedAt := timex.Now()
	first.Status = approval.InstanceApproved
	first.FinishedAt = &finishedAt
	_, err = s.db.NewUpdate().Model(first).Select("status", "finished_at").WherePK().Exec(s.ctx)
	s.Require().NoError(err, "Test setup should close the first approval instance")

	second, err := s.handler.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:    "apv-cmd-test-flow",
		Applicant:   approval.UserInfo{ID: "owner-2", Name: "Owner Two"},
		BusinessRef: &ref,
		Caller:      approval.SystemCaller,
	})
	s.Require().NoError(err, "A completed owner should allow a new approval round to claim the target")

	var status, owner string
	s.Require().NoError(s.db.NewRaw(`SELECT approval_status, apv_instance_id
		FROM biz_owned_order WHERE id = 'ord-owned'`).Scan(s.ctx, &status, &owner),
		"Should read the re-owned business row")
	s.Assert().Equal("running", status, "New approval round should project its running state")
	s.Assert().Equal(second.ID, owner, "New approval round should replace the business owner fence")

	first.Status = approval.InstanceRejected
	first.FinishedAt = &finishedAt
	s.Require().NoError(s.projector.Project(s.ctx, s.db, first),
		"A stale instance transition should be ignored after target ownership changes")

	s.Require().NoError(s.db.NewRaw(`SELECT approval_status, apv_instance_id
		FROM biz_owned_order WHERE id = 'ord-owned'`).Scan(s.ctx, &status, &owner),
		"Should read the business row after the stale projection attempt")
	s.Assert().Equal("running", status, "Stale instance must not overwrite the new owner's state")
	s.Assert().Equal(second.ID, owner, "Stale instance must not overwrite the new owner fence")
}

func (s *StartInstanceTestSuite) TestEventualImmediateCompletionProjectsOnlyLatestState() {
	_, err := s.db.NewRaw(`CREATE TABLE biz_eventual_final (
		id VARCHAR(64) PRIMARY KEY,
		approval_status VARCHAR(32),
		apv_instance_id VARCHAR(32),
		apv_started_at TIMESTAMP,
		apv_finished_at TIMESTAMP
	)`).Exec(s.ctx)

	s.Require().NoError(err, "Should create the eventual-completion business table")
	defer func() { _, _ = s.db.NewRaw(`DROP TABLE biz_eventual_final`).Exec(s.ctx) }()

	_, err = s.db.NewRaw(`INSERT INTO biz_eventual_final (id, approval_status)
		VALUES ('ord-final', 'submitted')`).Exec(s.ctx)
	s.Require().NoError(err, "Should seed the eventual-completion business row")

	fixture := deployAndPublishFlow(s.T(), s.ctx, s.db, "binding-eventual-final", simpleFlowDef())
	businessBinding := businessBindingForTable("biz_eventual_final")
	kind := approval.BusinessKind("order")
	_, err = s.db.NewUpdate().Model((*approval.Flow)(nil)).Set("business_kind", kind).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(fixture.FlowID) }).Exec(s.ctx)
	s.Require().NoError(err, "Should make the immediate-completion flow a business flow")
	_, err = s.db.NewUpdate().Model((*approval.FlowVersion)(nil)).
		Set("business_kind", kind).Set("business_binding", businessBinding).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(fixture.VersionID) }).Exec(s.ctx)
	s.Require().NoError(err, "Should configure the published binding snapshot")

	cfg := &config.ApprovalConfig{BusinessBinding: config.ApprovalBusinessBindingConfig{
		Consistency: config.ApprovalBindingEventual,
		BatchSize:   10,
	}}
	projector := binding.NewProjector(binding.NewIdentityResolver(), binding.NewWriter(), cfg)
	hooks := engine.NewLifecycleHookRunner(projector, nil, nil)
	eng := buildTestEngineWithHooks(s.db, hooks)
	start := wrapWithBusAndDB(s.db, eventtest.NewFakeBus(), command.NewStartInstanceHandler(
		s.db,
		eng,
		&MockInstanceNoGenerator{},
		service.NewValidationService(nil),
		testRegistry(StubBusinessHandler{}),
		projector,
		nil,
	))

	ref := "ord-final"
	instance, err := start.Handle(s.ctx, command.StartInstanceCmd{
		FlowCode:    "binding-eventual-final-flow",
		Applicant:   approval.UserInfo{ID: "final-user", Name: "Final User"},
		BusinessRef: &ref,
		Caller:      approval.SystemCaller,
	})
	s.Require().NoError(err, "Immediate-completion instance should commit its desired projection")
	s.Assert().Equal(approval.InstanceApproved, instance.Status, "Start-to-end flow should finish as approved")
	s.Require().NotNil(instance.BusinessProjectionID, "Business-bound instance should link to its projection")

	projection := new(approval.BusinessProjection)
	projection.ID = *instance.BusinessProjectionID
	s.Require().NoError(s.db.NewSelect().Model(projection).WherePK().Scan(s.ctx),
		"Should load the immediate-completion projection")
	s.Assert().Equal(approval.InstanceApproved, projection.DesiredStatus,
		"Projection should retain only the latest final desired state")
	s.Assert().Equal(int64(2), projection.DesiredRevision,
		"Running bind and final transition should advance one durable target revision")
	s.Assert().Zero(projection.AppliedRevision,
		"Eventual mode should not write the business row inside the approval action")
	s.Require().NotNil(projection.NextAttemptAt,
		"A pending eventual revision should be immediately eligible for worker convergence")

	var status, owner string
	s.Require().NoError(s.db.NewRaw(`SELECT approval_status, COALESCE(apv_instance_id, '')
		FROM biz_eventual_final WHERE id = 'ord-final'`).Scan(s.ctx, &status, &owner),
		"Should read the business row before worker convergence")
	s.Assert().Equal("submitted", status, "Approval commit should not synchronously mutate eventual business state")
	s.Assert().Empty(owner, "Approval commit should not synchronously stamp eventual ownership")

	worker := binding.NewWorker(s.db, eventtest.NewFakeBus(), binding.NewWriter(), cfg)
	processed, err := worker.ProcessPending(s.ctx)
	s.Require().NoError(err, "Eventual worker should apply the latest desired state")
	s.Assert().Equal(1, processed, "Eventual worker should process the one pending target")

	s.Require().NoError(s.db.NewRaw(`SELECT approval_status, apv_instance_id
		FROM biz_eventual_final WHERE id = 'ord-final'`).Scan(s.ctx, &status, &owner),
		"Should read the converged business row")
	s.Assert().Equal("approved", status, "Worker should project the final state without an intermediate running write")
	s.Assert().Equal(instance.ID, owner, "Worker should stamp the final instance owner")
}
