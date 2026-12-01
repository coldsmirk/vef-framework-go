package formapi_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/formapi"
)

func TestDynamicValueKindIsValid(t *testing.T) {
	tests := []struct {
		name     string
		kind     formapi.DynamicValueKind
		expected bool
	}{
		{"Literal", formapi.DynamicValueLiteral, true},
		{"Reference", formapi.DynamicValueReference, true},
		{"Expression", formapi.DynamicValueExpression, true},
		{"Empty", formapi.DynamicValueKind(""), false},
		{"Unknown", formapi.DynamicValueKind("script"), false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, tc.kind.IsValid(), "IsValid must reflect defined DynamicValueKind constants")
		})
	}
}

func TestDynamicValueIsBound(t *testing.T) {
	tests := []struct {
		name     string
		value    formapi.DynamicValue
		expected bool
	}{
		{"Literal", formapi.DynamicValue{Kind: formapi.DynamicValueLiteral, Value: "x"}, false},
		{"Reference", formapi.DynamicValue{Kind: formapi.DynamicValueReference, Path: "$form.deptId"}, true},
		{"Expression", formapi.DynamicValue{Kind: formapi.DynamicValueExpression, Source: "$form.x + 1"}, true},
		{"EmptyKind", formapi.DynamicValue{}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, tc.value.IsBound(), "IsBound must be true only for reference and expression values")
		})
	}
}

func TestDynamicValueJSONRoundTrip(t *testing.T) {
	t.Run("PreservesFalsyLiterals", func(t *testing.T) {
		falsy := []any{false, float64(0), ""}

		for _, value := range falsy {
			values := map[string]formapi.DynamicValue{
				"p": {Kind: formapi.DynamicValueLiteral, Value: value},
			}

			encoded, err := json.Marshal(values)
			require.NoError(t, err, "literal DynamicValue must marshal")

			var decoded map[string]formapi.DynamicValue
			require.NoError(t, json.Unmarshal(encoded, &decoded), "literal DynamicValue must unmarshal")

			assert.Equal(t, value, decoded["p"].Value, "falsy literal %#v must survive JSON round trip", value)
		}
	})

	t.Run("RoundTripsReferenceAndExpression", func(t *testing.T) {
		ref := formapi.DynamicValue{Kind: formapi.DynamicValueReference, Path: "$applicant.departmentId"}
		expr := formapi.DynamicValue{Kind: formapi.DynamicValueExpression, Source: "$form.deptId"}

		for _, original := range []formapi.DynamicValue{ref, expr} {
			encoded, err := json.Marshal(original)
			require.NoError(t, err, "DynamicValue must marshal")

			var decoded formapi.DynamicValue
			require.NoError(t, json.Unmarshal(encoded, &decoded), "DynamicValue must unmarshal")
			assert.Equal(t, original, decoded, "DynamicValue must survive JSON round trip")
		}
	})
}
