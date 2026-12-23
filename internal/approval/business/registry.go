package business

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/orm"
)

var kindPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// maxFlowCodeLength is the width of apv_flow.code.
const maxFlowCodeLength = 64

type Registry struct {
	handlers map[approval.BusinessKind]approval.BusinessHandler
	ordered  []approval.BusinessKind
	// flowCodes maps each declared FlowCode to the single-flow kind it names.
	flowCodes map[string]approval.BusinessKind
}

// NewRegistry registers the handlers, refusing a descriptor that validate
// rejects — the caller's check of its field catalog and binding — and a flow
// code two kinds declare, since a code names one flow per tenant.
func NewRegistry(handlers []approval.BusinessHandler, validate func(approval.BusinessKindDescriptor) error, builtins ...approval.BusinessHandler) (*Registry, error) {
	byKind := make(map[approval.BusinessKind]approval.BusinessHandler, len(handlers))
	flowCodes := make(map[string]approval.BusinessKind)

	for i, h := range slices.Concat(handlers, builtins) {
		d := h.Describe()
		if len(d.Kind) > 64 || !kindPattern.MatchString(string(d.Kind)) || strings.HasPrefix(string(d.Kind), "approval.") != (i >= len(handlers)) || strings.TrimSpace(d.Label) == "" {
			return nil, fmt.Errorf("%w: %q", ErrInvalidDescriptor, d.Kind)
		}

		if _, ok := byKind[d.Kind]; ok {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateKind, d.Kind)
		}

		if err := validate(d); err != nil {
			return nil, fmt.Errorf("business kind %q: %w", d.Kind, err)
		}

		if d.FlowCode != "" {
			if strings.TrimSpace(d.FlowCode) != d.FlowCode || len(d.FlowCode) > maxFlowCodeLength {
				return nil, fmt.Errorf("%w: %q declares flow code %q", ErrInvalidDescriptor, d.Kind, d.FlowCode)
			}

			if owner, ok := flowCodes[d.FlowCode]; ok {
				return nil, fmt.Errorf("%w: %q is declared by %q and %q", ErrDuplicateFlowCode, d.FlowCode, owner, d.Kind)
			}

			flowCodes[d.FlowCode] = d.Kind
		}

		byKind[d.Kind] = h
	}

	return &Registry{handlers: byKind, ordered: slices.Sorted(maps.Keys(byKind)), flowCodes: flowCodes}, nil
}

// CheckFlowIdentity reports whether a flow coded code may serve kind (nil for
// a form flow): a single-flow kind's flow must carry its declared code, and a
// declared code belongs to its kind alone.
func (r *Registry) CheckFlowIdentity(code string, kind *approval.BusinessKind) error {
	if r == nil {
		return nil
	}

	if kind != nil {
		if declared := r.FlowCode(*kind); declared != "" && declared != code {
			return approval.ErrFlowCodeMismatch(*kind, declared)
		}
	}

	if owner, ok := r.flowCodes[code]; ok && (kind == nil || *kind != owner) {
		return approval.ErrFlowCodeReserved(code, owner)
	}

	return nil
}

// FlowCode returns the code a single-flow kind's flows take, or "" when the
// kind lets its designer choose one.
func (r *Registry) FlowCode(kind approval.BusinessKind) string {
	h, ok := r.Lookup(kind)
	if !ok {
		return ""
	}

	return h.Describe().FlowCode
}

func (r *Registry) Lookup(kind approval.BusinessKind) (approval.BusinessHandler, bool) {
	if r == nil {
		return nil, false
	}

	h, ok := r.handlers[kind]

	return h, ok
}

func (r *Registry) Voider(kind approval.BusinessKind) (approval.BusinessVoider, bool) {
	h, _ := r.Lookup(kind)
	v, ok := h.(approval.BusinessVoider)

	return v, ok
}

func (r *Registry) Require(kind approval.BusinessKind) (approval.BusinessHandler, error) {
	if h, ok := r.Lookup(kind); ok {
		return h, nil
	}

	return nil, fmt.Errorf("%w: %s", approval.ErrBusinessKindNotRegistered, kind)
}

func (r *Registry) Descriptors() []approval.BusinessKindDescriptor {
	ds := make([]approval.BusinessKindDescriptor, 0, len(r.ordered))
	for _, kind := range r.ordered {
		d := r.handlers[kind].Describe()
		if d.FormFields == nil {
			d.FormFields = []approval.FormFieldDefinition{}
		}

		ds = append(ds, d)
	}

	return ds
}

// CanViewProgress asks the kind behind the instance whether someone outside its
// approval may follow it. An instance started before its flow had a kind is
// answered for by the kind the flow has since taken. One no registered kind
// speaks for — a form flow, or a kind whose module is not assembled — stays
// with its participants.
func (r *Registry) CanViewProgress(ctx context.Context, db orm.DB, flow *approval.Flow, pc *approval.ProgressContext) (bool, error) {
	if pc.Instance.BusinessRef == nil {
		return false, nil
	}

	kind := cmp.Or(pc.Instance.BusinessKind, flow.BusinessKind)
	if kind == nil {
		return false, nil
	}

	h, _ := r.Lookup(*kind)

	authorizer, ok := h.(approval.ProgressAuthorizer)
	if !ok {
		return false, nil
	}

	return authorizer.CanViewProgress(ctx, db, pc)
}

func (r *Registry) View(ctx context.Context, db orm.DB, vc *approval.ViewContext) (any, error) {
	if vc.Instance.BusinessKind == nil {
		return nil, nil
	}

	h, err := r.Require(*vc.Instance.BusinessKind)
	if err != nil {
		return nil, err
	}

	return h.View(ctx, db, vc)
}
