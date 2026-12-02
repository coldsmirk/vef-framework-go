package integration

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/hashx"
	"github.com/coldsmirk/vef-framework-go/integration"
	"github.com/coldsmirk/vef-framework-go/internal/app"
	"github.com/coldsmirk/vef-framework-go/internal/apptest"
	"github.com/coldsmirk/vef-framework-go/internal/integration/auth"
	"github.com/coldsmirk/vef-framework-go/internal/integration/definition"
	"github.com/coldsmirk/vef-framework-go/internal/integration/exec"
	"github.com/coldsmirk/vef-framework-go/internal/integration/worker"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
	"github.com/coldsmirk/vef-framework-go/timex"
)

// PatientInfo is the standard model used by the typed-call assertions.
type PatientInfo struct {
	Name   string `json:"name"`
	Gender string `json:"gender"`
}

// LabReport is the standard inbound model dispatched to the test handler.
type LabReport struct {
	ReportID string `json:"reportId"`
}

// LabAck is the standard output the test handler returns.
type LabAck struct {
	Accepted bool `json:"accepted"`
}

// ModuleTestSuite boots the full framework with the integration module
// against an in-memory SQLite primary and a live httptest upstream.
type ModuleTestSuite struct {
	suite.Suite

	app        *app.App
	cleanup    func()
	db         orm.DB
	invoker    integration.Invoker
	concrete   *exec.Invoker
	receiver   *exec.Receiver
	replayer   integration.Replayer
	codec      *definition.SecretCodec
	registry   *auth.OutboundRegistry
	inboundReg *auth.InboundRegistry

	upstream           *httptest.Server
	seenAuth           string
	seenBody           []byte
	seenSOAPBody       []byte
	seenReport         string
	seenEnvelopeBody   []byte
	seenEnvelopeBranch string
	countedCalls       int
}

func TestModuleSuite(t *testing.T) {
	suite.Run(t, new(ModuleTestSuite))
}

func (s *ModuleTestSuite) SetupSuite() {
	mux := http.NewServeMux()

	mux.HandleFunc("/patients/query", func(w http.ResponseWriter, r *http.Request) {
		s.seenAuth = r.Header.Get("Authorization")
		s.seenBody, _ = io.ReadAll(r.Body)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"brxm":"张三","xb":"1"}`))
	})

	mux.HandleFunc("/soap/patient", func(w http.ResponseWriter, r *http.Request) {
		s.seenSOAPBody, _ = io.ReadAll(r.Body)

		w.Header().Set("Content-Type", "text/xml; charset=utf-8")
		_, _ = w.Write([]byte(`<Envelope><Body><PatientResult><brxm>李四</brxm><xb>2</xb></PatientResult></Body></Envelope>`))
	})

	mux.HandleFunc("/whoami", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	})

	mux.HandleFunc("/fail", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"msg":"boom"}`))
	})

	mux.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)

		_, _ = w.Write([]byte(`{}`))
	})

	mux.HandleFunc("/counted", func(w http.ResponseWriter, _ *http.Request) {
		s.countedCalls++

		_, _ = w.Write([]byte(`{"n":1}`))
	})

	mux.HandleFunc("/wrapped/patients", func(w http.ResponseWriter, r *http.Request) {
		s.seenEnvelopeBody, _ = io.ReadAll(r.Body)
		s.seenEnvelopeBranch = r.Header.Get("X-Branch")

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"name":"张三"}}`))
	})

	mux.HandleFunc("/wrapped/fail", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":9001,"msg":"branch offline","data":null}`))
	})

	s.upstream = httptest.NewServer(mux)

	labHandler := func(contract string) integration.InboundHandler {
		return integration.NewInboundHandler(contract, func(_ context.Context, report LabReport) (LabAck, error) {
			if report.ReportID == "boom" {
				return LabAck{}, errors.New("laboratory rejected the report")
			}

			s.seenReport = report.ReportID

			return LabAck{Accepted: true}, nil
		})
	}

	s.app, s.cleanup = apptest.NewTestApp(s.T(),
		fx.Replace(&config.IntegrationConfig{
			AutoMigrate: true,
			SecretKey:   base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32)),
			Log:         config.IntegrationLogConfig{Mode: config.IntegrationLogAll, Replay: true},
			Inbound: config.IntegrationInboundConfig{
				RateLimit: config.IntegrationInboundRateLimitConfig{Max: 3, Period: time.Minute},
			},
		}),
		fx.Provide(fx.Annotate(
			func() integration.InboundHandler { return labHandler("lab.result_received") },
			fx.ResultTags(`group:"vef:integration:inbound_handlers"`),
		)),
		fx.Provide(fx.Annotate(
			func() integration.InboundHandler { return labHandler("gw.result_received") },
			fx.ResultTags(`group:"vef:integration:inbound_handlers"`),
		)),
		fx.Provide(fx.Annotate(
			func() integration.InboundHandler { return labHandler("codes.result_received") },
			fx.ResultTags(`group:"vef:integration:inbound_handlers"`),
		)),
		fx.Provide(fx.Annotate(
			func() integration.InboundHandler { return labHandler("replay.result_received") },
			fx.ResultTags(`group:"vef:integration:inbound_handlers"`),
		)),
		Module,
		fx.Populate(&s.db, &s.invoker, &s.concrete, &s.receiver, &s.replayer, &s.codec, &s.registry, &s.inboundReg),
	)
}

func (s *ModuleTestSuite) TearDownSuite() {
	if s.cleanup != nil {
		s.cleanup()
	}

	s.upstream.Close()
}

// --- Seed helpers ---

func (s *ModuleTestSuite) createContract(code string, input, output json.RawMessage) *integration.Contract {
	contract := &integration.Contract{
		Code:         code,
		Name:         code,
		InputSchema:  input,
		OutputSchema: output,
		IsEnabled:    true,
	}

	_, err := s.db.NewInsert().Model(contract).Exec(s.T().Context())
	s.Require().NoError(err, "Contract seed should insert")

	return contract
}

func (s *ModuleTestSuite) createSystem(code string, authCfg *integration.OutboundAuthConfig) *integration.System {
	if authCfg != nil {
		scheme, ok := s.registry.Resolve(authCfg)
		s.Require().True(ok, "Seed auth scheme should resolve")
		s.Require().NoError(s.codec.EncryptOutboundAuth(scheme, authCfg, nil), "Seed auth should encrypt")
	}

	system := &integration.System{
		Code:         code,
		Name:         code,
		BaseURL:      s.upstream.URL,
		OutboundAuth: authCfg,
		Params:       map[string]string{"branch": "east-01"},
		IsEnabled:    true,
	}

	_, err := s.db.NewInsert().Model(system).Exec(s.T().Context())
	s.Require().NoError(err, "System seed should insert")

	return system
}

// createInboundSystem seeds a system reachable only inbound: no base URL,
// with the given inbound auth sealed the way the management API would store
// it (sensitive params encrypted).
func (s *ModuleTestSuite) createInboundSystem(code string, inboundAuth *integration.InboundAuthConfig) *integration.System {
	if inboundAuth != nil {
		scheme, ok := s.inboundReg.Resolve(inboundAuth)
		s.Require().True(ok, "Seed inbound auth scheme should resolve")
		s.Require().NoError(s.codec.EncryptInboundAuth(scheme, inboundAuth, nil), "Seed inbound auth should encrypt")
	}

	system := &integration.System{
		Code:        code,
		Name:        code,
		InboundAuth: inboundAuth,
		IsEnabled:   true,
	}

	_, err := s.db.NewInsert().Model(system).Exec(s.T().Context())
	s.Require().NoError(err, "Inbound system seed should insert")

	return system
}

// inboundRequest builds the envelope an HTTP gateway would hand the receiver;
// header keys are lowercased per the envelope contract.
func inboundRequest(system, contract, body string, headers map[string]string) *integration.InboundRequest {
	return &integration.InboundRequest{
		SystemCode:   system,
		ContractCode: contract,
		Protocol:     "http",
		Method:       "POST",
		Path:         "/integration/inbound/" + system + "/" + contract,
		Headers:      headers,
		Body:         []byte(body),
		ClientAddr:   "203.0.113.7",
	}
}

func (s *ModuleTestSuite) createAdapter(system *integration.System, contract *integration.Contract, script string) *integration.Adapter {
	return s.createDirectedAdapter(system, contract, integration.DirectionOutbound, script)
}

func (s *ModuleTestSuite) createDirectedAdapter(system *integration.System, contract *integration.Contract, direction integration.Direction, script string) *integration.Adapter {
	adapter := &integration.Adapter{
		SystemID:   system.ID,
		ContractID: contract.ID,
		Direction:  direction,
		Script:     script,
		IsEnabled:  true,
	}

	_, err := s.db.NewInsert().Model(adapter).Exec(s.T().Context())
	s.Require().NoError(err, "Adapter seed should insert")

	return adapter
}

func (s *ModuleTestSuite) createRoute(key, contractID, systemID string) {
	route := &integration.Route{
		RouteKey:   key,
		ContractID: contractID,
		SystemID:   systemID,
		IsEnabled:  true,
	}

	_, err := s.db.NewInsert().Model(route).Exec(s.T().Context())
	s.Require().NoError(err, "Route seed should insert")
}

func (s *ModuleTestSuite) createCodeMap(m *integration.CodeMap) *integration.CodeMap {
	if m.Name == "" {
		m.Name = m.CodeSet
	}

	_, err := s.db.NewInsert().Model(m).Exec(s.T().Context())
	s.Require().NoError(err, "Code map seed should insert")

	return m
}

