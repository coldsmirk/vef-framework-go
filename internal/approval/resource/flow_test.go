package resource_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/suite"

	vef "github.com/coldsmirk/vef-framework-go"
	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/apptest"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
)

// FlowResourceTestSuite tests the flow resource operations via HTTP.
type FlowResourceTestSuite struct {
	apptest.Suite

	ctx        context.Context
	db         orm.DB
	token      string
	categoryID string
}

func TestFlowResource(t *testing.T) {
	suite.Run(t, new(FlowResourceTestSuite))
}

type OrderHandler struct {
	approval.BusinessHandler

	kind     approval.BusinessKind
	flowCode string
	binding  *approval.BusinessBindingConfig
}

func (h OrderHandler) Describe() approval.BusinessKindDescriptor {
	return approval.BusinessKindDescriptor{Kind: h.kind, Label: string(h.kind), FlowCode: h.flowCode, Binding: h.binding}
}

// orderBinding writes back to resource_binding_order, keyed by its composite
// unique key, so deploy checks a declaration against a live schema.
var orderBinding = &approval.BusinessBindingConfig{
	TableName:        "resource_binding_order",
	KeyColumns:       []string{"tenant_id", "order_no"},
	StatusColumn:     "approval_status",
	InstanceIDColumn: new("approval_instance_id"),
}

func (s *FlowResourceTestSuite) SetupSuite() {
	s.ctx = context.Background()
	s.db, s.token = setupResourceApp(
		&s.Suite,
		vef.ProvideApprovalBusinessHandler(func() approval.BusinessHandler {
			return OrderHandler{kind: "order", flowCode: "order_approval", binding: orderBinding}
		}),
		vef.ProvideApprovalBusinessHandler(func(approval.ParticipationReader) approval.BusinessHandler { return OrderHandler{kind: "meeting"} }),
	)

	// Insert a shared category for flow tests
	cat := &approval.FlowCategory{
		TenantID: "default",
		Code:     "flow-test-cat",
		Name:     "Flow Test Category",
		IsActive: true,
	}
	_, err := s.db.NewInsert().Model(cat).Exec(s.ctx)
	s.Require().NoError(err, "Should insert test category")
	s.categoryID = cat.ID

	_, err = s.db.NewRaw(`CREATE TABLE resource_binding_order (
		tenant_id VARCHAR(32) NOT NULL,
		order_no VARCHAR(64) NOT NULL,
		approval_status VARCHAR(32),
		approval_instance_id VARCHAR(32),
		UNIQUE (tenant_id, order_no)
	)`).Exec(s.ctx)
	s.Require().NoError(err, "Should create the business table used by binding API tests")
}

func (s *FlowResourceTestSuite) TearDownSuite() {
	cleanAllApprovalData(s.ctx, s.db)
	_, _ = s.db.NewRaw("DROP TABLE IF EXISTS resource_binding_order").Exec(s.ctx)
	s.TearDownApp()
}

func (s *FlowResourceTestSuite) TearDownTest() {
	// Clean flow data but keep the shared category
	deleteAll(s.ctx, s.db,
		(*approval.FormStorage)(nil),
		(*approval.FlowEdge)(nil),
		(*approval.FlowNodeCC)(nil),
		(*approval.FlowNodeAssignee)(nil),
		(*approval.FlowNode)(nil),
		(*approval.FlowVersion)(nil),
		(*approval.FlowInitiator)(nil),
		(*approval.Flow)(nil),
	)
}

// createFlow creates a flow via RPC and returns its ID.
func (s *FlowResourceTestSuite) createFlow(code, name string) string {
	resp := s.MakeRPCRequestWithToken(api.Request{
		Resource: "approval/flow",
		Action:   "create",
		Version:  "v1",
		Params: map[string]any{
			"tenantId":   "default",
			"code":       code,
			"name":       name,
			"categoryId": s.categoryID,

			"isAllInitiationAllowed": true,
			"instanceTitleTemplate":  fmt.Sprintf("%s {{.instanceNo}}", name),
		},
	}, s.token)

	s.Require().Equal(http.StatusOK, resp.StatusCode, "Flow create RPC should return HTTP 200")
	res := s.ReadResult(resp)
	s.Require().True(res.IsOk(), "Should create flow")

	data := s.ReadDataAsMap(res.Data)
	flowID, ok := data["id"].(string)
	s.Require().True(ok, "Flow ID should be a string")

	return flowID
}

