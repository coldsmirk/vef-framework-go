package command

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"text/template"
	"unicode/utf8"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/contextx"
	"github.com/coldsmirk/vef-framework-go/id"
	"github.com/coldsmirk/vef-framework-go/internal/approval/behavior"
	"github.com/coldsmirk/vef-framework-go/internal/approval/binding"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/engine"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
	"github.com/coldsmirk/vef-framework-go/internal/approval/storage"
	"github.com/coldsmirk/vef-framework-go/internal/cqrs"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// StartInstanceCmd starts a new approval flow instance.
type StartInstanceCmd struct {
	cqrs.BaseCommand
	approval.StartInstanceInput
}

// StartInstanceHandler handles the StartInstanceCmd command.
type StartInstanceHandler struct {
	db                  orm.DB
	engine              *engine.FlowEngine
	instanceNoGenerator approval.InstanceNoGenerator
	validationSvc       *service.ValidationService
	businessRegistry    *business.Registry
	bindingProjector    *binding.Projector
	formStorage         *storage.Projector
}

// NewStartInstanceHandler creates a new StartInstanceHandler. formStorage
// projects the submitted form data into the flow's projection tables when it
// has them; it may be nil in test fixtures that do not exercise table-mode
// storage.
func NewStartInstanceHandler(
	db orm.DB,
	engine *engine.FlowEngine,
	instanceNoGenerator approval.InstanceNoGenerator,
	validationSvc *service.ValidationService,
	businessRegistry *business.Registry,
	bindingProjector *binding.Projector,
	formStorage *storage.Projector,
) *StartInstanceHandler {
	return &StartInstanceHandler{
		db:                  db,
		engine:              engine,
		instanceNoGenerator: instanceNoGenerator,
		validationSvc:       validationSvc,
		businessRegistry:    businessRegistry,
		bindingProjector:    bindingProjector,
		formStorage:         formStorage,
	}
}

