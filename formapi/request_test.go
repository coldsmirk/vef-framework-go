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

func TestRequestHasBoundParams(t *testing.T) {
	literal := func(value any) formapi.DynamicValue {
		return formapi.DynamicValue{Kind: formapi.DynamicValueLiteral, Value: value}
	}

	tests := []struct {
		name     string
		request  *formapi.Request
		expected bool
	}{
		{
			name:     "NilRequest",
			request:  nil,
			expected: false,
		},
		{
			name:     "NoParamsOrMeta",
			request:  &formapi.Request{Resource: "city", Action: "list"},
			expected: false,
		},
		{
			name: "OnlyLiteralsInParamsAndMeta",
			request: &formapi.Request{
				Resource: "city",
				Action:   "find_options",
				Params:   map[string]formapi.DynamicValue{"level": literal(2)},
				Meta:     map[string]formapi.DynamicValue{"enabled": literal(true), "page": literal(1)},
			},
			expected: false,
		},
		{
			name: "ExpressionInParams",
			request: &formapi.Request{
				Resource: "ward",
				Action:   "list",
				Params: map[string]formapi.DynamicValue{
					"active": literal(true),
					"deptId": {Kind: formapi.DynamicValueExpression, Source: "formData.dept"},
				},
			},
			expected: true,
		},
		{
			name: "ReferenceInParams",
			request: &formapi.Request{
				Resource: "ward",
				Action:   "list",
				Params: map[string]formapi.DynamicValue{
					"active": literal(true),
					"deptId": {Kind: formapi.DynamicValueReference, Path: "$applicant.departmentId"},
				},
			},
			expected: true,
		},
		{
			name: "ReferenceOnlyInMeta",
			request: &formapi.Request{
				Resource: "org/ward",
				Action:   "find_options",
				Meta: map[string]formapi.DynamicValue{
					"deptId": {Kind: formapi.DynamicValueReference, Path: "$form.deptId"},
				},
			},
			expected: true,
		},
		{
			name: "ExpressionOnlyInMeta",
			request: &formapi.Request{
				Resource: "org/ward",
				Action:   "find_options",
				Params:   map[string]formapi.DynamicValue{"mode": literal("flat")},
				Meta: map[string]formapi.DynamicValue{
					"keyword": {Kind: formapi.DynamicValueExpression, Source: "$form.query"},
				},
			},
			expected: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, tc.request.HasBoundParams(),
				"HasBoundParams must inspect both Params and Meta for bound values")
		})
	}
}

func TestDynamicValueAndRequestRoundTrip(t *testing.T) {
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

	t.Run("MarshalsParamsAndMetaIndependently", func(t *testing.T) {
		req := formapi.Request{
			Resource: "org/employee",
			Action:   "find_options",
			Version:  "v1",
			Params: map[string]formapi.DynamicValue{
				"scope": {Kind: formapi.DynamicValueLiteral, Value: "active"},
			},
			Meta: map[string]formapi.DynamicValue{
				"deptId":      {Kind: formapi.DynamicValueReference, Path: "$form.deptId"},
				"labelColumn": {Kind: formapi.DynamicValueLiteral, Value: "name"},
			},
		}

		encoded, err := json.Marshal(req)
		require.NoError(t, err, "Request with params and meta must marshal")

		var decoded formapi.Request
		require.NoError(t, json.Unmarshal(encoded, &decoded), "Request with params and meta must unmarshal")

		assert.Equal(t, req, decoded, "Request must round-trip params and meta losslessly")
		assert.True(t, decoded.HasBoundParams(), "Decoded request with bound meta must report bound params")
	})

	t.Run("OmitsEmptyParamsAndMeta", func(t *testing.T) {
		raw, err := json.Marshal(formapi.Request{Resource: "city", Action: "list"})
		require.NoError(t, err, "minimal Request must marshal")
		assert.JSONEq(t, `{"resource":"city","action":"list"}`, string(raw), "empty params and meta must be omitted")
	})
}

func TestOptionMappingNormalize(t *testing.T) {
	t.Run("NilReturnsNil", func(t *testing.T) {
		var m *formapi.OptionMapping
		assert.Nil(t, m.Normalize(), "nil OptionMapping must normalize to nil")
	})

	t.Run("AllWhitespaceReturnsNil", func(t *testing.T) {
		m := &formapi.OptionMapping{
			LabelKey:    "  ",
			ValueKey:    "\t",
			ChildrenKey: "",
		}
		assert.Nil(t, m.Normalize(), "whitespace-only OptionMapping must normalize to nil")
	})

	t.Run("TrimsPopulatedKeys", func(t *testing.T) {
		m := &formapi.OptionMapping{
			LabelKey:       " name ",
			ValueKey:       " id ",
			DisabledKey:    "  frozen",
			DescriptionKey: "remark  ",
			ChildrenKey:    " items ",
			ParentKey:      " pid ",
		}
		assert.Equal(t, &formapi.OptionMapping{
			LabelKey:       "name",
			ValueKey:       "id",
			DisabledKey:    "frozen",
			DescriptionKey: "remark",
			ChildrenKey:    "items",
			ParentKey:      "pid",
		}, m.Normalize(), "Normalize must trim surrounding whitespace on every key")
	})
}