// deployFlow deploys a flow definition via RPC and returns the version ID.
func (s *FlowResourceTestSuite) deployFlow(flowID string, def approval.FlowDefinition) string {
	resp := s.MakeRPCRequestWithToken(api.Request{
		Resource: "approval/flow",
		Action:   "deploy",
		Version:  "v1",
		Params: map[string]any{
			"flowId":         flowID,
			"flowDefinition": toMap(def),
		},
	}, s.token)

	s.Require().Equal(http.StatusOK, resp.StatusCode, "Flow deploy RPC should return HTTP 200")
	res := s.ReadResult(resp)
	s.Require().True(res.IsOk(), "Should deploy flow")

	data := s.ReadDataAsMap(res.Data)
	versionID, ok := data["id"].(string)
	s.Require().True(ok, "Version ID should be a string")

	return versionID
}

func (s *FlowResourceTestSuite) TestCreateFlow() {
	resp := s.MakeRPCRequestWithToken(api.Request{
		Resource: "approval/flow",
		Action:   "create",
		Version:  "v1",
		Params: map[string]any{
			"tenantId":   "default",
			"code":       "test-flow-create",
			"name":       "Test Flow",
			"categoryId": s.categoryID,

			"isAllInitiationAllowed": true,
			"instanceTitleTemplate":  "Test {{.instanceNo}}",
		},
	}, s.token)

	s.Assert().Equal(http.StatusOK, resp.StatusCode, "Create flow RPC should return HTTP 200")
	res := s.ReadResult(resp)
	s.Assert().True(res.IsOk(), "Should create flow successfully")

	data := s.ReadDataAsMap(res.Data)
	s.Assert().Equal("test-flow-create", data["code"], "Created flow should echo the submitted code")
	s.Assert().Equal("Test Flow", data["name"], "Created flow should echo the submitted name")
	s.Assert().NotEmpty(data["id"], "Should generate an ID")
}

// TestCreateSingleFlowKindFlow pins the kind's contract on the wire: the flow
// of a single-flow kind takes the declared code without being sent one, and
// deploying it freezes the declared binding once a live schema accepts it.
func (s *FlowResourceTestSuite) TestCreateSingleFlowKindFlow() {
	resp := s.MakeRPCRequestWithToken(api.Request{
		Resource: "approval/flow",
		Action:   "create",
		Version:  "v1",
		Params: map[string]any{
			"tenantId":               "default",
			"name":                   "Order Approval",
			"categoryId":             s.categoryID,
			"businessKind":           "order",
			"isAllInitiationAllowed": true,
			"instanceTitleTemplate":  "Order {{.instanceNo}}",
		},
	}, s.token)

	s.Require().Equal(http.StatusOK, resp.StatusCode, "Business flow create RPC should return HTTP 200")
	res := s.ReadResult(resp)
	s.Require().True(res.IsOk(), "A single-flow kind's flow needs no code of its own")

	data := s.ReadDataAsMap(res.Data)
	s.Assert().Equal("order_approval", data["code"], "The flow should take the kind's declared code")
	s.Assert().NotContains(data, "businessBinding", "A flow carries no binding of its own")

	versionID := s.deployFlow(data["id"].(string), simpleFlowDef())

	var version approval.FlowVersion

	version.ID = versionID
	s.Require().NoError(s.db.NewSelect().Model(&version).WherePK().Scan(s.ctx), "Should load the deployed version")
	s.Require().NotNil(version.BusinessBinding, "Deploy should freeze the declared binding")
	s.Assert().Equal("resource_binding_order", version.BusinessBinding.TableName, "The version should write back to the declared table")
	s.Assert().Equal([]string{"order_no", "tenant_id"}, version.BusinessBinding.KeyColumns,
		"A composite unique key should pass live schema validation, normalized")

	resp = s.MakeRPCRequestWithToken(api.Request{
		Resource: "approval/flow",
		Action:   "create",
		Version:  "v1",
		Params: map[string]any{
			"tenantId":               "default",
			"code":                   "order_approval",
			"name":                   "Squatter",
			"categoryId":             s.categoryID,
			"isAllInitiationAllowed": true,
			"instanceTitleTemplate":  "Squatter",
		},
	}, s.token)
	s.Assert().Equal(approval.ErrCodeFlowCodeReserved, s.ReadResult(resp).Code, "A form flow must not take a kind's code")
}

