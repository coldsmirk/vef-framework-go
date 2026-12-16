package command

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/contextx"
	"github.com/coldsmirk/vef-framework-go/internal/approval/behavior"
	"github.com/coldsmirk/vef-framework-go/internal/approval/binding"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
	"github.com/coldsmirk/vef-framework-go/internal/approval/storage"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
)

// DeployFlowCmd deploys a flow definition to an existing flow. FormSchema is
// the host-owned form designer document, persisted verbatim; the handler's
// FormSchemaParser derives the flat field list the framework consumes.
type DeployFlowCmd struct {
	cqrs.BaseCommand

	FlowID         string
	Description    *string
	StorageMode    approval.StorageMode
	FlowDefinition approval.FlowDefinition
	FormSchema     json.RawMessage
	// FormMigration is how a table-storage version's data derives from the
	// published version's; see approval.FormMigration.
	FormMigration []approval.FieldMigration
}

// assigneeProvider is the interface for accessing assignees from typed node data.
type assigneeProvider interface {
	// GetAssignees returns this node's assignee definitions.
	GetAssignees() []approval.AssigneeDefinition
}

// ccProvider is the interface for accessing CC list from typed node data.
type ccProvider interface {
	// GetCCs returns this node's CC definitions.
	GetCCs() []approval.CCDefinition
}

// DeployFlowHandler handles the DeployFlowCmd command.
type DeployFlowHandler struct {
	business         *business.Registry
	db               orm.DB
	flowDefSvc       *service.FlowDefinitionService
	formParser       approval.FormSchemaParser
	projector        *storage.Projector
	bindingValidator *binding.ConfigValidator
}

// NewDeployFlowHandler creates a new DeployFlowHandler. projector checks a
// table-storage version's conversion rules against the published version;
// bindingValidator checks a kind's declared binding against the schema.
func NewDeployFlowHandler(
	db orm.DB,
	flowDefSvc *service.FlowDefinitionService,
	formParser approval.FormSchemaParser,
	registry *business.Registry,
	projector *storage.Projector,
	bindingValidator *binding.ConfigValidator,
) *DeployFlowHandler {
	return &DeployFlowHandler{
		business: registry, db: db, flowDefSvc: flowDefSvc, formParser: formParser,
		projector: projector, bindingValidator: bindingValidator,
	}
}

// loadDeployFlow loads the flow a deploy targets, locking its row for the rest
// of the transaction so concurrent deploys of one flow number their versions
// one after the other.
func loadDeployFlow(ctx context.Context, db orm.DB, flowID string) (approval.Flow, error) {
	flow := approval.Flow{
		ID: flowID,
	}

	if err := db.NewSelect().
		Model(&flow).
		Select("code", "name", "instance_title_template", "business_kind").
		WherePK().
		ForUpdate().
		Scan(ctx); err != nil {
		if result.IsRecordNotFound(err) {
			return approval.Flow{}, approval.ErrFlowNotFound
		}

		return approval.Flow{}, fmt.Errorf("load flow: %w", err)
	}

	return flow, nil
}

// nextVersionNumber numbers a new deployment after every version the flow
// already has, drafts included: a version is immutable once deployed, so
// deploying again before publishing yields a second draft rather than reusing
// the number of the first. The caller holds the flow row lock.
func nextVersionNumber(ctx context.Context, db orm.DB, flowID string) (int, error) {
	var latest sql.NullInt64

	if err := db.NewSelect().
		Model((*approval.FlowVersion)(nil)).
		SelectExpr(func(eb orm.ExprBuilder) any { return eb.MaxColumn("version") }, "latest").
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("flow_id", flowID)
		}).
		Scan(ctx, &latest); err != nil {
		return 0, fmt.Errorf("query latest version: %w", err)
	}

	return int(latest.Int64) + 1, nil
}

// deployment is what validating a deploy yields: the parsed node data that
// deploy persists verbatim, the form fields derived from the schema or
// declared by the kind, the kind's binding to freeze, and the resolved
// storage mode.
type deployment struct {
	nodeData    map[string]approval.NodeData
	fields      []approval.FormFieldDefinition
	binding     *approval.BusinessBindingConfig
	storageMode approval.StorageMode
}

