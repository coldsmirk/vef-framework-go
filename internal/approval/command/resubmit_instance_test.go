package command_test

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/stretchr/testify/suite"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/contextx"
	"github.com/coldsmirk/vef-framework-go/internal/approval/command"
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
		return &ResubmitInstanceTestSuite{ctx: env.Ctx, db: env.DB}
	})
}

// ResubmitInstanceTestSuite tests the ResubmitInstanceHandler.
type ResubmitInstanceTestSuite struct {
	suite.Suite

	ctx     context.Context
	db      orm.DB
	handler cqrs.Handler[command.ResubmitInstanceCmd, cqrs.Unit]
	fixture *FlowFixture
}

func (s *ResubmitInstanceTestSuite) SetupSuite() {
	s.fixture = setupApprovalFlow(s.T(), s.ctx, s.db)
	s.handler = wrapWithBusAndDB(s.db, eventtest.NewFakeBus(), command.NewResubmitInstanceHandler(
		s.db,
		buildTestEngine(s.db),
		service.NewValidationService(mustInitiatorComposite(nil)),
		service.NewInstanceService(nil),
		nil, nil,
	))
}

func (s *ResubmitInstanceTestSuite) TearDownTest() {
	cleanRuntimeData(s.ctx, s.db)
}

func (s *ResubmitInstanceTestSuite) TearDownSuite() {
	cleanAllApprovalData(s.ctx, s.db)
}

func (s *ResubmitInstanceTestSuite) TestResubmitClearsFinishedAt() {
	startNodeID := s.fixture.NodeIDs["start-1"]
	s.Require().NotEmpty(startNodeID, "Should have start node")

	finishedAt := timex.Now().AddHours(-2)
	instance := &approval.Instance{
		TenantID:      "default",
		FlowID:        s.fixture.FlowID,
		FlowVersionID: s.fixture.VersionID,
		Title:         "Returned Instance",
		InstanceNo:    "RESUBMIT-001",
		ApplicantID:   "applicant-1",
		Status:        approval.InstanceReturned,
		CurrentNodeID: &startNodeID,
		FinishedAt:    &finishedAt,
	}
	_, err := s.db.NewInsert().Model(instance).Exec(s.ctx)
	s.Require().NoError(err, "TestResubmitClearsFinishedAt should complete without error")

	_, err = s.handler.Handle(s.ctx, command.ResubmitInstanceCmd{
		InstanceID: instance.ID,
		Operator:   approval.UserInfo{ID: "applicant-1", Name: "Applicant"},
		Caller:     approval.SystemCaller,
	})
	s.Require().NoError(err, "Should resubmit returned instance")

	var updated approval.Instance

	updated.ID = instance.ID
	s.Require().NoError(s.db.NewSelect().Model(&updated).WherePK().Scan(s.ctx), "TestResubmitClearsFinishedAt should complete without error")

	s.Assert().Equal(approval.InstanceRunning, updated.Status, "Instance should be running after resubmit")
	s.Assert().Nil(updated.FinishedAt, "Resubmitted running instance should clear finished_at")
}

func (s *ResubmitInstanceTestSuite) TestResubmitShouldBeConcurrencySafe() {
	skipSQLiteConcurrencyTest(s.T(), s.ctx, s.db, "SQLite returns SQLITE_BUSY under write races in this concurrency scenario")

	startNodeID := s.fixture.NodeIDs["start-1"]
	s.Require().NotEmpty(startNodeID, "Should have start node")

	finishedAt := timex.Now().AddHours(-2)
	instance := &approval.Instance{
		TenantID:      "default",
		FlowID:        s.fixture.FlowID,
		FlowVersionID: s.fixture.VersionID,
		Title:         "Concurrent Returned Instance",
		InstanceNo:    "RESUBMIT-002",
		ApplicantID:   "applicant-1",
		Status:        approval.InstanceReturned,
		CurrentNodeID: &startNodeID,
		FinishedAt:    &finishedAt,
	}
	_, err := s.db.NewInsert().Model(instance).Exec(s.ctx)
	s.Require().NoError(err, "Should insert returned instance for concurrent resubmit")

	lockReady, releaseLock, lockDone := holdSharedTableLock(s.ctx, s.db, "apv_instance")

	<-lockReady

	start := make(chan struct{})
	errCh := make(chan error, 2)

	var wg sync.WaitGroup

	runOne := func() {
		<-start

		err := s.db.RunInTx(s.ctx, func(ctx context.Context, tx orm.DB) error {
			txCtx := contextx.SetDB(ctx, tx)
			_, err := s.handler.Handle(txCtx, command.ResubmitInstanceCmd{
				InstanceID: instance.ID,
				Operator:   approval.UserInfo{ID: "applicant-1", Name: "Applicant"},
				Caller:     approval.SystemCaller,
			})

			return err
		})
		errCh <- err
	}

	wg.Go(runOne)
	wg.Go(runOne)
	close(start)

	time.Sleep(200 * time.Millisecond)
	close(releaseLock)

	s.Require().NoError(<-lockDone, "Table lock transaction should complete without error")
	wg.Wait()
	close(errCh)

	successCount := 0

	notAllowedCount := 0
	for err := range errCh {
		if err == nil {
			successCount++

			continue
		}

		if errors.Is(err, approval.ErrResubmitNotAllowed) {
			notAllowedCount++
		}
	}

	s.Assert().Equal(1, successCount, "Concurrent resubmit should allow only one successful operation")
	s.Assert().Equal(1, notAllowedCount, "Concurrent resubmit should reject stale operation by resubmit state transition")

	var tasks []approval.Task
	s.Require().NoError(
		s.db.NewSelect().
			Model(&tasks).
			Where(func(cb orm.ConditionBuilder) {
				cb.Equals("instance_id", instance.ID)
			}).
			Scan(s.ctx),
		"Should query tasks created by concurrent resubmit",
	)
	s.Assert().Len(tasks, 2, "Concurrent resubmit should create only one batch of approval tasks")
}

