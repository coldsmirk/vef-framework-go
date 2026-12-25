package command_test

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/stretchr/testify/suite"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/command"
	"github.com/coldsmirk/vef-framework-go/internal/approval/formeditor"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// BoomFormParser is a host FormSchemaParser stand-in whose failure carries no
// result.Error, exercising the deploy handler's bare-error wrap branch.
type BoomFormParser struct{}

func (*BoomFormParser) ParseFormFields(context.Context, json.RawMessage) ([]approval.FormFieldDefinition, error) {
	return nil, errors.New("boom")
}

func init() {
	registry.Add(func(env *testx.DBEnv) suite.TestingSuite {
		return &DeployFlowTestSuite{
			ctx: env.Ctx,
			db:  env.DB,
		}
	})
}

// DeployFlowTestSuite tests the DeployFlowHandler.
type DeployFlowTestSuite struct {
	suite.Suite

	ctx     context.Context
	db      orm.DB
	handler *command.DeployFlowHandler
	flowID  string
}

func (s *DeployFlowTestSuite) SetupSuite() {
	category := &approval.FlowCategory{
		TenantID: "default",
		Code:     "deploy-test",
		Name:     "Deploy Test Category",
	}
	_, err := s.db.NewInsert().Model(category).Exec(s.ctx)
	s.Require().NoError(err, "Should insert test category")

	flow := &approval.Flow{
		TenantID:               "default",
		CategoryID:             category.ID,
		Code:                   "deploy-test-flow",
		Name:                   "Deploy Test Flow",
		IsAllInitiationAllowed: true,
		InstanceTitleTemplate:  "Test",
		IsActive:               true,
		CurrentVersion:         0,
	}
	_, err = s.db.NewInsert().Model(flow).Exec(s.ctx)
	s.Require().NoError(err, "Should insert test flow")

	s.flowID = flow.ID
	s.handler = command.NewDeployFlowHandler(s.db, service.NewFlowDefinitionService(), formeditor.NewParser(), testRegistry(StubBusinessHandler{}), nil, newTestBindingValidator())
}

func (s *DeployFlowTestSuite) TearDownTest() {
	deleteAll(s.ctx, s.db,
		(*approval.FlowEdge)(nil),
		(*approval.FlowNodeCC)(nil),
		(*approval.FlowNodeAssignee)(nil),
		(*approval.FlowNode)(nil),
		(*approval.FlowVersion)(nil),
	)
}

func (s *DeployFlowTestSuite) TearDownSuite() {
	_, err := s.db.NewDelete().
		Model((*approval.Flow)(nil)).
		Where(func(cb orm.ConditionBuilder) { cb.IsNotNull("id") }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should clean flows")

	_, err = s.db.NewDelete().
		Model((*approval.FlowCategory)(nil)).
		Where(func(cb orm.ConditionBuilder) { cb.IsNotNull("id") }).
		Exec(s.ctx)
	s.Require().NoError(err, "Should clean flow categories")
}

func (s *DeployFlowTestSuite) TestDeploySuccess() {
	cmd := command.DeployFlowCmd{
		FlowID:         s.flowID,
		FlowDefinition: simpleFlowDef(),
	}

	result, err := s.handler.Handle(s.ctx, cmd)
	s.Require().NoError(err, "Should deploy flow without error")
	s.Require().NotNil(result, "Should return created version")

	s.Assert().NotEmpty(result.ID, "Should generate version ID")
	s.Assert().Equal(s.flowID, result.FlowID, "Should set FlowID")
	s.Assert().Equal(1, result.Version, "Should set Version to CurrentVersion+1")
	s.Assert().Equal(approval.VersionDraft, result.Status, "Should set Status to draft")
	s.Assert().NotNil(result.FlowSchema, "Should set FlowSchema")

	// Verify version in DB
	var version approval.FlowVersion

	version.ID = result.ID
	err = s.db.NewSelect().Model(&version).WherePK().Scan(s.ctx)
	s.Require().NoError(err, "Should find version in DB")
	s.Assert().Equal(s.flowID, version.FlowID, "DB record should have correct FlowID")

	// Verify nodes created
	var nodes []approval.FlowNode

	err = s.db.NewSelect().
		Model(&nodes).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_version_id", result.ID)
		}).
		Scan(s.ctx)
	s.Require().NoError(err, "Should query nodes")
	s.Assert().Len(nodes, 2, "Should insert two nodes (start + end)")

	// Verify edge created
	var edges []approval.FlowEdge

	err = s.db.NewSelect().
		Model(&edges).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_version_id", result.ID)
		}).
		Scan(s.ctx)
	s.Require().NoError(err, "Should query edges")
	s.Assert().Len(edges, 1, "Should insert one edge")
}

