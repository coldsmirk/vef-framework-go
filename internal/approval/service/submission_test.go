package service

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/coldsmirk/vef-framework-go/approval"
)

func TestMergeSubmission(t *testing.T) {
	fields := []approval.FormFieldDefinition{
		{Key: "reason"},
		{Key: "currency", DefaultValue: "CNY"},
		{Key: "amount"},
	}
	permissions := map[string]approval.Permission{
		"reason":   approval.PermissionEditable,
		"currency": approval.PermissionVisible,
		"amount":   approval.PermissionHidden,
	}

	t.Run("StartTakesWritableFieldsAndDeclaredDefaults", func(t *testing.T) {
		got := MergeSubmission(fields, permissions, nil, map[string]any{"reason": "a", "currency": "USD", "amount": 1})
		assert.Equal(t, map[string]any{"reason": "a", "currency": "CNY"}, got,
			"a field kept from the applicant should hold its declared default or nothing")
	})

	t.Run("ResubmissionKeepsHeldValues", func(t *testing.T) {
		held := map[string]any{"reason": "a", "currency": "EUR", "amount": 5}
		got := MergeSubmission(fields, permissions, held, map[string]any{"reason": "b", "currency": "USD", "amount": 1})
		assert.Equal(t, map[string]any{"reason": "b", "currency": "EUR", "amount": 5}, got, "only the writable field should change")
		assert.Equal(t, "a", held["reason"], "the held data should not be written through")
	})

	t.Run("WritableFieldTakesNoDefault", func(t *testing.T) {
		got := MergeSubmission(fields, map[string]approval.Permission{"currency": approval.PermissionEditable}, nil, nil)
		assert.Empty(t, got, "an applicant who may fill a field in decides whether it holds a value")
	})

	t.Run("UnknownKeyPassesThrough", func(t *testing.T) {
		got := MergeSubmission(fields, permissions, nil, map[string]any{"ghost": 1})
		assert.Contains(t, got, "ghost", "an undeclared key should reach validation, which refuses it")
	})
}
