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
	t.Run("BidirectionalPrimaryAndAliasLookup", func(t *testing.T) {
		idx, err := BuildCodeMapIndex(validCodeMap())
		require.NoError(t, err, "the valid map should build")

		external, ok := idx.ExternalFor("1")
		require.True(t, ok, "the canonical primary should match")
		assert.Equal(t, "M", external, "toExternal should emit the external primary")

		external, ok = idx.ExternalFor("9")
		require.True(t, ok, "a canonical alias should match")
		assert.Equal(t, "U", external, "an alias lookup should emit the primary, not the alias")

		canonical, ok := idx.CanonicalFor("Male")
		require.True(t, ok, "an external alias should match")
		assert.Equal(t, "1", canonical, "toCanonical should emit the canonical primary")

		canonical, ok = idx.CanonicalFor("U")
		require.True(t, ok, "the external primary should match")
		assert.Equal(t, "0", canonical, "the reverse of an aliased entry lands on the canonical primary")

		_, ok = idx.ExternalFor("Male")
		assert.False(t, ok, "external-side values must not match canonical-side lookups")
	})

	t.Run("NumericValuesKeepTheirType", func(t *testing.T) {
		idx, err := BuildCodeMapIndex(&integration.CodeMap{
			Entries: []integration.CodeMapEntry{{Canonical: "high", External: float64(1)}},
		})
		require.NoError(t, err, "the numeric map should build")

		external, ok := idx.ExternalFor("high")
		require.True(t, ok, "the canonical primary should match")
		assert.Equal(t, float64(1), external, "the emitted value should keep its JSON number type")

		canonical, ok := idx.CanonicalFor("1")
		require.True(t, ok, "a numeric external should be addressable by normalized string form")
		assert.Equal(t, "high", canonical, "the numeric entry should translate back")
	})

	t.Run("PolicyDefaultsToReject", func(t *testing.T) {
		idx, err := BuildCodeMapIndex(validCodeMap())
		require.NoError(t, err, "the valid map should build")
		assert.Equal(t, integration.UnmappedPolicyReject, idx.Policy(), "an empty policy resolves to reject")

		withPolicy := validCodeMap()
		withPolicy.OnUnmapped = integration.UnmappedPolicyPassthrough

		idx, err = BuildCodeMapIndex(withPolicy)
		require.NoError(t, err, "the map with an explicit policy should build")
		assert.Equal(t, integration.UnmappedPolicyPassthrough, idx.Policy(), "an explicit policy is kept")
	})
}

func TestCodeMapIndexCache(t *testing.T) {
	cache := NewCodeMapIndexCache()

	t.Run("SameContentSharesTheIndex", func(t *testing.T) {
		first, err := cache.Get(validCodeMap())
		require.NoError(t, err, "the first build should succeed")

		second, err := cache.Get(validCodeMap())
		require.NoError(t, err, "the cached read should succeed")
		assert.Same(t, first, second, "identical content should hit the same compiled index")
	})

	t.Run("EditedContentRebuilds", func(t *testing.T) {
		first, err := cache.Get(validCodeMap())
		require.NoError(t, err, "the first build should succeed")

		edited := validCodeMap()
		edited.Entries[0].External = "MALE"

		second, err := cache.Get(edited)
		require.NoError(t, err, "the edited map should build")
		assert.NotSame(t, first, second, "changed content must invalidate implicitly")
	})

	t.Run("InvalidContentFails", func(t *testing.T) {
		invalid := validCodeMap()
		invalid.Entries = append(invalid.Entries, integration.CodeMapEntry{Canonical: "1", External: "X"})

		_, err := cache.Get(invalid)
		require.Error(t, err, "a colliding map must not produce an index")
	})
}
