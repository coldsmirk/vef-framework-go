package vef

import (
	"context"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/app"
	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/integration"
	iapp "github.com/coldsmirk/vef-framework-go/internal/app"
	"github.com/coldsmirk/vef-framework-go/internal/apptest"
	iexec "github.com/coldsmirk/vef-framework-go/internal/integration/exec"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/security"
)

// HostMiddleware is shaped like an application's own middleware: it names the
// public contract, which is all a host in another module can reach.
type HostMiddleware struct{}

func (*HostMiddleware) Name() string { return "host-middleware" }

func (*HostMiddleware) Order() int { return 460 }

func (*HostMiddleware) Apply(fiber.Router) {}

// HostAuthenticator is shaped like an application's own login mechanism.
type HostAuthenticator struct{}

func (*HostAuthenticator) Supports(authType string) bool { return authType == "host" }

func (*HostAuthenticator) Authenticate(context.Context, security.Authentication) (*security.Principal, error) {
	return nil, nil
}

// TestProvideMiddlewareReachesTheRouter pins the property a host depends on:
// the type ProvideMiddleware puts into the group is the very type internal/app
// collects. fx matches a group by exact type and drops a mismatch without an
// error, so a break here surfaces as a route that silently never registers —
// declaring the collector exactly as the framework does is what catches it.
func TestProvideMiddlewareReachesTheRouter(t *testing.T) {
	type collector struct {
		fx.In

		Middlewares []iapp.Middleware `group:"vef:app:middlewares"`
	}

	var collected []iapp.Middleware

	fxApp := fx.New(
		ProvideMiddleware(func() app.Middleware { return new(HostMiddleware) }),
		fx.Invoke(func(c collector) { collected = c.Middlewares }),
		fx.NopLogger,
	)

	require.NoError(t, fxApp.Err(), "The middleware graph should resolve")
	require.Len(t, collected, 1,
		"A middleware registered through the public contract must reach the group the router assembles from")
	require.Equal(t, "host-middleware", collected[0].Name(),
		"The collected middleware should be the one that was registered")
}

// TestProvideAuthenticatorReachesTheAuthManager pins the same property for the
// login mechanism group: a custom authenticator must arrive where AuthManager
// aggregates, or security/auth.login rejects its type as unsupported.
func TestProvideAuthenticatorReachesTheAuthManager(t *testing.T) {
	type collector struct {
		fx.In

		Authenticators []security.Authenticator `group:"vef:security:authenticators"`
	}

	var collected []security.Authenticator

	fxApp := fx.New(
		ProvideAuthenticator(func() security.Authenticator { return new(HostAuthenticator) }),
		fx.Invoke(func(c collector) { collected = c.Authenticators }),
		fx.NopLogger,
	)

	require.NoError(t, fxApp.Err(), "The authenticator graph should resolve")
	require.Len(t, collected, 1,
		"An authenticator registered through the public contract must reach the group AuthManager aggregates")
	require.True(t, collected[0].Supports("host"),
		"The collected authenticator should be the one that was registered")
}

// HostAssigneeResolver, HostCCResolver, and HostInitiatorResolver are shaped
// like an application's own principal kinds: each names only the public
// contract, which is all a host in another module can reach. The kinds they
// describe need no designer input — the "resolved from the applicant at run
// time" shape a host reaches for when a role list cannot express the rule.
type HostAssigneeResolver struct{}

func (*HostAssigneeResolver) Describe() approval.KindDescriptor[approval.AssigneeKind] {
	return approval.KindDescriptor[approval.AssigneeKind]{
		Kind:      "head_nurse",
		Label:     "Head nurse",
		Selection: approval.SelectionNone,
	}
}

func (*HostAssigneeResolver) Resolve(context.Context, *approval.AssigneeResolveContext) ([]approval.ResolvedAssignee, error) {
	return nil, nil
}

type HostCCResolver struct{}

func (*HostCCResolver) Describe() approval.KindDescriptor[approval.CCKind] {
	return approval.KindDescriptor[approval.CCKind]{
		Kind:      "head_nurse",
		Label:     "Head nurse",
		Selection: approval.SelectionNone,
	}
}

func (*HostCCResolver) Resolve(context.Context, *approval.CCResolveContext) ([]string, error) {
	return nil, nil
}

type HostInitiatorResolver struct{}

func (*HostInitiatorResolver) Describe() approval.KindDescriptor[approval.InitiatorKind] {
	return approval.KindDescriptor[approval.InitiatorKind]{
		Kind:      "ward_supervisor",
		Label:     "Ward supervisor",
		Selection: approval.SelectionNone,
	}
}

