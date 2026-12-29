package vef

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/app"
	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/cron"
	"github.com/coldsmirk/vef-framework-go/datasource"
	"github.com/coldsmirk/vef-framework-go/integration"
	iapp "github.com/coldsmirk/vef-framework-go/internal/app"
	"github.com/coldsmirk/vef-framework-go/internal/apptest"
	iexec "github.com/coldsmirk/vef-framework-go/internal/integration/exec"
	"github.com/coldsmirk/vef-framework-go/js"
	"github.com/coldsmirk/vef-framework-go/js/jsconsole"
	"github.com/coldsmirk/vef-framework-go/js/jscrypto"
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

// HostGroupingResolver is shaped like an application's own grouping.
type HostGroupingResolver struct{}

func (*HostGroupingResolver) Describe() approval.KindDescriptor[approval.GroupingKind] {
	return approval.KindDescriptor[approval.GroupingKind]{
		Kind:      "specialty",
		Label:     "Specialty",
		Selection: approval.SelectionNone,
	}
}

func (*HostGroupingResolver) Resolve(context.Context, *approval.GroupingContext) ([]approval.ApproverGroupMembers, error) {
	return nil, nil
}

// TestProvideApprovalResolversReachTheirGroups pins the same property for the
// open approval vocabularies. A resolver that misses its group is not an
// error: the kind simply never becomes deployable and never appears in the
// designer, which reads as "the framework ignores my extension".
func TestProvideApprovalResolversReachTheirGroups(t *testing.T) {
	type collector struct {
		fx.In

		Assignees  []approval.AssigneeResolver  `group:"vef:approval:assignee_resolvers"`
		CCs        []approval.CCResolver        `group:"vef:approval:cc_resolvers"`
		Initiators []approval.InitiatorResolver `group:"vef:approval:initiator_resolvers"`
		Groupings  []approval.GroupingResolver  `group:"vef:approval:grouping_resolvers"`
	}

	var collected collector

	fxApp := fx.New(
		ProvideApprovalAssigneeResolver(func() approval.AssigneeResolver { return new(HostAssigneeResolver) }),
		ProvideApprovalCCResolver(func() approval.CCResolver { return new(HostCCResolver) }),
		ProvideApprovalInitiatorResolver(func() approval.InitiatorResolver { return new(HostInitiatorResolver) }),
		ProvideApprovalGroupingResolver(func() approval.GroupingResolver { return new(HostGroupingResolver) }),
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

	require.Len(t, collected.Groupings, 1, "A host grouping resolver must reach the group the composite assembles from")
	require.Equal(t, approval.GroupingKind("specialty"), collected.Groupings[0].Describe().Kind,
		"The collected grouping resolver should be the one that was registered")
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

var (
	errHostInstallFailed = errors.New("host script lib setup unavailable")
	errHostLookupFailed  = errors.New("host display lookup failed")
)

// HostInstallRecord captures one ScriptLib.Install invocation for ordering and
// scope assertions.
type HostInstallRecord struct {
	LibName    string
	SystemCode string
	HadCodes   bool
}

// HostInstallRecorder records ScriptLib.Install calls across executions.
type HostInstallRecorder struct {
	mu      sync.Mutex
	records []HostInstallRecord
}

func (r *HostInstallRecorder) record(rec HostInstallRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.records = append(r.records, rec)
}

func (r *HostInstallRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.records = nil
}

func (r *HostInstallRecorder) snapshot() []HostInstallRecord {
	r.mu.Lock()
	defer r.mu.Unlock()

	copied := make([]HostInstallRecord, len(r.records))
	copy(copied, r.records)

	return copied
}

// HostDisplayNamesLib models a business project's display-name script library
// scoped to the current external system.
type HostDisplayNamesLib struct {
	recorder          *HostInstallRecorder
	failInstallSystem string
	externalNames     map[string]map[string]string
	canonicalNames    map[string]map[string]string
}

func (*HostDisplayNamesLib) Name() string { return "displayNames" }

func (l *HostDisplayNamesLib) Install(rt *js.Runtime, scope integration.ScriptScope) error {
	var sysCode string
	if scope.System != nil {
		sysCode = scope.System.Code
	}

	if l.recorder != nil {
		l.recorder.record(HostInstallRecord{
			LibName:    l.Name(),
			SystemCode: sysCode,
			HadCodes:   rt.VM().GlobalObject().Get("codes") != nil,
		})
	}

	if l.failInstallSystem != "" && sysCode == l.failInstallSystem {
		return errHostInstallFailed
	}

	return rt.Set(l.Name(), map[string]any{
		"toExternalName": func(codeSet, value string) (string, error) {
			if err := rt.Context().Err(); err != nil {
				return "", err
			}

			if value == "BOOM" {
				return "", errHostLookupFailed
			}

			return l.externalNames[sysCode][codeSet+":"+value], nil
		},
		"toCanonicalName": func(codeSet, value string) (string, error) {
			if err := rt.Context().Err(); err != nil {
				return "", err
			}

			return l.canonicalNames[sysCode][codeSet+":"+value], nil
		},
	})
}

// HostOrderProbeLib binds a tiny global while recording when Install ran.
type HostOrderProbeLib struct {
	name     string
	recorder *HostInstallRecorder
}

func (l *HostOrderProbeLib) Name() string { return l.name }

func (l *HostOrderProbeLib) Install(rt *js.Runtime, scope integration.ScriptScope) error {
	var sysCode string
	if scope.System != nil {
		sysCode = scope.System.Code
	}

	if l.recorder != nil {
		l.recorder.record(HostInstallRecord{
			LibName:    l.name,
			SystemCode: sysCode,
			HadCodes:   rt.VM().GlobalObject().Get("codes") != nil,
		})
	}

	return rt.Set(l.name, map[string]any{"system": sysCode})
}

// TestProvideIntegrationScriptLib pins the end-to-end host script-library
// extension point: registered libraries install in deterministic sorted order
// after framework libs into outbound (including outbound envelope scripts),
// inbound, dry-run, and replay runtimes with the right ScriptScope.System,
// stay absent from zero-IO outbound/inbound script auth runtimes, and classify
// Install failures as config while normal function errors classify normally.
func TestProvideIntegrationScriptLib(t *testing.T) {
	type inboundPayload struct {
		GenderName string `json:"genderName"`
	}

	type inboundAck struct {
		Accepted bool `json:"accepted"`
	}

	recorder := new(HostInstallRecorder)
	displayLib := &HostDisplayNamesLib{
		recorder:          recorder,
		failInstallSystem: "sys-install-fail",
		externalNames: map[string]map[string]string{
			"his-a": {"gender:M": "HIS-A:男", "gender:F": "HIS-A:女"},
			"his-b": {"gender:M": "HIS-B:Male", "gender:F": "HIS-B:Female"},
		},
		canonicalNames: map[string]map[string]string{
			"his-a": {"gender:1": "HIS-A:男性", "gender:2": "HIS-A:女性"},
			"his-b": {"gender:1": "HIS-B:Man", "gender:2": "HIS-B:Woman"},
		},
	}

	var (
		seenAuthSawHost string
		seenEnvHeader   string
		upstreamMu      sync.Mutex
	)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamMu.Lock()
		seenAuthSawHost = r.Header.Get("X-Auth-Saw-Host")
		seenEnvHeader = r.Header.Get("X-Env-Name")
		upstreamMu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"authSawHost": r.Header.Get("X-Auth-Saw-Host"),
			"envName":     r.Header.Get("X-Env-Name"),
		})
	}))
	t.Cleanup(upstream.Close)

	var (
		db              orm.DB
		invoker         integration.Invoker
		concreteInvoker *iexec.Invoker
		receiver        *iexec.Receiver
		replayer        integration.Replayer
		seenInbound     inboundPayload
	)

	secretKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x33}, 32))

	_, cleanup := apptest.NewTestApp(t,
		fx.Replace(&config.IntegrationConfig{
			AutoMigrate: true,
			SecretKey:   secretKey,
			Log: config.IntegrationLogConfig{
				Mode:   "all",
				Replay: true,
			},
		}),
		IntegrationModule,
		// Register deliberately out of alphabetical order to prove sorting.
		ProvideIntegrationScriptLib(func() integration.ScriptLib {
			return &HostOrderProbeLib{name: "zetaProbe", recorder: recorder}
		}),
		ProvideIntegrationScriptLib(func(injectedDB orm.DB) integration.ScriptLib {
			require.NotNil(t, injectedDB, "a ScriptLib constructor should receive graph dependencies")

			return displayLib
		}),
		ProvideIntegrationScriptLib(func() integration.ScriptLib {
			return &HostOrderProbeLib{name: "alphaProbe", recorder: recorder}
		}),
		ProvideIntegrationInboundHandler(func() integration.InboundHandler {
			return integration.NewInboundHandler("scriptlib.in", func(_ context.Context, in inboundPayload) (inboundAck, error) {
				seenInbound = in

				return inboundAck{Accepted: true}, nil
			})
		}),
		fx.Populate(&db, &invoker, &concreteInvoker, &receiver, &replayer),
	)
	t.Cleanup(cleanup)

	ctx := t.Context()

	systemA := &integration.System{
		Code:    "his-a",
		Name:    "HIS A",
		BaseURL: upstream.URL,
		OutboundAuth: &integration.OutboundAuthConfig{
			Scheme: "script",
			Script: `return { 'X-Auth-Saw-Host': typeof displayNames + ':' + typeof alphaProbe }`,
		},
		OutboundEnvelope: &integration.OutboundEnvelopeConfig{
			Request: `
request.headers = Object.assign({}, request.headers, { 'X-Env-Name': displayNames.toExternalName('gender', 'M') })
return request`,
			Response: `return { wire: response.json(), envCanonical: displayNames.toCanonicalName('gender', '1') }`,
		},
		InboundAuth: &integration.InboundAuthConfig{
			Scheme: "script",
			Script: `return typeof displayNames === 'undefined' && typeof alphaProbe === 'undefined'`,
		},
		IsEnabled: true,
	}
	_, err := db.NewInsert().Model(systemA).Exec(ctx)
	require.NoError(t, err, "system A seed should insert")

	systemB := &integration.System{
		Code:      "his-b",
		Name:      "HIS B",
		IsEnabled: true,
	}
	_, err = db.NewInsert().Model(systemB).Exec(ctx)
	require.NoError(t, err, "system B seed should insert")

	systemAuthDenied := &integration.System{
		Code: "his-auth-denied",
		Name: "HIS Auth Denied",
		InboundAuth: &integration.InboundAuthConfig{
			Scheme: "script",
			Script: `return typeof displayNames !== 'undefined'`,
		},
		IsEnabled: true,
	}
	_, err = db.NewInsert().Model(systemAuthDenied).Exec(ctx)
	require.NoError(t, err, "auth-denied system seed should insert")

	systemInstallFail := &integration.System{
		Code:        "sys-install-fail",
		Name:        "System Install Fail",
		InboundAuth: &integration.InboundAuthConfig{Scheme: "none"},
		IsEnabled:   true,
	}
	_, err = db.NewInsert().Model(systemInstallFail).Exec(ctx)
	require.NoError(t, err, "install-fail system seed should insert")

	outContract := &integration.Contract{Code: "scriptlib.out", Name: "ScriptLib Out", IsEnabled: true}
	_, err = db.NewInsert().Model(outContract).Exec(ctx)
	require.NoError(t, err, "outbound contract seed should insert")

	outAdapterA := &integration.Adapter{
		SystemID:   systemA.ID,
		ContractID: outContract.ID,
		Direction:  integration.DirectionOutbound,
		Script: `
const res = http.get('/echo')
return {
	wire: res.wire,
	envCanonical: res.envCanonical,
	adapterExt: displayNames.toExternalName('gender', 'F'),
	adapterCan: displayNames.toCanonicalName('gender', '2'),
	alpha: alphaProbe.system,
	zeta: zetaProbe.system,
}`,
		IsEnabled: true,
	}
	_, err = db.NewInsert().Model(outAdapterA).Exec(ctx)
	require.NoError(t, err, "outbound adapter A seed should insert")

	outAdapterB := &integration.Adapter{
		SystemID:   systemB.ID,
		ContractID: outContract.ID,
		Direction:  integration.DirectionOutbound,
		Script:     `return { ext: displayNames.toExternalName('gender', 'M'), can: displayNames.toCanonicalName('gender', '1') }`,
		IsEnabled:  true,
	}
	_, err = db.NewInsert().Model(outAdapterB).Exec(ctx)
	require.NoError(t, err, "outbound adapter B seed should insert")

	outAdapterFailInstall := &integration.Adapter{
		SystemID:   systemInstallFail.ID,
		ContractID: outContract.ID,
		Direction:  integration.DirectionOutbound,
		Script:     `return displayNames.toExternalName('gender', 'M')`,
		IsEnabled:  true,
	}
	_, err = db.NewInsert().Model(outAdapterFailInstall).Exec(ctx)
	require.NoError(t, err, "install-fail outbound adapter seed should insert")

	throwContract := &integration.Contract{Code: "scriptlib.throw", Name: "ScriptLib Throw", IsEnabled: true}
	_, err = db.NewInsert().Model(throwContract).Exec(ctx)
	require.NoError(t, err, "throw contract seed should insert")

	throwAdapter := &integration.Adapter{
		SystemID:   systemA.ID,
		ContractID: throwContract.ID,
		Direction:  integration.DirectionOutbound,
		Script:     `return displayNames.toExternalName('gender', 'BOOM')`,
		IsEnabled:  true,
	}
	_, err = db.NewInsert().Model(throwAdapter).Exec(ctx)
	require.NoError(t, err, "throw adapter seed should insert")

	inContract := &integration.Contract{Code: "scriptlib.in", Name: "ScriptLib In", IsEnabled: true}
	_, err = db.NewInsert().Model(inContract).Exec(ctx)
	require.NoError(t, err, "inbound contract seed should insert")

	inScript := `
const payload = JSON.parse(request.body)
const ack = dispatch({ genderName: displayNames.toCanonicalName('gender', payload.sex) })
return { accepted: ack.accepted, extName: displayNames.toExternalName('gender', 'M'), probe: alphaProbe.system }`

	for _, sys := range []*integration.System{systemA, systemAuthDenied, systemInstallFail} {
		adapter := &integration.Adapter{
			SystemID:   sys.ID,
			ContractID: inContract.ID,
			Direction:  integration.DirectionInbound,
			Script:     inScript,
			IsEnabled:  true,
		}
		_, err = db.NewInsert().Model(adapter).Exec(ctx)
		require.NoError(t, err, "inbound adapter seed should insert for %s", sys.Code)
	}

	assertSortedInstallOrder := func(t *testing.T, expectedSystem string, records []HostInstallRecord) {
		t.Helper()
		assert.Equal(t, []HostInstallRecord{
			{LibName: "alphaProbe", SystemCode: expectedSystem, HadCodes: true},
			{LibName: "displayNames", SystemCode: expectedSystem, HadCodes: true},
			{LibName: "zetaProbe", SystemCode: expectedSystem, HadCodes: true},
		}, records, "host libs must install in deterministic sorted order after framework libs for %s", expectedSystem)
	}

	latestLog := func(t *testing.T, systemCode, contractCode string, direction integration.Direction) *integration.InvocationLog {
		t.Helper()

		var logs []integration.InvocationLog

		err := db.NewSelect().
			Model(&logs).
			Where(func(cb orm.ConditionBuilder) {
				cb.Equals("system_code", systemCode).
					Equals("contract_code", contractCode).
					Equals("direction", direction)
			}).
			OrderByDesc("id").
			Limit(1).
			Scan(ctx)
		require.NoError(t, err, "invocation log query should succeed")
		require.Len(t, logs, 1, "expected one invocation log row for %s/%s (%s)", systemCode, contractCode, direction)

		return &logs[0]
	}

	t.Run("OutboundInvokeEnvelopeMultiSystemAndAuthIsolation", func(t *testing.T) {
		recorder.reset()

		resA, err := invoker.Invoke(ctx, outContract.Code, nil, integration.WithSystem(systemA.Code))
		require.NoError(t, err, "outbound invoke for system A should succeed")

		outA, ok := resA.Output().(map[string]any)
		require.True(t, ok, "outbound output should be an object")
		assert.Equal(t, "HIS-A:女性", outA["adapterCan"], "adapter should see displayNames scoped to system A")
		assert.Equal(t, "HIS-A:女", outA["adapterExt"], "adapter should call toExternalName scoped to system A")
		assert.Equal(t, "HIS-A:男性", outA["envCanonical"], "outbound response envelope script should see displayNames")
		assert.Equal(t, "his-a", outA["alpha"], "alphaProbe should receive system A scope")
		assert.Equal(t, "his-a", outA["zeta"], "zetaProbe should receive system A scope")

		upstreamMu.Lock()
		gotAuthSawHost := seenAuthSawHost
		gotEnvHeader := seenEnvHeader
		upstreamMu.Unlock()

		assert.Equal(t, "undefined:undefined", gotAuthSawHost, "outbound script auth runtime must NOT see host script libs")
		assert.Equal(t, "HIS-A:男", gotEnvHeader, "outbound request envelope script should see displayNames")
		assertSortedInstallOrder(t, systemA.Code, recorder.snapshot())

		recorder.reset()

		resB, err := invoker.Invoke(ctx, outContract.Code, nil, integration.WithSystem(systemB.Code))
		require.NoError(t, err, "outbound invoke for system B should succeed")

		outB, ok := resB.Output().(map[string]any)
		require.True(t, ok, "outbound output for system B should be an object")
		assert.Equal(t, "HIS-B:Male", outB["ext"], "system B run must scope displayNames to system B")
		assert.Equal(t, "HIS-B:Man", outB["can"], "system B canonical lookup must scope to system B")
		assertSortedInstallOrder(t, systemB.Code, recorder.snapshot())
	})

	t.Run("OutboundDryRunAndReplaySeeHostLibs", func(t *testing.T) {
		recorder.reset()

		dry := concreteInvoker.DryRun(ctx, outContract, systemA, `return displayNames.toExternalName('gender', 'M')`, nil)
		require.Empty(t, dry.Error, "outbound dry run should succeed with host script lib")
		assert.Equal(t, "HIS-A:男", dry.Output, "outbound dry run should see displayNames scoped to system A")
		assertSortedInstallOrder(t, systemA.Code, recorder.snapshot())

		logRow := latestLog(t, systemB.Code, outContract.Code, integration.DirectionOutbound)
		require.True(t, logRow.Replayable, "logged outbound run should be replayable")

		recorder.reset()

		replayRes, err := replayer.Replay(ctx, logRow.ID, "")
		require.NoError(t, err, "outbound replay should succeed")
		require.Empty(t, replayRes.Error, "outbound replay script should succeed with host script lib")
		assert.JSONEq(t, `{"ext":"HIS-B:Male","can":"HIS-B:Man"}`, string(replayRes.Output),
			"outbound replay must see host script libs scoped to the logged system")
		assertSortedInstallOrder(t, systemB.Code, recorder.snapshot())
	})

	t.Run("InboundReceiveAndAuthScriptIsolation", func(t *testing.T) {
		recorder.reset()

		reply, err := receiver.Receive(ctx, &integration.InboundRequest{
			Protocol:     "http",
			Method:       "POST",
			Path:         "/integration/inbound/his-a/scriptlib.in",
			SystemCode:   systemA.Code,
			ContractCode: inContract.Code,
			Body:         []byte(`{"sex":"1"}`),
		})
		require.NoError(t, err, "inbound receive should pass zero-IO script auth and run host script libs in adapter")

		replyMap, ok := reply.(map[string]any)
		require.True(t, ok, "inbound reply should export as a map")
		assert.Equal(t, true, replyMap["accepted"], "business handler ack should reach the reply")
		assert.Equal(t, "HIS-A:男", replyMap["extName"], "inbound adapter should see displayNames scoped to system A")
		assert.Equal(t, "his-a", replyMap["probe"], "inbound adapter should see alphaProbe scoped to system A")
		assert.Equal(t, inboundPayload{GenderName: "HIS-A:男性"}, seenInbound,
			"inbound handler should receive display name resolved by host script lib")
		assertSortedInstallOrder(t, systemA.Code, recorder.snapshot())

		// An inbound script auth expecting host libs must fail verification because
		// host libs are never installed into the zero-IO verification runtime.
		_, err = receiver.Receive(ctx, &integration.InboundRequest{
			Protocol:     "http",
			Method:       "POST",
			Path:         "/integration/inbound/his-auth-denied/scriptlib.in",
			SystemCode:   systemAuthDenied.Code,
			ContractCode: inContract.Code,
			Body:         []byte(`{"sex":"1"}`),
		})
		require.ErrorIs(t, err, integration.ErrInboundAuthFailed,
			"inbound script auth runtime must NOT see host script libs")
	})

	t.Run("InboundDryRunAndReplaySeeHostLibs", func(t *testing.T) {
		recorder.reset()

		dry := receiver.DryRun(ctx, inContract, systemA, inScript, &integration.InboundRequest{
			Protocol:     "http",
			Method:       "POST",
			Path:         "/integration/inbound/his-a/scriptlib.in",
			SystemCode:   systemA.Code,
			ContractCode: inContract.Code,
			Body:         []byte(`{"sex":"2"}`),
		}, inboundAck{Accepted: true})
		require.Empty(t, dry.Error, "inbound dry run should succeed with host script libs")
		assert.Equal(t, map[string]any{"genderName": "HIS-A:女性"}, dry.DispatchedInput,
			"inbound dry run should resolve host script lib lookups")
		assert.Equal(t, map[string]any{"accepted": true, "extName": "HIS-A:男", "probe": "his-a"}, dry.Reply,
			"inbound dry run reply should include host script lib results")
		assertSortedInstallOrder(t, systemA.Code, recorder.snapshot())

		logRow := latestLog(t, systemA.Code, inContract.Code, integration.DirectionInbound)
		require.True(t, logRow.Replayable, "logged inbound run should be replayable")

		recorder.reset()

		replayRes, err := replayer.Replay(ctx, logRow.ID, "")
		require.NoError(t, err, "inbound replay should succeed")
		require.Empty(t, replayRes.Error, "inbound replay script should succeed with host script libs")
		assert.JSONEq(t, `{"genderName":"HIS-A:男性"}`, string(replayRes.Input),
			"inbound replay must see host script libs scoped to the logged system")
		assertSortedInstallOrder(t, systemA.Code, recorder.snapshot())
	})

	t.Run("InstallFailureClassifiesConfigAndFunctionThrowClassifiesNormally", func(t *testing.T) {
		_, err := invoker.Invoke(ctx, outContract.Code, nil, integration.WithSystem(systemInstallFail.Code))
		require.ErrorIs(t, err, errHostInstallFailed, "outbound invoke should surface the host lib install error")

		outLog := latestLog(t, systemInstallFail.Code, outContract.Code, integration.DirectionOutbound)
		assert.Equal(t, integration.FailureConfig, outLog.FailureKind, "outbound Install failure must classify as config")

		outDry := concreteInvoker.DryRun(ctx, outContract, systemInstallFail, `return 1`, nil)
		assert.Equal(t, integration.FailureConfig, outDry.FailureKind, "outbound DryRun Install failure must classify as config")
		assert.Contains(t, outDry.Error, "displayNames", "outbound DryRun error should name the failing lib")

		_, err = receiver.Receive(ctx, &integration.InboundRequest{
			Protocol:     "http",
			Method:       "POST",
			Path:         "/integration/inbound/sys-install-fail/scriptlib.in",
			SystemCode:   systemInstallFail.Code,
			ContractCode: inContract.Code,
			Body:         []byte(`{"sex":"1"}`),
		})
		require.ErrorIs(t, err, errHostInstallFailed, "inbound receive should surface the host lib install error")

		inLog := latestLog(t, systemInstallFail.Code, inContract.Code, integration.DirectionInbound)
		assert.Equal(t, integration.FailureConfig, inLog.FailureKind, "inbound Install failure must classify as config")

		inDry := receiver.DryRun(ctx, inContract, systemInstallFail, inScript, &integration.InboundRequest{
			Protocol:     "http",
			Method:       "POST",
			Path:         "/integration/inbound/sys-install-fail/scriptlib.in",
			SystemCode:   systemInstallFail.Code,
			ContractCode: inContract.Code,
			Body:         []byte(`{"sex":"1"}`),
		}, inboundAck{Accepted: true})
		assert.Equal(t, integration.FailureConfig, inDry.FailureKind, "inbound DryRun Install failure must classify as config")

		_, err = invoker.Invoke(ctx, throwContract.Code, nil, integration.WithSystem(systemA.Code))
		require.ErrorIs(t, err, integration.ErrScriptFailed(""),
			"a host script lib function error during execution must classify through the normal script vocabulary")

		throwLog := latestLog(t, systemA.Code, throwContract.Code, integration.DirectionOutbound)
		assert.Equal(t, integration.FailureScript, throwLog.FailureKind,
			"a host script lib function error should log as FailureScript, not FailureConfig")
	})
}