func (s *ModuleTestSuite) findLogs(contractCode string) []integration.InvocationLog {
	var logs []integration.InvocationLog

	err := s.db.NewSelect().
		Model(&logs).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("contract_code", contractCode)
		}).
		Scan(s.T().Context())
	s.Require().NoError(err, "Log query should succeed")

	return logs
}

var (
	patientInputSchema  = json.RawMessage(`{"type":"object","properties":{"idCardNo":{"type":"string"}},"required":["idCardNo"]}`)
	patientOutputSchema = json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"gender":{"type":"string"}},"required":["name","gender"]}`)
)

const patientAdapterScript = `
const resp = http.post('/patients/query', { zjhm: input.idCardNo, branch: system.params.branch })
if (!resp.ok) errors.upstream('HIS returned ' + resp.status)
const d = resp.json()
return { name: d.brxm, gender: d.xb === '1' ? 'male' : 'female' }
`

const soapAdapterScript = `
const reqXml = new fxp.XMLBuilder().build({ Envelope: { Body: { QueryPatient: { zjhm: input.idCardNo } } } })
const resp = http.post('/soap/patient', reqXml, { headers: { 'Content-Type': 'text/xml; charset=utf-8' } })
if (!resp.ok) errors.upstream('HIS returned ' + resp.status)
const d = new fxp.XMLParser().parse(resp.text()).Envelope.Body.PatientResult
return { name: d.brxm, gender: String(d.xb) === '2' ? 'female' : 'male' }
`

// --- Tests ---

func (s *ModuleTestSuite) TestInvoke() {
	contract := s.createContract("patient.get", patientInputSchema, patientOutputSchema)
	system := s.createSystem("his-a", &integration.OutboundAuthConfig{
		Scheme: auth.OutboundSchemeBearer,
		Params: map[string]string{"token": "his-token"},
	})
	s.createAdapter(system, contract, patientAdapterScript)

	s.Run("StandardModelReturned", func() {
		result, err := s.invoker.Invoke(s.T().Context(), "patient.get",
			map[string]any{"idCardNo": "110101199001010011"},
			integration.WithSystem("his-a"),
		)
		s.Require().NoError(err, "Invocation should succeed")

		s.Equal("his-a", result.System(), "Result should carry the serving system")
		s.False(result.Cached(), "Fresh invocation should not be cached")

		var patient PatientInfo
		s.Require().NoError(result.Decode(&patient), "Output should decode into the business struct")
		s.Equal("张三", patient.Name, "Adapter should map the external field")
		s.Equal("male", patient.Gender, "Adapter should translate the external code")
	})

	s.Run("CredentialsDecryptedForUpstreamOnly", func() {
		s.Equal("Bearer his-token", s.seenAuth, "Upstream should receive the decrypted bearer token")

		stored := new(integration.System)
		err := s.db.NewSelect().Model(stored).Where(func(cb orm.ConditionBuilder) {
			cb.Equals("code", "his-a")
		}).Scan(s.T().Context())
		s.Require().NoError(err, "Stored system should load")
		s.Contains(stored.OutboundAuth.Params["token"], "enc:", "Stored token should be encrypted at rest")
	})

	s.Run("ScriptBindingsReachUpstream", func() {
		s.Contains(string(s.seenBody), "east-01", "system.params should be visible to the script")
		s.Contains(string(s.seenBody), "110101199001010011", "input should be visible to the script")
	})

	s.Run("TypedCallDecodes", func() {
		patient, err := integration.Call[PatientInfo](s.T().Context(), s.invoker, "patient.get",
			map[string]any{"idCardNo": "110101199001010011"},
			integration.WithSystem("his-a"),
		)
		s.Require().NoError(err, "Typed call should succeed")
		s.Equal("张三", patient.Name, "Typed call should decode the standard model")
	})

	s.Run("InvocationLogged", func() {
		logs := s.findLogs("patient.get")
		s.Require().NotEmpty(logs, "Success should be logged in mode=all")

		entry := logs[0]
		s.Equal(integration.FailureKind(""), entry.FailureKind, "Success should carry no failure kind")
		s.Require().NotEmpty(entry.HTTPTrace, "Wire trace should be captured")
		s.Equal(integration.MaskedSecret, entry.HTTPTrace[0].RequestHeaders["authorization"],
			"Captured Authorization header must be masked")
	})

	s.Run("StatsRecorded", func() {
		stats := s.concrete.Stats()
		s.Require().NotEmpty(stats, "Stats should have entries")

		found := false
		for _, stat := range stats {
			if stat.System == "his-a" && stat.Contract == "patient.get" {
				found = true

				s.Positive(stat.Successes, "Successes should be counted")
			}
		}

		s.True(found, "Stats should carry the (system, contract) pair")
	})
}

func (s *ModuleTestSuite) TestXMLAdapter() {
	contract := s.createContract("patient.get_soap", patientInputSchema, patientOutputSchema)
	system := s.createSystem("his-soap", nil)
	s.createAdapter(system, contract, soapAdapterScript)

	patient, err := integration.Call[PatientInfo](s.T().Context(), s.invoker, "patient.get_soap",
		map[string]any{"idCardNo": "110101199001010011"},
		integration.WithSystem("his-soap"),
	)
	s.Require().NoError(err, "SOAP-style invocation should succeed")

	s.Run("ResponseParsedWithXMLParser", func() {
		s.Equal("李四", patient.Name, "Adapter should extract the name from the XML envelope")
		s.Equal("female", patient.Gender, "Adapter should translate the external gender code")
	})

	s.Run("RequestBuiltWithXMLBuilder", func() {
		s.Contains(string(s.seenSOAPBody), "<zjhm>110101199001010011</zjhm>",
			"Script should serialize the request through fxp.XMLBuilder")
	})
}

var (
	labInputSchema  = json.RawMessage(`{"type":"object","properties":{"reportId":{"type":"string"}},"required":["reportId"]}`)
	labOutputSchema = json.RawMessage(`{"type":"object","properties":{"accepted":{"type":"boolean"}},"required":["accepted"]}`)
)

const labInboundScript = `
const doc = JSON.parse(request.body)
const ack = dispatch({ reportId: doc.rid })
return { $response: { status: 200, body: { received: ack.accepted } } }
`

func (s *ModuleTestSuite) TestInboundDelivery() {
	contract := s.createContract("lab.result_received", labInputSchema, labOutputSchema)
	system := s.createInboundSystem("lis-in", &integration.InboundAuthConfig{
		Scheme: auth.InboundSchemeHeader,
		Params: map[string]string{"x-api-key": "cb-key-1"},
	})
	s.createDirectedAdapter(system, contract, integration.DirectionInbound, labInboundScript)

	authed := map[string]string{"x-api-key": "cb-key-1"}

	s.Run("DeliveryDispatchesToHandler", func() {
		reply, err := s.receiver.Receive(s.T().Context(), inboundRequest("lis-in", "lab.result_received",
			`{"rid":"R-1001"}`, authed))
		s.Require().NoError(err, "An authenticated delivery should succeed")

		s.Equal("R-1001", s.seenReport, "The handler should receive the translated standard input")

		replyMap, ok := reply.(map[string]any)
		s.Require().True(ok, "The script reply should export as a map")

		envelope, ok := replyMap["$response"].(map[string]any)
		s.Require().True(ok, "The reply should carry the response envelope")
		s.Equal(map[string]any{"received": true}, envelope["body"], "The reply should carry the handler output")
	})

	s.Run("CredentialsStoredEncrypted", func() {
		stored := new(integration.System)
		err := s.db.NewSelect().Model(stored).Where(func(cb orm.ConditionBuilder) {
			cb.Equals("code", "lis-in")
		}).Scan(s.T().Context())
		s.Require().NoError(err, "Stored system should load")
		s.Contains(stored.InboundAuth.Params["x-api-key"], "enc:",
			"The credential header value must be encrypted at rest via the sensitive-all wildcard")
	})

	s.Run("PresentedCredentialScrubbedFromTrace", func() {
		logs := s.findLogs("lab.result_received")
		s.Require().NotEmpty(logs, "The delivery should be logged in mode=all")

		captured := false

		for _, entry := range logs {
			trace, err := json.Marshal(entry.HTTPTrace)
			s.Require().NoError(err, "The recorded trace should marshal")
			s.NotContains(string(trace), "cb-key-1",
				"A presented inbound credential must never reach the invocation log")

			for _, exchange := range entry.HTTPTrace {
				if value, ok := exchange.RequestHeaders["x-api-key"]; ok {
					captured = true

					s.Equal(integration.MaskedSecret, value, "The credential header must be captured masked")
				}
			}
		}

		s.True(captured, "The credential header must actually reach the capture, otherwise the scrubbing assertion is vacuous")
	})

	s.Run("WrongKeyRejectedUniformly", func() {
		_, err := s.receiver.Receive(s.T().Context(), inboundRequest("lis-in", "lab.result_received",
			`{"rid":"R-x"}`, map[string]string{"x-api-key": "wrong"}))
		s.Require().ErrorIs(err, integration.ErrInboundAuthFailed, "A wrong key must deny with the uniform sentinel")

		_, err = s.receiver.Receive(s.T().Context(), inboundRequest("lis-in", "lab.result_received",
			`{"rid":"R-x"}`, nil))
		s.Require().ErrorIs(err, integration.ErrInboundAuthFailed, "A missing key must deny identically")
	})

	s.Run("NoInboundAuthFailsClosed", func() {
		s.createInboundSystem("lis-closed", nil)

		_, err := s.receiver.Receive(s.T().Context(), inboundRequest("lis-closed", "lab.result_received",
			`{"rid":"R-x"}`, authed))
		s.Require().ErrorIs(err, integration.ErrInboundAuthFailed,
			"A system without inbound auth must refuse inbound delivery")
	})

	s.Run("InputSchemaEnforcedAtDispatch", func() {
		mistranslating := s.createInboundSystem("lis-mistranslating", &integration.InboundAuthConfig{
			Scheme: auth.InboundSchemeHeader,
			Params: map[string]string{"x-api-key": "cb-key-1"},
		})
		s.createDirectedAdapter(mistranslating, contract, integration.DirectionInbound,
			`dispatch({ wrong: true }); return {}`)

		_, err := s.receiver.Receive(s.T().Context(), inboundRequest("lis-mistranslating", "lab.result_received", `{}`, authed))
		s.Require().Error(err, "A dispatch violating the input schema should fail")
		s.ErrorIs(err, integration.ErrInputInvalid(""), "The failure should classify as input-invalid")
	})

	s.Run("HandlerErrorKeepsClassification", func() {
		_, err := s.receiver.Receive(s.T().Context(), inboundRequest("lis-in", "lab.result_received",
			`{"rid":"boom"}`, authed))
		s.Require().Error(err, "An uncaught handler error should surface")
		s.Contains(err.Error(), "laboratory rejected", "The handler's own error should be preserved")

		logs := s.findLogs("lab.result_received")
		s.Require().NotEmpty(logs, "Inbound deliveries should be logged")

		found := false
		for _, entry := range logs {
			if entry.FailureKind == integration.FailureHandler {
				found = true

				s.Equal(integration.DirectionInbound, entry.Direction, "The log entry should carry the inbound direction")
			}
		}

		s.True(found, "The handler failure should be classified as handler, not script")
	})

	s.Run("ScriptMayShapeTheErrorReply", func() {
		catching := s.createInboundSystem("lis-catching", &integration.InboundAuthConfig{
			Scheme: auth.InboundSchemeHeader,
			Params: map[string]string{"x-api-key": "cb-key-1"},
		})
		s.createDirectedAdapter(catching, contract, integration.DirectionInbound, `
