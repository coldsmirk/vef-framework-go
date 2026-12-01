package approval_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/formapi"
)

func TestFieldOptionSourceRoundTripWithMeta(t *testing.T) {
	source := approval.FieldOptionSource{
		Kind: approval.OptionSourceRemote,
		Request: &formapi.Request{
			Resource: "org/ward",
			Action:   "find_options",
			Version:  "v1",
			Meta: map[string]formapi.DynamicValue{
				"deptId": {Kind: formapi.DynamicValueReference, Path: "$form.deptId"},
			},
		},
		Mapping: &formapi.OptionMapping{
			LabelKey: "name",
			ValueKey: "code",
		},
	}

	encoded, err := json.Marshal(source)
	require.NoError(t, err, "FieldOptionSource with formapi.Request must marshal")

	var decoded approval.FieldOptionSource
	require.NoError(t, json.Unmarshal(encoded, &decoded), "FieldOptionSource with formapi.Request must unmarshal")

	assert.Equal(t, source, decoded, "FieldOptionSource must preserve request meta and mapping across JSON round trips")
	assert.True(t, decoded.Request.HasBoundParams(), "Meta-only reference binding must be reported by HasBoundParams")
}
