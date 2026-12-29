package query_test

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/stretchr/testify/suite"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/query"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/security"
)

func init() {
	registry.Add(func(env *testx.DBEnv) suite.TestingSuite {
		return &GetInstanceProgressTestSuite{ctx: env.Ctx, db: env.DB}
	})
}

// ClosedKindHandler serves a kind that leaves its progress to participants.
type ClosedKindHandler struct {
	approval.BusinessHandler
}

func (*ClosedKindHandler) Describe() approval.BusinessKindDescriptor {
	return approval.BusinessKindDescriptor{Kind: "closed", Label: "Closed"}
}

var errRecordLookup = errors.New("record lookup failed")

// OpenKindHandler serves a kind whose clerks may follow the records they manage.
type OpenKindHandler struct {
	approval.BusinessHandler

	asked []*approval.ProgressContext
}

func (*OpenKindHandler) Describe() approval.BusinessKindDescriptor {
	return approval.BusinessKindDescriptor{Kind: "open", Label: "Open"}
}

func (h *OpenKindHandler) CanViewProgress(_ context.Context, _ orm.DB, pc *approval.ProgressContext) (bool, error) {
	h.asked = append(h.asked, pc)

	if *pc.Instance.BusinessRef == "broken" {
		return false, errRecordLookup
	}

	return pc.Principal.ID == "clerk", nil
}

// GetInstanceProgressTestSuite tests the GetInstanceProgressHandler.
type GetInstanceProgressTestSuite struct {
	suite.Suite

	ctx     context.Context
	db      orm.DB
	kind    *OpenKindHandler
	handler *query.GetInstanceProgressHandler
	fixture *QueryFixture
}

func (s *GetInstanceProgressTestSuite) SetupSuite() {
	s.kind = new(OpenKindHandler)
	kinds, err := business.NewRegistry([]approval.BusinessHandler{s.kind, new(ClosedKindHandler)}, func(approval.BusinessKindDescriptor) error { return nil })
	s.Require().NoError(err, "Should register the kinds")

	s.handler = query.NewGetInstanceProgressHandler(s.db, kinds, nil)
	s.fixture = setupQueryFixture(s.T(), s.ctx, s.db, "progress-flow", 1)
}

func (s *GetInstanceProgressTestSuite) TearDownSuite() {
	cleanAllQueryData(s.ctx, s.db)
}

func (s *GetInstanceProgressTestSuite) SetupTest() {
	s.kind.asked = nil
}

// start inserts a running instance applied for by "applicant" and pending on
// "approver", in tenant t1.
func (s *GetInstanceProgressTestSuite) start(no string, kind *approval.BusinessKind, ref *string) string {
	inst := &approval.Instance{
		TenantID: "t1", FlowID: s.fixture.FlowID, FlowCode: "progress-flow", FlowVersionID: s.fixture.VersionID,
		Title: "Progress " + no, InstanceNo: no, ApplicantID: "applicant", ApplicantName: "Applicant",
		Status: approval.InstanceRunning, CurrentNodeID: &s.fixture.NodeIDs[0],
		BusinessKind: kind, BusinessRef: ref,
		FormData: map[string]any{"diagnosis": "confidential finding"},
	}
	_, err := s.db.NewInsert().Model(inst).Exec(s.ctx)
	s.Require().NoError(err, "Should insert instance")

	insertTask(s.T(), s.ctx, s.db, &approval.Task{
		TenantID: "t1", InstanceID: inst.ID, NodeID: s.fixture.NodeIDs[0],
		AssigneeID: "approver", AssigneeName: "Approver", SortOrder: 1, Status: approval.TaskPending,
	})

	return inst.ID
}

func (s *GetInstanceProgressTestSuite) view(instanceID, userID, tenantID string) (*approval.InstanceProgress, error) {
	return s.handler.Handle(s.ctx, query.GetInstanceProgressQuery{
		InstanceID: instanceID,
		Principal:  security.NewUser(userID, userID),
		Caller:     approval.CallerContext{TenantID: tenantID},
	})
}