// TestProvideIntegrationScriptLibBootValidation proves that registering a nil,
// invalid, colliding, or duplicate ScriptLib through ProvideIntegrationScriptLib
// fails fx boot and names the offending library.
func TestProvideIntegrationScriptLibBootValidation(t *testing.T) {
	boot := func(t *testing.T, extra ...fx.Option) error {
		t.Helper()

		engine, err := js.NewEngine(js.WithBaseLibs(jsconsole.New(nil), jscrypto.New()))
		require.NoError(t, err, "test JS engine should construct cleanly")

		opts := []fx.Option{
			fx.NopLogger,
			fx.Supply(engine, &config.IntegrationConfig{}, &config.DataSourcesConfig{}),
			fx.Provide(
				func() orm.DB { return nil },
				func() datasource.Registry { return nil },
				func() cron.Scheduler { return nil },
			),
			IntegrationModule,
			fx.Invoke(func(integration.Invoker) {}),
		}
		opts = append(opts, extra...)

		return fx.New(opts...).Err()
	}

	t.Run("NilLibFailsBoot", func(t *testing.T) {
		err := boot(t, ProvideIntegrationScriptLib(func() integration.ScriptLib { return nil }))
		require.ErrorIs(t, err, iexec.ErrNilScriptLib, "a nil host ScriptLib must fail boot")
	})

	t.Run("InvalidIdentifierFailsBoot", func(t *testing.T) {
		for _, bad := range []string{"bad-name", "class"} {
			err := boot(t, ProvideIntegrationScriptLib(func() integration.ScriptLib {
				return &HostOrderProbeLib{name: bad}
			}))
			require.ErrorIs(t, err, iexec.ErrInvalidScriptLibName, "invalid name %q must fail boot", bad)
			assert.Contains(t, err.Error(), bad, "boot error must name the invalid lib %q", bad)
		}
	})

	t.Run("AdapterBindingCollisionFailsBoot", func(t *testing.T) {
		for _, reserved := range []string{"codes", "http", "dispatch"} {
			err := boot(t, ProvideIntegrationScriptLib(func() integration.ScriptLib {
				return &HostOrderProbeLib{name: reserved}
			}))
			require.ErrorIs(t, err, iexec.ErrReservedScriptLibName, "adapter binding collision %q must fail boot", reserved)
			assert.Contains(t, err.Error(), reserved, "boot error must name colliding binding %q", reserved)
		}
	})

	t.Run("EngineBaselineCollisionFailsBoot", func(t *testing.T) {
		for _, baseline := range []string{"dayjs", "console", "Object"} {
			err := boot(t, ProvideIntegrationScriptLib(func() integration.ScriptLib {
				return &HostOrderProbeLib{name: baseline}
			}))
			require.ErrorIs(t, err, iexec.ErrReservedScriptLibName, "baseline global collision %q must fail boot", baseline)
			assert.Contains(t, err.Error(), baseline, "boot error must name colliding global %q", baseline)
		}
	})

	t.Run("DuplicateNameFailsBoot", func(t *testing.T) {
		err := boot(t,
			ProvideIntegrationScriptLib(func() integration.ScriptLib { return &HostOrderProbeLib{name: "dupHelper"} }),
			ProvideIntegrationScriptLib(func() integration.ScriptLib { return &HostOrderProbeLib{name: "dupHelper"} }),
		)
		require.ErrorIs(t, err, iexec.ErrDuplicateScriptLib, "duplicate host ScriptLib names must fail boot")
		assert.Contains(t, err.Error(), "dupHelper", "boot error must name the duplicate lib")
	})
}
