package definition

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/integration"
)

// validCodeMap builds a well-formed map for index and cache tests.
func validCodeMap() *integration.CodeMap {
	return &integration.CodeMap{
		SystemID: "sys-1",
		CodeSet:  "gender",
		Name:     "Gender",
		Entries: []integration.CodeMapEntry{
			{Canonical: "1", External: "M", ExternalAliases: []any{"Male", "m"}},
			{Canonical: "2", External: "F"},
			{Canonical: "0", External: "U", CanonicalAliases: []any{"9"}},
		},
	}
}

func TestBuildCodeMapIndex(t *testing.T) {
	t.Run("DirectionalPrimaryAndAliasLookup", func(t *testing.T) {
		outIdx, err := BuildCodeMapIndex(validCodeMap(), integration.CodeMapToExternal)
		require.NoError(t, err, "the valid map should build for to_external")

		external, ok := outIdx.Lookup("1")
		require.True(t, ok, "the canonical primary should match")
		assert.Equal(t, "M", external, "toExternal should emit the external primary")

		external, ok = outIdx.Lookup("9")
		require.True(t, ok, "a canonical alias should match")
		assert.Equal(t, "U", external, "an alias lookup should emit the primary, not the alias")

		_, ok = outIdx.Lookup("Male")
		assert.False(t, ok, "external-side values must not match to_external lookups")

		inIdx, err := BuildCodeMapIndex(validCodeMap(), integration.CodeMapToCanonical)
		require.NoError(t, err, "the valid map should build for to_canonical")

		canonical, ok := inIdx.Lookup("Male")
		require.True(t, ok, "an external alias should match")
		assert.Equal(t, "1", canonical, "toCanonical should emit the canonical primary")

		canonical, ok = inIdx.Lookup("U")
		require.True(t, ok, "the external primary should match")
		assert.Equal(t, "0", canonical, "the reverse of an aliased entry lands on the canonical primary")

		_, ok = inIdx.Lookup("9")
		assert.False(t, ok, "canonical-side aliases must not match to_canonical lookups")
	})

	t.Run("NumericValuesKeepTheirType", func(t *testing.T) {
		m := &integration.CodeMap{
			Entries: []integration.CodeMapEntry{{Canonical: "high", External: float64(1)}},
		}

		outIdx, err := BuildCodeMapIndex(m, integration.CodeMapToExternal)
		require.NoError(t, err, "the numeric map should build for to_external")

		external, ok := outIdx.Lookup("high")
		require.True(t, ok, "the canonical primary should match")
		assert.Equal(t, float64(1), external, "the emitted value should keep its JSON number type")

		inIdx, err := BuildCodeMapIndex(m, integration.CodeMapToCanonical)
		require.NoError(t, err, "the numeric map should build for to_canonical")

		canonical, ok := inIdx.Lookup("1")
		require.True(t, ok, "a numeric external should be addressable by normalized string form")
		assert.Equal(t, "high", canonical, "the numeric entry should translate back")
	})

	t.Run("ManyToOneAllowedPerDirection", func(t *testing.T) {
		orgWriteback := &integration.CodeMap{
			Entries: []integration.CodeMapEntry{
				{Canonical: "org-a", External: "ORG002"},
				{Canonical: "org-b", External: "ORG002"},
			},
		}

		outIdx, err := BuildCodeMapIndex(orgWriteback, integration.CodeMapToExternal)
		require.NoError(t, err, "many-to-one writeback map should build for to_external")

		v, ok := outIdx.Lookup("org-a")
		require.True(t, ok, "first canonical ID should match")
		assert.Equal(t, "ORG002", v, "first canonical ID should emit ORG002")

		v, ok = outIdx.Lookup("org-b")
		require.True(t, ok, "second canonical ID should match")
		assert.Equal(t, "ORG002", v, "second canonical ID should emit ORG002")

		_, err = BuildCodeMapIndex(orgWriteback, integration.CodeMapToCanonical)
		require.Error(t, err, "the same many-to-one map must fail for to_canonical due to duplicate external keys")
	})

	t.Run("PolicyFallbackAndSaveTimeExclusion", func(t *testing.T) {
		// CodeSet identifier check is save-time only: a host map need not echo it.
		noCodeSet := validCodeMap()
		noCodeSet.CodeSet = ""

		idx, err := BuildCodeMapIndex(noCodeSet, integration.CodeMapToExternal)
		require.NoError(t, err, "empty CodeSet should be accepted at runtime index build")
		assert.Equal(t, integration.UnmappedPolicyReject, idx.Policy(), "an empty policy resolves to reject")
		assert.Nil(t, idx.Fallback(), "reject policy carries no fallback")

		withFallback := validCodeMap()
		withFallback.OnUnmapped = integration.UnmappedPolicyFallback
		withFallback.FallbackExternal = "U"
		withFallback.FallbackCanonical = nil

		idx, err = BuildCodeMapIndex(withFallback, integration.CodeMapToExternal)
		require.NoError(t, err, "to_external needs only FallbackExternal")
		assert.Equal(t, integration.UnmappedPolicyFallback, idx.Policy(), "fallback policy should be preserved")
		assert.Equal(t, "U", idx.Fallback(), "to_external fallback should be exposed")

		_, err = BuildCodeMapIndex(withFallback, integration.CodeMapToCanonical)
		require.Error(t, err, "to_canonical must fail when FallbackCanonical is missing under fallback policy")

		strayFallback := validCodeMap()
		strayFallback.OnUnmapped = integration.UnmappedPolicyPassthrough
		strayFallback.FallbackCanonical = "0"

		idx, err = BuildCodeMapIndex(strayFallback, integration.CodeMapToExternal)
		require.NoError(t, err, "to_external must ignore FallbackCanonical under passthrough")
		assert.Equal(t, integration.UnmappedPolicyPassthrough, idx.Policy(), "explicit passthrough policy is kept")

		_, err = BuildCodeMapIndex(strayFallback, integration.CodeMapToCanonical)
		require.Error(t, err, "to_canonical must reject FallbackCanonical under passthrough")

		unknownPolicy := validCodeMap()
		unknownPolicy.OnUnmapped = "ignore"
		_, err = BuildCodeMapIndex(unknownPolicy, integration.CodeMapToExternal)
		require.Error(t, err, "unknown unmapped policy must fail at runtime build")

		_, err = BuildCodeMapIndex(validCodeMap(), integration.CodeMapDirection("bogus"))
		require.Error(t, err, "unknown direction must fail at runtime build")

		_, err = BuildCodeMapIndex(nil, integration.CodeMapToExternal)
		require.Error(t, err, "nil code map must fail at runtime build")
	})
}

