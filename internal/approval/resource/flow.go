package resource

import (
	"context"
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/calendar"
	"github.com/coldsmirk/vef-framework-go/internal/approval/command"
	"github.com/coldsmirk/vef-framework-go/internal/approval/query"
	"github.com/coldsmirk/vef-framework-go/internal/approval/shared"
	"github.com/coldsmirk/vef-framework-go/internal/approval/storage"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/page"
	"github.com/coldsmirk/vef-framework-go/result"
	"github.com/coldsmirk/vef-framework-go/security"
)

// formTableTimeout bounds the operations that may convert every instance of a
// flow into its projection tables, writing or only previewing.
const formTableTimeout = 10 * time.Minute

// FlowResource handles flow definition management.
type FlowResource struct {
	api.Resource

	bus       cqrs.Bus
	projector *storage.Projector
}

// NewFlowResource creates a new flow resource. Flow definitions are managed
// across tenants: each operation is gated by its permission, and a flow's tenant
// is whatever the request names.
func NewFlowResource(bus cqrs.Bus, projector *storage.Projector) api.Resource {
	return &FlowResource{
		bus:       bus,
		projector: projector,
		Resource: api.NewRPCResource(
			"approval/flow",
			api.WithOperations(
				// Flow CRUD writes touch shared definition state and warrant
				// framework-level audit beyond business events.
				api.OperationSpec{Action: "create", RequiredPermission: "approval.flow.create", EnableAudit: true},
				api.OperationSpec{Action: "deploy", RequiredPermission: "approval.flow.deploy", EnableAudit: true},
				api.OperationSpec{
					Action:             "publish_version",
					RequiredPermission: "approval.flow.publish",
					EnableAudit:        true,
					Timeout:            formTableTimeout,
				},
				api.OperationSpec{
					Action:             "enable_form_table",
					RequiredPermission: "approval.flow.publish",
					EnableAudit:        true,
					Timeout:            formTableTimeout,
				},
				api.OperationSpec{
					Action:             "preview_form_table",
					RequiredPermission: "approval.flow.publish",
					ReadOnly:           true,
					Timeout:            formTableTimeout,
				},
				api.OperationSpec{Action: "disable_form_table", RequiredPermission: "approval.flow.publish", EnableAudit: true},
				api.OperationSpec{
					Action:             "rebuild_form_table",
					RequiredPermission: "approval.flow.publish",
					EnableAudit:        true,
					Timeout:            formTableTimeout,
				},
				api.OperationSpec{
					Action:             "preview_form_migration",
					RequiredPermission: "approval.flow.deploy",
					ReadOnly:           true,
					Timeout:            formTableTimeout,
				},
				api.OperationSpec{Action: "update", RequiredPermission: "approval.flow.update", EnableAudit: true},
				api.OperationSpec{Action: "toggle_active", RequiredPermission: "approval.flow.update", EnableAudit: true},
				api.OperationSpec{Action: "assign_business_kind", RequiredPermission: "approval.flow.update", EnableAudit: true},
				api.OperationSpec{Action: "get_graph", RequiredPermission: "approval.flow.query"},
				api.OperationSpec{Action: "find_flows", RequiredPermission: "approval.flow.query"},
				api.OperationSpec{Action: "find_versions", RequiredPermission: "approval.flow.query"},
				api.OperationSpec{Action: "find_initiators", RequiredPermission: "approval.flow.query"},
				api.OperationSpec{Action: "list_business_kinds", RequiredPermission: "approval.flow.query"},
				api.OperationSpec{Action: "list_kind_options", RequiredPermission: "approval.flow.query"},
			),
		),
	}
}