func (s *GetInstanceProgressTestSuite) TestParticipants() {
	id := s.start("PRG-001", new(approval.BusinessKind("closed")), new("record-1"))

	for _, userID := range []string{"applicant", "approver"} {
		progress, err := s.view(id, userID, "t1")
		s.Require().NoError(err, "A participant follows an instance of any kind: %s", userID)
		s.Equal("PRG-001", progress.Instance.InstanceNo, "Should identify the instance")
		s.Require().NotNil(progress.Instance.CurrentNodeName, "Should name the node the instance sits on")
		s.Equal("progress-flow Node", *progress.Instance.CurrentNodeName, "Should name the current node")
		s.Require().Len(progress.Timeline, 1, "Timeline should carry the visited node")
		s.Equal("approver", progress.Timeline[0].Participants[0].User.ID, "Timeline should name the pending assignee")
	}

	_, err := s.view(id, "approver", "t2")
	s.Require().NoError(err, "Work routed across tenants stays followable from the assignee's own tenant")
	s.Empty(s.kind.asked, "Participation needs no word from the kind")
}

func (s *GetInstanceProgressTestSuite) TestRecordViewers() {
	open, closed := new(approval.BusinessKind("open")), new(approval.BusinessKind("closed"))

	s.Run("AdmittedByTheKind", func() {
		id := s.start("PRG-101", open, new("record-1"))

		progress, err := s.view(id, "clerk", "t1")
		s.Require().NoError(err, "The kind lets its clerk follow the record's approval")
		s.Require().Len(s.kind.asked, 1, "The kind should decide once")
		s.Equal("record-1", *s.kind.asked[0].Instance.BusinessRef, "The kind should receive the record's reference")

		body, err := json.Marshal(progress)
		s.Require().NoError(err, "Should serialize the progress")
		s.NotContains(string(body), "confidential finding", "Progress must not carry the submitted form")
		s.NotContains(string(body), "availableActions", "Progress offers no action")
	})

	s.Run("RefusedByTheKind", func() {
		id := s.start("PRG-102", open, new("record-1"))

		_, err := s.view(id, "stranger", "t1")
		s.ErrorIs(err, approval.ErrAccessDenied, "Someone who may not see the record may not follow its approval")
	})

	s.Run("OutsideTheTenant", func() {
		id := s.start("PRG-103", open, new("record-1"))
		s.kind.asked = nil

		_, err := s.view(id, "clerk", "t2")
		s.Require().ErrorIs(err, approval.ErrAccessDenied, "A record viewer stays within the instance's tenant")
		s.Empty(s.kind.asked, "The kind is not asked about another tenant's instance")
	})

	s.Run("KindFailure", func() {
		id := s.start("PRG-104", open, new("broken"))

		_, err := s.view(id, "clerk", "t1")
		s.ErrorIs(err, errRecordLookup, "A failed decision should surface instead of reading as a refusal")
	})

	for name, tc := range map[string]struct {
		kind *approval.BusinessKind
		ref  *string
	}{
		"ClosedKind":       {closed, new("record-1")},
		"UnregisteredKind": {new(approval.BusinessKind("retired")), new("record-1")},
		"FormFlow":         {nil, nil},
		"NoKindAnywhere":   {nil, new("record-1")},
	} {
		s.Run(name, func() {
			id := s.start("PRG-2-"+name, tc.kind, tc.ref)

			_, err := s.view(id, "clerk", "t1")
			s.ErrorIs(err, approval.ErrAccessDenied, "Without a kind opening it, progress stays with its participants")
		})
	}
}

// TestInstanceOlderThanItsKind covers an instance started before its flow was
// assigned a kind: the flow's kind answers for it once there is one.
func (s *GetInstanceProgressTestSuite) TestInstanceOlderThanItsKind() {
	older := s.start("PRG-301", nil, new("record-1"))
	form := s.start("PRG-302", nil, nil)

	assign := func(kind *approval.BusinessKind) {
		_, err := s.db.NewUpdate().Model((*approval.Flow)(nil)).
			Set("business_kind", kind).
			Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.fixture.FlowID) }).
			Exec(s.ctx)
		s.Require().NoError(err, "Should set the flow's kind")
	}

	assign(new(approval.BusinessKind("open")))
	defer assign(nil)

	_, err := s.view(older, "clerk", "t1")
	s.Require().NoError(err, "The kind the flow took since should answer for the older instance")

	_, err = s.view(form, "clerk", "t1")
	s.ErrorIs(err, approval.ErrAccessDenied, "An instance without a record has nothing the kind could vouch for")
}

func (s *GetInstanceProgressTestSuite) TestNotFound() {
	_, err := s.view("missing", "applicant", "t1")
	s.ErrorIs(err, approval.ErrInstanceNotFound, "Should report a missing instance")
}
