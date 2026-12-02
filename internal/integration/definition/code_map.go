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

// CodeMapIndex is a code map compiled for constant-time bidirectional lookup:
// each side's primary and aliases fold into one normalized-string key space
// pointing at the opposite side's primary value.
type CodeMapIndex struct {
	entries           []integration.CodeMapEntry
	policy            integration.UnmappedPolicy
	fallbackCanonical any
	fallbackExternal  any
	external          map[string]any
	canonical         map[string]any
}

// BuildCodeMapIndex compiles m's entries into the bidirectional lookup index,
// rejecting non-scalar values and per-side collisions — a value reachable
// through two entries would make lookups order-dependent.
func BuildCodeMapIndex(m *integration.CodeMap) (*CodeMapIndex, error) {
	builder := codemap.NewBuilder(len(m.Entries))
	for i, entry := range m.Entries {
		if err := builder.Add(i, entry.Canonical, entry.External, entry.CanonicalAliases, entry.ExternalAliases); err != nil {
			return nil, err
		}
	}

	external, canonical := builder.Tables()

	return &CodeMapIndex{
		entries:           m.Entries,
		policy:            m.OnUnmapped,
		fallbackCanonical: m.FallbackCanonical,
		fallbackExternal:  m.FallbackExternal,
		external:          external,
		canonical:         canonical,
	}, nil
}

// ExternalFor returns the external primary value the normalized canonical-side
// key maps to.
func (idx *CodeMapIndex) ExternalFor(key string) (any, bool) {
	value, ok := idx.external[key]

	return value, ok
}

// CanonicalFor returns the canonical primary value the normalized
// external-side key maps to.
func (idx *CodeMapIndex) CanonicalFor(key string) (any, bool) {
	value, ok := idx.canonical[key]

	return value, ok
}

// Entries returns the mapping pairs the index was built from.
func (idx *CodeMapIndex) Entries() []integration.CodeMapEntry {
	return idx.entries
}

// Policy returns the map's unmapped policy, an empty value resolved to reject
// (fail closed).
func (idx *CodeMapIndex) Policy() integration.UnmappedPolicy {
	if idx.policy == "" {
		return integration.UnmappedPolicyReject
	}

	return idx.policy
}

// FallbackCanonical returns the fallback value for the canonical side.
func (idx *CodeMapIndex) FallbackCanonical() any {
	return idx.fallbackCanonical
}

// FallbackExternal returns the fallback value for the external side.
func (idx *CodeMapIndex) FallbackExternal() any {
	return idx.fallbackExternal
}

// CodeMapIndexCache caches compiled lookup indexes keyed by the content that
// affects lookup semantics, so editing a code map invalidates its entry
// implicitly and unchanged maps never rebuild.
type CodeMapIndexCache struct {
	cache *lru.Synced[*CodeMapIndex]
}

// NewCodeMapIndexCache creates an empty compiled-index cache.
func NewCodeMapIndexCache() *CodeMapIndexCache {
	return &CodeMapIndexCache{cache: lru.NewSynced[*CodeMapIndex](codeMapCacheCapacity)}
}

// Get returns the compiled index for m, building and caching it on first
// sight.
func (c *CodeMapIndexCache) Get(m *integration.CodeMap) (*CodeMapIndex, error) {
	content, err := json.Marshal(struct {
		Entries           []integration.CodeMapEntry `json:"entries"`
		Policy            integration.UnmappedPolicy `json:"policy"`
		FallbackCanonical any                        `json:"fallbackCanonical"`
		FallbackExternal  any                        `json:"fallbackExternal"`
	}{m.Entries, m.OnUnmapped, m.FallbackCanonical, m.FallbackExternal})
	if err != nil {
		return nil, err
	}

	return c.cache.GetOrBuild(hashx.SHA256Bytes(content), func() (*CodeMapIndex, error) {
		return BuildCodeMapIndex(m)
	})
}