try {
  dispatch({ reportId: 'boom' })
  return { $response: { status: 200, body: 'OK' } }
} catch (e) {
  return { $response: { status: 200, body: 'REJECTED' } }
}`)

		reply, err := s.receiver.Receive(s.T().Context(), inboundRequest("lis-catching", "lab.result_received", `{}`, authed))
		s.Require().NoError(err, "The script owns the external-facing reply when it catches the failure")

		replyMap, ok := reply.(map[string]any)
		s.Require().True(ok, "The caught-error reply should export as a map")

		envelope, ok := replyMap["$response"].(map[string]any)
		s.Require().True(ok, "The caught-error reply should carry the response envelope")
		s.Equal("REJECTED", envelope["body"], "The script should shape the external-facing error reply")

		var caughtLog []integration.InvocationLog

		err = s.db.NewSelect().Model(&caughtLog).Where(func(cb orm.ConditionBuilder) {
			cb.Equals("system_code", "lis-catching")
		}).Scan(s.T().Context())
		s.Require().NoError(err, "Log query should succeed")
		s.Require().NotEmpty(caughtLog, "The delivery should be logged")
		s.Equal(integration.FailureHandler, caughtLog[0].FailureKind,
			"The caught dispatch failure must still be classified for the record")
	})

	s.Run("MissingHandlerIsConfigFault", func() {
		orphan := s.createContract("lab.orphan", nil, nil)
		s.createDirectedAdapter(system, orphan, integration.DirectionInbound, `dispatch({}); return {}`)

		_, err := s.receiver.Receive(s.T().Context(), inboundRequest("lis-in", "lab.orphan", `{}`, authed))
		s.Require().ErrorIs(err, integration.ErrInboundHandlerMissing, "A contract without a handler is a config fault")
	})

	s.Run("ScriptSchemeVerifies", func() {
		scripted := s.createInboundSystem("lis-scripted", &integration.InboundAuthConfig{
			Scheme: auth.InboundSchemeScript,
			Params: map[string]string{"token": "tok-9"},
			Script: `return request.headers['x-partner-token'] === params.token`,
		})
		s.createDirectedAdapter(scripted, contract, integration.DirectionInbound, labInboundScript)

		_, err := s.receiver.Receive(s.T().Context(), inboundRequest("lis-scripted", "lab.result_received",
			`{"rid":"R-2"}`, map[string]string{"x-partner-token": "tok-9"}))
		s.Require().NoError(err, "The verification script should decrypt params and grant access")

		_, err = s.receiver.Receive(s.T().Context(), inboundRequest("lis-scripted", "lab.result_received",
			`{"rid":"R-2"}`, map[string]string{"x-partner-token": "nope"}))
		s.Require().ErrorIs(err, integration.ErrInboundAuthFailed, "A falsy script verdict must deny")
	})

	s.Run("StatsCarryDirection", func() {
		stats := s.concrete.Stats()

		var inbound, rejected, authRejected bool

		for _, stat := range stats {
			if stat.System == "lis-in" && stat.Contract == "lab.result_received" && stat.Direction == integration.DirectionInbound {
				inbound = true

				s.Positive(stat.Successes, "Successful deliveries should be counted")

				rejected = stat.Failures[integration.FailureHandler] > 0
			}

			// Verification rejections aggregate under the system alone: the
			// contract code is unvalidated caller input at rejection time.
			if stat.System == "lis-in" && stat.Contract == "" && stat.Direction == integration.DirectionInbound {
				authRejected = stat.Failures[integration.FailureAuth] > 0
			}
		}

		s.True(inbound, "Stats should carry the inbound (system, contract, direction) tuple")
		s.True(rejected, "Handler failures should surface in stats")
		s.True(authRejected, "Auth rejections should surface under the system with an empty contract")
	})
}

// postInbound sends one request through the full HTTP stack to the inbound
// gateway endpoint.
func (s *ModuleTestSuite) postInbound(system, contract, body string, headers map[string]string) *http.Response {
	req := httptest.NewRequestWithContext(context.Background(), "POST",
		"/integration/inbound/"+system+"/"+contract, strings.NewReader(body))
	for name, value := range headers {
		req.Header.Set(name, value)
	}

	resp, err := s.app.Test(req)
	s.Require().NoError(err, "Gateway test request should not fail")

	return resp
}

func (s *ModuleTestSuite) TestInboundGateway() {
	contract := s.createContract("gw.result_received", labInputSchema, labOutputSchema)
	system := s.createInboundSystem("lis-http", &integration.InboundAuthConfig{
		Scheme: auth.InboundSchemeHeader,
		Params: map[string]string{"x-api-key": "cb-key-9"},
	})
	s.createDirectedAdapter(system, contract, integration.DirectionInbound, `
const doc = JSON.parse(request.body)
const ack = dispatch({ reportId: doc.rid })
return { $response: { status: 200, headers: { 'Content-Type': 'text/xml' }, body: '<Ack>' + (ack.accepted ? '0' : '1') + '</Ack>' } }
`)

	s.Run("ExternalShapedReply", func() {
		resp := s.postInbound("lis-http", "gw.result_received", `{"rid":"R-GW-1"}`,
			map[string]string{"X-API-Key": "cb-key-9"})

		s.Equal(http.StatusOK, resp.StatusCode, "The delivery should succeed end to end")
		s.Equal("text/xml", resp.Header.Get("Content-Type"), "The script should control the content type")

		body, err := io.ReadAll(resp.Body)
		s.Require().NoError(err, "Response body should read")
		s.Equal("<Ack>0</Ack>", string(body), "The external system should receive the script-shaped XML reply")
		s.Equal("R-GW-1", s.seenReport, "The handler should receive the dispatched standard input")
	})

	s.Run("AuthFailureRendersUniform401", func() {
		resp := s.postInbound("lis-http", "gw.result_received", `{"rid":"R-GW-2"}`,
			map[string]string{"X-API-Key": "wrong"})

		s.Equal(http.StatusUnauthorized, resp.StatusCode, "A failed verification should render 401")

		body, err := io.ReadAll(resp.Body)
		s.Require().NoError(err, "Response body should read")
		s.NotContains(string(body), "mismatch", "The rejection reason must stay server-side")
	})

	s.Run("UnknownSystemRejected", func() {
		resp := s.postInbound("no-such-system", "gw.result_received", `{}`, nil)

		s.Equal(http.StatusUnauthorized, resp.StatusCode,
			"An unknown system must deny exactly like a failed verification so system codes cannot be enumerated")
	})

	s.Run("PlainReplyRendersAsJSON", func() {
		jsonSystem := s.createInboundSystem("lis-json", &integration.InboundAuthConfig{Scheme: auth.InboundSchemeNone})
		s.createDirectedAdapter(jsonSystem, contract, integration.DirectionInbound, `