// validate checks a deploy on its own — the graph, the form, and where the two
// meet — before creating the version.
func (h *DeployFlowHandler) validate(ctx context.Context, cmd DeployFlowCmd, flow *approval.Flow) (*deployment, error) {
	parsedNodeData, err := h.flowDefSvc.ValidateFlowDefinition(&cmd.FlowDefinition)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", approval.ErrInvalidFlowDesign, err)
	}

	// A flow saved before its kind declared a code, or before codes were
	// checked, must not gain a version business code can never start.
	if err := h.business.CheckFlowIdentity(flow.Code, flow.BusinessKind); err != nil {
		return nil, err
	}

	// A business flow takes its fields and binding from the kind's declaration;
	// a form flow derives its fields from the host-owned designer document,
	// whose schema stays opaque and is persisted verbatim below.
	var (
		fields          []approval.FormFieldDefinition
		businessBinding *approval.BusinessBindingConfig
	)

	if flow.BusinessKind != nil {
		handler, err := h.business.Require(*flow.BusinessKind)
		if err != nil {
			return nil, err
		}

		if (len(cmd.FormSchema) > 0 && string(cmd.FormSchema) != "null") || cmp.Or(cmd.StorageMode, approval.StorageJSON) != approval.StorageJSON {
			return nil, approval.ErrInvalidFlowDesign
		}

		for _, node := range cmd.FlowDefinition.Nodes {
			if len(node.Data) == 0 {
				continue
			}

			var data map[string]json.RawMessage
			if err := json.Unmarshal(node.Data, &data); err != nil {
				return nil, fmt.Errorf("%w: node %q: %w", approval.ErrInvalidFlowDesign, node.ID, err)
			}

			if _, present := data["rollbackDataStrategy"]; present {
				return nil, fmt.Errorf("%w: node %q: rollbackDataStrategy cannot be set on a business flow", approval.ErrInvalidFlowDesign, node.ID)
			}
		}

		descriptor := handler.Describe()
		fields = descriptor.FormFields

		if businessBinding, err = h.declaredBinding(ctx, descriptor.Binding); err != nil {
			return nil, err
		}
	} else {
		fields, err = service.DeriveFormFields(ctx, h.formParser, cmd.FormSchema)
		if err != nil {
			return nil, err
		}
	}

	if err := h.flowDefSvc.ValidateFormFields(fields); err != nil {
		return nil, fmt.Errorf("%w: %w", approval.ErrInvalidFormDesign, err)
	}

	if err := validateTitleFields(flow.InstanceTitleTemplate, fields); err != nil {
		return nil, err
	}

	// Field conditions reference form fields (aggregates over tables and scalar
	// operator compatibility against each field's kind and multiplicity), so
	// they can only be fully validated where the flow definition and form
	// fields meet.
	if err := h.flowDefSvc.ValidateConditionFields(parsedNodeData, fields); err != nil {
		return nil, fmt.Errorf("%w: %w", approval.ErrInvalidFlowDesign, err)
	}

	if err := h.flowDefSvc.ValidatePrincipalFields(parsedNodeData, fields); err != nil {
		return nil, fmt.Errorf("%w: %w", approval.ErrInvalidFlowDesign, err)
	}

	// Field permissions reference form fields the same way aggregate
	// conditions do, so they are validated at the same point.
	if err := h.flowDefSvc.ValidateFieldPermissions(parsedNodeData, fields); err != nil {
		return nil, fmt.Errorf("%w: %w", approval.ErrInvalidFlowDesign, err)
	}

	// An omitted storage mode resolves to the JSON default (the displayed
	// designer default); any other unrecognized value is a client error.
	storageMode := cmp.Or(cmd.StorageMode, approval.StorageJSON)
	if !storageMode.IsValid() {
		return nil, approval.ErrInvalidStorageMode
	}

	// In table mode every form field key becomes a physical column, so reject a
	// schema whose keys cannot map to safe, unique, non-reserved identifiers now
	// — surfaced as a form-design error the admin sees on save — instead of
	// deferring the failure to publish, where it would surface opaquely.
	if storageMode == approval.StorageTable {
		if err := storage.ValidateTableFormSchema(fields); err != nil {
			return nil, fmt.Errorf("%w: %w", approval.ErrInvalidFormDesign, err)
		}
	}

	return &deployment{nodeData: parsedNodeData, fields: fields, binding: businessBinding, storageMode: storageMode}, nil
}