// TestDeployFreezesDeclaredBinding pins where a version's binding comes from:
// the kind's declaration, normalized and checked against the schema at
// deploy, then frozen so a later change to the declaration leaves the version
// — and every instance running on it — as it was.
func (s *DeployFlowTestSuite) TestDeployFreezesDeclaredBinding() {
	stub := &StubBusinessHandler{descriptor: approval.BusinessKindDescriptor{
		Kind:  "order",
		Label: "Order",
		Binding: &approval.BusinessBindingConfig{
			TableName:        "biz_deploy_order",
			KeyColumns:       []string{" order_no ", "tenant_id"},
			StatusColumn:     "approval_status",
			InstanceIDColumn: new("apv_instance_id"),
			StatusMapping:    map[approval.InstanceStatus]string{approval.InstanceRunning: "  in_review  "},
		},
	}}
	handler := command.NewDeployFlowHandler(s.db, service.NewFlowDefinitionService(), formeditor.NewParser(), testRegistry(stub), nil, newTestBindingValidator())

	_, err := s.db.NewUpdate().Model((*approval.Flow)(nil)).Set("business_kind", "order").
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.flowID) }).Exec(s.ctx)
	s.Require().NoError(err, "Should make the flow a business flow")

	defer func() {
		_, _ = s.db.NewUpdate().Model((*approval.Flow)(nil)).Set("business_kind", nil).
			Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.flowID) }).Exec(s.ctx)
	}()

	version, err := handler.Handle(s.ctx, command.DeployFlowCmd{FlowID: s.flowID, FlowDefinition: simpleFlowDef()})
	s.Require().NoError(err, "Deploy should freeze the kind's binding")
	s.Require().NotNil(version.BusinessBinding, "Deployed version should carry the declared binding")
	s.Assert().Equal([]string{"order_no", "tenant_id"}, version.BusinessBinding.KeyColumns,
		"Frozen binding should use normalized key order")
	s.Assert().Equal("in_review", version.BusinessBinding.StatusMapping[approval.InstanceRunning],
		"Frozen binding should use the normalized status mapping")

	stub.descriptor.Binding = &approval.BusinessBindingConfig{
		TableName:        "biz_replacement_order",
		KeyColumns:       []string{"id"},
		StatusColumn:     "approval_status",
		InstanceIDColumn: new("apv_instance_id"),
	}

	reloaded := new(approval.FlowVersion)
	reloaded.ID = version.ID
	s.Require().NoError(s.db.NewSelect().Model(reloaded).WherePK().Scan(s.ctx), "Should reload the deployed version")
	s.Require().NotNil(reloaded.BusinessBinding, "Persisted version should retain its binding")
	s.Assert().Equal("biz_deploy_order", reloaded.BusinessBinding.TableName,
		"A changed declaration must not rewrite a deployed version")

	s.Run("RejectsBindingTheSchemaLacks", func() {
		stub.descriptor.Binding = &approval.BusinessBindingConfig{
			TableName:        "biz_deploy_order",
			KeyColumns:       []string{"id"},
			StatusColumn:     "state",
			InstanceIDColumn: new("apv_instance_id"),
		}
		_, err := handler.Handle(s.ctx, command.DeployFlowCmd{FlowID: s.flowID, FlowDefinition: simpleFlowDef()})
		s.Assert().ErrorIs(err, approval.ErrBindingColumnMissing("state"), "Deploy checks the declaration against the live schema")
	})

	s.Run("FormFlowFreezesNoBinding", func() {
		_, err := s.db.NewUpdate().Model((*approval.Flow)(nil)).Set("business_kind", nil).
			Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.flowID) }).Exec(s.ctx)
		s.Require().NoError(err, "Should make the flow a form flow")

		version, err := handler.Handle(s.ctx, command.DeployFlowCmd{FlowID: s.flowID, FlowDefinition: simpleFlowDef()})
		s.Require().NoError(err, "A form flow deploys")
		s.Assert().Nil(version.BusinessBinding, "A form flow writes nothing back")
	})
}

// TestDeployRejectsBrokenIdentity pins that a flow whose code its kind does not
// allow — saved before the kind declared one — gains no new version.
func (s *DeployFlowTestSuite) TestDeployRejectsBrokenIdentity() {
	leave := approval.BusinessKind("leave")
	handler := command.NewDeployFlowHandler(s.db, service.NewFlowDefinitionService(), formeditor.NewParser(), testRegistry(StubBusinessHandler{
		descriptor: approval.BusinessKindDescriptor{Kind: leave, Label: "Leave", FlowCode: "leave_approval"},
	}), nil, newTestBindingValidator())

	defer func() {
		_, _ = s.db.NewUpdate().Model((*approval.Flow)(nil)).Set("business_kind", nil).
			Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.flowID) }).Exec(s.ctx)
	}()

	_, err := s.db.NewUpdate().Model((*approval.Flow)(nil)).Set("business_kind", string(leave)).
		Where(func(cb orm.ConditionBuilder) { cb.PKEquals(s.flowID) }).Exec(s.ctx)
	s.Require().NoError(err, "Should give the flow a single-flow kind under another code")

	_, err = handler.Handle(s.ctx, command.DeployFlowCmd{FlowID: s.flowID, FlowDefinition: simpleFlowDef()})
	s.Assert().ErrorIs(err, approval.ErrFlowCodeMismatch(leave, "leave_approval"), "Business code could never start such a version")
}