const ack = dispatch({ reportId: JSON.parse(request.body).rid })
return { received: ack.accepted }
`)

		resp := s.postInbound("lis-json", "gw.result_received", `{"rid":"R-GW-3"}`, nil)

		s.Equal(http.StatusOK, resp.StatusCode, "A plain reply should succeed")
		s.Contains(resp.Header.Get("Content-Type"), "application/json", "A non-envelope reply should render as JSON")

		body, err := io.ReadAll(resp.Body)
		s.Require().NoError(err, "Response body should read")
		s.JSONEq(`{"received":true}`, string(body), "The reply value should be the JSON body")
	})

	s.Run("PerSystemRateLimit", func() {
		floodSystem := s.createInboundSystem("lis-flood", &integration.InboundAuthConfig{Scheme: auth.InboundSchemeNone})
		s.createDirectedAdapter(floodSystem, contract, integration.DirectionInbound,
			`dispatch({ reportId: 'R-FLOOD' }); return { $response: { status: 200, body: 'ok' } }`)

		var last int
		for range 4 {
			resp := s.postInbound("lis-flood", "gw.result_received", `{}`, nil)
			last = resp.StatusCode
		}

		s.Equal(http.StatusTooManyRequests, last, "The fourth delivery should trip the per-system limit")

		resp := s.postInbound("lis-json", "gw.result_received", `{"rid":"R-GW-4"}`, nil)
		s.Equal(http.StatusOK, resp.StatusCode, "Another system's deliveries must not be starved")
	})
}

func (s *ModuleTestSuite) TestInboundDryRun() {
	contract := s.createContract("dry.inbound", labInputSchema, labOutputSchema)
	system := s.createInboundSystem("lis-dry", nil)

	request := inboundRequest("lis-dry", "dry.inbound", `{"rid":"R-DRY"}`, nil)

	s.Run("UnsavedScriptRunsAgainstStubbedHandler", func() {
		dryRun := s.receiver.DryRun(s.T().Context(), contract, system, `
const doc = JSON.parse(request.body)
const ack = dispatch({ reportId: doc.rid })
return { $response: { status: 200, body: '<Ack>' + (ack.accepted ? '0' : '1') + '</Ack>' } }
`, request, map[string]any{"accepted": true})

		s.Empty(dryRun.Error, "The dry run should succeed without a registered handler or inbound auth")
		s.Equal(map[string]any{"reportId": "R-DRY"}, dryRun.DispatchedInput,
			"The dispatched standard input should be reported for inspection")

		reply, ok := dryRun.Reply.(map[string]any)
		s.Require().True(ok, "The reply should export as a map")

		envelope, ok := reply["$response"].(map[string]any)
		s.Require().True(ok, "The reply should carry the response envelope")
		s.Equal("<Ack>0</Ack>", envelope["body"], "The stubbed output should flow through the reply shaping")
	})

	s.Run("InputSchemaStillEnforced", func() {
		dryRun := s.receiver.DryRun(s.T().Context(), contract, system,
			`dispatch({ wrong: true }); return {}`, request, map[string]any{"accepted": true})

		s.Equal(integration.FailureInputInvalid, dryRun.FailureKind,
			"A dispatch violating the input schema should classify as input-invalid")
		s.NotEmpty(dryRun.Error, "The schema violation should be reported")
	})

	s.Run("SampleOutputStillSchemaChecked", func() {
		dryRun := s.receiver.DryRun(s.T().Context(), contract, system, `
dispatch({ reportId: JSON.parse(request.body).rid })
return {}
`, request, map[string]any{"accepted": "yes"})

		s.Equal(integration.FailureOutputInvalid, dryRun.FailureKind,
			"A sample output violating the output schema should classify as output-invalid")
	})
}

// TestContractLabelsFilter covers the shared label equality filter against
// the real contract table: pairs AND-combine and unlabeled rows never match.
func (s *ModuleTestSuite) TestContractLabelsFilter() {
	insert := func(code string, labels map[string]string) {
		contract := &integration.Contract{Code: code, Name: code, Labels: labels, IsEnabled: true}
		_, err := s.db.NewInsert().Model(contract).Exec(s.T().Context())
		s.Require().NoError(err, "Labeled contract seed should insert")
	}

	insert("lbl-inspection", map[string]string{"scene": "inspection", "app": "smp"})
	insert("lbl-billing", map[string]string{"scene": "billing"})
	insert("lbl-none", nil)

	find := func(labels map[string]string) []string {
		var contracts []integration.Contract

		err := s.db.NewSelect().Model(&contracts).
			Where(func(cb orm.ConditionBuilder) { cb.Contains("code", "lbl-") }).
			Where(orm.LabelsEqual("labels", labels)).
			OrderBy("code").
			Scan(s.T().Context())
		s.Require().NoError(err, "Label-filtered query should run")

		codes := make([]string, 0, len(contracts))
		for _, contract := range contracts {
			codes = append(codes, contract.Code)
		}

		return codes
	}

	s.Run("SinglePairMatches", func() {
		s.Equal([]string{"lbl-inspection"}, find(map[string]string{"scene": "inspection"}), "One pair should select the matching contract only")
	})

	s.Run("PairsAndCombine", func() {
		s.Equal([]string{"lbl-inspection"}, find(map[string]string{"scene": "inspection", "app": "smp"}), "All pairs must match")
		s.Empty(find(map[string]string{"scene": "inspection", "app": "other"}), "A mismatching pair should exclude the row")
	})

	s.Run("UnlabeledRowsNeverMatch", func() {
		s.Equal([]string{"lbl-billing"}, find(map[string]string{"scene": "billing"}), "Rows without labels stay out of every label query")
	})
}

func (s *ModuleTestSuite) TestRouting() {
	echoScript := `return { sys: system.code }`

	c1 := s.createContract("route.c1", nil, nil)
	c2 := s.createContract("route.c2", nil, nil)
	sysA := s.createSystem("route-sys-a", nil)
	sysB := s.createSystem("route-sys-b", nil)
	sysC := s.createSystem("route-sys-c", nil)

	for _, system := range []*integration.System{sysA, sysB, sysC} {
		s.createAdapter(system, c1, echoScript)
		s.createAdapter(system, c2, echoScript)
	}

	s.createRoute("east", c1.ID, sysA.ID) // exact: c1 + east
	s.createRoute("east", "", sysB.ID)    // wildcard: any contract + east
	s.createRoute("", "", sysC.ID)        // default route

	servedBy := func(contract string, opts ...integration.InvokeOption) string {
		result, err := s.invoker.Invoke(s.T().Context(), contract, nil, opts...)
		s.Require().NoError(err, "Routed invocation should succeed")

		return result.System()
	}

	s.Run("ExactMatchWins", func() {
		s.Equal("route-sys-a", servedBy("route.c1", integration.WithRoute("east")),
			"Exact (key, contract) rule should win")
	})

	s.Run("WildcardCoversOtherContracts", func() {
		s.Equal("route-sys-b", servedBy("route.c2", integration.WithRoute("east")),
			"Contract-wildcard rule should serve other contracts")
	})

	s.Run("DefaultRouteWithoutTarget", func() {
		s.Equal("route-sys-c", servedBy("route.c1"),
			"No target option should resolve the empty route key")
	})

	s.Run("UnknownKeyFails", func() {
		_, err := s.invoker.Invoke(s.T().Context(), "route.c1", nil, integration.WithRoute("west"))
		s.Require().Error(err, "Unmatched route key should fail")
		s.ErrorIs(err, integration.ErrRouteNotFound, "Error should be route-not-found")
	})

	s.Run("AmbiguousTargetFails", func() {
		_, err := s.invoker.Invoke(s.T().Context(), "route.c1", nil,
			integration.WithSystem("route-sys-a"), integration.WithRoute("east"))
		s.Require().Error(err, "Both target options should fail")
		s.ErrorIs(err, integration.ErrTargetAmbiguous, "Error should be target-ambiguous")
	})
}

func (s *ModuleTestSuite) TestCodeMapTranslation() {
	system := s.createSystem("codes-sys", nil)

	s.createCodeMap(&integration.CodeMap{
		SystemID: system.ID,
		CodeSet:  "gender",
		Name:     "性别",
		Entries: []integration.CodeMapEntry{
			{Canonical: "1", External: "M", ExternalAliases: []any{"Male", "m"}},
			{Canonical: "2", External: "F"},
			{Canonical: "0", External: "U", CanonicalAliases: []any{"9"}},
		},
		IsEnabled: true,
	})
	s.createCodeMap(&integration.CodeMap{
		SystemID:   system.ID,
		CodeSet:    "nation",
		Entries:    []integration.CodeMapEntry{{Canonical: "01", External: "CN"}},
		OnUnmapped: integration.UnmappedPolicyPassthrough,
		IsEnabled:  true,
	})
	s.createCodeMap(&integration.CodeMap{
		SystemID:          system.ID,
		CodeSet:           "marital",
		Entries:           []integration.CodeMapEntry{{Canonical: "10", External: "MARRIED"}},
		OnUnmapped:        integration.UnmappedPolicyFallback,
		FallbackCanonical: "0",
		FallbackExternal:  "UNK",
		IsEnabled:         true,
	})
	// Deliberately disabled: a disabled map must behave exactly like a missing one.
	s.createCodeMap(&integration.CodeMap{
		SystemID: system.ID,
		CodeSet:  "off",
		Entries:  []integration.CodeMapEntry{{Canonical: "1", External: "A"}},
	})

	run := func(contractCode, script string) (*integration.Result, error) {
		contract := s.createContract(contractCode, nil, nil)
		s.createAdapter(system, contract, script)

		return s.invoker.Invoke(s.T().Context(), contractCode, nil, integration.WithSystem(system.Code))
	}

	output := func(res *integration.Result) map[string]any {
		out, ok := res.Output().(map[string]any)
		s.Require().True(ok, "Output should be an object")

		return out
	}

	s.Run("AliasesMatchPrimariesEmit", func() {
		res, err := run("codes.translate", `