func (*HostInitiatorResolver) Permits(context.Context, *approval.InitiatorResolveContext) (bool, error) {
	return false, nil
}

// TestProvideApprovalResolversReachTheirGroups pins the same property for the
// three principal vocabularies. A resolver that misses its group is not an
// error: the kind simply never becomes deployable and never appears in the
// designer, which reads as "the framework ignores my extension".
func TestProvideApprovalResolversReachTheirGroups(t *testing.T) {
	type collector struct {
		fx.In

		Assignees  []approval.AssigneeResolver  `group:"vef:approval:assignee_resolvers"`
		CCs        []approval.CCResolver        `group:"vef:approval:cc_resolvers"`
		Initiators []approval.InitiatorResolver `group:"vef:approval:initiator_resolvers"`
	}

	var collected collector

	fxApp := fx.New(
		ProvideApprovalAssigneeResolver(func() approval.AssigneeResolver { return new(HostAssigneeResolver) }),
		ProvideApprovalCCResolver(func() approval.CCResolver { return new(HostCCResolver) }),
		ProvideApprovalInitiatorResolver(func() approval.InitiatorResolver { return new(HostInitiatorResolver) }),
		fx.Invoke(func(c collector) { collected = c }),
		fx.NopLogger,
	)

	require.NoError(t, fxApp.Err(), "The resolver graph should resolve")

	require.Len(t, collected.Assignees, 1, "A host assignee resolver must reach the group the composite assembles from")
	require.Equal(t, approval.AssigneeKind("head_nurse"), collected.Assignees[0].Describe().Kind,
		"The collected assignee resolver should be the one that was registered")

	require.Len(t, collected.CCs, 1, "A host CC resolver must reach the group the composite assembles from")
	require.Equal(t, approval.CCKind("head_nurse"), collected.CCs[0].Describe().Kind,
		"The collected CC resolver should be the one that was registered")

	require.Len(t, collected.Initiators, 1, "A host initiator resolver must reach the group the composite assembles from")
	require.Equal(t, approval.InitiatorKind("ward_supervisor"), collected.Initiators[0].Describe().Kind,
		"The collected initiator resolver should be the one that was registered")
}

// HostCodeMapKey addresses a host-stored code map by code set and direction.
type HostCodeMapKey struct {
	CodeSet   string
	Direction integration.CodeMapDirection
}

// HostCodeMapCall records one invocation of HostCodeMapLoader.Load.
type HostCodeMapCall struct {
	SystemID  string
	CodeSet   string
	Direction integration.CodeMapDirection
}

// HostCodeMapLoader is shaped like an application's own per-direction code-map
// loader, serving separate translation tables outside itg_code_map and
// recording every (system, codeSet, direction) lookup the framework issues.
type HostCodeMapLoader struct {
	mu    sync.Mutex
	maps  map[HostCodeMapKey]*integration.CodeMap
	calls []HostCodeMapCall
}

func (l *HostCodeMapLoader) Load(_ context.Context, system *integration.System, codeSet string, direction integration.CodeMapDirection) (*integration.CodeMap, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var systemID string
	if system != nil {
		systemID = system.ID
	}

	l.calls = append(l.calls, HostCodeMapCall{
		SystemID:  systemID,
		CodeSet:   codeSet,
		Direction: direction,
	})

	if m, ok := l.maps[HostCodeMapKey{CodeSet: codeSet, Direction: direction}]; ok {
		return m, nil
	}

	return nil, integration.ErrMissingCodeMap(codeSet)
}

func (l *HostCodeMapLoader) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.calls = nil
}

func (l *HostCodeMapLoader) snapshot() []HostCodeMapCall {
	l.mu.Lock()
	defer l.mu.Unlock()

	copied := make([]HostCodeMapCall, len(l.calls))
	copy(copied, l.calls)

	return copied
}