// CreateFlowParams contains the parameters for creating a flow.
type CreateFlowParams struct {
	api.P

	// TenantID is the tenant the flow belongs to.
	TenantID string `json:"tenantId" validate:"required"`
	// IsShared offers the flow to every tenant beside its own flows; it is
	// fixed at creation.
	IsShared bool `json:"isShared"`
	// Code names the flow in its tenant. It may be omitted for a kind that
	// declares its flows' code (BusinessKindDescriptor.FlowCode).
	Code        string            `json:"code"`
	Name        string            `json:"name" validate:"required"`
	CategoryID  string            `json:"categoryId" validate:"required"`
	Icon        *string           `json:"icon"`
	Description *string           `json:"description"`
	Labels      map[string]string `json:"labels"`
	// BusinessKind is the kind the flow serves, omitted for a form flow; it is
	// fixed at creation.
	BusinessKind           *approval.BusinessKind  `json:"businessKind"`
	AdminUserIDs           []string                `json:"adminUserIds"`
	IsAllInitiationAllowed bool                    `json:"isAllInitiationAllowed"`
	InstanceTitleTemplate  string                  `json:"instanceTitleTemplate"`
	Initiators             []CreateInitiatorParams `json:"initiators"`
	VoidPolicy             approval.VoidPolicy     `json:"voidPolicy"`
	VoidFlowCode           *string                 `json:"voidFlowCode"`
	InitiationWindow       *calendar.WindowRule    `json:"initiationWindow"`
	// FormTableName turns table storage on for the flow, naming its projection
	// tables; omitted leaves it off. An existing flow turns it on and off
	// through enable_form_table and disable_form_table.
	FormTableName string `json:"formTableName"`
}

// CreateInitiatorParams contains the parameters for a flow initiator.
type CreateInitiatorParams struct {
	Kind approval.InitiatorKind `json:"kind" validate:"required"`
	IDs  []string               `json:"ids" validate:"required"`
}

// Create creates a new flow.
func (r *FlowResource) Create(ctx fiber.Ctx, params CreateFlowParams) error {
	initiators := make([]shared.CreateFlowInitiatorCmd, len(params.Initiators))
	for i, initiator := range params.Initiators {
		initiators[i] = shared.CreateFlowInitiatorCmd{
			Kind: initiator.Kind,
			IDs:  initiator.IDs,
		}
	}

	flow, err := cqrs.Send[command.CreateFlowCmd, *approval.Flow](
		ctx.Context(),
		r.bus,
		command.CreateFlowCmd{
			TenantID:               params.TenantID,
			IsShared:               params.IsShared,
			Code:                   params.Code,
			Name:                   params.Name,
			CategoryID:             params.CategoryID,
			Icon:                   params.Icon,
			Description:            params.Description,
			Labels:                 params.Labels,
			BusinessKind:           params.BusinessKind,
			AdminUserIDs:           params.AdminUserIDs,
			IsAllInitiationAllowed: params.IsAllInitiationAllowed,
			InstanceTitleTemplate:  params.InstanceTitleTemplate,
			Initiators:             initiators,
			VoidPolicy:             params.VoidPolicy, VoidFlowCode: params.VoidFlowCode,
			InitiationWindow: params.InitiationWindow,
			FormTableName:    params.FormTableName,
		},
	)
	if err != nil {
		return err
	}

	return result.Ok(flow).Response(ctx)
}

// FormMigrationParams carries the conversion rules of a design for a flow with
// table storage, and the removed fields whose columns go for good; the version
// they read is always the published one, resolved by the server.
type FormMigrationParams struct {
	Fields  []approval.FieldMigration `json:"fields"`
	Dropped []string                  `json:"dropped"`
}

func (p *FormMigrationParams) rules() storage.MigrationRules {
	if p == nil {
		return storage.MigrationRules{}
	}

	return storage.MigrationRules{Fields: p.Fields, Dropped: p.Dropped}
}

// DeployFlowParams contains the parameters for deploying a flow definition.
// FormSchema is the host-owned form designer document, passed through opaque
// and optional — flows without forms exist.
type DeployFlowParams struct {
	api.P

	FlowID         string                  `json:"flowId" validate:"required"`
	Description    *string                 `json:"description"`
	FlowDefinition approval.FlowDefinition `json:"flowDefinition" validate:"required"`
	FormSchema     json.RawMessage         `json:"formSchema"`
	FormMigration  *FormMigrationParams    `json:"formMigration"`
}

// Deploy deploys a flow definition.
func (r *FlowResource) Deploy(ctx fiber.Ctx, params DeployFlowParams) error {
	version, err := cqrs.Send[command.DeployFlowCmd, *approval.FlowVersion](
		ctx.Context(),
		r.bus,
		command.DeployFlowCmd{
			FlowID:         params.FlowID,
			Description:    params.Description,
			FlowDefinition: params.FlowDefinition,
			FormSchema:     params.FormSchema,
			FormMigration:  params.FormMigration.rules(),
		},
	)
	if err != nil {
		return err
	}

	return result.Ok(version).Response(ctx)
}

// PreviewFormMigrationParams contains the parameters for previewing what
// deploying a design would do to the flow's projection tables.
type PreviewFormMigrationParams struct {
	api.P

	FlowID        string               `json:"flowId" validate:"required"`
	FormSchema    json.RawMessage      `json:"formSchema"`
	FormMigration *FormMigrationParams `json:"formMigration"`
}