return {
  m: codes.toCanonical('gender', 'Male'),
  f: codes.toExternal('gender', '2'),
  nine: codes.toExternal('gender', 9),
  u: codes.toCanonical('gender', 'U'),
}`)
		s.Require().NoError(err, "Translation should succeed")

		out := output(res)
		s.Equal("1", out["m"], "An external alias should land on the canonical primary")
		s.Equal("F", out["f"], "The canonical primary should emit the external primary")
		s.Equal("U", out["nine"], "A canonical alias should match across value types and emit the primary")
		s.Equal("0", out["u"], "The external primary should land on the canonical primary")
	})

	s.Run("NumericValuesKeepTheirType", func() {
		s.createCodeMap(&integration.CodeMap{
			SystemID:  system.ID,
			CodeSet:   "priority",
			Entries:   []integration.CodeMapEntry{{Canonical: "high", External: float64(1)}},
			IsEnabled: true,
		})

		res, err := run("codes.numeric", `
return { wire: codes.toExternal('priority', 'high'), name: codes.toCanonical('priority', 1) }`)
		s.Require().NoError(err, "Numeric translation should succeed")

		out := output(res)
		s.Equal(float64(1), out["wire"], "The emitted value should stay a JSON number")
		s.Equal("high", out["name"], "A number input should address the entry by normalized form")
	})

	s.Run("UnmappedRejectClassifiesConfig", func() {
		_, err := run("codes.reject", `return codes.toExternal('gender', 'X')`)
		s.Require().ErrorIs(err, integration.ErrUnmappedValue("gender", "X"), "The reject policy should surface the unmapped-value error")

		logs := s.findLogs("codes.reject")
		s.Require().Len(logs, 1, "The failed invocation should be logged")
		s.Equal(integration.FailureConfig, logs[0].FailureKind, "An unmapped value is a configuration failure")
	})

	s.Run("PassthroughAndFallbackPolicies", func() {
		res, err := run("codes.lenient", `
return { pt: codes.toExternal('nation', 'ZZ'), fbOut: codes.toExternal('marital', '99'), fbIn: codes.toCanonical('marital', 'X') }`)
		s.Require().NoError(err, "Lenient policies should succeed")

		out := output(res)
		s.Equal("ZZ", out["pt"], "Passthrough should return the input unchanged")
		s.Equal("UNK", out["fbOut"], "toExternal should fall back to the external-side value")
		s.Equal("0", out["fbIn"], "toCanonical should fall back to the canonical-side value")
	})

	s.Run("PerCallOverrides", func() {
		res, err := run("codes.override", `
return { fb: codes.toExternal('gender', 'X', { fallback: 'U' }), pt: codes.toExternal('gender', 'X', { passthrough: true }) }`)
		s.Require().NoError(err, "Overrides on a reject map should succeed")

		out := output(res)
		s.Equal("U", out["fb"], "The per-call fallback should win over the stored reject policy")
		s.Equal("X", out["pt"], "The per-call passthrough should win over the stored reject policy")

		_, err = run("codes.override_reject", `return codes.toExternal('nation', 'ZZ', { reject: true })`)
		s.Require().ErrorIs(err, integration.ErrUnmappedValue("nation", "ZZ"), "A reject override should beat the stored passthrough policy")
	})

	s.Run("NullPassesThrough", func() {
		res, err := run("codes.null", `return { v: codes.toExternal('gender', null), tag: 'ok' }`)
		s.Require().NoError(err, "Null translation should succeed")

		out := output(res)
		s.Nil(out["v"], "null should pass through untranslated")
	})

	s.Run("MissingAndDisabledMapsReject", func() {
		_, err := run("codes.missing", `return codes.toExternal('ghost', '1')`)
		s.Require().ErrorIs(err, integration.ErrMissingCodeMap("ghost"), "An unconfigured code set should fail as missing")

		_, err = run("codes.disabled", `return codes.toExternal('off', '1')`)
		s.Require().ErrorIs(err, integration.ErrMissingCodeMap("off"), "A disabled map should fail exactly like a missing one")
	})

	s.Run("EntriesAccessor", func() {
		res, err := run("codes.entries", `
const outEntries = codes.entries('gender', 'toExternal')
const inEntries = codes.entries('gender', 'toCanonical')
return { nOut: outEntries.length, nIn: inEntries.length, first: outEntries[0].external }`)
		s.Require().NoError(err, "The entries accessor should succeed with an explicit direction")

		out := output(res)
		s.Equal(float64(3), out["nOut"], "All entries should be visible for toExternal")
		s.Equal(float64(3), out["nIn"], "All entries should be visible for toCanonical")
		s.Equal("M", out["first"], "Entries should surface the raw pair values")

		_, err = run("codes.entries_missing_dir", `return codes.entries('gender')`)
		s.Require().ErrorIs(err, integration.ErrScriptFailed(""), "Omitting the direction must fail as a script error")

		_, err = run("codes.entries_bad_dir", `return codes.entries('gender', 'to_external')`)
		s.Require().ErrorIs(err, integration.ErrScriptFailed(""), "An unknown direction must fail as a script error")
	})

	s.Run("InvalidOptionRejectedEagerly", func() {
		_, err := run("codes.badopt", `return codes.toExternal('gender', '1', { bogus: true })`)
		s.Require().ErrorIs(err, integration.ErrScriptFailed(""), "An unknown option must fail even when the value maps")
	})

	s.Run("InboundTranslation", func() {
		inbound := s.createInboundSystem("codes-in", &integration.InboundAuthConfig{Scheme: auth.InboundSchemeNone})
		contract := s.createContract("codes.result_received", nil, nil)
		s.createDirectedAdapter(inbound, contract, integration.DirectionInbound, `