func TestCodeMapIndexCache(t *testing.T) {
	cache := NewCodeMapIndexCache()

	t.Run("SameContentAndDirectionSharesIndex", func(t *testing.T) {
		first, err := cache.Get(validCodeMap(), integration.CodeMapToExternal)
		require.NoError(t, err, "the first build should succeed")

		second, err := cache.Get(validCodeMap(), integration.CodeMapToExternal)
		require.NoError(t, err, "the cached read should succeed")
		assert.Same(t, first, second, "identical content and direction should hit the same compiled index")
	})

	t.Run("SameMapDifferentDirectionsStayDistinct", func(t *testing.T) {
		outIdx, err := cache.Get(validCodeMap(), integration.CodeMapToExternal)
		require.NoError(t, err, "to_external build should succeed")

		inIdx, err := cache.Get(validCodeMap(), integration.CodeMapToCanonical)
		require.NoError(t, err, "to_canonical build should succeed")
		assert.NotSame(t, outIdx, inIdx, "opposite directions must not collide in the cache")

		v, ok := outIdx.Lookup("1")
		require.True(t, ok, "to_external index should match canonical key")
		assert.Equal(t, "M", v, "to_external index should emit external value")

		v, ok = inIdx.Lookup("M")
		require.True(t, ok, "to_canonical index should match external key")
		assert.Equal(t, "1", v, "to_canonical index should emit canonical value")
	})

	t.Run("EditedContentRebuilds", func(t *testing.T) {
		first, err := cache.Get(validCodeMap(), integration.CodeMapToExternal)
		require.NoError(t, err, "the first build should succeed")

		edited := validCodeMap()
		edited.Entries[0].External = "MALE"

		second, err := cache.Get(edited, integration.CodeMapToExternal)
		require.NoError(t, err, "the edited map should build")
		assert.NotSame(t, first, second, "changed content must invalidate implicitly")
	})

	t.Run("OtherDirectionFallbackDoesNotInvalidate", func(t *testing.T) {
		base := validCodeMap()
		base.OnUnmapped = integration.UnmappedPolicyFallback
		base.FallbackExternal = "U"
		base.FallbackCanonical = "0"

		first, err := cache.Get(base, integration.CodeMapToExternal)
		require.NoError(t, err, "initial to_external build should succeed")

		otherFallbackChanged := validCodeMap()
		otherFallbackChanged.OnUnmapped = integration.UnmappedPolicyFallback
		otherFallbackChanged.FallbackExternal = "U"
		otherFallbackChanged.FallbackCanonical = "9"

		second, err := cache.Get(otherFallbackChanged, integration.CodeMapToExternal)
		require.NoError(t, err, "to_external read with changed FallbackCanonical should succeed")
		assert.Same(t, first, second, "to_external cache entry should not depend on FallbackCanonical")
	})

	t.Run("InvalidContentFails", func(t *testing.T) {
		invalid := validCodeMap()
		invalid.Entries = append(invalid.Entries, integration.CodeMapEntry{Canonical: "1", External: "X"})

		_, err := cache.Get(invalid, integration.CodeMapToExternal)
		require.Error(t, err, "a colliding map must not produce an index for to_external")

		_, err = cache.Get(nil, integration.CodeMapToExternal)
		require.Error(t, err, "a nil map must fail")

		_, err = cache.Get(validCodeMap(), integration.CodeMapDirection("invalid"))
		require.Error(t, err, "an invalid direction must fail")
	})
}