func (s *DeployFlowTestSuite) TestDeployWithDescription() {
	desc := "版本描述"
	cmd := command.DeployFlowCmd{
		FlowID:         s.flowID,
		Description:    &desc,
		FlowDefinition: simpleFlowDef(),
	}

	result, err := s.handler.Handle(s.ctx, cmd)
	s.Require().NoError(err, "Should deploy flow without error")
	s.Require().NotNil(result.Description, "Should have Description")
	s.Assert().Equal("版本描述", *result.Description, "Should set Description")

	// Verify in DB
	var version approval.FlowVersion

	version.ID = result.ID
	err = s.db.NewSelect().Model(&version).WherePK().Scan(s.ctx)
	s.Require().NoError(err, "Should find version in DB")
	s.Require().NotNil(version.Description, "DB should have Description")
	s.Assert().Equal("版本描述", *version.Description, "DB should persist Description")
}

func (s *DeployFlowTestSuite) TestDeployFlowNotFound() {
	cmd := command.DeployFlowCmd{
		FlowID:         "non-existent-flow-id",
		FlowDefinition: simpleFlowDef(),
	}

	_, err := s.handler.Handle(s.ctx, cmd)
	s.Require().Error(err, "Should fail for non-existent flow")
	s.Assert().ErrorIs(err, approval.ErrFlowNotFound, "Should return ErrFlowNotFound")
}

func (s *DeployFlowTestSuite) TestDeployInvalidFlowDesign() {
	cmd := command.DeployFlowCmd{
		FlowID: s.flowID,
		FlowDefinition: approval.FlowDefinition{
			Nodes: []approval.NodeDefinition{
				{
					ID:   "orphan-1",
					Kind: approval.NodeApproval,
					Data: mustMarshal(approval.ApprovalNodeData{
						Name: "审批",
					}),
				},
			},
		},
	}

	_, err := s.handler.Handle(s.ctx, cmd)
	s.Require().Error(err, "Should fail for invalid flow design")
	s.Assert().ErrorIs(err, approval.ErrInvalidFlowDesign, "Should return ErrInvalidFlowDesign")
}

func (s *DeployFlowTestSuite) TestDeployInvalidAddAssigneeTypeInNodeData() {
	cmd := command.DeployFlowCmd{
		FlowID: s.flowID,
		FlowDefinition: approval.FlowDefinition{
			Nodes: []approval.NodeDefinition{
				{ID: "start-1", Kind: approval.NodeStart, Data: mustMarshal(approval.StartNodeData{Name: "开始"})},
				{ID: "approval-1", Kind: approval.NodeApproval, Data: []byte(`{"name":"审批","isAddAssigneeAllowed":true,"addAssigneeTypes":["before","invalid"]}`)},
				{ID: "end-1", Kind: approval.NodeEnd, Data: mustMarshal(approval.EndNodeData{Name: "结束"})},
			},
			Edges: []approval.EdgeDefinition{
				{ID: "edge-1", Source: "start-1", Target: "approval-1"},
				{ID: "edge-2", Source: "approval-1", Target: "end-1"},
			},
		},
	}

	_, err := s.handler.Handle(s.ctx, cmd)
	s.Require().Error(err, "Should fail for invalid add assignee type in node data")
	s.Assert().ErrorContains(err, "invalid AddAssigneeType", "Should surface invalid add assignee type")
}

// TestDeployRejectsDanglingFieldPermission proves ValidateFieldPermissions is
// wired into the deploy pipeline: a node whose fieldPermissions reference a form
// field key the derived schema does not define fails the deploy with
// ErrInvalidFlowDesign, before any version row is written. The field permission
// / form-field pairing can only be checked where the flow definition and the
// derived form fields meet — this pins that they actually do.
func (s *DeployFlowTestSuite) TestDeployRejectsDanglingFieldPermission() {
	cmd := command.DeployFlowCmd{
		FlowID: s.flowID,
		FlowDefinition: approval.FlowDefinition{
			Nodes: []approval.NodeDefinition{
				{ID: "start-1", Kind: approval.NodeStart, Data: mustMarshal(approval.StartNodeData{Name: "开始"})},
				{
					ID:   "approval-1",
					Kind: approval.NodeApproval,
					Data: mustMarshal(approval.ApprovalNodeData{
						Name:                "审批",
						Assignees:           []approval.AssigneeDefinition{{Kind: approval.AssigneeUser, IDs: []string{"user-1"}, SortOrder: 1}},
						ExecutionType:       approval.ExecutionManual,
						EmptyAssigneeAction: approval.EmptyAssigneeAutoPass,
						// "ghost" is not a key of the derived form (only "reason" is),
						// so this permission is a dangling reference.
						FieldPermissions: map[string]approval.Permission{"ghost": approval.PermissionEditable},
						ApprovalMethod:   approval.ApprovalSequential,
						PassRule:         approval.PassAll,
					}),
				},
				{ID: "end-1", Kind: approval.NodeEnd, Data: mustMarshal(approval.EndNodeData{Name: "结束"})},
			},
			Edges: []approval.EdgeDefinition{
				{ID: "edge-1", Source: "start-1", Target: "approval-1"},
				{ID: "edge-2", Source: "approval-1", Target: "end-1"},
			},
		},
		FormSchema: formEditorSchemaJSON(s.T(), formEditorWidget{Type: "textfield", Key: "reason", Label: "Reason"}),
	}

	_, err := s.handler.Handle(s.ctx, cmd)
	s.Require().Error(err, "Should fail when a field permission references an undefined form field")
	s.Assert().ErrorIs(err, approval.ErrInvalidFlowDesign, "A dangling field permission must surface as invalid flow design")
	s.Assert().ErrorContains(err, "ghost", "The error must name the dangling field key")

	count, err := s.db.NewSelect().
		Model((*approval.FlowVersion)(nil)).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("flow_id", s.flowID) }).
		Count(s.ctx)
	s.Require().NoError(err, "Should count versions")
	s.Assert().Zero(count, "A field-permission validation failure must abort the deploy before any version is created")
}