const payload = JSON.parse(request.body)
const ack = dispatch({ reportId: codes.toCanonical('report_type', payload.type) })
return { accepted: ack.accepted, type: codes.toExternal('report_type', 'blood') }`)
		s.createCodeMap(&integration.CodeMap{
			SystemID:  inbound.ID,
			CodeSet:   "report_type",
			Entries:   []integration.CodeMapEntry{{Canonical: "blood", External: "BL"}},
			IsEnabled: true,
		})

		reply, err := s.receiver.Receive(s.T().Context(), inboundRequest("codes-in", "codes.result_received", `{"type":"BL"}`, nil))
		s.Require().NoError(err, "Inbound delivery should succeed")

		replyMap, ok := reply.(map[string]any)
		s.Require().True(ok, "The reply should export as a map")
		s.Equal(true, replyMap["accepted"], "The handler ack should reach the reply")
		s.Equal("BL", replyMap["type"], "The reply should translate back to the external code")
		s.Equal("blood", s.seenReport, "The handler should receive the canonical code")
	})
}

func (s *ModuleTestSuite) TestFailureClassification() {
	contract := s.createContract("classify.op", patientInputSchema, patientOutputSchema)
	system := s.createSystem("classify-sys", nil)

	invoke := func(script string, input any, opts ...integration.InvokeOption) error {
		adapter := s.createAdapter(system, contract, script)
		defer func() {
			_, err := s.db.NewDelete().Model(adapter).WherePK().Exec(s.T().Context())
			s.Require().NoError(err, "Adapter cleanup should succeed")
		}()

		opts = append(opts, integration.WithSystem("classify-sys"))
		_, err := s.invoker.Invoke(s.T().Context(), "classify.op", input, opts...)

		return err
	}

	validInput := map[string]any{"idCardNo": "1"}

	s.Run("InputInvalid", func() {
		err := invoke(patientAdapterScript, map[string]any{"wrong": true})
		s.Require().Error(err, "Schema-violating input should fail")
		s.ErrorIs(err, integration.ErrInputInvalid(""), "Error should carry the input-invalid code")
	})

	s.Run("UpstreamFailure", func() {
		err := invoke(`
			const resp = http.get('/fail')
			if (!resp.ok) errors.upstream('upstream said ' + resp.json().msg)
			return {}
		`, validInput)
		s.Require().Error(err, "Upstream 500 should fail")
		s.ErrorIs(err, integration.ErrUpstreamFailed(""), "Error should carry the upstream code")
		s.Contains(err.Error(), "boom", "Upstream message should surface")
	})

	s.Run("OutputInvalid", func() {
		err := invoke(`return { unexpected: 1 }`, validInput)
		s.Require().Error(err, "Schema-violating output should fail")
		s.ErrorIs(err, integration.ErrOutputInvalid(""), "Error should carry the output-invalid code")
	})

	s.Run("ScriptFailure", func() {
		err := invoke(`const x = null; return x.field`, validInput)
		s.Require().Error(err, "Throwing script should fail")
		s.ErrorIs(err, integration.ErrScriptFailed(""), "Error should carry the script code")
	})

	s.Run("Timeout", func() {
		err := invoke(`http.get('/slow'); return { name: 'x', gender: 'male' }`, validInput,
			integration.WithTimeout(80*time.Millisecond))
		s.Require().Error(err, "Slow upstream should exceed the run timeout")
		s.ErrorIs(err, integration.ErrInvocationTimeout, "Error should be the timeout sentinel")
	})

	s.Run("FailureKindsLogged", func() {
		kinds := make(map[integration.FailureKind]bool)
		for _, entry := range s.findLogs("classify.op") {
			kinds[entry.FailureKind] = true
		}

		for _, kind := range []integration.FailureKind{
			integration.FailureInputInvalid,
			integration.FailureUpstream,
			integration.FailureOutputInvalid,
			integration.FailureScript,
			integration.FailureTimeout,
		} {
			s.True(kinds[kind], "Failure kind %q should be logged", kind)
		}
	})
}

func (s *ModuleTestSuite) TestDefinitionGuards() {
	s.Run("UnknownContract", func() {
		_, err := s.invoker.Invoke(s.T().Context(), "no.such.contract", nil, integration.WithSystem("x"))
		s.Require().Error(err, "Unknown contract should fail")
		s.ErrorIs(err, integration.ErrContractNotFound, "Error should be contract-not-found")
	})

	s.Run("DisabledSystem", func() {
		contract := s.createContract("guard.op", nil, nil)
		system := s.createSystem("guard-sys", nil)
		s.createAdapter(system, contract, `return {}`)

		_, err := s.db.NewUpdate().Model(system).Set("is_enabled", false).WherePK().Exec(s.T().Context())
		s.Require().NoError(err, "System disable should persist")

		_, err = s.invoker.Invoke(s.T().Context(), "guard.op", nil, integration.WithSystem("guard-sys"))
		s.Require().Error(err, "Disabled system should refuse invocations")
		s.ErrorIs(err, integration.ErrSystemDisabled, "Error should be system-disabled")
	})

	s.Run("MissingAdapter", func() {
		s.createContract("guard.no-adapter", nil, nil)
		s.createSystem("guard-sys-2", nil)

		_, err := s.invoker.Invoke(s.T().Context(), "guard.no-adapter", nil, integration.WithSystem("guard-sys-2"))
		s.Require().Error(err, "Missing adapter should fail")
		s.ErrorIs(err, integration.ErrAdapterNotFound, "Error should be adapter-not-found")
	})

	s.Run("InboundAdapterDoesNotServeOutbound", func() {
		contract := s.createContract("guard.directed", nil, nil)
		system := s.createSystem("guard-sys-3", nil)
		s.createDirectedAdapter(system, contract, integration.DirectionInbound, `return {}`)

		_, err := s.invoker.Invoke(s.T().Context(), "guard.directed", nil, integration.WithSystem("guard-sys-3"))
		s.Require().Error(err, "An inbound-only binding should not serve outbound invocations")
		s.ErrorIs(err, integration.ErrAdapterNotFound, "The flows must stay direction-isolated")
	})
}

func (s *ModuleTestSuite) TestResponseCache() {
	contract := s.createContract("cache.op", nil, nil)
	system := s.createSystem("cache-sys", nil)
	s.createAdapter(system, contract, `return http.get('/counted').json()`)

	s.countedCalls = 0
	input := map[string]any{"q": 1}

	first, err := s.invoker.Invoke(s.T().Context(), "cache.op", input,
		integration.WithSystem("cache-sys"), integration.WithCache(time.Minute))
	s.Require().NoError(err, "First cached invocation should succeed")
	s.False(first.Cached(), "First invocation should hit the upstream")

	second, err := s.invoker.Invoke(s.T().Context(), "cache.op", input,
		integration.WithSystem("cache-sys"), integration.WithCache(time.Minute))
	s.Require().NoError(err, "Second cached invocation should succeed")
	s.True(second.Cached(), "Second invocation should come from the cache")
	s.Equal(first.Output(), second.Output(), "Cached output should match the original")
	s.Equal(1, s.countedCalls, "Upstream should be hit exactly once with caching")

	_, err = s.invoker.Invoke(s.T().Context(), "cache.op", input, integration.WithSystem("cache-sys"))
	s.Require().NoError(err, "Uncached invocation should succeed")
	s.Equal(2, s.countedCalls, "Without WithCache every invocation hits the upstream")
}

func (s *ModuleTestSuite) TestDryRun() {
	contract := s.createContract("dry.op", nil, patientOutputSchema)
	system := s.createSystem("dry-sys", &integration.OutboundAuthConfig{
		Scheme: auth.OutboundSchemeBearer,
		Params: map[string]string{"token": "dry-token"},
	})

	s.Run("UnsavedScriptRuns", func() {
		result := s.concrete.DryRun(s.T().Context(), contract, system, `
			const d = http.post('/patients/query', { probe: true }).json()
			return { name: d.brxm, gender: 'male' }
		`, nil)

		s.Empty(result.Error, "Dry run should succeed")
		s.Empty(result.FailureKind, "Dry run should carry no failure kind")
		s.Require().NotEmpty(result.Trace, "Dry run should capture the wire trace")
		s.Equal(integration.MaskedSecret, result.Trace[0].RequestHeaders["authorization"],
			"Dry-run trace must mask credentials")
		s.NotNil(result.Output, "Dry run should return the output")
	})

	s.Run("FailureIsClassifiedWithTrace", func() {
		result := s.concrete.DryRun(s.T().Context(), contract, system, `
			const resp = http.get('/fail')
			if (!resp.ok) errors.upstream('nope')
			return {}
		`, nil)

		s.Equal(integration.FailureUpstream, result.FailureKind, "Dry-run failure should be classified")
		s.NotEmpty(result.Trace, "Failed dry run should still carry the trace")
	})
}

func (s *ModuleTestSuite) TestConnectionProbe() {
	system := s.createSystem("probe-sys", nil)

	s.Run("Reachable", func() {
		check, err := s.concrete.TestConnection(s.T().Context(), system, "", "/whoami")
		s.Require().NoError(err, "Probe should not error on a live upstream")
		s.Require().NotNil(check.HTTP, "Base-url system should get an HTTP probe")
		s.True(check.HTTP.Reachable, "Live upstream should be reachable")
		s.Equal(http.StatusOK, check.HTTP.Status, "Probe should report the status")
		s.Nil(check.Database, "System without a data source should get no database probe")
	})

	s.Run("Unreachable", func() {
		dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		dead.Close()

		system := &integration.System{Code: "dead-sys", Name: "dead", BaseURL: dead.URL, IsEnabled: true}

		check, err := s.concrete.TestConnection(s.T().Context(), system, "", "/")
		s.Require().NoError(err, "Transport failure is data, not an error")
		s.Require().NotNil(check.HTTP, "Dead upstream should still get an HTTP probe")
		s.False(check.HTTP.Reachable, "Dead upstream should be unreachable")
		s.NotEmpty(check.HTTP.Error, "Probe should report the transport error")
	})
}

func (s *ModuleTestSuite) TestOutboundScriptAuth() {
	contract := s.createContract("auth.echo", nil, nil)

	system := s.createSystem("auth-script-sys", &integration.OutboundAuthConfig{
		Scheme: auth.OutboundSchemeScript,
		Params: map[string]string{"secret": "s3cr3t"},
		Script: `return { 'Authorization': 'Sign ' + crypto.md5(request.method + request.path + params.secret) }`,
	})
	s.createAdapter(system, contract, `http.post('/patients/query', { ping: 1 }); return {}`)

	s.Run("SignsEveryAdapterCall", func() {
		_, err := s.invoker.Invoke(s.T().Context(), "auth.echo", nil, integration.WithSystem("auth-script-sys"))
		s.Require().NoError(err, "Script-signed invocation should succeed")

		expected := "Sign " + hashx.MD5(http.MethodPost+"/patients/query"+"s3cr3t")
		s.Equal(expected, s.seenAuth, "The upstream should observe the script-computed credential")
	})

	s.Run("SecretStoredEncrypted", func() {
		stored := new(integration.System)
		err := s.db.NewSelect().Model(stored).Where(func(cb orm.ConditionBuilder) {
			cb.Equals("code", "auth-script-sys")
		}).Scan(s.T().Context())
		s.Require().NoError(err, "Stored system should load")
		s.Contains(stored.OutboundAuth.Params["secret"], "enc:",
			"The signing secret must be encrypted at rest via the sensitive-all wildcard")
		s.Contains(stored.OutboundAuth.Script, "crypto.md5",
			"The signing script is code, not a secret; it stays plaintext")
	})

	s.Run("ThrowingAuthScriptClassifiesConfig", func() {
		broken := s.createSystem("auth-broken-sys", &integration.OutboundAuthConfig{
			Scheme: auth.OutboundSchemeScript,
			Script: `throw new Error('vault unreachable')`,
		})
		s.createAdapter(broken, contract, `http.get('/patients/query'); return {}`)

		_, err := s.invoker.Invoke(s.T().Context(), "auth.echo", nil, integration.WithSystem("auth-broken-sys"))
		s.Require().Error(err, "A throwing signing script should fail the invocation")
		s.ErrorIs(err, integration.ErrInvalidAuthParams(""),
			"An auth-hook failure should classify as a configuration fault, not transport")
	})
}

func (s *ModuleTestSuite) TestOutboundEnvelope() {
	contract := s.createContract("envelope.get_patient", nil,
		json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"]}`))
	failContract := s.createContract("envelope.fail_call", nil, nil)

	system := &integration.System{
		Code:    "env-sys",
		Name:    "env-sys",
		BaseURL: s.upstream.URL,
		OutboundEnvelope: &integration.OutboundEnvelopeConfig{
			Request: `
				request.headers = Object.assign({}, request.headers, { 'X-Branch': system.params.branch })
				request.body = { biz: request.body }
				return request
			`,
			Response: `
				const parsed = response.json()
				if (parsed.code !== 0) { errors.upstream(parsed.msg) }
				return parsed.data
			`,
		},
		Params:    map[string]string{"branch": "east-01"},
		IsEnabled: true,
	}

	_, err := s.db.NewInsert().Model(system).Exec(s.T().Context())
	s.Require().NoError(err, "Enveloped system seed should insert")

	s.createAdapter(system, contract, `return http.post('/wrapped/patients', { id: input.id })`)
	s.createAdapter(system, failContract, `return http.get('/wrapped/fail')`)

	s.Run("WrapsAndUnwraps", func() {
		result, err := s.invoker.Invoke(s.T().Context(), "envelope.get_patient",
			map[string]any{"id": "P1"}, integration.WithSystem("env-sys"))
		s.Require().NoError(err, "Enveloped invocation should succeed")

		output, ok := result.Output().(map[string]any)
		s.Require().True(ok, "Output should be the standard model object")
		s.Equal("张三", output["name"], "The adapter should receive the unwrapped payload")
		s.JSONEq(`{"biz":{"id":"P1"}}`, string(s.seenEnvelopeBody), "The wrap script's body should reach the wire")
		s.Equal("east-01", s.seenEnvelopeBranch, "The wrap script should read the system binding")
	})

	s.Run("TraceRecordsTheWrappedRequest", func() {
		logs := s.findLogs("envelope.get_patient")
		s.Require().NotEmpty(logs, "Invocation should be logged")
		s.Require().NotEmpty(logs[0].HTTPTrace, "Log should carry the wire trace")
		s.Contains(logs[0].HTTPTrace[0].RequestBody, "biz",
			"The trace should record the wrapped request that crossed the wire")
	})

	s.Run("VendorErrorClassifiesUpstream", func() {
		_, err := s.invoker.Invoke(s.T().Context(), "envelope.fail_call", nil, integration.WithSystem("env-sys"))
		s.Require().Error(err, "A vendor-level error code should fail the invocation")
		s.ErrorIs(err, integration.ErrUpstreamFailed(""), "errors.upstream in the unwrap script should classify as upstream")
		s.Contains(err.Error(), "branch offline", "The vendor message should surface")
	})
}

