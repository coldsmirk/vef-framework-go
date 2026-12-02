package integration

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/internal/integration/codemap"
)

// validCodeMap builds a well-formed bidirectional map the test cases mutate.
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

// validateBidirectional mirrors the framework's itg_code_map save path, which
// validates one row for both directions.
func validateBidirectional(m *CodeMap) error {
	for _, direction := range []CodeMapDirection{CodeMapToExternal, CodeMapToCanonical} {
		if err := ValidateCodeMap(m, direction); err != nil {
			return err
		}
	}

	return nil
}

func TestCodeMapDirectionIsValid(t *testing.T) {
	assert.True(t, CodeMapToExternal.IsValid(), "to_external should be valid")
	assert.True(t, CodeMapToCanonical.IsValid(), "to_canonical should be valid")
	assert.False(t, CodeMapDirection("").IsValid(), "empty direction should be invalid")
	assert.False(t, CodeMapDirection("toExternal").IsValid(), "JS spelling should not be a Go CodeMapDirection")
	assert.False(t, CodeMapDirection("both").IsValid(), "unknown direction should be invalid")
}

// TestCodeMapVocabularyMatchesEngine pins the copy of the direction and policy
// vocabulary the internal codemap engine keeps to break the import cycle: a
// value added or renamed here without the engine would pass the public IsValid
// checks yet fail every validation and lookup as unknown.
func TestCodeMapVocabularyMatchesEngine(t *testing.T) {
	assert.Equal(t, codemap.DirectionToExternal, string(CodeMapToExternal), "the engine should spell to_external like the public direction")
	assert.Equal(t, codemap.DirectionToCanonical, string(CodeMapToCanonical), "the engine should spell to_canonical like the public direction")
	assert.Equal(t, codemap.PolicyReject, string(UnmappedPolicyReject), "the engine should spell reject like the public policy")
	assert.Equal(t, codemap.PolicyPassthrough, string(UnmappedPolicyPassthrough), "the engine should spell passthrough like the public policy")
	assert.Equal(t, codemap.PolicyFallback, string(UnmappedPolicyFallback), "the engine should spell fallback like the public policy")
}