func (s *DeployFlowTestSuite) TestDeployWithAssigneesAndCCs() {
	cmd := command.DeployFlowCmd{
		FlowID:         s.flowID,
		FlowDefinition: approvalFlowDef(),
	}

	result, err := s.handler.Handle(s.ctx, cmd)
	s.Require().NoError(err, "Should deploy flow with assignees and CCs")

	// Find the approval node
	var nodes []approval.FlowNode

	err = s.db.NewSelect().
		Model(&nodes).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_version_id", result.ID).
				Equals("kind", approval.NodeApproval)
		}).
		Scan(s.ctx)
	s.Require().NoError(err, "Should query approval nodes")
	s.Require().Len(nodes, 1, "Should have one approval node")

	approvalNodeID := nodes[0].ID

	// Verify assignees
	var assignees []approval.FlowNodeAssignee

	err = s.db.NewSelect().
		Model(&assignees).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("node_id", approvalNodeID)
		}).
		Scan(s.ctx)
	s.Require().NoError(err, "Should query assignees")
	s.Require().Len(assignees, 1, "Should insert one assignee")
	s.Assert().Equal(approval.AssigneeUser, assignees[0].Kind, "Should set assignee kind")
	s.Assert().Equal([]string{"user-1", "user-2"}, assignees[0].IDs, "Should set assignee IDs")
	s.Assert().Equal(1, assignees[0].SortOrder, "Should set assignee sort order")

	// Verify CCs
	var ccs []approval.FlowNodeCC

	err = s.db.NewSelect().
		Model(&ccs).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("node_id", approvalNodeID)
		}).
		Scan(s.ctx)
	s.Require().NoError(err, "Should query CCs")
	s.Require().Len(ccs, 1, "Should insert one CC")
	s.Assert().Equal(approval.CCUser, ccs[0].Kind, "Should set CC kind")
	s.Assert().Equal([]string{"cc-user-1"}, ccs[0].IDs, "Should set CC IDs")
	s.Assert().Equal(approval.CCTimingAlways, ccs[0].Timing, "Should set CC timing")
}

// TestDeployKeepsDesignerOnlyRuleFields pins that the node definition is stored
// as the designer wrote it: a tenant the designer picked an assignee or CC rule's
// ids from (a flow spanning tenants picks the tenant first) is no concern of the
// engine, yet must come back when the version is opened for editing.
func (s *DeployFlowTestSuite) TestDeployKeepsDesignerOnlyRuleFields() {
	def := approvalFlowDef()

	for i := range def.Nodes {
		if def.Nodes[i].Kind != approval.NodeApproval {
			continue
		}

		var data map[string]any

		s.Require().NoError(json.Unmarshal(def.Nodes[i].Data, &data), "Should decode the approval node data")

		for _, list := range []string{"assignees", "ccs"} {
			rules, ok := data[list].([]any)
			s.Require().True(ok, "The approval node should carry %s", list)

			for _, rule := range rules {
				rule.(map[string]any)["tenantId"] = "org-1"
			}
		}

		def.Nodes[i].Data = mustMarshal(data)
	}

	version, err := s.handler.Handle(s.ctx, command.DeployFlowCmd{FlowID: s.flowID, FlowDefinition: def})
	s.Require().NoError(err, "Should deploy rules carrying a designer-only tenant")

	var stored approval.FlowVersion

	stored.ID = version.ID
	s.Require().NoError(s.db.NewSelect().Model(&stored).WherePK().Scan(s.ctx), "Should reload the version")
	s.Require().NotNil(stored.FlowSchema, "The version should keep the designer's definition")

	for _, node := range stored.FlowSchema.Nodes {
		if node.Kind != approval.NodeApproval {
			continue
		}

		var data struct {
			Assignees []struct {
				TenantID string `json:"tenantId"`
			} `json:"assignees"`
			CCs []struct {
				TenantID string `json:"tenantId"`
			} `json:"ccs"`
		}

		s.Require().NoError(json.Unmarshal(node.Data, &data), "Should decode the stored node data")
		s.Require().NotEmpty(data.Assignees, "The stored node should keep its assignee rules")
		s.Require().NotEmpty(data.CCs, "The stored node should keep its CC rules")
		s.Assert().Equal("org-1", data.Assignees[0].TenantID, "The assignee rule should keep the tenant it was picked from")
		s.Assert().Equal("org-1", data.CCs[0].TenantID, "The CC rule should keep the tenant it was picked from")
	}
}

