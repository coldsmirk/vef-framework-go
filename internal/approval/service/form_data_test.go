package service

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/coldsmirk/vef-framework-go/approval"
)

func TestNormalizeFormData(t *testing.T) {
	fields := []approval.FormFieldDefinition{
		{Key: "reason", Kind: approval.FieldInput},
		{Key: "urgent", Kind: approval.FieldBoolean},
		{
			Key: "checks", Kind: approval.FieldTable,
			Columns: []approval.FormFieldDefinition{
				{Key: "item", Kind: approval.FieldInput},
				{Key: "verified", Kind: approval.FieldBoolean},
			},
		},
	}

	t.Run("AbsentAndNullBecomeFalse", func(t *testing.T) {
		data := NormalizeFormData(fields, map[string]any{
			"checks": []any{
				map[string]any{"item": "a"},
				map[string]any{"item": "b", "verified": nil},
				map[string]any{"item": "c", "verified": true},
			},
		})

		assert.Equal(t, false, data["urgent"], "An absent boolean field should be stored as false")
		assert.Equal(t, []any{
			map[string]any{"item": "a", "verified": false},
			map[string]any{"item": "b", "verified": false},
			map[string]any{"item": "c", "verified": true},
		}, data["checks"], "Absent and null boolean cells should become false, answered ones stay")
		assert.NotContains(t, data, "reason", "Other kinds must keep their absence")
	})

	t.Run("AnswersAreKept", func(t *testing.T) {
		data := NormalizeFormData(fields, map[string]any{"urgent": true})

		assert.Equal(t, true, data["urgent"], "An answered boolean must not be overwritten")
	})

	t.Run("NilDataIsAllocatedForABoolean", func(t *testing.T) {
		data := NormalizeFormData(fields, nil)

		assert.Equal(t, map[string]any{"urgent": false}, data, "Nil form data should be allocated to hold the boolean answer")
	})

	t.Run("NilDataWithoutBooleansStaysNil", func(t *testing.T) {
		data := NormalizeFormData([]approval.FormFieldDefinition{{Key: "reason", Kind: approval.FieldInput}}, nil)

		assert.Nil(t, data, "Form data without boolean fields should not be allocated")
	})

	t.Run("MalformedTableLeftForValidation", func(t *testing.T) {
		data := NormalizeFormData(fields, map[string]any{"urgent": false, "checks": "bad"})

		assert.Equal(t, "bad", data["checks"], "A malformed table value should be left for validation to reject")
	})
}