// TestAssignBusinessKind pins the way out for a flow without a kind under a
// kind's code — one predating kinds: it cannot be deployed until it takes the
// kind, after which its next version serves the kind and the kind is fixed.
func (s *FlowResourceTestSuite) TestAssignBusinessKind() {
	legacy := &approval.Flow{
		TenantID:               "default",
		CategoryID:             s.categoryID,
		Code:                   "order_approval",
		Name:                   "Legacy Order Approval",
		IsAllInitiationAllowed: true,
		InstanceTitleTemplate:  "Order {{.instanceNo}}",
		IsActive:               true,
	}
	_, err := s.db.NewInsert().Model(legacy).Exec(s.ctx)
	s.Require().NoError(err, "Should insert a flow predating kinds")

	deploy := func() api.Request {
		return api.Request{
			Resource: "approval/flow", Action: "deploy", Version: "v1",
			Params: map[string]any{"flowId": legacy.ID, "flowDefinition": toMap(simpleFlowDef())},
		}
	}
	assign := func(kind string) api.Request {
		return api.Request{
			Resource: "approval/flow", Action: "assign_business_kind", Version: "v1",
			Params: map[string]any{"flowId": legacy.ID, "businessKind": kind},
		}
	}

	s.Assert().Equal(approval.ErrCodeFlowCodeReserved, s.ReadResult(s.MakeRPCRequestWithToken(deploy(), s.token)).Code,
		"A flow without a kind under a kind's code must not gain a version")

	res := s.ReadResult(s.MakeRPCRequestWithToken(assign("order"), s.token))
	s.Require().True(res.IsOk(), "The flow should take the kind its code is declared for")
	s.Assert().Equal("order", s.ReadDataAsMap(res.Data)["businessKind"], "The returned flow should carry the kind")

	versionID := s.deployFlow(legacy.ID, simpleFlowDef())

	var version approval.FlowVersion

	version.ID = versionID
	s.Require().NoError(s.db.NewSelect().Model(&version).WherePK().Scan(s.ctx), "Should load the deployed version")
	s.Assert().Equal(new(approval.BusinessKind("order")), version.BusinessKind, "The next version should serve the kind")
	s.Require().NotNil(version.BusinessBinding, "The next version should freeze the kind's declared binding")
	s.Assert().Equal("resource_binding_order", version.BusinessBinding.TableName, "The version should write back to the declared table")

	s.Assert().Equal(approval.ErrCodeBusinessKindFixed, s.ReadResult(s.MakeRPCRequestWithToken(assign("meeting"), s.token)).Code,
		"A flow's kind must never change once set")
}

func (s *FlowResourceTestSuite) TestDeployFlow() {
	flowID := s.createFlow("test-flow-deploy", "Deploy Test")
	versionID := s.deployFlow(flowID, simpleFlowDef())
	s.Assert().NotEmpty(versionID, "Should return version ID")

	// Verify version in DB
	var version approval.FlowVersion

	version.ID = versionID
	s.Require().NoError(s.db.NewSelect().Model(&version).WherePK().Scan(s.ctx), "TestDeployFlow should complete without error")
	s.Assert().Equal(1, version.Version, "Should be version 1")
	s.Assert().Equal(approval.VersionDraft, version.Status, "Should be draft status")
}

