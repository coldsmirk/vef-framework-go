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
	t.Run("ValidEntriesPopulateBothTables", func(t *testing.T) {
		builder := NewBuilder(2)
		require.NoError(t, builder.Add(0, "1", "M", []any{"male"}, []any{"Male", "m"}), "first entry should index cleanly")
		require.NoError(t, builder.Add(1, float64(2), "F", nil, nil), "second entry should index cleanly")

		external, canonical := builder.Tables()
		assert.Equal(t, "M", external["1"], "canonical primary should map to external primary")
		assert.Equal(t, "M", external["male"], "canonical alias should map to external primary")
		assert.Equal(t, "F", external["2"], "numeric canonical should normalize to string key")
		assert.Equal(t, "1", canonical["M"], "external primary should map to canonical primary")
		assert.Equal(t, "1", canonical["Male"], "external alias should map to canonical primary")
		assert.Equal(t, float64(2), canonical["F"], "external primary should preserve numeric canonical type")
	})

	t.Run("DuplicateCanonicalRejected", func(t *testing.T) {
		builder := NewBuilder(2)
		require.NoError(t, builder.Add(0, "1", "M", nil, nil), "first entry should index cleanly")

		err := builder.Add(1, int64(1), "X", nil, nil)
		require.ErrorIs(t, err, ErrDuplicateValue, "cross-type canonical collision should be rejected")
		assert.Contains(t, err.Error(), "entry 2 canonical side", "error should report the colliding entry and side")
	})

	t.Run("DuplicateExternalAliasRejected", func(t *testing.T) {
		builder := NewBuilder(2)
		require.NoError(t, builder.Add(0, "1", "M", nil, []any{"Male"}), "first entry should index cleanly")

		err := builder.Add(1, "2", "F", nil, []any{"Male"})
		require.ErrorIs(t, err, ErrDuplicateValue, "colliding external alias should be rejected")
		assert.Contains(t, err.Error(), "entry 2 external side", "error should report the colliding entry and side")
	})
}
