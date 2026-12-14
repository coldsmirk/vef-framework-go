package licensing

import (
	"strings"

	"github.com/coldsmirk/vef-framework-go/licensing"
)

// catalog indexes a product's entitlement tree for the two questions the
// license answers: which grants cover an item (its lineage) and which item a
// permission token belongs to (its owner).
type catalog struct {
	parents map[string]string
	names   map[string]string
}

func newCatalog(items []licensing.Item) *catalog {
	c := &catalog{parents: make(map[string]string), names: make(map[string]string)}

	var index func(parent string, items []licensing.Item)

	index = func(parent string, items []licensing.Item) {
		for _, item := range items {
			c.parents[item.Code] = parent
			c.names[item.Code] = item.Name
			index(item.Code, item.Children)
		}
	}

	index("", items)

	return c
}

func (c *catalog) has(code string) bool {
	_, ok := c.parents[code]

	return ok
}

// lineage returns code and its ancestors, nearest first: the grants that cover it.
func (c *catalog) lineage(code string) []string {
	var codes []string
	for ; code != ""; code = c.parents[code] {
		codes = append(codes, code)
	}

	return codes
}

// owner returns the item a permission token belongs to: the longest catalog
// code that equals the token or is a segment-wise prefix of it. The tree, not
// the prefix, decides packaging, so an add-on coded under a module's prefix but
// placed elsewhere in the tree is not granted with that module.
func (c *catalog) owner(token string) (string, bool) {
	for candidate := token; ; {
		if c.has(candidate) {
			return candidate, true
		}

		cut := strings.LastIndexByte(candidate, '.')
		if cut < 0 {
			return "", false
		}

		candidate = candidate[:cut]
	}
}