func (s *FlowResourceTestSuite) TestPublishVersion() {
	flowID := s.createFlow("test-flow-publish", "Publish Test")
	versionID := s.deployFlow(flowID, approvalFlowDef())

	resp := s.MakeRPCRequestWithToken(api.Request{
		Resource: "approval/flow",
		Action:   "publish_version",
		Version:  "v1",
		Params: map[string]any{
			"versionId": versionID,
		},
	}, s.token)

	s.Assert().Equal(http.StatusOK, resp.StatusCode, "Publish version RPC should return HTTP 200")
	res := s.ReadResult(resp)
	s.Assert().True(res.IsOk(), "Should publish version successfully")

	// Verify version status
	var version approval.FlowVersion

	version.ID = versionID
	s.Require().NoError(s.db.NewSelect().Model(&version).WherePK().Scan(s.ctx), "TestPublishVersion should complete without error")
	s.Assert().Equal(approval.VersionPublished, version.Status, "Should be published")

	// Verify flow.currentVersion updated
	var flow approval.Flow

	flow.ID = flowID
	s.Require().NoError(s.db.NewSelect().Model(&flow).WherePK().Scan(s.ctx), "TestPublishVersion should complete without error")
	s.Assert().Equal(1, flow.CurrentVersion, "Current version should be 1 after publish")
}

func (s *FlowResourceTestSuite) TestGetGraph() {
	flowID := s.createFlow("test-flow-graph", "Graph Test")
	versionID := s.deployFlow(flowID, approvalFlowDef())

	// Publish first
	resp := s.MakeRPCRequestWithToken(api.Request{
		Resource: "approval/flow",
		Action:   "publish_version",
		Version:  "v1",
		Params: map[string]any{
			"versionId": versionID,
		},
	}, s.token)
	s.Require().Equal(http.StatusOK, resp.StatusCode, "Publish version RPC (prerequisite for graph) should return HTTP 200")

	// Get graph
	resp = s.MakeRPCRequestWithToken(api.Request{
		Resource: "approval/flow",
		Action:   "get_graph",
		Version:  "v1",
		Params: map[string]any{
			"flowId": flowID,
		},
	}, s.token)

	s.Assert().Equal(http.StatusOK, resp.StatusCode, "Get graph RPC should return HTTP 200")
	res := s.ReadResult(resp)
	s.Assert().True(res.IsOk(), "Should get flow graph")

	data := s.ReadDataAsMap(res.Data)
	s.Assert().NotNil(data["nodes"], "Graph should contain nodes")
	s.Assert().NotNil(data["edges"], "Graph should contain edges")
}

// rpc sends one approval/flow operation and returns its data.
func (s *FlowResourceTestSuite) rpc(action string, params map[string]any) result.Result {
	resp := s.MakeRPCRequestWithToken(api.Request{Resource: "approval/flow", Action: action, Version: "v1", Params: params}, s.token)
	s.Require().Equal(http.StatusOK, resp.StatusCode, "%s should return HTTP 200", action)

	return s.ReadResult(resp)
}