// PreviewFormMigration reports the structural changes a design makes against
// the published version and the existing values its rules fail to convert.
func (r *FlowResource) PreviewFormMigration(ctx fiber.Ctx, params PreviewFormMigrationParams) error {
	preview, err := cqrs.Send[query.PreviewFormMigrationQuery, *storage.Preview](
		ctx.Context(),
		r.bus,
		query.PreviewFormMigrationQuery{
			FlowID:        params.FlowID,
			FormSchema:    params.FormSchema,
			FormMigration: params.FormMigration.rules(),
		},
	)
	if err != nil {
		return err
	}

	return result.Ok(preview).Response(ctx)
}

// PublishVersionParams contains the parameters for publishing a version.
type PublishVersionParams struct {
	api.P

	VersionID string `json:"versionId" validate:"required"`
}

// PublishVersion publishes a flow version. The flow's projection tables are
// aligned with the version first, outside the publish transaction.
func (r *FlowResource) PublishVersion(ctx fiber.Ctx, principal *security.Principal, params PublishVersionParams) error {
	if err := r.projector.Publish(ctx.Context(), params.VersionID, func(ctx context.Context) error {
		_, err := cqrs.Send[command.PublishVersionCmd, cqrs.Unit](
			ctx,
			r.bus,
			command.PublishVersionCmd{
				VersionID:  params.VersionID,
				OperatorID: principal.ID,
			},
		)

		return err
	}); err != nil {
		return err
	}

	return result.Ok().Response(ctx)
}

// EnableFormTableParams contains the parameters for turning table storage on
// for a flow.
type EnableFormTableParams struct {
	api.P

	FlowID    string `json:"flowId" validate:"required"`
	TableName string `json:"tableName" validate:"required"`
}

// EnableFormTable turns table storage on for a flow and builds its projection
// tables from every instance, answering how many it wrote and which values did
// not fit. A flow without a published version gets its tables when it first
// publishes one.
func (r *FlowResource) EnableFormTable(ctx fiber.Ctx, params EnableFormTableParams) error {
	report, err := r.projector.Enable(ctx.Context(), params.FlowID, params.TableName)
	if err != nil {
		return err
	}

	return result.Ok(report).Response(ctx)
}

// PreviewFormTableParams contains the parameters for previewing what turning
// table storage on would write.
type PreviewFormTableParams struct {
	api.P

	FlowID string `json:"flowId" validate:"required"`
}

// PreviewFormTable reports what EnableFormTable would write for a flow,
// without writing anything.
func (r *FlowResource) PreviewFormTable(ctx fiber.Ctx, params PreviewFormTableParams) error {
	report, err := r.projector.PreviewEnable(ctx.Context(), params.FlowID)
	if err != nil {
		return err
	}

	return result.Ok(report).Response(ctx)
}

// DisableFormTableParams contains the parameters for turning table storage off
// for a flow.
type DisableFormTableParams struct {
	api.P

	FlowID string `json:"flowId" validate:"required"`
}

// DisableFormTable turns table storage off for a flow and drops its projection
// tables. The instances' form data is untouched.
func (r *FlowResource) DisableFormTable(ctx fiber.Ctx, params DisableFormTableParams) error {
	if err := r.projector.Disable(ctx.Context(), params.FlowID); err != nil {
		return err
	}

	return result.Ok().Response(ctx)
}

// RebuildFormTableParams contains the parameters for rebuilding a flow's
// projection tables.
type RebuildFormTableParams struct {
	api.P

	FlowID string `json:"flowId" validate:"required"`
}

// RebuildFormTable drops a flow's projection tables and builds them again
// from every instance, answering how many it wrote and which values did not
// fit.
func (r *FlowResource) RebuildFormTable(ctx fiber.Ctx, params RebuildFormTableParams) error {
	report, err := r.projector.Rebuild(ctx.Context(), params.FlowID)
	if err != nil {
		return err
	}

	return result.Ok(report).Response(ctx)
}

// GetGraphParams contains the parameters for getting a flow graph.
type GetGraphParams struct {
	api.P

	FlowID string `json:"flowId" validate:"required"`
	// VersionID selects an explicit version (a designer resuming from the
	// newest deployment, published or not); omitted resolves the latest
	// published version.
	VersionID *string `json:"versionId"`
}