// TestDeployStoresLongKindNames pins that a kind identifier round-trips
// through the schema. The kind vocabularies are open registries — a host
// registers "the applicant's head nurse" and the flow that names it must
// persist — and even the framework's own `department_leader` is 17 characters,
// so a narrow `kind` column silently made a built-in kind undeployable on the
// dialects that enforce a width.
func (s *DeployFlowTestSuite) TestDeployStoresLongKindNames() {
	hostKind := approval.AssigneeKind("attending_physician_on_duty")

	definition := approval.FlowDefinition{
		Nodes: []approval.NodeDefinition{
			{ID: "start-1", Kind: approval.NodeStart, Data: mustMarshal(approval.StartNodeData{Name: "开始"})},
			{
				ID:   "approval-1",
				Kind: approval.NodeApproval,
				Data: mustMarshal(approval.ApprovalNodeData{
					Name: "审批",
					Assignees: []approval.AssigneeDefinition{
						{Kind: approval.AssigneeDepartmentLeader, SortOrder: 1},
					},
					CCs: []approval.CCDefinition{
						{Kind: approval.CCDepartment, IDs: []string{"dept-1"}, Timing: approval.CCTimingAlways},
					},
				}),
			},
			{ID: "end-1", Kind: approval.NodeEnd, Data: mustMarshal(approval.EndNodeData{Name: "结束"})},
		},
		Edges: []approval.EdgeDefinition{
			{ID: "edge-1", Source: "start-1", Target: "approval-1"},
			{ID: "edge-2", Source: "approval-1", Target: "end-1"},
		},
	}

	result, err := s.handler.Handle(s.ctx, command.DeployFlowCmd{
		FlowID:         s.flowID,
		FlowDefinition: definition,
	})
	s.Require().NoError(err, "A built-in kind whose name exceeds a narrow column must still deploy")

	var nodes []approval.FlowNode

	err = s.db.NewSelect().
		Model(&nodes).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_version_id", result.ID).
				Equals("kind", approval.NodeApproval)
		}).
		Scan(s.ctx)
	s.Require().NoError(err, "Should query approval nodes")
	s.Require().Len(nodes, 1, "Should have one approval node")

	var assignees []approval.FlowNodeAssignee

	err = s.db.NewSelect().
		Model(&assignees).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("node_id", nodes[0].ID)
		}).
		Scan(s.ctx)
	s.Require().NoError(err, "Should query assignees")
	s.Require().Len(assignees, 1, "Should insert one assignee")
	s.Assert().Equal(approval.AssigneeDepartmentLeader, assignees[0].Kind, "The stored kind must not be truncated")

	// A host kind is longer still: the column must hold whatever identifier a
	// registered resolver describes itself with.
	_, err = s.db.NewInsert().
		Model(&approval.FlowNodeAssignee{NodeID: assignees[0].NodeID, Kind: hostKind, IDs: []string{}, SortOrder: 2}).
		Exec(s.ctx)
	s.Require().NoError(err, "A host kind identifier must fit the column")
}

func (s *DeployFlowTestSuite) TestDeployEdgesWithNodeKeys() {
	cmd := command.DeployFlowCmd{
		FlowID:         s.flowID,
		FlowDefinition: simpleFlowDef(),
	}

	result, err := s.handler.Handle(s.ctx, cmd)
	s.Require().NoError(err, "Should deploy flow")

	var edges []approval.FlowEdge

	err = s.db.NewSelect().
		Model(&edges).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_version_id", result.ID)
		}).
		Scan(s.ctx)
	s.Require().NoError(err, "Should query edges")
	s.Require().Len(edges, 1, "Should have one edge")

	s.Assert().Equal("start-1", edges[0].SourceNodeKey, "Should set SourceNodeKey")
	s.Assert().Equal("end-1", edges[0].TargetNodeKey, "Should set TargetNodeKey")
	s.Assert().NotEmpty(edges[0].SourceNodeID, "Should set SourceNodeID")
	s.Assert().NotEmpty(edges[0].TargetNodeID, "Should set TargetNodeID")
}

func (s *DeployFlowTestSuite) TestDeployPersistsFormSchemaVerbatimAndDerivesFields() {
	schema := formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "textfield", Key: "reason", Label: "Reason"},
		formEditorWidget{Type: "number", Key: "amount", Label: "Amount"},
	)

	result, err := s.handler.Handle(s.ctx, command.DeployFlowCmd{
		FlowID:         s.flowID,
		FlowDefinition: simpleFlowDef(),
		FormSchema:     schema,
	})
	s.Require().NoError(err, "Should deploy flow with a form schema")

	var version approval.FlowVersion

	version.ID = result.ID
	err = s.db.NewSelect().Model(&version).WherePK().Scan(s.ctx)
	s.Require().NoError(err, "Should find version in DB")

	// The designer document is opaque to the framework and must round-trip
	// verbatim (JSON-semantically — the jsonb column normalizes whitespace).
	s.Assert().JSONEq(string(schema), string(version.FormSchema), "form_schema should persist the designer document verbatim")

	// form_fields carries the parser-derived flat list the framework consumes.
	s.Require().Len(version.FormFields, 2, "form_fields should hold both derived fields")
	s.Assert().Equal("reason", version.FormFields[0].Key, "First derived field should keep its key")
	s.Assert().Equal(approval.FieldInput, version.FormFields[0].Kind, "textfield should project to the input kind")
	s.Assert().Equal("Reason", version.FormFields[0].Label, "Derived field should keep its label")
	s.Assert().Equal("amount", version.FormFields[1].Key, "Second derived field should keep its key")
	s.Assert().Equal(approval.FieldNumber, version.FormFields[1].Kind, "number should project to the number kind")
}