// declaredBinding normalizes a kind's declared binding — the registry already
// refused one that cannot normalize — and checks it against the live schema,
// which may have changed since boot.
func (h *DeployFlowHandler) declaredBinding(ctx context.Context, declared *approval.BusinessBindingConfig) (*approval.BusinessBindingConfig, error) {
	normalized, err := binding.NormalizeConfig(declared)
	if err != nil || normalized == nil {
		return normalized, err
	}

	if err := h.bindingValidator.ValidateSchema(ctx, normalized); err != nil {
		return nil, err
	}

	return normalized, nil
}

// formMigration checks a table-storage version's conversion rules against the
// published version and returns what the version records; the flow must have
// a storage table name. A JSON-storage version takes no rules.
func (h *DeployFlowHandler) formMigration(
	ctx context.Context,
	db orm.DB,
	flowID string,
	planned *deployment,
	rules []approval.FieldMigration,
) (*approval.FormMigration, error) {
	if planned.storageMode != approval.StorageTable {
		if len(rules) > 0 {
			return nil, fmt.Errorf("%w: conversion rules apply to table storage only", approval.ErrFormMigrationInvalid)
		}

		return nil, nil
	}

	formStorage, err := storage.LoadStorage(ctx, db, flowID)
	if err != nil {
		return nil, err
	}

	if formStorage == nil {
		return nil, approval.ErrFormTableNameRequired
	}

	return h.projector.ValidateMigration(ctx, db, flowID, planned.fields, rules)
}

