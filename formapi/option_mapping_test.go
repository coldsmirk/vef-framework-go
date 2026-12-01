package formapi_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/coldsmirk/vef-framework-go/formapi"
)

func TestOptionMappingNormalize(t *testing.T) {
	t.Run("NilReturnsNil", func(t *testing.T) {
		var m *formapi.OptionMapping
		assert.Nil(t, m.Normalize(), "nil OptionMapping must normalize to nil")
	})

	t.Run("AllWhitespaceReturnsNil", func(t *testing.T) {
		m := &formapi.OptionMapping{
			LabelKey:    "  ",
			ValueKey:    "\t",
			ChildrenKey: "",
		}
		assert.Nil(t, m.Normalize(), "whitespace-only OptionMapping must normalize to nil")
	})

	t.Run("TrimsPopulatedKeys", func(t *testing.T) {
		m := &formapi.OptionMapping{
			LabelKey:       " name ",
			ValueKey:       " id ",
			DisabledKey:    "  frozen",
			DescriptionKey: "remark  ",
			ChildrenKey:    " items ",
			ParentKey:      " pid ",
		}
		assert.Equal(t, &formapi.OptionMapping{
			LabelKey:       "name",
			ValueKey:       "id",
			DisabledKey:    "frozen",
			DescriptionKey: "remark",
			ChildrenKey:    "items",
			ParentKey:      "pid",
		}, m.Normalize(), "Normalize must trim surrounding whitespace on every key")
	})
}
