package command

import (
	"context"
	"fmt"
	"strings"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/calendar"
	"github.com/coldsmirk/vef-framework-go/contextx"
	"github.com/coldsmirk/vef-framework-go/internal/approval/behavior"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/shared"
	"github.com/coldsmirk/vef-framework-go/internal/approval/storage"
	"github.com/coldsmirk/vef-framework-go/internal/approval/strategy"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
)

// CreateFlowCmd creates a new flow with its initiator configurations.
type CreateFlowCmd struct {
	cqrs.BaseCommand

	// TenantID is the tenant the flow belongs to, as the request names it.
	// Managing flow definitions is gated by permission, not by the caller's own
	// tenant.
	TenantID string
	// IsShared offers the flow to every tenant (approval.Flow.IsShared).
	IsShared bool
	// Code names the flow in its tenant. A single-flow kind's flow takes the
	// kind's declared code, so Code may be left empty for it.
	Code                   string
	Name                   string
	CategoryID             string
	Icon                   *string
	Description            *string
	Labels                 map[string]string
	BusinessKind           *approval.BusinessKind
	AdminUserIDs           []string
	IsAllInitiationAllowed bool
	InstanceTitleTemplate  string
	Initiators             []shared.CreateFlowInitiatorCmd
	VoidPolicy             approval.VoidPolicy
	VoidFlowCode           *string
	InitiationWindow       *calendar.WindowRule
	// FormTableName turns table storage on for the flow, naming its projection
	// tables; they are built when a version is first published. Empty leaves it
	// off.
	FormTableName string
}

// CreateFlowHandler handles the CreateFlowCmd command.
type CreateFlowHandler struct {
	business *business.Registry
	db       orm.DB
	// initiatorKinds is the boot-registered initiator vocabulary with the
	// input each kind requires. Save-time validation accepts exactly this set,
	// so a host kind registered through vef.ProvideApprovalInitiatorResolver
	// becomes configurable with no framework change.
	initiatorKinds map[approval.InitiatorKind]approval.SelectionMode
	projector      *storage.Projector
}

// NewCreateFlowHandler creates a new CreateFlowHandler.
func NewCreateFlowHandler(
	db orm.DB,
	initiators *strategy.CompositeInitiatorResolver,
	registry *business.Registry,
	projector *storage.Projector,
) *CreateFlowHandler {
	return &CreateFlowHandler{
		db: db, business: registry,
		initiatorKinds: shared.SelectionIndex(initiators.Descriptors()),
		projector:      projector,
	}
}