// GetGraph returns the flow graph: the latest published version by default,
// or an explicit version when versionId is given.
func (r *FlowResource) GetGraph(ctx fiber.Ctx, params GetGraphParams) error {
	versionID := ""
	if params.VersionID != nil {
		versionID = *params.VersionID
	}

	graph, err := cqrs.Send[query.GetFlowGraphQuery, *shared.FlowGraph](
		ctx.Context(),
		r.bus,
		query.GetFlowGraphQuery{
			FlowID:    params.FlowID,
			VersionID: versionID,
		},
	)
	if err != nil {
		return err
	}

	return result.Ok(graph).Response(ctx)
}

// FindFlowsParams contains the parameters for finding flows.
type FindFlowsParams struct {
	api.P

	// TenantID narrows the list to one tenant's flows; omitted, every
	// tenant's are listed.
	TenantID *string `json:"tenantId"`
	// IncludeShared adds the shared flows of other tenants that TenantID has
	// not replaced with a flow of its own: what a picker of the flows a tenant
	// can start needs.
	IncludeShared bool                   `json:"includeShared"`
	CategoryID    *string                `json:"categoryId"`
	Keyword       *string                `json:"keyword"`
	IsActive      *bool                  `json:"isActive"`
	Labels        map[string]string      `json:"labels"`
	BusinessKind  *approval.BusinessKind `json:"businessKind"`
	Page          int                    `json:"page"`
	PageSize      int                    `json:"pageSize"`
	// FormOnly selects flows with no business kind. It is mutually exclusive with BusinessKind.
	FormOnly bool `json:"formOnly"`
}

// FindFlows queries flows for admin management.
func (r *FlowResource) FindFlows(ctx fiber.Ctx, params FindFlowsParams) error {
	res, err := cqrs.Send[query.FindFlowsQuery, *page.Page[approval.Flow]](
		ctx.Context(),
		r.bus,
		query.FindFlowsQuery{
			TenantID:      params.TenantID,
			IncludeShared: params.IncludeShared,
			CategoryID:    params.CategoryID,
			Keyword:       params.Keyword,
			IsActive:      params.IsActive,
			Labels:        params.Labels,
			BusinessKind:  params.BusinessKind,
			FormOnly:      params.FormOnly,
			Page:          params.Page,
			Size:          params.PageSize,
		},
	)
	if err != nil {
		return err
	}

	return result.Ok(res).Response(ctx)
}

// UpdateFlowParams contains the parameters for updating a flow.
type UpdateFlowParams struct {
	api.P

	FlowID                 string                  `json:"flowId" validate:"required"`
	Name                   string                  `json:"name" validate:"required"`
	Icon                   *string                 `json:"icon"`
	Description            *string                 `json:"description"`
	Labels                 map[string]string       `json:"labels"`
	AdminUserIDs           []string                `json:"adminUserIds"`
	IsAllInitiationAllowed bool                    `json:"isAllInitiationAllowed"`
	InstanceTitleTemplate  string                  `json:"instanceTitleTemplate" validate:"required"`
	Initiators             []CreateInitiatorParams `json:"initiators"`
	VoidPolicy             approval.VoidPolicy     `json:"voidPolicy"`
	VoidFlowCode           *string                 `json:"voidFlowCode"`
	InitiationWindow       *calendar.WindowRule    `json:"initiationWindow"`
}

// Update updates an existing flow.
func (r *FlowResource) Update(ctx fiber.Ctx, params UpdateFlowParams) error {
	initiators := make([]shared.CreateFlowInitiatorCmd, len(params.Initiators))
	for i, initiator := range params.Initiators {
		initiators[i] = shared.CreateFlowInitiatorCmd{
			Kind: initiator.Kind,
			IDs:  initiator.IDs,
		}
	}

	flow, err := cqrs.Send[command.UpdateFlowCmd, *approval.Flow](
		ctx.Context(),
		r.bus,
		command.UpdateFlowCmd{
			FlowID:                 params.FlowID,
			Name:                   params.Name,
			Icon:                   params.Icon,
			Description:            params.Description,
			Labels:                 params.Labels,
			AdminUserIDs:           params.AdminUserIDs,
			IsAllInitiationAllowed: params.IsAllInitiationAllowed,
			InstanceTitleTemplate:  params.InstanceTitleTemplate,
			Initiators:             initiators,
			VoidPolicy:             params.VoidPolicy, VoidFlowCode: params.VoidFlowCode,
			InitiationWindow: params.InitiationWindow,
		},
	)
	if err != nil {
		return err
	}

	return result.Ok(flow).Response(ctx)
}