// TestProvideIntegrationCodeMapLoader pins the end-to-end DI override chain:
// replacing the default itg_code_map loader through the public helper must
// reach the codes library in both outbound and inbound execution paths with
// the matching direction, winning over any row present in itg_code_map.
func TestProvideIntegrationCodeMapLoader(t *testing.T) {
	type inboundPayload struct {
		Gender     string `json:"gender"`
		PaymentWay string `json:"paymentWay"`
	}

	type inboundAck struct {
		Accepted bool `json:"accepted"`
	}

	loader := &HostCodeMapLoader{
		maps: map[HostCodeMapKey]*integration.CodeMap{
			{CodeSet: "common.gender", Direction: integration.CodeMapToCanonical}: {
				CodeSet: "common.gender",
				Entries: []integration.CodeMapEntry{
					{External: "1", Canonical: "M"},
					{External: "2", Canonical: "F"},
					{External: "3", Canonical: "U"},
					{External: "9", Canonical: "U"},
				},
			},
			{CodeSet: "common.gender", Direction: integration.CodeMapToExternal}: {
				CodeSet: "common.gender",
				Entries: []integration.CodeMapEntry{
					{Canonical: "M", External: "1"},
					{Canonical: "F", External: "2"},
					{Canonical: "U", External: "3"},
				},
			},
			{CodeSet: "mms.pat.payment_way", Direction: integration.CodeMapToCanonical}: {
				CodeSet: "mms.pat.payment_way",
				Entries: []integration.CodeMapEntry{
					{External: "1", Canonical: "1.1"},
					{External: "2", Canonical: "2.1"},
					{External: "3", Canonical: "9"},
					{External: "4", Canonical: "4"},
					{External: "9", Canonical: "9"},
				},
			},
			{CodeSet: "mms.pat.payment_way", Direction: integration.CodeMapToExternal}: {
				CodeSet: "mms.pat.payment_way",
				Entries: []integration.CodeMapEntry{
					{Canonical: "4", External: "4"},
					{Canonical: "9", External: "9"},
				},
			},
		},
	}

	var (
		db              orm.DB
		invoker         integration.Invoker
		concreteInvoker *iexec.Invoker
		receiver        *iexec.Receiver
		seenInbound     inboundPayload
	)

	_, cleanup := apptest.NewTestApp(t,
		fx.Replace(&config.IntegrationConfig{AutoMigrate: true}),
		IntegrationModule,
		ProvideIntegrationCodeMapLoader(func(injectedDB orm.DB) integration.CodeMapLoader {
			require.NotNil(t, injectedDB, "a decorated CodeMapLoader constructor should receive graph dependencies")

			return loader
		}),
		ProvideIntegrationInboundHandler(func() integration.InboundHandler {
			return integration.NewInboundHandler("codes.override_in", func(_ context.Context, in inboundPayload) (inboundAck, error) {
				seenInbound = in

				return inboundAck{Accepted: true}, nil
			})
		}),
		fx.Populate(&db, &invoker, &concreteInvoker, &receiver),
	)
	t.Cleanup(cleanup)

	ctx := t.Context()

	system := &integration.System{
		Code:        "his-override",
		Name:        "HIS Override",
		InboundAuth: &integration.InboundAuthConfig{Scheme: "none"},
		IsEnabled:   true,
	}
	_, err := db.NewInsert().Model(system).Exec(ctx)
	require.NoError(t, err, "system seed should insert")

	// Seed a conflicting table row to prove the host loader replaced the
	// default table loader rather than running only on table misses.
	tableRow := &integration.CodeMap{
		SystemID:  system.ID,
		CodeSet:   "common.gender",
		Name:      "Table Gender",
		Entries:   []integration.CodeMapEntry{{Canonical: "U", External: "TABLE_U"}},
		IsEnabled: true,
	}
	_, err = db.NewInsert().Model(tableRow).Exec(ctx)
	require.NoError(t, err, "conflicting table code map seed should insert")

	outContract := &integration.Contract{Code: "codes.override_out", Name: "Override Out", IsEnabled: true}
	_, err = db.NewInsert().Model(outContract).Exec(ctx)
	require.NoError(t, err, "outbound contract seed should insert")

	outAdapter := &integration.Adapter{
		SystemID:   system.ID,
		ContractID: outContract.ID,
		Direction:  integration.DirectionOutbound,
		Script:     `return { outGender: codes.toExternal('common.gender', 'U'), outPay: codes.toExternal('mms.pat.payment_way', '4'), inPay: codes.toCanonical('mms.pat.payment_way', '1') }`,
		IsEnabled:  true,
	}
	_, err = db.NewInsert().Model(outAdapter).Exec(ctx)
	require.NoError(t, err, "outbound adapter seed should insert")

	oneWayContract := &integration.Contract{Code: "codes.override_oneway", Name: "Override One Way", IsEnabled: true}
	_, err = db.NewInsert().Model(oneWayContract).Exec(ctx)
	require.NoError(t, err, "one-way contract seed should insert")

	oneWayAdapter := &integration.Adapter{
		SystemID:   system.ID,
		ContractID: oneWayContract.ID,
		Direction:  integration.DirectionOutbound,
		Script:     `return codes.toExternal('mms.pat.payment_way', '1.1')`,
		IsEnabled:  true,
	}
	_, err = db.NewInsert().Model(oneWayAdapter).Exec(ctx)
	require.NoError(t, err, "one-way adapter seed should insert")

	inContract := &integration.Contract{Code: "codes.override_in", Name: "Override In", IsEnabled: true}
	_, err = db.NewInsert().Model(inContract).Exec(ctx)
	require.NoError(t, err, "inbound contract seed should insert")

	inAdapter := &integration.Adapter{
		SystemID:   system.ID,
		ContractID: inContract.ID,
		Direction:  integration.DirectionInbound,
		Script: `
const payload = JSON.parse(request.body)
const ack = dispatch({
	gender: codes.toCanonical('common.gender', payload.sex),
	paymentWay: codes.toCanonical('mms.pat.payment_way', payload.pay),
})
return { accepted: ack.accepted, sex: codes.toExternal('common.gender', 'U') }`,
		IsEnabled: true,
	}
	_, err = db.NewInsert().Model(inAdapter).Exec(ctx)
	require.NoError(t, err, "inbound adapter seed should insert")

	t.Run("OutboundInvokeUsesDirectionalHostLoader", func(t *testing.T) {
		loader.reset()

		res, err := invoker.Invoke(ctx, "codes.override_out", nil, integration.WithSystem(system.Code))
		require.NoError(t, err, "outbound invoke should succeed using the directional host loader")

		out, ok := res.Output().(map[string]any)
		require.True(t, ok, "outbound output should be an object")
		assert.Equal(t, "3", out["outGender"], "outbound toExternal must use the to_external host map instead of itg_code_map")
		assert.Equal(t, "4", out["outPay"], "outbound toExternal must translate from the to_external payment map")
		assert.Equal(t, "1.1", out["inPay"], "outbound toCanonical must translate from the to_canonical payment map")

		assert.Equal(t, []HostCodeMapCall{
			{SystemID: system.ID, CodeSet: "common.gender", Direction: integration.CodeMapToExternal},
			{SystemID: system.ID, CodeSet: "mms.pat.payment_way", Direction: integration.CodeMapToExternal},
			{SystemID: system.ID, CodeSet: "mms.pat.payment_way", Direction: integration.CodeMapToCanonical},
		}, loader.snapshot(), "outbound calls must pass the matching direction for each lookup")

		_, err = invoker.Invoke(ctx, "codes.override_oneway", nil, integration.WithSystem(system.Code))
		require.ErrorIs(t, err, integration.ErrUnmappedValue("mms.pat.payment_way", "1.1"), "a SYNC-only entry must reject on outbound toExternal")
	})

	t.Run("OutboundDryRunUsesDirectionalHostLoader", func(t *testing.T) {
		loader.reset()

		dry := concreteInvoker.DryRun(ctx, outContract, system, `return codes.toExternal('common.gender', 'M')`, nil)
		require.Empty(t, dry.Error, "outbound dry run should succeed using the host loader")
		assert.Equal(t, "1", dry.Output, "outbound dry run must use the to_external host map")
		assert.Equal(t, []HostCodeMapCall{
			{SystemID: system.ID, CodeSet: "common.gender", Direction: integration.CodeMapToExternal},
		}, loader.snapshot(), "outbound dry run must pass to_external")
	})

	t.Run("InboundReceiveUsesDirectionalHostLoader", func(t *testing.T) {
		loader.reset()

		reply, err := receiver.Receive(ctx, &integration.InboundRequest{
			Protocol:     "http",
			Method:       "POST",
			Path:         "/integration/inbound/his-override/codes.override_in",
			SystemCode:   system.Code,
			ContractCode: inContract.Code,
			Body:         []byte(`{"sex":"9","pay":"2"}`),
		})
		require.NoError(t, err, "inbound receive should succeed using the directional host loader")

		replyMap, ok := reply.(map[string]any)
		require.True(t, ok, "inbound reply should export as a map")
		assert.Equal(t, true, replyMap["accepted"], "inbound handler acknowledgement should reach the reply")
		assert.Equal(t, "3", replyMap["sex"], "inbound reply toExternal should use the WRITEBACK map (U -> 3)")
		assert.Equal(t, inboundPayload{Gender: "U", PaymentWay: "2.1"}, seenInbound,
			"inbound handler should receive canonical values translated by the SYNC maps (9 -> U, 2 -> 2.1)")
		assert.Equal(t, []HostCodeMapCall{
			{SystemID: system.ID, CodeSet: "common.gender", Direction: integration.CodeMapToCanonical},
			{SystemID: system.ID, CodeSet: "mms.pat.payment_way", Direction: integration.CodeMapToCanonical},
			{SystemID: system.ID, CodeSet: "common.gender", Direction: integration.CodeMapToExternal},
		}, loader.snapshot(), "inbound toCanonical must pass to_canonical and reply toExternal must pass to_external")
	})
}
