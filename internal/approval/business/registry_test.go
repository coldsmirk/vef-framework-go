package business_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/internal/approval/business"
	"github.com/coldsmirk/vef-framework-go/internal/approval/service"
)

type DescribedHandler struct {
	approval.BusinessHandler

	d approval.BusinessKindDescriptor
}

func (h *DescribedHandler) Describe() approval.BusinessKindDescriptor { return h.d }
func TestRegistry(t *testing.T) {
	validateFields := service.NewFlowDefinitionService().ValidateFormFields
	validate := func(d approval.BusinessKindDescriptor) error { return validateFields(d.FormFields) }
	h := func(k approval.BusinessKind) *DescribedHandler {
		return &DescribedHandler{d: approval.BusinessKindDescriptor{Kind: k, Label: "Label"}}
	}
	t.Run("RejectsInvalidRegistrations", func(t *testing.T) {
		for _, k := range []approval.BusinessKind{"A", "a..b", "approval.reserved", approval.BusinessKind(strings.Repeat("a", 65))} {
			_, err := business.NewRegistry([]approval.BusinessHandler{h(k)}, validate)
			require.ErrorContains(t, err, string(k), "Error should identify the invalid kind")
		}

		a := h("site.booking")
		_, err := business.NewRegistry([]approval.BusinessHandler{a, a}, validate)
		require.ErrorIs(t, err, business.ErrDuplicateKind, "Kinds must be unique")

		a.d.Label = " "
		_, err = business.NewRegistry([]approval.BusinessHandler{a}, validate)
		require.ErrorIs(t, err, business.ErrInvalidDescriptor, "A kind needs a label")

		a.d.Label = "Label"
		a.d.FormFields = []approval.FormFieldDefinition{{Key: "field"}}
		_, err = business.NewRegistry([]approval.BusinessHandler{a}, validate)
		require.ErrorContains(t, err, "site.booking", "Catalog errors identify their handler")
	})
	t.Run("RejectsInvalidFlowCodes", func(t *testing.T) {
		for _, code := range []string{" padded", "padded ", strings.Repeat("c", 65)} {
			a := h("x.a")
			a.d.FlowCode = code
			_, err := business.NewRegistry([]approval.BusinessHandler{a}, validate)
			require.ErrorIs(t, err, business.ErrInvalidDescriptor, "A declared flow code must be a trimmed code that fits apv_flow.code: %q", code)
		}

		a, b := h("x.a"), h("x.b")
		a.d.FlowCode, b.d.FlowCode = "shared_code", "shared_code"
		_, err := business.NewRegistry([]approval.BusinessHandler{a, b}, validate)
		require.ErrorIs(t, err, business.ErrDuplicateFlowCode, "A code names one flow per tenant, so two kinds cannot declare it")
		require.ErrorContains(t, err, "x.a", "Error should name the first kind")
		require.ErrorContains(t, err, "x.b", "Error should name the second kind")
	})
	t.Run("PassesWholeDescriptorToValidator", func(t *testing.T) {
		a := h("x.a")
		a.d.Binding = &approval.BusinessBindingConfig{TableName: "orders"}

		var seen approval.BusinessKindDescriptor

		_, err := business.NewRegistry([]approval.BusinessHandler{a}, func(d approval.BusinessKindDescriptor) error {
			seen = d

			return approval.ErrBindingIncomplete
		})
		require.ErrorIs(t, err, approval.ErrBindingIncomplete, "A descriptor the validator rejects must not register")
		require.Same(t, a.d.Binding, seen.Binding, "Validator should receive the declared binding")
	})
	t.Run("ChecksFlowIdentity", func(t *testing.T) {
		single, multi := h("x.single"), h("x.multi")
		single.d.FlowCode = "single_code"
		r, err := business.NewRegistry([]approval.BusinessHandler{single, multi}, validate)
		require.NoError(t, err, "Valid handlers should register")

		singleKind, multiKind := new(single.d.Kind), new(multi.d.Kind)
		require.Equal(t, "single_code", r.FlowCode(single.d.Kind), "A single-flow kind reports its code")
		require.Empty(t, r.FlowCode(multi.d.Kind), "A multi-flow kind declares no code")
		require.Empty(t, r.FlowCode("x.unknown"), "An unregistered kind declares no code")

		require.NoError(t, r.CheckFlowIdentity("single_code", singleKind), "A single-flow kind's flow carries its code")
		require.NoError(t, r.CheckFlowIdentity("any_code", multiKind), "A multi-flow kind's flow takes any free code")
		require.NoError(t, r.CheckFlowIdentity("form_code", nil), "A form flow takes any free code")
		require.NoError(t, r.CheckFlowIdentity("any_code", new(approval.BusinessKind("x.unknown"))), "An unregistered kind constrains no code")

		err = r.CheckFlowIdentity("other_code", singleKind)
		require.ErrorIs(t, err, approval.ErrFlowCodeMismatch(single.d.Kind, "single_code"), "A single-flow kind's flow must carry its code")
		require.ErrorContains(t, err, "single_code", "Error should name the required code")

		for name, kind := range map[string]*approval.BusinessKind{"FormFlow": nil, "OtherKind": multiKind} {
			err = r.CheckFlowIdentity("single_code", kind)
			require.ErrorIs(t, err, approval.ErrFlowCodeReserved("single_code", single.d.Kind), "%s: a declared code belongs to its kind alone", name)
			require.ErrorContains(t, err, "x.single", "%s: error should name the owning kind", name)
		}
	})
	t.Run("OrdersKindsAndRefreshesLabels", func(t *testing.T) {
		a, b := h("x.a"), h("x.b")
		r, err := business.NewRegistry([]approval.BusinessHandler{b, a}, validate)
		require.NoError(t, err, "Valid handlers should register")

		a.d.Label = "Localized"
		ds := r.Descriptors()
		require.Equal(t, a.d.Kind, ds[0].Kind, "Catalog sorts by kind")
		require.Equal(t, "Localized", ds[0].Label, "Each read resolves the current label")
		require.Equal(t, b.d.Kind, ds[1].Kind, "Second entry follows first")
	})
}
