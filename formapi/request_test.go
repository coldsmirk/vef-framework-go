package formapi_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/formapi"
)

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

func TestRequestJSONRoundTrip(t *testing.T) {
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