// TestTableStorageLifecycle drives a flow created with table storage through
// the HTTP surface: the first publish building the tables, the storage state on
// the graph, a migration preview and a rebuild.
func (s *FlowResourceTestSuite) TestTableStorageLifecycle() {
	defer func() {
		_, _ = s.db.NewRaw("DROP TABLE IF EXISTS apv_form_resource_leave").Exec(s.ctx)
	}()

	schema := func(widget, key string) json.RawMessage {
		return json.RawMessage(`{"version":2,"presentations":{"pc":{"children":[` +
			`{"id":"F1","type":"` + widget + `","key":"` + key + `","label":"Due"}]}}}`)
	}

	res := s.rpc("create", map[string]any{
		"tenantId":               "default",
		"code":                   "test-flow-table",
		"name":                   "Table Storage",
		"categoryId":             s.categoryID,
		"isAllInitiationAllowed": true,
		"instanceTitleTemplate":  "Table {{.instanceNo}}",
		"formTableName":          "resource_leave",
	})
	s.Require().True(res.IsOk(), "Should create a flow with a table name: %s", res.Message)
	flowID := s.ReadDataAsMap(res.Data)["id"]

	res = s.rpc("deploy", map[string]any{
		"flowId":         flowID,
		"flowDefinition": toMap(simpleFlowDef()),
		"formSchema":     schema("textarea", "due"),
	})
	s.Require().True(res.IsOk(), "Should deploy: %s", res.Message)
	versionID := s.ReadDataAsMap(res.Data)["id"]

	res = s.rpc("publish_version", map[string]any{"versionId": versionID})
	s.Require().True(res.IsOk(), "Should publish: %s", res.Message)

	res = s.rpc("get_graph", map[string]any{"flowId": flowID})
	s.Require().True(res.IsOk(), "Should load the graph")
	formStorage := s.ReadDataAsMap(s.ReadDataAsMap(res.Data)["formStorage"])
	s.Equal("resource_leave", formStorage["tableName"], "The graph names the storage table")
	s.Equal(versionID, formStorage["versionId"], "The graph names the mirrored version")
	s.Equal(false, formStorage["isStale"], "Nothing is left to reproject")

	res = s.rpc("preview_form_migration", map[string]any{"flowId": flowID, "formSchema": schema("date", "due")})
	s.Require().True(res.IsOk(), "Should preview a retype: %s", res.Message)
	preview := s.ReadDataAsMap(res.Data)
	s.Equal(versionID, preview["baseVersionId"], "The preview is against the published version")
	changes, ok := preview["changes"].([]any)
	s.Require().True(ok, "The preview lists its changes")
	s.Require().Len(changes, 1, "Retyping one field is one change")
	change := s.ReadDataAsMap(changes[0])
	s.Equal("retyped", change["change"], "The change is a retype")
	s.Equal(true, change["isRuleRequired"], "Text to date needs a rule")

	res = s.rpc("deploy", map[string]any{
		"flowId":         flowID,
		"flowDefinition": toMap(simpleFlowDef()),
		"formSchema":     schema("date", "due"),
	})
	s.False(res.IsOk(), "Deploying the retype without a rule fails")
	s.Equal(approval.ErrCodeFormMigrationRuleRequired, res.Code, "The failure asks for the rule")

	other := schema("textarea", "other")
	res = s.rpc("preview_form_migration", map[string]any{"flowId": flowID, "formSchema": other})
	s.Require().True(res.IsOk(), "Should preview a removal: %s", res.Message)
	preview = s.ReadDataAsMap(res.Data)
	s.Contains(preview["changes"], map[string]any{"key": "due", "change": "removed", "isRuleRequired": false, "isRetained": true},
		"A removed field keeps its column")
	s.Equal([]any{}, preview["retired"], "Nothing was retired before, reported as an empty list")

	res = s.rpc("preview_form_migration", map[string]any{
		"flowId": flowID, "formSchema": other, "formMigration": map[string]any{"dropped": []string{"due"}},
	})
	s.Require().True(res.IsOk(), "Should preview a drop: %s", res.Message)
	s.Contains(s.ReadDataAsMap(res.Data)["changes"], map[string]any{"key": "due", "change": "removed", "isRuleRequired": false},
		"A dropped one does not")

	res = s.rpc("rebuild_form_table", map[string]any{"flowId": flowID})
	s.Require().True(res.IsOk(), "Should rebuild: %s", res.Message)
	s.EqualValues(0, s.ReadDataAsMap(res.Data)["instanceCount"], "A flow without instances rebuilds empty tables")
}

