package command

import (
	"context"
	"fmt"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/contextx"
	"github.com/coldsmirk/vef-framework-go/internal/approval/behavior"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/storage"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
)

// AssignFlowBusinessKindCmd gives a flow without a business kind one: a flow
// predating kinds whose versions still carry a write-back, or a form flow
// becoming a business flow. Its next deployed version serves the kind.
type AssignFlowBusinessKindCmd struct {
	cqrs.BaseCommand

	FlowID       string
	BusinessKind approval.BusinessKind
}

// AssignFlowBusinessKindHandler handles the AssignFlowBusinessKindCmd command.
type AssignFlowBusinessKindHandler struct {
	business *business.Registry
	db       orm.DB
}

// NewAssignFlowBusinessKindHandler creates a new AssignFlowBusinessKindHandler.
func NewAssignFlowBusinessKindHandler(db orm.DB, registry *business.Registry) *AssignFlowBusinessKindHandler {
	return &AssignFlowBusinessKindHandler{db: db, business: registry}
}

func (h *AssignFlowBusinessKindHandler) Handle(ctx context.Context, cmd AssignFlowBusinessKindCmd) (*approval.Flow, error) {
	db := contextx.DB(ctx, h.db)

	flow := approval.Flow{ID: cmd.FlowID}
	if err := db.NewSelect().Model(&flow).WherePK().ForUpdate().Scan(ctx); err != nil {
		if result.IsRecordNotFound(err) {
			return nil, approval.ErrFlowNotFound
		}

		return nil, fmt.Errorf("load flow: %w", err)
	}

	// A kind, once set, never changes: business code starts it, and its
	// instances and write-back follow it. Repeating the same kind is a no-op so
	// an interrupted migration can be run again.
	if flow.BusinessKind != nil {
		if *flow.BusinessKind == cmd.BusinessKind {
			return &flow, nil
		}

		return nil, approval.ErrBusinessKindFixed(*flow.BusinessKind)
	}

	if _, err := h.business.Require(cmd.BusinessKind); err != nil {
		return nil, err
	}

	kind := cmd.BusinessKind
	if err := h.business.CheckFlowIdentity(flow.Code, &kind); err != nil {
		return nil, err
	}

	// A business flow has no projection tables; dropping the ones this flow has
	// is a decision of its own, not a side effect of the assignment.
	formStorage, err := storage.LoadStorage(ctx, db, flow.ID)
	if err != nil {
		return nil, err
	}

	if formStorage != nil {
		return nil, approval.ErrFormTableNotApplicable
	}

	// The flow's void policy was saved for a form flow; it must hold for the kind.
	if _, err := normalizeVoidPolicy(ctx, db, h.business, flow.TenantID, flow.Code, &kind, flow.VoidPolicy, flow.VoidFlowCode); err != nil {
		return nil, err
	}

	flow.BusinessKind = &kind
	if _, err := db.NewUpdate().Model(&flow).Select("business_kind").WherePK().Exec(ctx); err != nil {
		return nil, fmt.Errorf("assign flow business kind: %w", err)
	}

	behavior.EventCollectorFromContext(ctx).Add(approval.NewFlowUpdatedEvent(&flow))

	return &flow, nil
}