func (s *ResubmitInstanceTestSuite) TestResubmitShouldRejectInvalidFormDataBySchema() {
	setPublishedFormFields(s.T(), s.ctx, s.db, s.fixture.VersionID, []approval.FormFieldDefinition{
		{Key: "amount", Kind: approval.FieldNumber, Label: "Amount", IsRequired: true},
	})

	startNodeID := s.fixture.NodeIDs["start-1"]
	s.Require().NotEmpty(startNodeID, "Should have start node")

	instance := &approval.Instance{
		TenantID:      "default",
		FlowID:        s.fixture.FlowID,
		FlowVersionID: s.fixture.VersionID,
		Title:         "Returned Instance",
		InstanceNo:    "RESUBMIT-003",
		ApplicantID:   "applicant-1",
		Status:        approval.InstanceReturned,
		CurrentNodeID: &startNodeID,
		FormData:      map[string]any{"amount": 100},
	}
	_, err := s.db.NewInsert().Model(instance).Exec(s.ctx)
	s.Require().NoError(err, "Should insert returned instance")

	_, err = s.handler.Handle(s.ctx, command.ResubmitInstanceCmd{
		InstanceID: instance.ID,
		Operator:   approval.UserInfo{ID: "applicant-1", Name: "Applicant"},
		FormData:   map[string]any{"amount": "invalid"},
		Caller:     approval.SystemCaller,
	})
	s.Require().Error(err, "Should reject invalid resubmit form data")

	var re result.Error
	s.Require().ErrorAs(err, &re, "Should return business error")
	s.Assert().Equal(approval.ErrCodeFormValidationFailed, re.Code, "Should return form validation error code")
}

// TestResubmitKeepsWhatTheApplicantMayNotWrite pins that returning an instance
// does not hand the approvers' fields to the applicant: their values stand
// whatever the resubmission carries, and are not checked again, since the
// applicant could not correct them.
func (s *ResubmitInstanceTestSuite) TestResubmitKeepsWhatTheApplicantMayNotWrite() {
	setPublishedFormFields(s.T(), s.ctx, s.db, s.fixture.VersionID, []approval.FormFieldDefinition{
		{Key: "reason", Kind: approval.FieldInput, Label: "Reason", IsRequired: true},
		{
			Key: "grade", Kind: approval.FieldSelect, Label: "Grade",
			Options: []approval.FieldOption{{Label: "A", Value: "a"}},
		},
	})
	setStartFieldPermissions(s.T(), s.ctx, s.db, s.fixture.VersionID, map[string]approval.Permission{"grade": approval.PermissionVisible})

	defer func() {
		setPublishedFormFields(s.T(), s.ctx, s.db, s.fixture.VersionID, nil)
		setStartFieldPermissions(s.T(), s.ctx, s.db, s.fixture.VersionID, nil)
	}()

	startNodeID := s.fixture.NodeIDs["start-1"]
	instance := &approval.Instance{
		TenantID:      "default",
		FlowID:        s.fixture.FlowID,
		FlowVersionID: s.fixture.VersionID,
		Title:         "Returned Instance",
		InstanceNo:    "RESUBMIT-004",
		ApplicantID:   "applicant-1",
		Status:        approval.InstanceReturned,
		CurrentNodeID: &startNodeID,
		FormData:      map[string]any{"reason": "old", "grade": "retired"},
	}
	_, err := s.db.NewInsert().Model(instance).Exec(s.ctx)
	s.Require().NoError(err, "Should insert returned instance")

	_, err = s.handler.Handle(s.ctx, command.ResubmitInstanceCmd{
		InstanceID: instance.ID,
		Operator:   approval.UserInfo{ID: "applicant-1", Name: "Applicant"},
		FormData:   map[string]any{"reason": "new", "grade": "a"},
		Caller:     approval.SystemCaller,
	})
	s.Require().NoError(err, "Should resubmit without answering for the approvers' field")

	stored := approval.Instance{ID: instance.ID}
	s.Require().NoError(s.db.NewSelect().Model(&stored).WherePK().Scan(s.ctx), "Should reload the instance")
	s.Assert().Equal(map[string]any{"reason": "new", "grade": "retired"}, stored.FormData, "Only the writable field should change")
}