func (s *DeployFlowTestSuite) TestDeployParserErrorAbortsDeploy() {
	// A widget type the parser does not know binds a value no field kind
	// describes, so the built-in parser rejects it with an outward
	// invalid-form-design error.
	schema := formEditorSchemaJSON(s.T(), formEditorWidget{Type: "rating", Key: "toggle"})

	_, err := s.handler.Handle(s.ctx, command.DeployFlowCmd{
		FlowID:         s.flowID,
		FlowDefinition: simpleFlowDef(),
		FormSchema:     schema,
	})
	s.Require().Error(err, "Should fail when the form schema cannot be parsed")
	s.Assert().ErrorIs(err, approval.ErrInvalidFormDesign, "Parser errors should surface as invalid form design")

	// The built-in parser's specific message survives the wrap: a bare context
	// wrap keeps it first, so the caller sees which field / widget was rejected.
	s.Assert().ErrorContains(err, "toggle", "The built-in parser's message must name the offending field key")
	s.Assert().ErrorContains(err, "rating", "The built-in parser's message must name the offending widget type")

	count, err := s.db.NewSelect().
		Model((*approval.FlowVersion)(nil)).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("flow_id", s.flowID) }).
		Count(s.ctx)
	s.Require().NoError(err, "Should count versions")
	s.Assert().Zero(count, "A parser failure must abort the deploy before any version is created")
}

// TestDeployHostParserBareErrorWrapsAsInvalidFormDesign pins the host-parser
// opacity fix: a parser whose error carries no result.Error is wrapped in the
// form-design sentinel so it surfaces as an invalid-form-design outcome rather
// than a raw 500.
func (s *DeployFlowTestSuite) TestDeployHostParserBareErrorWrapsAsInvalidFormDesign() {
	handler := command.NewDeployFlowHandler(s.db, service.NewFlowDefinitionService(), new(BoomFormParser), nil, nil, newTestBindingValidator())

	_, err := handler.Handle(s.ctx, command.DeployFlowCmd{
		FlowID:         s.flowID,
		FlowDefinition: simpleFlowDef(),
		FormSchema:     json.RawMessage(`{"version":2}`),
	})
	s.Require().Error(err, "A host parser failure must abort the deploy")
	s.Assert().ErrorIs(err, approval.ErrInvalidFormDesign, "A bare parser error must be wrapped in the form-design sentinel")

	count, err := s.db.NewSelect().
		Model((*approval.FlowVersion)(nil)).
		Where(func(cb orm.ConditionBuilder) { cb.Equals("flow_id", s.flowID) }).
		Count(s.ctx)
	s.Require().NoError(err, "Should count versions")
	s.Assert().Zero(count, "A parser failure must abort the deploy before any version is created")
}

func (s *DeployFlowTestSuite) TestDeployDoesNotUpdateFlowCurrentVersion() {
	cmd := command.DeployFlowCmd{
		FlowID:         s.flowID,
		FlowDefinition: simpleFlowDef(),
	}

	_, err := s.handler.Handle(s.ctx, cmd)
	s.Require().NoError(err, "Should deploy flow")

	// Verify flow's CurrentVersion is unchanged (still 0)
	var flow approval.Flow

	flow.ID = s.flowID
	err = s.db.NewSelect().Model(&flow).WherePK().Scan(s.ctx)
	s.Require().NoError(err, "Should find flow")
	s.Assert().Equal(0, flow.CurrentVersion, "Deploy should not update flow CurrentVersion")
}

// TestDeployNumbersAfterEveryVersion pins version numbering to the versions a
// flow already has, drafts included: deploying twice before publishing yields
// two drafts instead of reusing a number, and publishing an older draft does
// not rewind the count. It deploys to a flow of its own so the suite flow's
// current version stays untouched.
func (s *DeployFlowTestSuite) TestDeployNumbersAfterEveryVersion() {
	var flow approval.Flow

	flow.ID = s.flowID
	s.Require().NoError(s.db.NewSelect().Model(&flow).Select("category_id").WherePK().Scan(s.ctx), "Should load the suite flow")

	numbered := &approval.Flow{
		TenantID:               "default",
		CategoryID:             flow.CategoryID,
		Code:                   "deploy-numbering-flow",
		Name:                   "Deploy Numbering Flow",
		IsAllInitiationAllowed: true,
		InstanceTitleTemplate:  "Test",
		IsActive:               true,
	}
	_, err := s.db.NewInsert().Model(numbered).Exec(s.ctx)
	s.Require().NoError(err, "Should insert the numbering flow")

	defer func() {
		_, _ = s.db.NewDelete().Model((*approval.Flow)(nil)).
			Where(func(cb orm.ConditionBuilder) { cb.PKEquals(numbered.ID) }).
			Exec(s.ctx)
	}()

	deploy := func() *approval.FlowVersion {
		version, err := s.handler.Handle(s.ctx, command.DeployFlowCmd{
			FlowID:         numbered.ID,
			FlowDefinition: simpleFlowDef(),
		})
		s.Require().NoError(err, "Should deploy")

		return version
	}

	first := deploy()
	second := deploy()

	s.Assert().Equal(1, first.Version, "The first deploy should be version 1")
	s.Assert().Equal(2, second.Version, "A second deploy before publishing must not reuse the draft's number")

	_, err = command.NewPublishVersionHandler(s.db, nil).Handle(s.ctx, command.PublishVersionCmd{
		VersionID:  first.ID,
		OperatorID: "admin",
	})
	s.Require().NoError(err, "Should publish the first draft")

	s.Assert().Equal(3, deploy().Version, "Publishing an older draft must not rewind the numbering")
}