func TestValidateCodeMap(t *testing.T) {
	t.Run("NilCodeMapRejected", func(t *testing.T) {
		for _, direction := range []CodeMapDirection{CodeMapToExternal, CodeMapToCanonical} {
			err := ValidateCodeMap(nil, direction)
			require.ErrorIs(t, err, ErrInvalidCodeMap(""), "a nil code map should fail with ErrInvalidCodeMap for %s", direction)
		}
	})

	t.Run("UnknownDirectionRejected", func(t *testing.T) {
		for _, direction := range []CodeMapDirection{"", "toExternal", "toCanonical", "both"} {
			err := ValidateCodeMap(validCodeMap(), direction)
			require.ErrorIs(t, err, ErrInvalidCodeMap(""), "unknown direction %q should fail with ErrInvalidCodeMap", direction)
		}
	})

	t.Run("BidirectionalUnionEquivalence", func(t *testing.T) {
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

				err := validateBidirectional(m)
				if tt.wantErr {
					require.ErrorIs(t, err, ErrInvalidCodeMap(""), "validating both directions should reject with ErrInvalidCodeMap")

					return
				}

				require.NoError(t, err, "validating both directions should accept the map")
			})
		}
	})

	t.Run("DirectionalAsymmetry", func(t *testing.T) {
		tests := []struct {
			name            string
			codeMap         *CodeMap
			wantToExternal  bool
			wantToCanonical bool
		}{
			{
				name: "CommonGenderSyncManyToOne",
				codeMap: &CodeMap{
					CodeSet: "common.gender",
					Entries: []CodeMapEntry{
						{External: "1", Canonical: "M"},
						{External: "2", Canonical: "F"},
						{External: "3", Canonical: "U"},
						{External: "9", Canonical: "U"},
					},
				},
				wantToExternal:  false,
				wantToCanonical: true,
			},
			{
				name: "SysOrganizationWritebackManyToOne",
				codeMap: &CodeMap{
					CodeSet: "sys.organization",
					Entries: []CodeMapEntry{
						{Canonical: "org-01", External: "ORG002"},
						{Canonical: "org-02", External: "ORG002"},
					},
				},
				wantToExternal:  true,
				wantToCanonical: false,
			},
			{
				name: "EmittedExternalAliasesIgnored",
				codeMap: &CodeMap{
					CodeSet: "gender",
					Entries: []CodeMapEntry{
						{Canonical: "M", External: "1", ExternalAliases: []any{[]any{"nested"}, ""}},
					},
				},
				wantToExternal:  true,
				wantToCanonical: false,
			},
			{
				name: "EmittedCanonicalAliasesIgnored",
				codeMap: &CodeMap{
					CodeSet: "gender",
					Entries: []CodeMapEntry{
						{Canonical: "M", External: "1", CanonicalAliases: []any{map[string]any{"bad": 1}}},
					},
				},
				wantToExternal:  false,
				wantToCanonical: true,
			},
			{
				name: "FallbackExternalOnlyValidForToExternal",
				codeMap: &CodeMap{
					CodeSet:           "gender",
					OnUnmapped:        UnmappedPolicyFallback,
					FallbackExternal:  "3",
					FallbackCanonical: map[string]any{"ignored": true},
				},
				wantToExternal:  true,
				wantToCanonical: false,
			},
			{
				name: "FallbackCanonicalOnlyValidForToCanonical",
				codeMap: &CodeMap{
					CodeSet:           "gender",
					OnUnmapped:        UnmappedPolicyFallback,
					FallbackCanonical: "U",
					FallbackExternal:  "",
				},
				wantToExternal:  false,
				wantToCanonical: true,
			},
			{
				name: "OtherSideFallbackIgnoredUnderReject",
				codeMap: &CodeMap{
					CodeSet:           "gender",
					OnUnmapped:        UnmappedPolicyReject,
					FallbackCanonical: "U",
				},
				wantToExternal:  true,
				wantToCanonical: false,
			},
			{
				name: "OtherSideFallbackIgnoredUnderPassthrough",
				codeMap: &CodeMap{
					CodeSet:          "gender",
					OnUnmapped:       UnmappedPolicyPassthrough,
					FallbackExternal: "3",
				},
				wantToExternal:  false,
				wantToCanonical: true,
			},
			{
				name: "ZeroAndBoolFallbacksAllowed",
				codeMap: &CodeMap{
					CodeSet:           "flag",
					OnUnmapped:        UnmappedPolicyFallback,
					FallbackCanonical: false,
					FallbackExternal:  0,
				},
				wantToExternal:  true,
				wantToCanonical: true,
			},
			{
				name: "EmptyEmittedPrimaryStillRejected",
				codeMap: &CodeMap{
					CodeSet: "gender",
					Entries: []CodeMapEntry{{Canonical: "M", External: ""}},
				},
				wantToExternal:  false,
				wantToCanonical: false,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				errOut := ValidateCodeMap(tt.codeMap, CodeMapToExternal)
				if tt.wantToExternal {
					assert.NoError(t, errOut, "to_external validation should accept the map")
				} else {
					assert.ErrorIs(t, errOut, ErrInvalidCodeMap(""), "to_external validation should reject with ErrInvalidCodeMap")
				}

				errIn := ValidateCodeMap(tt.codeMap, CodeMapToCanonical)
				if tt.wantToCanonical {
					assert.NoError(t, errIn, "to_canonical validation should accept the map")
				} else {
					assert.ErrorIs(t, errIn, ErrInvalidCodeMap(""), "to_canonical validation should reject with ErrInvalidCodeMap")
				}
			})
		}
	})
}
