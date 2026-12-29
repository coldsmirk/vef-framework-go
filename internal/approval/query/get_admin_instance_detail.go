package query

import (
	"context"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/approval/admin"
	"github.com/coldsmirk/vef-framework-go/contextx"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
	"github.com/coldsmirk/vef-framework-go/internal/approval/strategy"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// GetAdminInstanceDetailQuery retrieves the full admin detail of an instance.
// Tenant-scoped: handler authorizes Caller against the loaded instance's
// TenantID before returning data so a tenant admin cannot peek at another
// tenant's instance by guessing the ID.
type GetAdminInstanceDetailQuery struct {
	cqrs.BaseQuery

	InstanceID string
	Caller     approval.CallerContext
	Viewer     approval.UserInfo
}

// GetAdminInstanceDetailHandler handles the GetAdminInstanceDetailQuery.
type GetAdminInstanceDetailHandler struct {
	db          orm.DB
	registry    *business.Registry
	formGlobals *service.FormGlobalsService
	groupings   *strategy.CompositeGroupingResolver
}

// NewGetAdminInstanceDetailHandler creates a new GetAdminInstanceDetailHandler.
func NewGetAdminInstanceDetailHandler(db orm.DB, formGlobals *service.FormGlobalsService, registry *business.Registry, groupings *strategy.CompositeGroupingResolver) *GetAdminInstanceDetailHandler {
	return &GetAdminInstanceDetailHandler{db: db, registry: registry, formGlobals: formGlobals, groupings: groupings}
}

func (h *GetAdminInstanceDetailHandler) Handle(ctx context.Context, query GetAdminInstanceDetailQuery) (*admin.InstanceDetail, error) {
	db := contextx.DB(ctx, h.db)

	bundle, err := loadInstanceDetailBundle(ctx, db, query.InstanceID, h.groupings)
	if err != nil {
		return nil, err
	}

	if !query.Caller.Allows(bundle.Instance.TenantID) {
		// Indistinguishable from "no such instance" on purpose — see
		// opaque response policy for query handlers (avoids cross-tenant
		// existence probing).
		return nil, approval.ErrInstanceNotFound
	}

	// Build DTO.
	instance := bundle.Instance
	flow := bundle.Flow

	detail := &admin.InstanceDetail{
		Instance: admin.InstanceDetailInfo{
			InstanceID:      instance.ID,
			InstanceNo:      instance.InstanceNo,
			Title:           instance.Title,
			TenantID:        instance.TenantID,
			FlowID:          instance.FlowID,
			FlowCode:        instance.FlowCode,
			FlowName:        flow.Name,
			FlowVersionID:   instance.FlowVersionID,
			Labels:          flow.Labels,
			Applicant:       instance.Applicant(),
			Status:          string(instance.Status),
			CurrentNodeID:   instance.CurrentNodeID,
			CurrentNodeName: bundle.currentNodeName(),
			BusinessRef:     instance.BusinessRef,
			BusinessKind:    instance.BusinessKind,
			VoidPolicy:      flow.VoidPolicy, VoidFlowCode: flow.VoidFlowCode,
			FormData:   instance.FormData,
			Globals:    h.formGlobals.Visible(instance.FlowCode, instance.Globals),
			CreatedAt:  instance.CreatedAt,
			FinishedAt: instance.FinishedAt,
		},
		FormSchema: bundle.FormSchema,
		Timeline:   buildInstanceTimeline(bundle),
		FlowGraph:  buildInstanceFlowGraph(bundle),
	}

	detail.VoidRecord, detail.VoidRequest, err = loadVoidDetail(ctx, db, &instance)
	if err != nil {
		return nil, err
	}

	detail.AvailableActions = []string{}
	if canOfferVoid(bundle, h.registry, detail.VoidRequest, approval.VoidDirect) {
		detail.AvailableActions = append(detail.AvailableActions, "void")
	}

	detail.Annotations, err = loadAnnotations(ctx, db, bundle, nil)
	if err != nil {
		return nil, err
	}

	detail.BusinessView, err = h.registry.View(ctx, db, &approval.ViewContext{Instance: &instance, Viewer: query.Viewer})
	if err != nil {
		return nil, err
	}

	return detail, nil
}
