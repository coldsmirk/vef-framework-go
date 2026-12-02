package codemap

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCodeEnum and TestCodeName stand in for a host's own named code types,
// which a CodeMapLoader may put into the entries it builds.
type (
	TestCodeEnum int
	TestCodeName string
)

func TestNormalize(t *testing.T) {
	tests := []struct {
		name    string
		value   any
		want    string
		wantErr error
	}{
		{name: "String", value: "M", want: "M"},
		{name: "EmptyStringRejected", value: "", wantErr: ErrEmptyValue},
		{name: "BoolTrue", value: true, want: "true"},
		{name: "BoolFalse", value: false, want: "false"},
		{name: "IntegralFloat", value: float64(1), want: "1"},
		{name: "FractionalFloat", value: 1.5, want: "1.5"},
		{name: "Int64", value: int64(7), want: "7"},
		{name: "Int", value: 7, want: "7"},
		{name: "NegativeInt32", value: int32(-3), want: "-3"},
		{name: "Uint16", value: uint16(9), want: "9"},
		{name: "Float32", value: float32(1.5), want: "1.5"},
		{name: "NamedIntKind", value: TestCodeEnum(2), want: "2"},
		{name: "NamedStringKind", value: TestCodeName("F"), want: "F"},
		{name: "EmptyNamedStringRejected", value: TestCodeName(""), wantErr: ErrEmptyValue},
		{name: "NilRejected", value: nil, wantErr: ErrNonScalarValue},
		{name: "PointerRejected", value: new(int), wantErr: ErrNonScalarValue},
		{name: "ObjectRejected", value: map[string]any{"a": 1}, wantErr: ErrNonScalarValue},
		{name: "ArrayRejected", value: []any{"a"}, wantErr: ErrNonScalarValue},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Normalize(tt.value)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr, "normalization should reject the value with the expected sentinel")

				return
			}

			require.NoError(t, err, "normalization should accept the value")
			assert.Equal(t, tt.want, got, "normalized form should match")
		})
	}
}