func (h *StartInstanceHandler) Handle(ctx context.Context, cmd StartInstanceCmd) (*approval.Instance, error) {
	db := contextx.DB(ctx, h.db)

	// Tenant guard: cmd.TenantID is client-supplied, so it only counts for a
	// privileged caller; everyone else starts in their own tenant. A caller
	// without one sees FlowNotFound (rather than CrossTenantAccess), the same
	// answer a missing flow gets, so probing reveals nothing.
	tenantID, err := cmd.Caller.ResolveWriteTenant(cmd.TenantID)
	if err != nil {
		return nil, approval.ErrFlowNotFound
	}

	var key *submissionKey
	if cmd.IdempotencyKey != "" {
		var submission rpcSubmission

		ctx, submission = takeRPCSubmission(ctx, cmd.FormData)

		key, err = newSubmissionKey(
			cmd.IdempotencyKey,
			"start",
			submissionRequest{ApplicantID: cmd.Applicant.ID, FlowCode: cmd.FlowCode, BusinessRef: cmd.BusinessRef, FormData: submission.form},
		)
		if err != nil {
			return nil, err
		}

		key.TenantID = tenantID

		fresh, err := key.reserve(ctx, db)
		if err != nil {
			return nil, err
		}

		if !fresh {
			instanceID, err := key.replay(ctx, db)
			if err != nil {
				return nil, err
			}

			inst := &approval.Instance{ID: instanceID}
			if err = db.NewSelect().Model(inst).WherePK().ForShare().Scan(ctx); err != nil {
				return nil, fmt.Errorf("load replayed instance: %w", err)
			}

			return inst, nil
		}

		if submission.resolveGlobals != nil {
			cmd.Globals, err = submission.resolveGlobals(ctx)
			if err != nil {
				return nil, err
			}
		}
	}

	start, err := h.validationSvc.LoadInitiableFlow(ctx, db, tenantID, cmd.FlowCode, cmd.Applicant)
	if err != nil {
		return nil, err
	}

	flow, version := start.Flow, start.Version

	instanceID := id.Generate()

	var permissions map[string]approval.Permission

	if version.BusinessKind != nil {
		submission, err := h.businessRegistry.Submit(
			ctx,
			db,
			&approval.SubmissionContext{
				InstanceID:  instanceID,
				Flow:        flow,
				Version:     version,
				TenantID:    tenantID,
				Applicant:   cmd.Applicant,
				BusinessRef: cmd.BusinessRef,
				FormData:    cmd.FormData,
			},
		)
		if err != nil {
			return nil, err
		}

		cmd.FormData = submission.FormData
		cmd.BusinessRef = &submission.BusinessRef
	} else if version.BusinessBinding != nil {
		return nil, approval.ErrBusinessKindRequired
	} else {
		permissions, err = service.LoadStartFieldPermissions(ctx, db, version)
		if err != nil {
			return nil, err
		}

		cmd.FormData = service.MergeSubmission(version.FormFields, permissions, nil, cmd.FormData)
	}

	cmd.FormData = service.NormalizeFormData(version.FormFields, cmd.FormData)
	if err := h.validationSvc.ValidateFormData(ctx, version.FormFields, permissions, cmd.FormData); err != nil {
		return nil, err
	}

	instanceNo, err := h.instanceNoGenerator.Generate(ctx, tenantID, flow.Code)
	if err != nil {
		return nil, fmt.Errorf("generate instance number: %w", err)
	}

	title, err := renderInstanceTitle(
		flow.InstanceTitleTemplate,
		map[string]any{
			"flowName":      flow.Name,
			"flowCode":      flow.Code,
			"instanceNo":    instanceNo,
			"formData":      titleFormData(version.FormFields, cmd.FormData),
			"applicantId":   cmd.Applicant.ID,
			"applicantName": cmd.Applicant.Name,
			"flow": map[string]any{
				"name": flow.Name,
				"code": flow.Code,
			},
			"applicant": map[string]any{
				"id":   cmd.Applicant.ID,
				"name": cmd.Applicant.Name,
			},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("render instance title: %w", err)
	}

	// The instance runs in the starting tenant: for a shared flow that is the
	// applicant's tenant, never the one owning the flow, so everything the
	// instance produces stays inside the tenant the work is done in.
	instance := &approval.Instance{
		ID: instanceID, BusinessKind: version.BusinessKind,
		TenantID:                tenantID,
		FlowID:                  flow.ID,
		FlowCode:                flow.Code,
		FlowVersionID:           version.ID,
		Title:                   title,
		InstanceNo:              instanceNo,
		ApplicantID:             cmd.Applicant.ID,
		ApplicantName:           cmd.Applicant.Name,
		ApplicantDepartmentID:   cmd.Applicant.DepartmentID,
		ApplicantDepartmentName: cmd.Applicant.DepartmentName,
		Status:                  approval.InstanceRunning,
		BusinessRef:             cmd.BusinessRef,
		FormData:                cmd.FormData,
		Globals:                 cmd.Globals,
	}

	if _, err := db.NewInsert().
		Model(instance).
		Exec(ctx); err != nil {
		return nil, fmt.Errorf("insert instance: %w", err)
	}

	// Resolve and claim the version-pinned business binding. The mutable flow
	// may already carry configuration for a later version; existing published
	// versions deliberately keep the snapshot captured at deploy.
	if version.BusinessBinding != nil && h.bindingProjector != nil {
		if err := h.bindingProjector.Bind(ctx, db, version, instance); err != nil {
			return nil, fmt.Errorf("bind business projection on start: %w", err)
		}
	}

	// Project the form data into the flow's projection tables when it has them.
	// The instance row (with form_data) is already persisted, so a flow without
	// tables is a no-op; otherwise the rows are written inside this same
	// transaction, so a projection failure rolls the start back.
	if h.formStorage != nil {
		if err := h.formStorage.SyncInstanceProjection(ctx, db, instance); err != nil {
			return nil, fmt.Errorf("sync form projection: %w", err)
		}
	}

	submitLog := cmd.Applicant.NewActionLog(instance.ID, approval.ActionSubmit)
	behavior.ActionLogCollectorFromContext(ctx).Add(submitLog)

	if hooks := h.engine.LifecycleHooks(); hooks != nil {
		if err := hooks.OnInstanceCreated(ctx, db, instance); err != nil {
			return nil, fmt.Errorf("lifecycle hooks on instance created: %w", err)
		}
	}

	// Announced before the engine runs: StartProcess emits every event the
	// traversal produces, and a flow whose start node reaches an end node
	// without stopping completes inside this call — deferring the creation
	// event would put approval.instance.completed ahead of the
	// approval.instance.created of the very instance it completed. The payload
	// is a snapshot of fields the traversal does not touch, so the earlier
	// position changes only the order.
	behavior.EventCollectorFromContext(ctx).Add(
		approval.NewInstanceCreatedEvent(instance),
	)

	if err := h.engine.EnterInstance(ctx, db, h.businessRegistry, instance, version, false); err != nil {
		return nil, fmt.Errorf("start process: %w", err)
	}

	if key != nil {
		if err := key.link(ctx, db, instance.ID); err != nil {
			return nil, err
		}
	}

	return instance, nil
}

// instanceTitleMaxRunes bounds the rendered instance title to the width of
// the apv_instance.title column (VARCHAR(256) in every dialect). The title
// template input is admin-controlled but interpolates applicant-controlled
// form fields, so an oversize value is degraded gracefully here rather than
// failing the whole StartInstance INSERT (Postgres rejects, MySQL silently
// truncates). Keep in sync with the column definition in migration scripts.
const instanceTitleMaxRunes = 256

// renderInstanceTitle renders an instance title from a Go text/template
// string. text/template (unlike Jinja2) cannot execute arbitrary code, so
// the only escape hatch is reading fields out of the data map. The data
// map exposes flow / applicant / formData verbatim; the trust boundary is
// the flow-definition admin, who already sees the same form payload they
// could embed here. Future tightening (allowlisting formData keys) would
// be a host-policy concern rather than a framework concern.
//
// The result is rune-aware truncated to instanceTitleMaxRunes so an
// oversize template output (e.g. a template interpolating a multi-KB form
// field) cannot overflow the title column.
func renderInstanceTitle(titleTemplate string, data map[string]any) (string, error) {
	if titleTemplate == "" {
		flowName, _ := data["flowName"].(string)
		instanceNo, _ := data["instanceNo"].(string)

		return truncateRunes(flowName+"-"+instanceNo, instanceTitleMaxRunes), nil
	}

	tmpl, err := template.New("title").Parse(titleTemplate)
	if err != nil {
		return "", fmt.Errorf("parse title template: %w", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("execute title template: %w", err)
	}

	return truncateRunes(buf.String(), instanceTitleMaxRunes), nil
}

// titleFormData returns the form data a title template reads, with an empty
// string for every field that holds no value, such as one its linkage hid. A
// template prints a missing key or a nil as "<no value>".
func titleFormData(fields []approval.FormFieldDefinition, formData map[string]any) map[string]any {
	filled := maps.Clone(formData)
	if filled == nil {
		filled = make(map[string]any, len(fields))
	}

	for _, field := range fields {
		if filled[field.Key] == nil {
			filled[field.Key] = ""
		}
	}

	return filled
}

// truncateRunes returns s limited to at most maxRunes runes, counting
// characters rather than bytes so multi-byte text (e.g. CJK) is never split
// mid-rune — matching the rune-counting idiom used by form-field length
// validation (service/validation.go).
func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}

	return string([]rune(s)[:maxRunes])
}