func (s *ModuleTestSuite) TestDatabaseSystem() {
	contract := s.createContract("db.op", nil, nil)

	system := &integration.System{
		Code:       "db-sys",
		Name:       "db-sys",
		DataSource: &integration.DataSourceConfig{Kind: config.SQLite},
		IsEnabled:  true,
	}

	_, err := s.db.NewInsert().Model(system).Exec(s.T().Context())
	s.Require().NoError(err, "Database system seed should insert")

	s.createAdapter(system, contract, `return { answer: sql.queryOne('SELECT 42 AS answer').answer }`)

	s.Run("ScopedSQLQueries", func() {
		result, err := s.invoker.Invoke(s.T().Context(), "db.op", nil, integration.WithSystem("db-sys"))
		s.Require().NoError(err, "Database-backed invocation should succeed")

		output, ok := result.Output().(map[string]any)
		s.Require().True(ok, "Output should be the standard model object")
		s.InEpsilon(float64(42), output["answer"], 0, "sql.queryOne should reach the system database")
	})

	s.Run("WritesAreRejected", func() {
		roSystem := &integration.System{
			Code:       "db-sys-w",
			Name:       "db-sys-w",
			DataSource: &integration.DataSourceConfig{Kind: config.SQLite},
			IsEnabled:  true,
		}

		_, err := s.db.NewInsert().Model(roSystem).Exec(s.T().Context())
		s.Require().NoError(err, "Read-only system seed should insert")

		s.createAdapter(roSystem, contract, `sql.execute('CREATE TABLE x (y INTEGER)'); return {}`)

		_, err = s.invoker.Invoke(s.T().Context(), "db.op", nil, integration.WithSystem("db-sys-w"))
		s.Require().Error(err, "Write through the scoped sql lib should fail")
		s.ErrorIs(err, integration.ErrScriptFailed(""), "Read-only violation should classify as a script failure")
	})

	s.Run("WritesAllowedInReadWriteMode", func() {
		rwSystem := &integration.System{
			Code:       "db-sys-rw",
			Name:       "db-sys-rw",
			DataSource: &integration.DataSourceConfig{Kind: config.SQLite, Mode: integration.DataSourceModeReadWrite},
			IsEnabled:  true,
		}

		_, err := s.db.NewInsert().Model(rwSystem).Exec(s.T().Context())
		s.Require().NoError(err, "Read-write system seed should insert")

		s.createAdapter(rwSystem, contract, `
			sql.execute('CREATE TABLE exchange (id INTEGER)')
			sql.execute('INSERT INTO exchange (id) VALUES (?)', 7)
			return { count: sql.queryOne('SELECT COUNT(*) AS n FROM exchange').n }
		`)

		result, err := s.invoker.Invoke(s.T().Context(), "db.op", nil, integration.WithSystem("db-sys-rw"))
		s.Require().NoError(err, "Write through a read-write system should succeed")

		output, ok := result.Output().(map[string]any)
		s.Require().True(ok, "Output should be the standard model object")
		s.InEpsilon(float64(1), output["count"], 0, "The written row should read back")
	})

	s.Run("DatabaseProbe", func() {
		check, err := s.concrete.TestConnection(s.T().Context(), system, "", "")
		s.Require().NoError(err, "Database probe should not error")
		s.Require().NotNil(check.Database, "Data-source system should get a database probe")
		s.True(check.Database.Reachable, "In-memory SQLite should be reachable")
		s.NotEmpty(check.Database.Version, "Probe should report the server version")
		s.Nil(check.HTTP, "System without a base URL should get no HTTP probe")
	})

	s.Run("ReleaseSystemUnregisters", func() {
		s.Require().NoError(s.concrete.ReleaseSystem(s.T().Context(), "db-sys"), "Release should succeed")

		result, err := s.invoker.Invoke(s.T().Context(), "db.op", nil, integration.WithSystem("db-sys"))
		s.Require().NoError(err, "Invocation after release should lazily re-register the source")
		s.NotNil(result.Output(), "Re-registered source should serve queries")
	})
}

func (s *ModuleTestSuite) TestDiagnoseRoutes() {
	echoScript := `return {}`

	healthy := s.createContract("diag.ok", nil, nil)
	orphan := s.createContract("diag.orphan", nil, nil)
	s.createContract("diag.uncovered", nil, nil)
	sysUp := s.createSystem("diag-sys-up", nil)
	sysDown := s.createSystem("diag-sys-down", nil)

	s.createAdapter(sysUp, healthy, echoScript)

	_, err := s.db.NewUpdate().Model(sysDown).Set("is_enabled", false).WherePK().Exec(s.T().Context())
	s.Require().NoError(err, "System disable should persist")

	s.createRoute("diag-east", healthy.ID, sysUp.ID) // healthy: adapter exists
	s.createRoute("diag-east", orphan.ID, sysUp.ID)  // dangling: no adapter for orphan
	s.createRoute("diag-west", "", sysDown.ID)       // disabled system + wildcard gaps
	s.createRoute("diag-south", healthy.ID, sysDown.ID)

	report, err := definition.DiagnoseRoutes(s.T().Context(), s.db)
	s.Require().NoError(err, "Diagnosis should succeed")

	type probe struct {
		kind     integration.RouteFindingKind
		key      string
		contract string
		system   string
	}

	seen := make(map[probe]bool)
	for _, f := range report.Findings {
		seen[probe{kind: f.Kind, key: f.RouteKey, contract: f.ContractCode, system: f.SystemCode}] = true
	}

	s.Run("DanglingAdapterReported", func() {
		s.True(seen[probe{integration.RouteFindingDanglingAdapter, "diag-east", "diag.orphan", "diag-sys-up"}],
			"Contract-scoped route without an adapter should be reported")
	})

	s.Run("DisabledSystemReported", func() {
		s.True(seen[probe{integration.RouteFindingDisabledSystem, "diag-west", "", "diag-sys-down"}],
			"Wildcard route to a disabled system should be reported")
		s.True(seen[probe{integration.RouteFindingDisabledSystem, "diag-south", "diag.ok", "diag-sys-down"}],
			"Contract-scoped route to a disabled system should be reported")
	})

	s.Run("WildcardGapReported", func() {
		s.True(seen[probe{integration.RouteFindingWildcardGap, "diag-west", "diag.orphan", "diag-sys-down"}],
			"Wildcard route should report contracts its system cannot serve")
	})

	s.Run("UncoveredContractReported", func() {
		s.True(seen[probe{integration.RouteFindingUncoveredContract, "diag-east", "diag.uncovered", ""}],
			"An exact-only key should report contracts it does not cover")

		s.False(seen[probe{integration.RouteFindingUncoveredContract, "diag-east", "diag.orphan", ""}],
			"A contract with an exact rule under the key should not be reported, even a dangling one")

		s.False(seen[probe{integration.RouteFindingUncoveredContract, "diag-west", "diag.uncovered", ""}],
			"A key with a wildcard rule covers every contract")
	})

	s.Run("HealthyPairSilent", func() {
		for f := range seen {
			if f.contract == "diag.ok" && f.system == "diag-sys-up" {
				s.Failf("unexpected finding", "healthy route should produce no finding, got %+v", f)
			}
		}
	})
}

func (s *ModuleTestSuite) TestLogRetention() {
	insertLog := func(age time.Duration) *integration.InvocationLog {
		entry := &integration.InvocationLog{
			SystemCode:   "retention-sys",
			ContractCode: "retention.op",
		}

		_, err := s.db.NewInsert().Model(entry).Exec(s.T().Context())
		s.Require().NoError(err, "Log seed should insert")

		if age > 0 {
			_, err = s.db.NewUpdate().Model(entry).
				Set("created_at", time.Now().Add(-age)).
				WherePK().
				Exec(s.T().Context())
			s.Require().NoError(err, "Log backdating should persist")
		}

		return entry
	}

	old := insertLog(48 * time.Hour)
	fresh := insertLog(0)

	_, err := s.db.NewInsert().Model(&exec.InvocationReplay{ID: old.ID, Payload: "{}", CreatedAt: timex.Now().Add(-48 * time.Hour)}).Exec(s.T().Context())
	s.Require().NoError(err, "Replay payload seed should insert")

	pruner := worker.NewLogPruner(s.db, &config.IntegrationConfig{
		Log: config.IntegrationLogConfig{Retention: 24 * time.Hour},
	})
	pruner.Run(s.T().Context())

	remaining := s.findLogs("retention.op")
	s.Require().Len(remaining, 1, "Only the fresh row should survive the sweep")
	s.Equal(fresh.ID, remaining[0].ID, "The fresh row should survive")
	s.NotEqual(old.ID, remaining[0].ID, "The aged row should be pruned")

	exists, err := s.db.NewSelect().Model((*exec.InvocationReplay)(nil)).Where(func(cb orm.ConditionBuilder) {
		cb.Equals("id", old.ID)
	}).Exists(s.T().Context())
	s.Require().NoError(err, "Replay payload lookup should succeed")
	s.False(exists, "The aged row's replay payload should be pruned with it")
}