func (s *DeployFlowTestSuite) TestBusinessCatalog() {
	descriptor := approval.BusinessKindDescriptor{Kind: "order", Label: "Order", FormFields: []approval.FormFieldDefinition{{Key: "reason", Kind: approval.FieldInput, Label: "Reason"}}}
	h := command.NewDeployFlowHandler(s.db, service.NewFlowDefinitionService(), formeditor.NewParser(), testRegistry(StubBusinessHandler{descriptor: descriptor}), nil, newTestBindingValidator())
	flow := &approval.Flow{ID: s.flowID, BusinessKind: &descriptor.Kind, InstanceTitleTemplate: "{{.formData.reason}}"}
	_, err := s.db.NewUpdate().Model(flow).Select("business_kind", "instance_title_template").WherePK().Exec(s.ctx)

	s.Require().NoError(err, "Should configure the handler kind")
	defer func() {
		_, _ = s.db.NewUpdate().Model(flow).Set("business_kind", nil).Set("instance_title_template", "Test").WherePK().Exec(s.ctx)
	}()

	cmd := command.DeployFlowCmd{FlowID: s.flowID, FlowDefinition: simpleFlowDef()}
	v, err := h.Handle(s.ctx, cmd)
	s.Require().NoError(err, "The deployed catalog should validate the title")
	s.Equal(&descriptor.Kind, v.BusinessKind, "Should pin the handler to the version")
	s.Equal(descriptor.FormFields, v.FormFields, "Should freeze the handler catalog")

	s.Run("Schema", func() {
		bad := cmd
		bad.FormSchema = json.RawMessage(`{}`)
		_, err := h.Handle(s.ctx, bad)
		s.ErrorIs(err, approval.ErrInvalidFlowDesign, "A business version takes its fields from the kind, never from a form")
	})

	for _, tc := range []struct {
		name  string
		actor bool
		cc    bool
		valid bool
	}{{"Assignee", true, false, false}, {"CC", false, true, false}, {"Valid", true, true, true}} {
		s.Run(tc.name, func() {
			key := "absent"
			if tc.valid {
				key = "reason"
			}

			data := approval.ApprovalNodeData{Name: "Decision", Assignees: []approval.AssigneeDefinition{{Kind: approval.AssigneeSelf}}}
			if tc.actor {
				data.Assignees = []approval.AssigneeDefinition{{Kind: approval.AssigneeFormField, FormField: &key}}
			}

			if tc.cc {
				data.CCs = []approval.CCDefinition{{Kind: approval.CCFormField, FormField: &key}}
			}

			testCmd := cmd
			testCmd.FlowDefinition = approvalFlowDef()
			testCmd.FlowDefinition.Nodes[1].Data = mustMarshal(data)

			_, err := h.Handle(s.ctx, testCmd)
			if tc.valid {
				s.NoError(err, "Both selections may refer to a catalog field")
			} else {
				s.ErrorIs(err, approval.ErrInvalidFlowDesign, "Unknown principal fields must fail deployment")
			}
		})
	}

	for _, strategy := range []any{"keep", "clear", nil} {
		bad := cmd
		bad.FlowDefinition = approvalFlowDef()

		var data map[string]any
		s.Require().NoError(json.Unmarshal(bad.FlowDefinition.Nodes[1].Data, &data), "Should read the task node")
		data["rollbackDataStrategy"] = strategy
		bad.FlowDefinition.Nodes[1].Data = mustMarshal(data)
		_, err := h.Handle(s.ctx, bad)
		s.ErrorIs(err, approval.ErrInvalidFlowDesign, "An explicit rollback data strategy is inapplicable to business flows")
	}

	withStartPermissions := cmd
	withStartPermissions.FlowDefinition = approvalFlowDef()
	withStartPermissions.FlowDefinition.Nodes[0].Data = mustMarshal(approval.StartNodeData{
		Name:             "Start",
		FieldPermissions: map[string]approval.Permission{"reason": approval.PermissionHidden},
	})
	_, err = h.Handle(s.ctx, withStartPermissions)
	s.ErrorIs(err, approval.ErrInvalidFlowDesign, "A business page collects the submission, so the start node cannot govern it")

	_, err = s.db.NewUpdate().Model(flow).Set("instance_title_template", "{{.formData.typo}}").WherePK().Exec(s.ctx)
	s.Require().NoError(err, "Should configure an unknown title field")
	_, err = h.Handle(s.ctx, cmd)
	s.ErrorIs(err, approval.ErrInvalidTitleTemplate, "A business flow must reject unknown title fields")
	_, err = s.db.NewUpdate().Model(flow).Set("business_kind", nil).WherePK().Exec(s.ctx)
	s.Require().NoError(err, "Should switch to an ordinary form")
	_, err = h.Handle(s.ctx, cmd)
	s.ErrorIs(err, approval.ErrInvalidTitleTemplate, "An ordinary flow must reject unknown title fields too")
}

