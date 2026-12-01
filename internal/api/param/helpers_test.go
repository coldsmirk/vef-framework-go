package param

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/page"
)

// Test structs for helper functions.

type EmbeddedParams struct {
	api.P

	Name string
}

type EmbeddedMeta struct {
	api.M

	Page int
}

type DeepEmbeddedParams struct {
	EmbeddedParams

	Extra string
}

type NoEmbed struct {
	Name string
	Age  int
}

type WithInterface struct {
	Value string
}

type TaggedDive struct {
	Inner InnerTagged `api:"dive"`
}

type InnerTagged struct {
	Name string
}

// TestIsSentinelField tests sentinel channel-marker field detection.
func TestIsSentinelField(t *testing.T) {
	type sentinelCases struct {
		api.P
		api.M
		InnerTagged

		NamedParams api.P
		NamedMeta   api.M
		Title       string
	}

	typ := reflect.TypeFor[sentinelCases]()

	tests := []struct {
		fieldName string
		want      bool
	}{
		{"P", true},
		{"M", true},
		{"InnerTagged", false},
		{"NamedParams", false},
		{"NamedMeta", false},
		{"Title", false},
	}

	for _, tt := range tests {
		t.Run(tt.fieldName, func(t *testing.T) {
			field, ok := typ.FieldByName(tt.fieldName)
			assert.True(t, ok, "Test struct field should exist")
			assert.Equal(t, tt.want, IsSentinelField(field), "IsSentinelField should match expected")
		})
	}
}

// TestIsParamsStruct tests IsParamsStruct detection.
func TestIsParamsStruct(t *testing.T) {
	t.Run("DirectEmbed", func(t *testing.T) {
		assert.True(t, IsParamsStruct(reflect.TypeFor[EmbeddedParams]()), "Should detect direct api.P embed")
	})

	t.Run("DeepEmbed", func(t *testing.T) {
		assert.True(t, IsParamsStruct(reflect.TypeFor[DeepEmbeddedParams]()), "Should detect deeply embedded api.P")
	})

	t.Run("NoEmbed", func(t *testing.T) {
		assert.False(t, IsParamsStruct(reflect.TypeFor[NoEmbed]()), "Should return false for no api.P embed")
	})

	t.Run("PointerType", func(t *testing.T) {
		assert.True(t, IsParamsStruct(reflect.TypeFor[*EmbeddedParams]()), "Should handle pointer types")
	})

	t.Run("NonStruct", func(t *testing.T) {
		assert.False(t, IsParamsStruct(reflect.TypeFor[string]()), "Should return false for non-struct")
	})
}

// TestIsMetaStruct tests IsMetaStruct detection.
func TestIsMetaStruct(t *testing.T) {
	t.Run("DirectEmbed", func(t *testing.T) {
		assert.True(t, IsMetaStruct(reflect.TypeFor[EmbeddedMeta]()), "Should detect direct api.M embed")
	})

	t.Run("BuiltinMetaType", func(t *testing.T) {
		assert.True(t, IsMetaStruct(reflect.TypeFor[page.Pageable]()), "Should detect built-in page.Pageable meta type")
		assert.True(t, IsMetaStruct(reflect.TypeFor[*page.Pageable]()), "Should detect pointer to built-in meta type")
	})

	t.Run("NoEmbed", func(t *testing.T) {
		assert.False(t, IsMetaStruct(reflect.TypeFor[NoEmbed]()), "Should return false for no api.M embed")
	})
}

// TestClassifyParam tests shared parameter channel classification.
func TestClassifyParam(t *testing.T) {
	tests := []struct {
		name        string
		paramType   reflect.Type
		wantChannel Channel
		wantUntyped bool
	}{
		{"NilType", nil, ChannelNone, false},
		{"TypedParams", reflect.TypeFor[EmbeddedParams](), ChannelParams, false},
		{"DeepTypedParams", reflect.TypeFor[DeepEmbeddedParams](), ChannelParams, false},
		{"PointerTypedParams", reflect.TypeFor[*EmbeddedParams](), ChannelParams, false},
		{"UntypedParams", reflect.TypeFor[api.Params](), ChannelParams, true},
		{"TypedMeta", reflect.TypeFor[EmbeddedMeta](), ChannelMeta, false},
		{"BuiltinPageable", reflect.TypeFor[page.Pageable](), ChannelMeta, false},
		{"PointerPageable", reflect.TypeFor[*page.Pageable](), ChannelMeta, false},
		{"UntypedMeta", reflect.TypeFor[api.Meta](), ChannelMeta, true},
		{"PlainStruct", reflect.TypeFor[NoEmbed](), ChannelNone, false},
		{"Primitive", reflect.TypeFor[string](), ChannelNone, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel, untyped := ClassifyParam(tt.paramType)
			assert.Equal(t, tt.wantChannel, channel, "Classified channel should match expected")
			assert.Equal(t, tt.wantUntyped, untyped, "Untyped flag should match expected")
		})
	}
}

