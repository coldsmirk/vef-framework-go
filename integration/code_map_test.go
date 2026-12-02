package integration

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// validCodeMap builds a well-formed map the invalid cases mutate.
func validCodeMap() *CodeMap {
	return &CodeMap{
		SystemID: "sys-1",
		CodeSet:  "gender",
		Name:     "Gender",
		Entries: []CodeMapEntry{
			{Canonical: "1", External: "M", ExternalAliases: []any{"Male", "m"}},
			{Canonical: "2", External: "F"},
			{Canonical: "0", External: "U", CanonicalAliases: []any{"9"}},
		},
	}
}

func TestValidateCodeMap(t *testing.T) {
	t.Run("NilCodeMapRejected", func(t *testing.T) {
		err := ValidateCodeMap(nil)
		require.ErrorIs(t, err, ErrInvalidCodeMap(""), "a nil code map should fail with ErrInvalidCodeMap")
	})

	tests := []struct {
		name    string
		mutate  func(m *CodeMap)
		wantErr bool
	}{
		{name: "Valid", mutate: func(*CodeMap) {}},
		{name: "EmptyEntriesAllowed", mutate: func(m *CodeMap) { m.Entries = nil }},
		{name: "DottedAndDashedCodeSet", mutate: func(m *CodeMap) { m.CodeSet = "his.gender-x_1" }},
		{
			name: "FallbackPolicyWithBothValues",
			mutate: func(m *CodeMap) {
				m.OnUnmapped = UnmappedPolicyFallback
				m.FallbackCanonical = "0"
				m.FallbackExternal = "U"
			},
		},
		{name: "EmptyCodeSetRejected", mutate: func(m *CodeMap) { m.CodeSet = "" }, wantErr: true},
		{name: "EdgeDashCodeSetRejected", mutate: func(m *CodeMap) { m.CodeSet = "gender-" }, wantErr: true},
		{name: "WhitespaceCodeSetRejected", mutate: func(m *CodeMap) { m.CodeSet = "gen der" }, wantErr: true},
		{
			name:    "OverlongCodeSetRejected",
			mutate:  func(m *CodeMap) { m.CodeSet = strings.Repeat("a", 129) },
			wantErr: true,
		},
		{name: "UnknownPolicyRejected", mutate: func(m *CodeMap) { m.OnUnmapped = "ignore" }, wantErr: true},
		{
			name: "FallbackPolicyMissingValueRejected",
			mutate: func(m *CodeMap) {
				m.OnUnmapped = UnmappedPolicyFallback
				m.FallbackCanonical = "0"
			},
			wantErr: true,
		},
		{
			name: "FallbackValuesWithoutPolicyRejected",
			mutate: func(m *CodeMap) {
				m.OnUnmapped = UnmappedPolicyReject
				m.FallbackExternal = "U"
			},
			wantErr: true,
		},
		{
			name: "NonScalarFallbackRejected",
			mutate: func(m *CodeMap) {
				m.OnUnmapped = UnmappedPolicyFallback
				m.FallbackCanonical = map[string]any{"v": 1}
				m.FallbackExternal = "U"
			},
			wantErr: true,
		},
		{
			name: "EmptyStringFallbackRejected",
			mutate: func(m *CodeMap) {
				m.OnUnmapped = UnmappedPolicyFallback
				m.FallbackCanonical = ""
				m.FallbackExternal = "U"
			},
			wantErr: true,
		},
		{
			name: "DuplicateCanonicalPrimaryRejected",
			mutate: func(m *CodeMap) {
				m.Entries = append(m.Entries, CodeMapEntry{Canonical: "1", External: "X"})
			},
			wantErr: true,
		},
		{
			name: "DuplicateExternalPrimaryRejected",
			mutate: func(m *CodeMap) {
				m.Entries = append(m.Entries, CodeMapEntry{Canonical: "3", External: "M"})
			},
			wantErr: true,
		},
		{
			name: "CanonicalAliasCollidingWithPrimaryRejected",
			mutate: func(m *CodeMap) {
				m.Entries = append(m.Entries, CodeMapEntry{
					Canonical: "3", External: "X", CanonicalAliases: []any{"1"},
				})
			},
			wantErr: true,
		},
		{
			name: "ExternalAliasCollidingWithAliasRejected",
			mutate: func(m *CodeMap) {
				m.Entries = append(m.Entries, CodeMapEntry{
					Canonical: "3", External: "X", ExternalAliases: []any{"Male"},
				})
			},
			wantErr: true,
		},
		{
			name: "CrossTypeCollisionRejected",
			mutate: func(m *CodeMap) {
				m.Entries = append(m.Entries, CodeMapEntry{Canonical: float64(1), External: "X"})
			},
			wantErr: true,
		},
		{
			name: "NilCanonicalRejected",
			mutate: func(m *CodeMap) {
				m.Entries = append(m.Entries, CodeMapEntry{External: "X"})
			},
			wantErr: true,
		},
		{
			name: "EmptyExternalRejected",
			mutate: func(m *CodeMap) {
				m.Entries = append(m.Entries, CodeMapEntry{Canonical: "3", External: ""})
			},
			wantErr: true,
		},
		{
			name: "NonScalarAliasRejected",
			mutate: func(m *CodeMap) {
				m.Entries = append(m.Entries, CodeMapEntry{
					Canonical: "3", External: "X", ExternalAliases: []any{[]any{"nested"}},
				})
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := validCodeMap()
			tt.mutate(m)

			err := ValidateCodeMap(m)
			if tt.wantErr {
				require.ErrorIs(t, err, ErrInvalidCodeMap(""), "validation should reject with the invalid-code-map error")

				return
			}

			require.NoError(t, err, "validation should accept the map")
		})
	}
}
