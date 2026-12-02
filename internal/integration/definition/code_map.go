package definition

import (
	"encoding/json"

	"github.com/coldsmirk/vef-framework-go/hashx"
	"github.com/coldsmirk/vef-framework-go/integration"
	"github.com/coldsmirk/vef-framework-go/internal/integration/codemap"
	"github.com/coldsmirk/vef-framework-go/internal/integration/lru"
)

// codeMapCacheCapacity bounds the compiled lookup index cache; maps beyond it
// evict least recently used and rebuild on next use.
const codeMapCacheCapacity = 256

// CodeMapIndex is a single-direction code map compiled for constant-time
// lookup: the matched side's primary and aliases fold into one
// normalized-string key space pointing at the emitted side's primary value,
// paired with that direction's unmapped policy and fallback.
type CodeMapIndex struct {
	entries  []integration.CodeMapEntry
	policy   integration.UnmappedPolicy
	fallback any
	lookup   map[string]any
}

// BuildCodeMapIndex compiles m for direction through the same per-direction
// content rules ValidateCodeMap enforces, skipping only the save-time code-set
// identifier check.
func BuildCodeMapIndex(m *integration.CodeMap, direction integration.CodeMapDirection) (*CodeMapIndex, error) {
	if m == nil {
		return nil, codemap.ErrNilCodeMap
	}

	builder, err := codemap.NewBuilder(codemap.Spec{
		Direction:         string(direction),
		OnUnmapped:        string(m.OnUnmapped),
		FallbackCanonical: m.FallbackCanonical,
		FallbackExternal:  m.FallbackExternal,
		Capacity:          len(m.Entries),
	})
	if err != nil {
		return nil, err
	}

	for i, entry := range m.Entries {
		if err := builder.Add(i, entry.Canonical, entry.External, entry.CanonicalAliases, entry.ExternalAliases); err != nil {
			return nil, err
		}
	}

	policy, fallback, lookup := builder.Result()

	return &CodeMapIndex{
		entries:  m.Entries,
		policy:   integration.UnmappedPolicy(policy),
		fallback: fallback,
		lookup:   lookup,
	}, nil
}

// Lookup returns the emitted primary value the normalized matched-side key maps
// to.
func (idx *CodeMapIndex) Lookup(key string) (any, bool) {
	value, ok := idx.lookup[key]

	return value, ok
}

// Entries returns the mapping pairs the index was built from.
func (idx *CodeMapIndex) Entries() []integration.CodeMapEntry {
	return idx.entries
}

// Policy returns the map's resolved unmapped policy (an empty policy on the
// source map resolves to reject at build time).
func (idx *CodeMapIndex) Policy() integration.UnmappedPolicy {
	return idx.policy
}

// Fallback returns the fallback value configured for this index's direction.
func (idx *CodeMapIndex) Fallback() any {
	return idx.fallback
}

// CodeMapIndexCache caches compiled directional lookup indexes keyed by the
// direction and the content that affects its lookup semantics, so editing a
// code map invalidates its entry implicitly and unchanged maps never rebuild.
type CodeMapIndexCache struct {
	cache *lru.Synced[*CodeMapIndex]
}

// NewCodeMapIndexCache creates an empty compiled-index cache.
func NewCodeMapIndexCache() *CodeMapIndexCache {
	return &CodeMapIndexCache{cache: lru.NewSynced[*CodeMapIndex](codeMapCacheCapacity)}
}

// Get returns the compiled index for m in direction, building and caching it on
// first sight.
func (c *CodeMapIndexCache) Get(m *integration.CodeMap, direction integration.CodeMapDirection) (*CodeMapIndex, error) {
	if m == nil {
		return nil, codemap.ErrNilCodeMap
	}

	var fallback any

	switch direction {
	case integration.CodeMapToExternal:
		fallback = m.FallbackExternal
	case integration.CodeMapToCanonical:
		fallback = m.FallbackCanonical
	default:
		return BuildCodeMapIndex(m, direction)
	}

	content, err := json.Marshal(struct {
		Direction integration.CodeMapDirection `json:"direction"`
		Entries   []integration.CodeMapEntry   `json:"entries"`
		Policy    integration.UnmappedPolicy   `json:"policy"`
		Fallback  any                          `json:"fallback"`
	}{direction, m.Entries, m.OnUnmapped, fallback})
	if err != nil {
		return nil, err
	}

	return c.cache.GetOrBuild(hashx.SHA256Bytes(content), func() (*CodeMapIndex, error) {
		return BuildCodeMapIndex(m, direction)
	})
}