// TestReplay re-runs recorded invocations from their replay payloads: the
// lossless input reaches the upstream while every capture stays masked, the
// dry-run path records nothing, and an inbound replay answers each dispatch
// with the original handler result instead of running business code again.
func (s *ModuleTestSuite) TestReplay() {
	ctx := s.T().Context()

	contract := s.createContract("replay.op", patientInputSchema, patientOutputSchema)
	system := s.createSystem("replay-sys", nil)
	adapter := s.createAdapter(system, contract, `
const resp = http.post('/patients/query', { zjhm: input.idCardNo, pwd: input.password })
const d = resp.json()
return { name: d.brxm, gender: 'male' }
`)

	_, err := s.invoker.Invoke(ctx, "replay.op", map[string]any{"idCardNo": "110", "password": "s3cret"}, integration.WithSystem("replay-sys"))
	s.Require().NoError(err, "The original invocation should succeed")

	logs := s.findLogs("replay.op")
	s.Require().Len(logs, 1, "The invocation should be recorded")
	entry := logs[0]

	s.Run("PayloadIsKeptSealed", func() {
		s.True(entry.Replayable, "A recorded invocation should keep its replay payload")
		s.Contains(string(entry.Input), integration.MaskedSecret, "The log capture should still mask the sensitive field")

		stored := &exec.InvocationReplay{ID: entry.ID}
		s.Require().NoError(s.db.NewSelect().Model(stored).WherePK().Scan(ctx), "The replay payload should be stored")
		s.True(strings.HasPrefix(stored.Payload, "enc:"), "The payload should be sealed with the secret key")
		s.NotContains(stored.Payload, "s3cret", "The sealed payload should not expose the input")
	})

	s.Run("OutboundReplaysLosslessInput", func() {
		s.seenBody = nil

		replay, err := s.replayer.Replay(ctx, entry.ID, "")
		s.Require().NoError(err, "The replay should run")

		s.Empty(replay.FailureKind, "The replay should succeed")
		s.Contains(string(s.seenBody), "s3cret", "The upstream should receive the unmasked input")
		s.Contains(string(replay.Input), integration.MaskedSecret, "The replay result should mask what the log masks")
		s.NotContains(string(replay.Input), "s3cret", "The replay result should never disclose the masked value")
		s.JSONEq(string(entry.Output), string(replay.Output), "An unchanged adapter should reproduce the output")
		s.Require().Len(replay.HTTPTrace, 1, "The replay should carry its wire trace")
		s.False(replay.DefinitionChanged, "Untouched definitions should not be reported as changed")
		s.Len(s.findLogs("replay.op"), 1, "A replay should not be recorded to the invocation log")
	})

	s.Run("ScriptOverrideRunsInsteadOfTheSavedAdapter", func() {
		replay, err := s.replayer.Replay(ctx, entry.ID, `return { name: input.idCardNo, gender: 'female' }`)
		s.Require().NoError(err, "The replay should run")

		s.JSONEq(`{"name":"110","gender":"female"}`, string(replay.Output), "The unsaved script should produce the output")
		s.Empty(replay.HTTPTrace, "The override made no wire call")
	})

	s.Run("EditedDefinitionIsReported", func() {
		// Audit columns hold timex wall-clock values; writing a raw time.Time
		// would store it in UTC and misorder it under a non-UTC TZ.
		_, err := s.db.NewUpdate().Model(adapter).
			Set("updated_at", timex.Now().Add(time.Hour)).
			WherePK().
			Exec(ctx)
		s.Require().NoError(err, "The adapter edit should persist")

		replay, err := s.replayer.Replay(ctx, entry.ID, "")
		s.Require().NoError(err, "The replay should run")
		s.True(replay.DefinitionChanged, "An adapter edited after the invocation should be reported")
	})

	s.Run("EntryWithoutPayloadIsRefused", func() {
		bare := &integration.InvocationLog{SystemCode: "replay-sys", ContractCode: "replay.op"}
		_, err := s.db.NewInsert().Model(bare).Exec(ctx)
		s.Require().NoError(err, "Log seed should insert")

		_, err = s.replayer.Replay(ctx, bare.ID, "")
		s.ErrorIs(err, integration.ErrReplayUnavailable, "An entry recorded without a payload cannot be replayed")
	})

	s.Run("UnknownEntryIsNotFound", func() {
		_, err := s.replayer.Replay(ctx, "missing", "")
		s.ErrorIs(err, result.ErrRecordNotFound, "An unknown entry should be reported as not found")
	})
}

// TestInboundReplay re-runs recorded inbound deliveries: the stored request
// carries no credential, the translation script runs again against it, and the
// business handler's original results — failures included — answer the
// dispatches.
func (s *ModuleTestSuite) TestInboundReplay() {
	ctx := s.T().Context()

	contract := s.createContract("replay.result_received", labInputSchema, labOutputSchema)
	system := s.createInboundSystem("lis-replay", &integration.InboundAuthConfig{
		Scheme: auth.InboundSchemeHeader,
		Params: map[string]string{"x-api-key": "replay-key-1"},
	})
	s.createDirectedAdapter(system, contract, integration.DirectionInbound, labInboundScript)

	deliver := func(rid string) integration.InvocationLog {
		request := inboundRequest("lis-replay", "replay.result_received", `{"rid":"`+rid+`"}`,
			map[string]string{"x-api-key": "replay-key-1", "authorization": "Bearer caller-token"})
		request.Query = map[string]string{"batch": "7"}

		_, _ = s.receiver.Receive(ctx, request)

		logs := s.findLogs("replay.result_received")
		s.Require().NotEmpty(logs, "The delivery should be recorded")

		for _, entry := range logs {
			if strings.Contains(string(entry.Input), rid) {
				return entry
			}
		}

		s.FailNow("The delivery of " + rid + " should be recorded")

		return integration.InvocationLog{}
	}

	s.Run("TraceShowsQueryAndCaller", func() {
		entry := deliver("R-TRACE")

		s.Require().Len(entry.HTTPTrace, 1, "An inbound delivery should record one exchange")
		s.Contains(entry.HTTPTrace[0].URL, "batch=7", "The trace should keep the query string")
		s.Equal("203.0.113.7", entry.HTTPTrace[0].ClientAddr, "The trace should name the caller address")
	})

	s.Run("StoredRequestCarriesNoCredential", func() {
		entry := deliver("R-SEALED")

		stored := &exec.InvocationReplay{ID: entry.ID}
		s.Require().NoError(s.db.NewSelect().Model(stored).WherePK().Scan(ctx), "The replay payload should be stored")

		plain, err := s.codec.DecryptValue(stored.Payload)
		s.Require().NoError(err, "The payload should open with the secret key")
		s.NotContains(plain, "replay-key-1", "The verified credential should be scrubbed")
		s.NotContains(plain, "caller-token", "Credential headers should be dropped")
	})

	s.Run("ReplayUsesRecordedHandlerResults", func() {
		entry := deliver("R-OK")
		s.seenReport = ""

		replay, err := s.replayer.Replay(ctx, entry.ID, "")
		s.Require().NoError(err, "The replay should run")

		s.Empty(replay.FailureKind, "The replay should succeed")
		s.Empty(s.seenReport, "The business handler must not run again")
		s.JSONEq(string(entry.Input), string(replay.Input), "The script should dispatch the same standard input")
		s.JSONEq(string(entry.Output), string(replay.Output), "The dispatch should be answered with the recorded result")
		s.Require().Len(replay.HTTPTrace, 1, "The replay should render the delivery as one exchange")
		s.Contains(replay.HTTPTrace[0].ResponseBody, `"received":true`, "The reply should be shaped from the recorded result")
	})

	s.Run("ReplayReproducesHandlerFailure", func() {
		entry := deliver("boom")
		s.Require().Equal(integration.FailureHandler, entry.FailureKind, "The original delivery should fail in the handler")

		replay, err := s.replayer.Replay(ctx, entry.ID, "")
		s.Require().NoError(err, "The replay should run")

		s.Equal(integration.FailureHandler, replay.FailureKind, "The recorded handler failure should be reproduced")
		s.Contains(replay.Error, "laboratory rejected the report", "The recorded failure message should surface")
	})

	s.Run("EditedScriptDispatchingMoreThanRecordedFails", func() {
		entry := deliver("R-EXTRA")

		replay, err := s.replayer.Replay(ctx, entry.ID, `
const doc = JSON.parse(request.body)
dispatch({ reportId: doc.rid })
dispatch({ reportId: doc.rid })
return {}
`)
		s.Require().NoError(err, "The replay should run")
		s.Contains(replay.Error, exec.ErrReplayDispatchUnrecorded.Error(), "A dispatch the delivery never made has no recorded result")
	})
}