func (h *CreateFlowHandler) Handle(ctx context.Context, cmd CreateFlowCmd) (*approval.Flow, error) {
	db := contextx.DB(ctx, h.db)
	tenantID := cmd.TenantID

	code, err := h.flowCode(cmd)
	if err != nil {
		return nil, err
	}

	policy, err := normalizeVoidPolicy(ctx, db, h.business, tenantID, code, cmd.BusinessKind, cmd.VoidPolicy, cmd.VoidFlowCode)
	if err != nil {
		return nil, err
	}

	if err := validateInitiatorRules(cmd.IsAllInitiationAllowed, cmd.Initiators, h.initiatorKinds); err != nil {
		return nil, err
	}

	if cmd.InitiationWindow != nil {
		if err := cmd.InitiationWindow.Validate(); err != nil {
			return nil, err
		}
	}

	if err := validateFlowLabels(cmd.Labels); err != nil {
		return nil, err
	}

	if err := validateInstanceTitleTemplate(cmd.InstanceTitleTemplate); err != nil {
		return nil, err
	}

	exists, err := db.NewSelect().
		Model((*approval.Flow)(nil)).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("tenant_id", tenantID).
				Equals("code", code)
		}).
		Exists(ctx)
	if err != nil {
		return nil, fmt.Errorf("query flow by code: %w", err)
	}

	if exists {
		return nil, approval.ErrFlowCodeExists
	}

	if cmd.IsShared {
		if err := requireFreeSharedCode(ctx, db, code); err != nil {
			return nil, err
		}
	}

	if err := requireTenantCategory(ctx, db, cmd.CategoryID, tenantID); err != nil {
		return nil, err
	}

	flow := approval.Flow{
		TenantID:    tenantID,
		IsShared:    cmd.IsShared,
		CategoryID:  cmd.CategoryID,
		Code:        code,
		Name:        cmd.Name,
		Icon:        cmd.Icon,
		Description: cmd.Description,
		Labels:      cmd.Labels,
		VoidPolicy:  policy, VoidFlowCode: cmd.VoidFlowCode,
		BusinessKind:           cmd.BusinessKind,
		AdminUserIDs:           cmd.AdminUserIDs,
		IsAllInitiationAllowed: cmd.IsAllInitiationAllowed,
		InitiationWindow:       cmd.InitiationWindow,
		InstanceTitleTemplate:  cmd.InstanceTitleTemplate,
		IsActive:               true,
		CurrentVersion:         0,
	}
	if _, err := db.NewInsert().
		Model(&flow).
		Exec(ctx); err != nil {
		return nil, fmt.Errorf("insert flow: %w", err)
	}

	if cmd.FormTableName != "" {
		if _, err := h.projector.Reserve(ctx, db, &flow, cmd.FormTableName); err != nil {
			return nil, err
		}
	}

	if len(cmd.Initiators) > 0 {
		initiators := make([]approval.FlowInitiator, len(cmd.Initiators))
		for i, init := range cmd.Initiators {
			initiators[i] = approval.FlowInitiator{
				FlowID: flow.ID,
				Kind:   init.Kind,
				IDs:    init.IDs,
			}
		}

		if _, err := db.NewInsert().
			Model(&initiators).
			Exec(ctx); err != nil {
			return nil, fmt.Errorf("insert flow initiators: %w", err)
		}
	}

	behavior.EventCollectorFromContext(ctx).Add(
		approval.NewFlowCreatedEvent(&flow),
	)

	return &flow, nil
}

// flowCode resolves the code the new flow takes: a single-flow kind's declared
// code, which a supplied code must repeat, or else the supplied one, which may
// not be a code a single-flow kind declares for itself.
func (h *CreateFlowHandler) flowCode(cmd CreateFlowCmd) (string, error) {
	if cmd.BusinessKind != nil {
		if _, err := h.business.Require(*cmd.BusinessKind); err != nil {
			return "", err
		}
	}

	code := cmd.Code
	if code == "" && cmd.BusinessKind != nil {
		code = h.business.FlowCode(*cmd.BusinessKind)
	}

	if strings.TrimSpace(code) == "" {
		return "", approval.ErrFlowCodeRequired
	}

	if err := h.business.CheckFlowIdentity(code, cmd.BusinessKind); err != nil {
		return "", err
	}

	return code, nil
}

// requireFreeSharedCode rejects a shared flow whose code another shared flow
// already holds, in whichever tenant: every tenant is offered every shared
// flow, so a code must name at most one of them.
func requireFreeSharedCode(ctx context.Context, db orm.DB, code string) error {
	exists, err := db.NewSelect().
		Model((*approval.Flow)(nil)).
		Where(func(cb orm.ConditionBuilder) {
			cb.Equals("code", code).
				IsTrue("is_shared")
		}).
		Exists(ctx)
	if err != nil {
		return fmt.Errorf("query shared flow by code: %w", err)
	}

	if exists {
		return approval.ErrSharedFlowCodeExists
	}

	return nil
}

// requireTenantCategory rejects placing a flow of tenantID under a category
// that is missing or owned by another tenant, with ErrCategoryNotFound either
// way so the answer reveals nothing about other tenants. A flow and its
// category always share a tenant, so a shared flow sits under a category of
// the tenant that owns it.
func requireTenantCategory(ctx context.Context, db orm.DB, categoryID, tenantID string) error {
	var category approval.FlowCategory

	category.ID = categoryID

	if err := db.NewSelect().
		Model(&category).
		Select("tenant_id").
		WherePK().
		Scan(ctx); err != nil {
		if result.IsRecordNotFound(err) {
			return approval.ErrCategoryNotFound
		}

		return fmt.Errorf("load flow category: %w", err)
	}

	if category.TenantID != tenantID {
		return approval.ErrCategoryNotFound
	}

	return nil
}