// TestFormTableSwitch drives turning table storage on and off for a running
// flow through the HTTP surface. Reports carry empty lists rather than null,
// which clients iterate without a null check.
func (s *FlowResourceTestSuite) TestFormTableSwitch() {
	defer func() {
		_, _ = s.db.NewRaw("DROP TABLE IF EXISTS apv_form_resource_switch").Exec(s.ctx)
	}()

	schema := json.RawMessage(`{"version":2,"presentations":{"pc":{"children":[` +
		`{"id":"F1","type":"textarea","key":"reason","label":"Reason"}]}}}`)
	formStorage := func(flowID any) any {
		res := s.rpc("get_graph", map[string]any{"flowId": flowID})
		s.Require().True(res.IsOk(), "Should load the graph: %s", res.Message)

		return s.ReadDataAsMap(res.Data)["formStorage"]
	}

	flowID := s.createFlow("test-flow-table-switch", "Table Switch")

	res := s.rpc("deploy", map[string]any{"flowId": flowID, "flowDefinition": toMap(simpleFlowDef()), "formSchema": schema})
	s.Require().True(res.IsOk(), "Should deploy: %s", res.Message)
	versionID := s.ReadDataAsMap(res.Data)["id"]

	res = s.rpc("publish_version", map[string]any{"versionId": versionID})
	s.Require().True(res.IsOk(), "Should publish: %s", res.Message)
	s.Nil(formStorage(flowID), "A flow starts without table storage")

	res = s.rpc("preview_form_table", map[string]any{"flowId": flowID})
	s.Require().True(res.IsOk(), "Should preview: %s", res.Message)
	s.Equal([]any{}, s.ReadDataAsMap(res.Data)["failures"], "Nothing fails to fit, reported as an empty list")

	res = s.rpc("enable_form_table", map[string]any{"flowId": flowID, "tableName": "Resource__Switch"})
	s.Equal(approval.ErrCodeFormTableNameInvalid, res.Code, "A malformed table name is refused")

	res = s.rpc("enable_form_table", map[string]any{"flowId": flowID, "tableName": "resource_switch"})
	s.Require().True(res.IsOk(), "Should turn table storage on: %s", res.Message)
	s.Equal([]any{}, s.ReadDataAsMap(res.Data)["failures"], "The build reports an empty list too")

	enabled := s.ReadDataAsMap(formStorage(flowID))
	s.Equal("resource_switch", enabled["tableName"], "The graph names the tables")
	s.Equal(versionID, enabled["versionId"], "The tables mirror the published version")

	res = s.rpc("preview_form_migration", map[string]any{"flowId": flowID, "formSchema": schema})
	s.Require().True(res.IsOk(), "Should preview an unchanged design: %s", res.Message)
	preview := s.ReadDataAsMap(res.Data)
	s.Equal([]any{}, preview["changes"], "An untouched form reports an empty change list, not null")
	s.Equal([]any{}, preview["failures"], "Nothing fails to convert")

	res = s.rpc("disable_form_table", map[string]any{"flowId": flowID})
	s.Require().True(res.IsOk(), "Should turn table storage off: %s", res.Message)
	s.Nil(formStorage(flowID), "The graph carries no table storage")

	res = s.rpc("disable_form_table", map[string]any{"flowId": flowID})
	s.Equal(approval.ErrCodeFormTableNotEnabled, res.Code, "There is nothing left to turn off")
}

// TestDeployPreservesLargeIntegerInFormSchema is the end-to-end proof of the
// number-preserving request binding (api.Params.UnmarshalJSON with UseNumber +
// mapx hooks): a deploy whose formSchema carries an integer beyond 2^53 must
// round-trip through the full HTTP → api.Params → mapx → DeployFlowParams
// (FormSchema json.RawMessage) → jsonb pipeline with its exact digits intact. A
// float64 collapse would round 9007199254740993 to ...992, so the persisted
// form_schema is checked for the exact digits.
func (s *FlowResourceTestSuite) TestDeployPreservesLargeIntegerInFormSchema() {
	flowID := s.createFlow("test-flow-bigint", "BigInt Deploy")

	// A valid form-editor document whose select option carries an integer above
	// 2^53. The document is stored verbatim, so the digits must survive exactly.
	const bigInt = "9007199254740993"

	const rounded = "9007199254740992" // what a float64 round-trip would produce

	formSchema := json.RawMessage(`{"version":2,"presentations":{"pc":{"children":[` +
		`{"id":"F1","type":"select","key":"level","label":"Level",` +
		`"dataSource":{"kind":"static","options":[{"label":"Big","value":` + bigInt + `}]}}]}}}`)

	resp := s.MakeRPCRequestWithToken(api.Request{
		Resource: "approval/flow",
		Action:   "deploy",
		Version:  "v1",
		Params: map[string]any{
			"flowId":         flowID,
			"flowDefinition": toMap(simpleFlowDef()),
			"formSchema":     formSchema,
		},
	}, s.token)

	s.Require().Equal(http.StatusOK, resp.StatusCode, "Deploy RPC should return HTTP 200")
	res := s.ReadResult(resp)
	s.Require().True(res.IsOk(), "Should deploy flow with a big-integer form schema")

	data := s.ReadDataAsMap(res.Data)
	versionID, ok := data["id"].(string)
	s.Require().True(ok, "Version ID should be a string")

	var version approval.FlowVersion

	version.ID = versionID
	s.Require().NoError(s.db.NewSelect().Model(&version).WherePK().Scan(s.ctx), "Should load the deployed version")

	stored := string(version.FormSchema)
	s.Assert().Contains(stored, bigInt, "form_schema must persist the integer beyond 2^53 with its exact digits")
	s.Assert().NotContains(stored, rounded, "form_schema must not have collapsed the integer through float64")
}