func TestBuilder(t *testing.T) {
	t.Run("ToExternalIndexesCanonicalAndAllowsManyToOne", func(t *testing.T) {
		builder, err := NewBuilder(Spec{
			Direction:         DirectionToExternal,
			OnUnmapped:        PolicyFallback,
			FallbackExternal:  "ORG999",
			FallbackCanonical: map[string]any{"ignored": true},
			Capacity:          3,
		})
		require.NoError(t, err, "valid to_external spec should build")

		require.NoError(t, builder.Add(0, "org-1", "ORG002", []any{"primary-org"}, []any{[]any{"ignored-alias"}}), "first entry should index cleanly")
		require.NoError(t, builder.Add(1, float64(2), "ORG002", nil, nil), "duplicate emitted external primary should be allowed")

		policy, fallback, lookup := builder.Result()
		assert.Equal(t, PolicyFallback, policy, "explicit fallback policy should be preserved")
		assert.Equal(t, "ORG999", fallback, "to_external should select the external fallback")
		assert.Equal(t, "ORG002", lookup["org-1"], "canonical primary should map to external primary")
		assert.Equal(t, "ORG002", lookup["primary-org"], "canonical alias should map to external primary")
		assert.Equal(t, "ORG002", lookup["2"], "numeric canonical should normalize to string key")
	})

	t.Run("ToCanonicalIndexesExternalAndAllowsManyToOne", func(t *testing.T) {
		builder, err := NewBuilder(Spec{
			Direction:         DirectionToCanonical,
			OnUnmapped:        "",
			FallbackCanonical: nil,
			FallbackExternal:  "ignored",
			Capacity:          4,
		})
		require.NoError(t, err, "valid to_canonical spec should build")

		require.NoError(t, builder.Add(0, "M", "1", []any{map[string]any{"ignored": 1}}, []any{"Male"}), "first entry should index cleanly")
		require.NoError(t, builder.Add(1, "U", "3", nil, nil), "second entry should index cleanly")
		require.NoError(t, builder.Add(2, "U", float64(9), nil, nil), "duplicate emitted canonical primary should be allowed")

		policy, fallback, lookup := builder.Result()
		assert.Equal(t, PolicyReject, policy, "empty policy should resolve to reject")
		assert.Nil(t, fallback, "reject policy should carry no fallback")
		assert.Equal(t, "M", lookup["1"], "external primary should map to canonical primary")
		assert.Equal(t, "M", lookup["Male"], "external alias should map to canonical primary")
		assert.Equal(t, "U", lookup["3"], "third entry should map to U")
		assert.Equal(t, "U", lookup["9"], "numeric external should normalize and map to U")
	})

	t.Run("DuplicateMatchedKeyRejected", func(t *testing.T) {
		builder, err := NewBuilder(Spec{Direction: DirectionToExternal, Capacity: 2})
		require.NoError(t, err, "builder construction should succeed")
		require.NoError(t, builder.Add(0, "1", "M", nil, nil), "first entry should index cleanly")

		err = builder.Add(1, int64(1), "X", nil, nil)
		require.ErrorIs(t, err, ErrDuplicateValue, "cross-type canonical collision should be rejected")
		assert.Contains(t, err.Error(), "entry 2 canonical side", "error should report the colliding entry and side")
	})

	t.Run("DuplicateExternalAliasRejectedForToCanonical", func(t *testing.T) {
		builder, err := NewBuilder(Spec{Direction: DirectionToCanonical, Capacity: 2})
		require.NoError(t, err, "builder construction should succeed")
		require.NoError(t, builder.Add(0, "1", "M", nil, []any{"Male"}), "first entry should index cleanly")

		err = builder.Add(1, "2", "F", nil, []any{"Male"})
		require.ErrorIs(t, err, ErrDuplicateValue, "colliding external alias should be rejected")
		assert.Contains(t, err.Error(), "entry 2 external side", "error should report the colliding entry and side")
	})

	t.Run("InvalidEmittedPrimaryRejected", func(t *testing.T) {
		builder, err := NewBuilder(Spec{Direction: DirectionToExternal, Capacity: 1})
		require.NoError(t, err, "builder construction should succeed")

		err = builder.Add(0, "1", "", nil, nil)
		require.ErrorIs(t, err, ErrEmptyValue, "empty emitted primary should be rejected")
		assert.Contains(t, err.Error(), "entry 1 external side", "error should name the emitted side")
	})

	t.Run("SpecValidationErrors", func(t *testing.T) {
		_, err := NewBuilder(Spec{Direction: "both"})
		require.ErrorIs(t, err, ErrInvalidDirection, "unknown direction should fail with ErrInvalidDirection")

		_, err = NewBuilder(Spec{Direction: DirectionToExternal, OnUnmapped: "ignore"})
		require.ErrorIs(t, err, ErrInvalidPolicy, "unknown policy should fail with ErrInvalidPolicy")

		_, err = NewBuilder(Spec{
			Direction:         DirectionToExternal,
			OnUnmapped:        PolicyFallback,
			FallbackCanonical: "U",
		})
		require.ErrorIs(t, err, ErrFallbackRequired, "fallback policy without the direction's fallback should fail")

		_, err = NewBuilder(Spec{
			Direction:        DirectionToExternal,
			OnUnmapped:       PolicyFallback,
			FallbackExternal: "",
		})
		require.ErrorIs(t, err, ErrEmptyValue, "empty fallback value should fail")

		_, err = NewBuilder(Spec{
			Direction:         DirectionToCanonical,
			OnUnmapped:        PolicyReject,
			FallbackCanonical: "U",
		})
		require.ErrorIs(t, err, ErrFallbackUnexpected, "fallback value under reject policy should fail")
	})
}