// ToggleActiveParams contains the parameters for toggling flow active status.
type ToggleActiveParams struct {
	api.P

	FlowID   string `json:"flowId" validate:"required"`
	IsActive bool   `json:"isActive"`
}

// ToggleActive toggles the active status of a flow.
func (r *FlowResource) ToggleActive(ctx fiber.Ctx, params ToggleActiveParams) error {
	if _, err := cqrs.Send[command.ToggleFlowActiveCmd, cqrs.Unit](
		ctx.Context(),
		r.bus,
		command.ToggleFlowActiveCmd{
			FlowID:   params.FlowID,
			IsActive: params.IsActive,
		},
	); err != nil {
		return err
	}

	return result.Ok().Response(ctx)
}

// AssignBusinessKindParams contains the parameters for giving a flow without a
// business kind one.
type AssignBusinessKindParams struct {
	api.P

	FlowID       string                `json:"flowId" validate:"required"`
	BusinessKind approval.BusinessKind `json:"businessKind" validate:"required"`
}

// AssignBusinessKind gives a flow without a business kind one, once: a flow
// predating kinds, or a form flow becoming a business flow. The flow's next
// deployed version serves the kind and takes its declared write-back.
func (r *FlowResource) AssignBusinessKind(ctx fiber.Ctx, params AssignBusinessKindParams) error {
	flow, err := cqrs.Send[command.AssignFlowBusinessKindCmd, *approval.Flow](
		ctx.Context(),
		r.bus,
		command.AssignFlowBusinessKindCmd{FlowID: params.FlowID, BusinessKind: params.BusinessKind},
	)
	if err != nil {
		return err
	}

	return result.Ok(flow).Response(ctx)
}

// FindVersionsParams contains the parameters for finding flow versions.
type FindVersionsParams struct {
	api.P

	FlowID string `json:"flowId" validate:"required"`
}

// FindVersions queries flow versions for a specific flow.
func (r *FlowResource) FindVersions(ctx fiber.Ctx, params FindVersionsParams) error {
	versions, err := cqrs.Send[query.FindFlowVersionsQuery, []shared.FlowVersionSummary](
		ctx.Context(),
		r.bus,
		query.FindFlowVersionsQuery{
			FlowID: params.FlowID,
		},
	)
	if err != nil {
		return err
	}

	return result.Ok(versions).Response(ctx)
}

// FindInitiatorsParams contains the parameters for finding flow initiators.
type FindInitiatorsParams struct {
	api.P

	FlowID string `json:"flowId" validate:"required"`
}

// FindInitiators queries the initiator configurations of a specific flow.
func (r *FlowResource) FindInitiators(ctx fiber.Ctx, params FindInitiatorsParams) error {
	initiators, err := cqrs.Send[query.FindFlowInitiatorsQuery, []approval.FlowInitiator](
		ctx.Context(),
		r.bus,
		query.FindFlowInitiatorsQuery{
			FlowID: params.FlowID,
		},
	)
	if err != nil {
		return err
	}

	return result.Ok(initiators).Response(ctx)
}

// ListKindOptionsParams takes no input: the catalog is the application's, not
// a flow's — every flow is designed against the same registered vocabularies.
type ListKindOptionsParams struct {
	api.P
}

// ListKindOptions returns the assignee / CC / initiator / grouping kinds this application
// accepts, so the flow designer offers exactly what a deploy will validate.
func (r *FlowResource) ListKindOptions(ctx fiber.Ctx, _ ListKindOptionsParams) error {
	options, err := cqrs.Send[query.ListKindOptionsQuery, *approval.KindOptions](
		ctx.Context(),
		r.bus,
		query.ListKindOptionsQuery{},
	)
	if err != nil {
		return err
	}

	return result.Ok(options).Response(ctx)
}

type ListBusinessKindsParams struct{ api.P }

// ListBusinessKinds lists the registered handlers' current localized descriptors.
func (r *FlowResource) ListBusinessKinds(ctx fiber.Ctx, _ ListBusinessKindsParams) error {
	kinds, err := cqrs.Send[query.ListBusinessKindsQuery, []query.BusinessKindOption](ctx.Context(), r.bus, query.ListBusinessKindsQuery{})
	if err != nil {
		return err
	}

	return result.Ok(kinds).Response(ctx)
}