func (s *FlowResourceTestSuite) TestDeployInvalidDefinition() {
	flowID := s.createFlow("test-flow-invalid", "Invalid Deploy Test")

	// Deploy with empty definition (no nodes)
	resp := s.MakeRPCRequestWithToken(api.Request{
		Resource: "approval/flow",
		Action:   "deploy",
		Version:  "v1",
		Params: map[string]any{
			"flowId": flowID,
			"flowDefinition": map[string]any{
				"nodes": []any{},
				"edges": []any{},
			},
		},
	}, s.token)

	s.Assert().Equal(http.StatusOK, resp.StatusCode, "Deploy RPC should return HTTP 200 even for invalid definitions (error in result body)")
	res := s.ReadResult(resp)
	s.Assert().False(res.IsOk(), "Should fail to deploy with invalid definition")
}

func (s *FlowResourceTestSuite) TestListBusinessKinds() {
	resp := s.MakeRPCRequestWithToken(api.Request{Resource: "approval/flow", Action: "list_business_kinds", Version: "v1"}, s.token)
	res := s.ReadResult(resp)
	s.Require().True(res.IsOk(), "The flow reader should see the business catalog")
	items := s.ReadDataAsSlice(res.Data)
	s.Require().Len(items, 3, "Both host handlers and the framework void request should be listed")
	builtin := s.ReadDataAsMap(items[0])
	s.Equal("approval.void_request", builtin["kind"], "The reserved kind should be discoverable")
	s.Equal(false, builtin["isVoidable"], "A void request cannot be voided")
	s.Equal("meeting", s.ReadDataAsMap(items[1])["kind"], "Descriptors should be sorted by kind")
	order := s.ReadDataAsMap(items[2])
	s.Equal("order", order["kind"], "The later kind should follow")
	s.Equal("order_approval", order["flowCode"], "A single-flow kind should expose its code")
	s.Equal("resource_binding_order", s.ReadDataAsMap(order["binding"])["tableName"], "A kind should expose its declared binding")
	s.NotContains(s.ReadDataAsMap(items[1]), "flowCode", "A multi-flow kind declares no code")
}

func (s *FlowResourceTestSuite) TestFormOnlyFilter() {
	for _, kind := range []*approval.BusinessKind{nil, new(approval.BusinessKind("order"))} {
		name := "form"
		if kind != nil {
			name = "business"
		}

		f := &approval.Flow{TenantID: "default", CategoryID: s.categoryID, Name: "filter fixture " + name, Code: "picker-" + name, BusinessKind: kind}
		_, err := s.db.NewInsert().Model(f).Exec(s.ctx)
		s.Require().NoError(err, "Should seed the picker")
	}

	req := api.Request{
		Resource: "approval/flow",
		Action:   "find_flows",
		Version:  "v1",
		Params:   api.Params{"formOnly": true, "tenantId": "default", "includeShared": true, "keyword": "filter fixture", "page": 1, "pageSize": 1},
	}
	r := s.ReadResult(s.MakeRPCRequestWithToken(req, s.token))
	s.Require().True(r.IsOk(), "A form-only picker should succeed")
	items := s.ReadDataAsSlice(s.ReadDataAsMap(r.Data)["items"])
	s.Require().Len(items, 1, "Only the form flow should be listed")
	s.Equal("picker-form", s.ReadDataAsMap(items[0])["code"], "Should exclude business flows on the wire")

	req.Params["businessKind"] = "order"
	r = s.ReadResult(s.MakeRPCRequestWithToken(req, s.token))
	s.Equal(result.ErrCodeBadRequest, r.Code, "Combining the filters should report a request error")
}