// TestIsBuiltinMetaType tests isBuiltinMetaType.
func TestIsBuiltinMetaType(t *testing.T) {
	t.Run("PageableIsBuiltin", func(t *testing.T) {
		assert.True(t, isBuiltinMetaType(reflect.TypeFor[page.Pageable]()), "Pageable meta type should be builtin")
	})

	t.Run("NotBuiltin", func(t *testing.T) {
		assert.False(t, isBuiltinMetaType(reflect.TypeFor[string]()), "String should not be builtin meta type")
	})
}

// TestEmbedsSentinelType tests the embedsSentinelType BFS search.
func TestEmbedsSentinelType(t *testing.T) {
	t.Run("MatchesSelf", func(t *testing.T) {
		assert.True(t, embedsSentinelType(reflect.TypeFor[api.P](), apiParamsType), "Param sentinel api.P should match itself")
	})

	t.Run("NestedMatch", func(t *testing.T) {
		assert.True(t, embedsSentinelType(reflect.TypeFor[DeepEmbeddedParams](), apiParamsType), "Should find api.P in nested embed")
	})

	t.Run("NoMatch", func(t *testing.T) {
		assert.False(t, embedsSentinelType(reflect.TypeFor[NoEmbed](), apiParamsType), "Should return false when sentinel not embedded")
	})

	t.Run("NonStructType", func(t *testing.T) {
		assert.False(t, embedsSentinelType(reflect.TypeFor[int](), apiParamsType), "Should return false for non-struct type")
	})

	t.Run("PointerToStruct", func(t *testing.T) {
		assert.True(t, embedsSentinelType(reflect.TypeFor[*EmbeddedParams](), apiParamsType), "Should handle pointer indirection")
	})
}

// TestFindFieldInStruct tests the multi-pass field search strategy.
func TestFindFieldInStruct(t *testing.T) {
	type WithDirectField struct {
		DB     string
		Logger string
	}

	t.Run("DirectFieldMatch", func(t *testing.T) {
		target := reflect.ValueOf(WithDirectField{DB: "test_db"})
		found := findFieldInStruct(target, reflect.TypeFor[string]())

		assert.True(t, found.IsValid(), "Should find direct string field")
		assert.Equal(t, "test_db", found.String(), "Should return the first matching field")
	})

	t.Run("NoMatch", func(t *testing.T) {
		target := reflect.ValueOf(WithDirectField{DB: "test"})
		found := findFieldInStruct(target, reflect.TypeFor[int]())

		assert.False(t, found.IsValid(), "Should return invalid value when no match")
	})

	t.Run("TaggedFieldMatch", func(t *testing.T) {
		target := reflect.ValueOf(TaggedDive{Inner: InnerTagged{Name: "tagged"}})
		found := findFieldInStruct(target, reflect.TypeFor[string]())

		assert.True(t, found.IsValid(), "Should find tagged field via dive")
	})
}

// TestSearchDirectFields tests searchDirectFields.
func TestSearchDirectFields(t *testing.T) {
	type Target struct {
		Name  string
		Count int
	}

	t.Run("FoundByType", func(t *testing.T) {
		target := reflect.ValueOf(Target{Name: "hello", Count: 42})
		found := searchDirectFields(target, reflect.TypeFor[int]())

		assert.True(t, found.IsValid(), "Should find int field")
		assert.Equal(t, int64(42), found.Int(), "Should return correct value")
	})

	t.Run("NotFound", func(t *testing.T) {
		target := reflect.ValueOf(Target{Name: "hello"})
		found := searchDirectFields(target, reflect.TypeFor[float64]())

		assert.False(t, found.IsValid(), "Should return invalid when type not found")
	})
}

// TestSearchEmbeddedFields tests searchEmbeddedFields.
func TestSearchEmbeddedFields(t *testing.T) {
	type Base struct {
		ID string
	}

	type WithEmbed struct {
		Base

		Name string
	}

	t.Run("EmbeddedTypeMatch", func(t *testing.T) {
		target := reflect.ValueOf(WithEmbed{ID: "123", Name: "test"})
		found := searchEmbeddedFields(target, reflect.TypeFor[Base]())

		assert.True(t, found.IsValid(), "Should find embedded type")
	})

	t.Run("NoEmbeddedMatch", func(t *testing.T) {
		target := reflect.ValueOf(NoEmbed{Name: "test"})
		found := searchEmbeddedFields(target, reflect.TypeFor[WithInterface]())

		assert.False(t, found.IsValid(), "Should return invalid when no embedded match")
	})
}