// TestDeployStartFieldPermissions pins that the start node's permissions are
// stored with the version and checked against its form like any other node's.
func (s *DeployFlowTestSuite) TestDeployStartFieldPermissions() {
	deploy := func(permissions map[string]approval.Permission) (*approval.FlowVersion, error) {
		definition := simpleFlowDef()
		definition.Nodes[0].Data = mustMarshal(approval.StartNodeData{Name: "Start", FieldPermissions: permissions})

		return s.handler.Handle(s.ctx, command.DeployFlowCmd{
			FlowID:         s.flowID,
			FlowDefinition: definition,
			FormSchema:     formEditorSchemaJSON(s.T(), formEditorWidget{Type: "textfield", Key: "reason", Label: "Reason"}),
		})
	}

	permissions := map[string]approval.Permission{"reason": approval.PermissionHidden}
	version, err := deploy(permissions)
	s.Require().NoError(err, "Should deploy a start node with field permissions")

	var start approval.FlowNode
	s.Require().NoError(s.db.NewSelect().Model(&start).Where(func(cb orm.ConditionBuilder) {
		cb.Equals("flow_version_id", version.ID).Equals("kind", approval.NodeStart)
	}).Scan(s.ctx), "Should load the start node")
	s.Assert().Equal(permissions, start.FieldPermissions, "The node should carry the configured permissions")

	_, err = deploy(map[string]approval.Permission{"ghost": approval.PermissionHidden})
	s.Require().ErrorIs(err, approval.ErrInvalidFlowDesign, "A permission on an unknown field must fail the deploy")
	s.Assert().ErrorContains(err, "ghost", "The error must name the dangling field key")
}

func (s *DeployFlowTestSuite) TestDeployConditionOperatorValidation() {
	conditionFlow := func(cond approval.Condition) approval.FlowDefinition {
		b1 := "b1"
		bd := "bd"

		return approval.FlowDefinition{
			Nodes: []approval.NodeDefinition{
				{ID: "start-1", Kind: approval.NodeStart, Data: mustMarshal(approval.StartNodeData{Name: "开始"})},
				{
					ID:   "cond-1",
					Kind: approval.NodeCondition,
					Data: mustMarshal(approval.ConditionNodeData{
						Name: "分支",
						Branches: []approval.ConditionBranch{
							{
								ID:              b1,
								Label:           "命中",
								Priority:        1,
								ConditionGroups: []approval.ConditionGroup{{Conditions: []approval.Condition{cond}}},
							},
							{ID: bd, Label: "默认", Priority: 99, IsDefault: true},
						},
					}),
				},
				{ID: "end-1", Kind: approval.NodeEnd, Data: mustMarshal(approval.EndNodeData{Name: "结束"})},
			},
			Edges: []approval.EdgeDefinition{
				{ID: "e1", Source: "start-1", Target: "cond-1"},
				{ID: "e2", Source: "cond-1", Target: "end-1", SourceHandle: &b1},
				{ID: "e3", Source: "cond-1", Target: "end-1", SourceHandle: &bd},
			},
		}
	}

	formSchema := formEditorSchemaJSON(s.T(),
		formEditorWidget{Type: "multi-select", Key: "skills", Label: "技能"},
	)

	s.Run("RejectsEqualsOnMultiSelectField", func() {
		_, err := s.handler.Handle(s.ctx, command.DeployFlowCmd{
			FlowID:         s.flowID,
			FlowDefinition: conditionFlow(approval.Condition{Kind: approval.ConditionField, Subject: "skills", Operator: approval.OperatorEquals, Value: "go"}),
			FormSchema:     formSchema,
		})
		s.Require().Error(err, "eq on a multi-select field must fail deploy")
		s.Assert().ErrorIs(err, approval.ErrInvalidFlowDesign, "Must surface as an invalid flow design")
	})

	s.Run("AcceptsContainsOnMultiSelectField", func() {
		version, err := s.handler.Handle(s.ctx, command.DeployFlowCmd{
			FlowID:         s.flowID,
			FlowDefinition: conditionFlow(approval.Condition{Kind: approval.ConditionField, Subject: "skills", Operator: approval.OperatorContains, Value: "go"}),
			FormSchema:     formSchema,
		})
		s.Require().NoError(err, "contains on a multi-select field must deploy cleanly")
		s.Assert().NotNil(version, "Should return deployed version")
	})

	s.Run("SkipsHostGlobalSubject", func() {
		version, err := s.handler.Handle(s.ctx, command.DeployFlowCmd{
			FlowID:         s.flowID,
			FlowDefinition: conditionFlow(approval.Condition{Kind: approval.ConditionField, Subject: "tenantTier", Operator: approval.OperatorEquals, Value: "vip"}),
			FormSchema:     formSchema,
		})
		s.Require().NoError(err, "A host global subject absent from form_fields must not be rejected")
		s.Assert().NotNil(version, "Should return deployed version")
	})
}
