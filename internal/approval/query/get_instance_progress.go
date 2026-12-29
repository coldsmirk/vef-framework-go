package query

import (
	"context"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/contextx"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/strategy"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/security"
)

// GetInstanceProgressQuery retrieves the course of an instance for one of its
// participants, or for someone who may see the business record behind it.
type GetInstanceProgressQuery struct {
	cqrs.BaseQuery

	InstanceID string
	Principal  *security.Principal
	Caller     approval.CallerContext
}

// GetInstanceProgressHandler handles the GetInstanceProgressQuery.
type GetInstanceProgressHandler struct {
	db        orm.DB
	registry  *business.Registry
	groupings *strategy.CompositeGroupingResolver
}

// NewGetInstanceProgressHandler creates a new GetInstanceProgressHandler.
func NewGetInstanceProgressHandler(db orm.DB, registry *business.Registry, groupings *strategy.CompositeGroupingResolver) *GetInstanceProgressHandler {
	return &GetInstanceProgressHandler{db: db, registry: registry, groupings: groupings}
}

func (h *GetInstanceProgressHandler) Handle(ctx context.Context, query GetInstanceProgressQuery) (*approval.InstanceProgress, error) {
	db := contextx.DB(ctx, h.db)

	bundle, err := loadInstanceDetailBundle(ctx, db, query.InstanceID, h.groupings)
	if err != nil {
		return nil, err
	}

	allowed, err := h.canView(ctx, db, bundle, query)
	if err != nil {
		return nil, err
	}

	if !allowed {
		return nil, approval.ErrAccessDenied
	}

	return &approval.InstanceProgress{
		Instance: approval.InstanceProgressInfo{
			InstanceID:      bundle.Instance.ID,
			InstanceNo:      bundle.Instance.InstanceNo,
			Title:           bundle.Instance.Title,
			FlowName:        bundle.Flow.Name,
			Applicant:       bundle.Instance.Applicant(),
			Status:          string(bundle.Instance.Status),
			CurrentNodeName: bundle.currentNodeName(),
			CreatedAt:       bundle.Instance.CreatedAt,
			FinishedAt:      bundle.Instance.FinishedAt,
		},
		Timeline:  buildInstanceTimeline(bundle),
		FlowGraph: buildInstanceFlowGraph(bundle),
	}, nil
}

// canView admits participants of any tenant, since a flow may route work
// across tenants, and otherwise asks the instance's kind — within the tenant
// the instance runs in alone.
func (h *GetInstanceProgressHandler) canView(ctx context.Context, db orm.DB, bundle *instanceDetailBundle, query GetInstanceProgressQuery) (bool, error) {
	if bundle.participation(query.Principal.ID).IsParticipant() {
		return true, nil
	}

	if !query.Caller.Allows(bundle.Instance.TenantID) {
		return false, nil
	}

	return h.registry.CanViewProgress(ctx, db, &bundle.Flow, &approval.ProgressContext{
		Instance:  &bundle.Instance,
		Principal: query.Principal,
	})
}