func (h *DeployFlowHandler) Handle(ctx context.Context, cmd DeployFlowCmd) (*approval.FlowVersion, error) {
	db := contextx.DB(ctx, h.db)

	flow, err := loadDeployFlow(ctx, db, cmd.FlowID)
	if err != nil {
		return nil, err
	}

	planned, err := h.validate(ctx, cmd, &flow)
	if err != nil {
		return nil, err
	}

	parsedNodeData, fields := planned.nodeData, planned.fields

	migration, err := h.formMigration(ctx, db, flow.ID, planned, cmd.FormMigration)
	if err != nil {
		return nil, err
	}

	versionNumber, err := nextVersionNumber(ctx, db, flow.ID)
	if err != nil {
		return nil, err
	}

	version := approval.FlowVersion{
		FlowID:          flow.ID,
		Version:         versionNumber,
		Status:          approval.VersionDraft,
		Description:     cmd.Description,
		StorageMode:     planned.storageMode,
		FlowSchema:      &cmd.FlowDefinition,
		FormSchema:      cmd.FormSchema,
		FormFields:      fields,
		BusinessBinding: planned.binding,
		BusinessKind:    flow.BusinessKind,
		FormMigration:   migration,
	}
	if _, err := db.NewInsert().
		Model(&version).
		Exec(ctx); err != nil {
		return nil, fmt.Errorf("insert version: %w", err)
	}

	// Phase 1: Build node models from the data already parsed (and approved)
	// by ValidateFlowDefinition — the persisted configuration is exactly what
	// passed validation, by construction.
	type parsedNode struct {
		node approval.FlowNode
		data approval.NodeData
	}

	parsedNodes := make([]parsedNode, 0, len(cmd.FlowDefinition.Nodes))
	for _, nodeDef := range cmd.FlowDefinition.Nodes {
		nodeData := parsedNodeData[nodeDef.ID]

		node := approval.FlowNode{
			FlowVersionID: version.ID,
			Key:           nodeDef.ID,
			Kind:          nodeDef.Kind,
		}
		nodeData.ApplyTo(&node)

		parsedNodes = append(parsedNodes, parsedNode{node: node, data: nodeData})
	}

	// Phase 2: Batch insert nodes and build nodeKey -> nodeID mapping
	nodes := make([]approval.FlowNode, len(parsedNodes))
	for i := range parsedNodes {
		nodes[i] = parsedNodes[i].node
	}

	if len(nodes) > 0 {
		if _, err := db.NewInsert().Model(&nodes).Exec(ctx); err != nil {
			return nil, fmt.Errorf("insert nodes: %w", err)
		}
	}

	nodeKeyToID := make(map[string]string, len(nodes))
	for i := range nodes {
		nodeKeyToID[nodes[i].Key] = nodes[i].ID
	}

	// Phase 3: Collect and batch insert assignees and CCs
	var (
		allAssignees []approval.FlowNodeAssignee
		allCCs       []approval.FlowNodeCC
	)

	for i, pn := range parsedNodes {
		nodeID := nodes[i].ID

		if ap, ok := pn.data.(assigneeProvider); ok {
			for _, assigneeDef := range ap.GetAssignees() {
				allAssignees = append(allAssignees, approval.FlowNodeAssignee{
					NodeID:    nodeID,
					Kind:      assigneeDef.Kind,
					IDs:       assigneeDef.IDs,
					FormField: assigneeDef.FormField,
					SortOrder: assigneeDef.SortOrder,
				})
			}
		}

		if cp, ok := pn.data.(ccProvider); ok {
			for _, ccDef := range cp.GetCCs() {
				allCCs = append(allCCs, approval.FlowNodeCC{
					NodeID:    nodeID,
					Kind:      ccDef.Kind,
					IDs:       ccDef.IDs,
					FormField: ccDef.FormField,
					// An omitted timing resolves to "always" at deploy, the
					// designer's displayed default — the runtime timing match
					// only fires for concrete values.
					Timing: cmp.Or(ccDef.Timing, approval.DefaultCCTiming),
				})
			}
		}
	}

	if len(allAssignees) > 0 {
		if _, err := db.NewInsert().Model(&allAssignees).Exec(ctx); err != nil {
			return nil, fmt.Errorf("insert node assignees: %w", err)
		}
	}

	if len(allCCs) > 0 {
		if _, err := db.NewInsert().Model(&allCCs).Exec(ctx); err != nil {
			return nil, fmt.Errorf("insert node ccs: %w", err)
		}
	}

	// Phase 4: Validate and batch insert edges
	edges := make([]approval.FlowEdge, 0, len(cmd.FlowDefinition.Edges))
	for _, edgeDef := range cmd.FlowDefinition.Edges {
		sourceID, ok := nodeKeyToID[edgeDef.Source]
		if !ok {
			return nil, fmt.Errorf("%w: unknown source node key %q", approval.ErrInvalidFlowDesign, edgeDef.Source)
		}

		targetID, ok := nodeKeyToID[edgeDef.Target]
		if !ok {
			return nil, fmt.Errorf("%w: unknown target node key %q", approval.ErrInvalidFlowDesign, edgeDef.Target)
		}

		edges = append(edges, approval.FlowEdge{
			FlowVersionID: version.ID,
			Key:           edgeDef.ID,
			SourceNodeID:  sourceID,
			SourceNodeKey: edgeDef.Source,
			TargetNodeID:  targetID,
			TargetNodeKey: edgeDef.Target,
			SourceHandle:  edgeDef.SourceHandle,
		})
	}

	if len(edges) > 0 {
		if _, err := db.NewInsert().Model(&edges).Exec(ctx); err != nil {
			return nil, fmt.Errorf("insert edges: %w", err)
		}
	}

	behavior.EventCollectorFromContext(ctx).Add(
		approval.NewFlowDeployedEvent(&flow, version.ID, version.Version),
	)

	return &version, nil
}
