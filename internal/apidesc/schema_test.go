package apidesc

import (
	"encoding/json"
	"mime/multipart"
	"reflect"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/page"
	"github.com/coldsmirk/vef-framework-go/sortx"
	"github.com/coldsmirk/vef-framework-go/timex"
)

// customTextCode implements encoding.TextMarshaler on a value receiver.
type customTextCode struct {
	raw string
}

func (c customTextCode) MarshalText() ([]byte, error) {
	return []byte(c.raw), nil
}

// customPtrTextCode implements encoding.TextMarshaler on a pointer receiver.
type customPtrTextCode struct {
	raw string
}

//nolint:revive // intentionally uses pointer receiver to verify reflect.PointerTo detection
func (c *customPtrTextCode) MarshalText() ([]byte, error) {
	return []byte(c.raw), nil
}

// customJSONOnly implements json.Marshaler without encoding.TextMarshaler.
type customJSONOnly struct {
	Hidden int `json:"hidden"`
}

func (customJSONOnly) MarshalJSON() ([]byte, error) {
	return []byte(`{"dynamic":true}`), nil
}

// SelfEmbedding embeds a pointer to itself, which is legal Go and must not
// overflow the stack when flattening anonymous embeddings.
type SelfEmbedding struct {
	*SelfEmbedding

	Value string `json:"value"`
}

// MutualA and MutualB form a two-type anonymous embedding cycle.
type MutualA struct {
	*MutualB

	Left string `json:"left"`
}

type MutualB struct {
	*MutualA

	Right string `json:"right"`
}

// RecursiveNode references itself via a named slice field.
type RecursiveNode struct {
	ID       string          `json:"id"`
	Children []RecursiveNode `json:"children,omitempty"`
}

// unexportedBase tests promoted exported fields from an unexported embedded struct.
type unexportedBase struct {
	Code string `json:"code" label:"编码"`
}

type shadowedBase struct {
	ID   string `json:"id"`
	Name string `json:"name" label:"基类名称"`
}

type shadowingStruct struct {
	shadowedBase
	unexportedBase

	Name string `json:"name" validate:"required" label:"覆写名称"`
}

func TestSchemaPointerEscaping(t *testing.T) {
	cases := []struct {
		name string
		key  string
		ref  string
	}{
		{
			"PackagePath",
			"github.com/coldsmirk/vef-framework-go/crud.DataOption",
			"#/schemas/github.com~1coldsmirk~1vef-framework-go~1crud.DataOption",
		},
		{
			"GenericType",
			"github.com/coldsmirk/vef-framework-go/page.Page[github.com/coldsmirk/vef-framework-go/crud.DataOption]",
			"#/schemas/github.com~1coldsmirk~1vef-framework-go~1page.Page[github.com~1coldsmirk~1vef-framework-go~1crud.DataOption]",
		},
		{
			"TildeAndSlash",
			"pkg~name/sub~1type",
			"#/schemas/pkg~0name~1sub~01type",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref := SchemaRef(tc.key)
			assert.Equal(t, tc.ref, ref, "SchemaRef must escape ~ as ~0 and / as ~1 per RFC 6901")

			decoded, ok := SchemaKeyFromRef(ref)
			require.True(t, ok, "SchemaKeyFromRef must accept a local schemas ref")
			assert.Equal(t, tc.key, decoded, "SchemaKeyFromRef must round-trip the exact key including ~01")
		})
	}

	t.Run("RejectsInvalidRefs", func(t *testing.T) {
		_, ok := SchemaKeyFromRef("#/defs/foo")
		assert.False(t, ok, "Non-schemas JSON Pointer must not match")

		_, ok = SchemaKeyFromRef("#/schemas/")
		assert.False(t, ok, "Empty schema key ref must not match")
	})
}

func TestSchemaWalkerPrimitivesAndContainers(t *testing.T) {
	type payload struct {
		Flag     bool               `json:"flag"`
		Count    int                `json:"count"`
		Big      uint64             `json:"big"`
		Ratio    float64            `json:"ratio"`
		Text     string             `json:"text"`
		RawBytes []byte             `json:"rawBytes"`
		Fixed    [3]string          `json:"fixed"`
		Items    []int              `json:"items"`
		Labels   map[string]string  `json:"labels"`
		Meta     map[string]any     `json:"meta"`
		AnyVal   any                `json:"anyVal"`
		Inline   struct{ K string } `json:"inline"`
		Skipped  string             `json:"-"`
		unexport string             //nolint:unused // verifies unexported fields are excluded
	}

	w := newSchemaWalker()
	ref := w.describe(reflect.TypeFor[payload]())
	require.NotEmpty(t, ref.Ref, "Named struct must return a $ref")

	key, ok := SchemaKeyFromRef(ref.Ref)
	require.True(t, ok, "Ref must decode to a schema key")

	s := w.schemas[key]
	require.NotNil(t, s, "Struct schema must be recorded in shared schemas map")
	assert.Equal(t, "object", s.Type, "Struct must describe as an object")

	assert.Equal(t, "boolean", s.Properties["flag"].Type, "bool maps to boolean")
	assert.Equal(t, "integer", s.Properties["count"].Type, "int maps to integer")
	assert.Equal(t, "integer", s.Properties["big"].Type, "uint64 maps to integer")
	assert.Equal(t, "number", s.Properties["ratio"].Type, "float64 maps to number")
	assert.Equal(t, "string", s.Properties["text"].Type, "string maps to string")

	assert.Equal(t, "string", s.Properties["rawBytes"].Type, "[]byte maps to base64 string")
	assert.Equal(t, "base64", s.Properties["rawBytes"].ContentEncoding, "[]byte must declare base64 contentEncoding")

	fixed := s.Properties["fixed"]
	assert.Equal(t, "array", fixed.Type, "Go array maps to array")
	require.NotNil(t, fixed.MinItems, "Go array must carry minItems")
	require.NotNil(t, fixed.MaxItems, "Go array must carry maxItems")
	assert.Equal(t, 3, *fixed.MinItems, "Go array minItems equals its length")
	assert.Equal(t, 3, *fixed.MaxItems, "Go array maxItems equals its length")

	assert.Equal(t, "array", s.Properties["items"].Type, "slice maps to array")
	assert.Equal(t, "integer", s.Properties["items"].Items.Type, "slice items reflect element type")

	assert.Equal(t, "object", s.Properties["labels"].Type, "map maps to object")
	assert.Equal(t, "string", s.Properties["labels"].AdditionalProperties.Type, "map value type populates additionalProperties")

	assert.Equal(t, "object", s.Properties["meta"].Type, "map[string]any maps to object")
	require.NotNil(t, s.Properties["meta"].AdditionalProperties, "map[string]any must set additionalProperties")
	rawMetaProp, err := json.Marshal(s.Properties["meta"])
	require.NoError(t, err, "map[string]any schema must marshal")
	assert.JSONEq(t, `{"type":"object","additionalProperties":true}`, string(rawMetaProp), "map[string]any must marshal as an open object")

	rawAny, err := json.Marshal(s.Properties["anyVal"])
	require.NoError(t, err, "any schema must marshal")
	assert.Equal(t, "true", string(rawAny), "Unconstrained any field marshals as JSON Schema true")

	inline := s.Properties["inline"]
	assert.Equal(t, "object", inline.Type, "Anonymous struct must be described inline")
	assert.Contains(t, inline.Properties, "K", "Anonymous struct fields must be preserved")

	assert.NotContains(t, s.Properties, "Skipped", `json:"-" must omit field`)
	assert.NotContains(t, s.Properties, "unexport", "Unexported field must be omitted")

	// Verify encoding/json's literal "-" field name (`json:"-,"`) without tripping
	// staticcheck SA5008 on struct tag literals.
	hyphenStruct := reflect.StructOf([]reflect.StructField{
		{Name: "Hyphen", Type: reflect.TypeFor[string](), Tag: `json:"-,"`},
	})
	hyphenSchema := w.describe(hyphenStruct)
	assert.Contains(t, hyphenSchema.Properties, "-", `json:"-," must keep literal field name "-"`)
}

func TestSchemaWalkerBuiltinAndMarshalerTypes(t *testing.T) {
	type temporalAndCustom struct {
		StdTime  time.Time             `json:"stdTime"`
		Date     timex.Date            `json:"date"`
		DateTime timex.DateTime        `json:"dateTime"`
		Clock    timex.Time            `json:"clock"`
		Dir      sortx.OrderDirection  `json:"dir"`
		Upload   *multipart.FileHeader `json:"upload"`
		Raw      json.RawMessage       `json:"raw"`
		Num      json.Number           `json:"num"`
		TextVal  customTextCode        `json:"textVal"`
		TextPtr  customPtrTextCode     `json:"textPtr"`
		JSONOnly customJSONOnly        `json:"jsonOnly"`
	}

	w := newSchemaWalker()
	ref := w.describe(reflect.TypeFor[temporalAndCustom]())
	key, _ := SchemaKeyFromRef(ref.Ref)
	s := w.schemas[key]

	assert.Equal(t, "string", s.Properties["stdTime"].Type, "time.Time must be string")
	assert.Equal(t, "date-time", s.Properties["stdTime"].Format, "time.Time uses RFC 3339 date-time format")

	assert.Equal(t, "string", s.Properties["date"].Type, "timex.Date must be string")
	assert.Equal(t, "date", s.Properties["date"].Format, "timex.Date matches RFC 3339 full-date")
	assert.Empty(t, s.Properties["date"].Pattern, "timex.Date uses format date rather than pattern")

	assert.Equal(t, "string", s.Properties["dateTime"].Type, "timex.DateTime must be string")
	assert.Empty(t, s.Properties["dateTime"].Format, "timex.DateTime is not RFC 3339 and must not claim date-time format")
	assert.Equal(t, `^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$`, s.Properties["dateTime"].Pattern, "timex.DateTime must describe its wire pattern")

	assert.Equal(t, "string", s.Properties["clock"].Type, "timex.Time must be string")
	assert.Empty(t, s.Properties["clock"].Format, "timex.Time is not RFC 3339 and must not claim time format")
	assert.Equal(t, `^\d{2}:\d{2}:\d{2}$`, s.Properties["clock"].Pattern, "timex.Time must describe its wire pattern")

	assert.Equal(t, "string", s.Properties["dir"].Type, "sortx.OrderDirection must be string")
	assert.Equal(t, []any{"asc", "desc"}, s.Properties["dir"].Enum, "sortx.OrderDirection must enumerate asc and desc")

	assert.Equal(t, "string", s.Properties["upload"].Type, "multipart.FileHeader must be string")
	assert.Equal(t, "application/octet-stream", s.Properties["upload"].ContentMediaType, "multipart.FileHeader must declare binary media type")

	assert.Equal(t, "number", s.Properties["num"].Type, "json.Number must be number")

	assert.Equal(t, "string", s.Properties["textVal"].Type, "TextMarshaler value type must map to string")
	assert.Equal(t, "string", s.Properties["textPtr"].Type, "TextMarshaler pointer-receiver type must map to string")

	rawJSONOnly, err := json.Marshal(s.Properties["jsonOnly"])
	require.NoError(t, err, "json.Marshaler-only schema must marshal")
	assert.Equal(t, "true", string(rawJSONOnly), "json.Marshaler without TextMarshaler must not expand internal struct fields")

	assert.Len(t, w.schemas, 1, "None of the built-in or self-marshaling leaf types may be expanded into shared schemas")
}

func TestSchemaWalkerTagsAndRequired(t *testing.T) {
	type requestPayload struct {
		api.P

		Name      string   `json:"name" validate:"required,min=2,max=64" label:"姓名"`
		Code      string   `json:"code" validate:"required,len=6" label:"编码"`
		Email     string   `json:"email" validate:"omitempty,email"`
		Status    string   `json:"status" validate:"required,oneof=active inactive 'on leave'"`
		Age       int      `json:"age" validate:"required,min=1,max=120" label:"年龄"`
		Score     float64  `json:"score" validate:"gte=0,lte=100,gt=0.5,lt=99.5"`
		Priority  *int     `json:"priority,omitempty" validate:"omitempty,oneof=1 2 3"`
		Tags      []string `json:"tags" validate:"required,min=1,max=5,dive,required,max=10"`
		CondField string   `json:"condField" validate:"required_if=Status active"`
	}

	t.Run("ValidateTagsAndRequiredMapping", func(t *testing.T) {
		w := newSchemaWalker()
		ref := w.describe(reflect.TypeFor[requestPayload]())
		key, _ := SchemaKeyFromRef(ref.Ref)
		s := w.schemas[key]

		assert.Equal(t, []string{"name", "code", "status", "age", "tags"}, s.Required,
			"Required must derive strictly from top-level validate:required (ignoring required_if and post-dive rules)")

		name := s.Properties["name"]
		assert.Equal(t, "姓名", name.Title, "label tag must map to title")
		require.NotNil(t, name.MinLength, "String min must map to minLength")
		require.NotNil(t, name.MaxLength, "String max must map to maxLength")
		assert.Equal(t, 2, *name.MinLength, "minLength must match min=2")
		assert.Equal(t, 64, *name.MaxLength, "maxLength must match max=64")
		assert.Equal(t, "required,min=2,max=64", name.Extra[validateExtKey], "Raw validate string must be preserved in x-validate")

		code := s.Properties["code"]
		require.NotNil(t, code.MinLength, "String len must set minLength")
		require.NotNil(t, code.MaxLength, "String len must set maxLength")
		assert.Equal(t, 6, *code.MinLength, "len=6 sets minLength=6")
		assert.Equal(t, 6, *code.MaxLength, "len=6 sets maxLength=6")

		assert.Equal(t, "email", s.Properties["email"].Format, "email rule maps to format email")
		assert.Equal(t, []any{"active", "inactive", "on leave"}, s.Properties["status"].Enum, "oneof maps to enum including single-quoted values")

		age := s.Properties["age"]
		require.NotNil(t, age.Minimum, "Numeric min maps to minimum")
		require.NotNil(t, age.Maximum, "Numeric max maps to maximum")
		assert.InDelta(t, 1.0, *age.Minimum, 1e-9, "minimum must match min=1")
		assert.InDelta(t, 120.0, *age.Maximum, 1e-9, "maximum must match max=120")

		score := s.Properties["score"]
		require.NotNil(t, score.Minimum, "gte maps to minimum")
		require.NotNil(t, score.Maximum, "lte maps to maximum")
		require.NotNil(t, score.ExclusiveMinimum, "gt maps to exclusiveMinimum")
		require.NotNil(t, score.ExclusiveMaximum, "lt maps to exclusiveMaximum")
		assert.InDelta(t, 0.0, *score.Minimum, 1e-9, "minimum must match gte=0")
		assert.InDelta(t, 100.0, *score.Maximum, 1e-9, "maximum must match lte=100")
		assert.InDelta(t, 0.5, *score.ExclusiveMinimum, 1e-9, "exclusiveMinimum must match gt=0.5")
		assert.InDelta(t, 99.5, *score.ExclusiveMaximum, 1e-9, "exclusiveMaximum must match lt=99.5")

		priority := s.Properties["priority"]
		assert.Equal(t, "integer", priority.Type, "Pointer to int unwraps to integer")
		assert.Equal(t, []any{int64(1), int64(2), int64(3)}, priority.Enum, "Integer oneof values must be typed integers")

		tags := s.Properties["tags"]
		require.NotNil(t, tags.MinItems, "Slice min maps to minItems")
		require.NotNil(t, tags.MaxItems, "Slice max maps to maxItems")
		assert.Equal(t, 1, *tags.MinItems, "minItems must match min=1")
		assert.Equal(t, 5, *tags.MaxItems, "maxItems must match max=5 (not overwritten by post-dive max=10)")
		assert.Equal(t, "required,min=1,max=5,dive,required,max=10", tags.Extra[validateExtKey], "x-validate keeps the entire raw rule string")
	})

	t.Run("OmitsRequiredWithoutValidateTag", func(t *testing.T) {
		type modelView struct {
			bun.BaseModel `bun:"table:demo"`
			orm.Model

			Title       string  `json:"title" label:"标题"`
			Description string  `json:"description,omitempty"`
			Note        *string `json:"note"`
			Hidden      string  `json:"-"`
		}

		w := newSchemaWalker()
		ref := w.describe(reflect.TypeFor[modelView]())
		key, _ := SchemaKeyFromRef(ref.Ref)
		s := w.schemas[key]

		assert.Empty(t, s.Required,
			"Fields without validate:required must not be marked required regardless of omitempty or pointer types")
		assert.Contains(t, s.Properties, "id", "Flattened orm.Model embed must contribute id")
		assert.Equal(t, "标题", s.Properties["title"].Title, "Fields without validate tags still preserve label as title")
		assert.NotContains(t, s.Properties, "BaseModel", "Empty bun.BaseModel embed must not produce a property")
		assert.NotContains(t, s.Properties, "Hidden", `json:"-" field must be skipped`)
	})
}

func TestSchemaWalkerEmbeddingCyclesAndShadowing(t *testing.T) {
	t.Run("TerminatesOnSelfAndMutualEmbeddingCycles", func(t *testing.T) {
		w := newSchemaWalker()

		selfRef := w.describe(reflect.TypeFor[SelfEmbedding]())
		selfKey, _ := SchemaKeyFromRef(selfRef.Ref)
		selfSchema := w.schemas[selfKey]
		assert.Equal(t, []string{"value"}, selfSchema.PropertyOrder, "Self-embedding pointer must contribute its field once")

		mutualRef := w.describe(reflect.TypeFor[MutualA]())
		mutualKey, _ := SchemaKeyFromRef(mutualRef.Ref)
		mutualSchema := w.schemas[mutualKey]
		assert.Equal(t, []string{"right", "left"}, mutualSchema.PropertyOrder, "Mutual embedding cycle must include each side once")

		_, err := json.Marshal(w.schemas)
		require.NoError(t, err, "Schemas produced from cyclic embeddings must marshal cleanly")
	})

	t.Run("TerminatesOnSelfReferentialField", func(t *testing.T) {
		w := newSchemaWalker()
		ref := w.describe(reflect.TypeFor[RecursiveNode]())
		key, _ := SchemaKeyFromRef(ref.Ref)
		node := w.schemas[key]

		require.Contains(t, node.Properties, "children", "Self-referential slice field must be present")
		assert.Equal(t, "array", node.Properties["children"].Type, "Children field must be an array")
		assert.Equal(t, ref.Ref, node.Properties["children"].Items.Ref, "Recursive item must reference the enclosing schema")
	})

	t.Run("DirectFieldShadowsEmbeddedAndFlattensUnexportedEmbed", func(t *testing.T) {
		w := newSchemaWalker()
		ref := w.describe(reflect.TypeFor[shadowingStruct]())
		key, _ := SchemaKeyFromRef(ref.Ref)
		s := w.schemas[key]

		assert.Equal(t, []string{"id", "code", "name"}, s.PropertyOrder,
			"Shadowed embedded field must be skipped in favor of the direct field without duplicate PropertyOrder")
		assert.Equal(t, "覆写名称", s.Properties["name"].Title, "Direct field metadata must override embedded field")
		assert.Equal(t, "编码", s.Properties["code"].Title, "Exported fields promoted from unexported embeds must be included")
		assert.Equal(t, []string{"name"}, s.Required, "Direct field required tag must take effect")

		_, err := json.Marshal(s)
		require.NoError(t, err, "Schema with shadowed field must marshal without duplicate PropertyOrder error")
	})

	t.Run("GenericPageSchemaRoundTripsJSON", func(t *testing.T) {
		w := newSchemaWalker()
		ref := w.describe(reflect.TypeFor[page.Page[RecursiveNode]]())

		key, ok := SchemaKeyFromRef(ref.Ref)
		require.True(t, ok, "Generic Page ref must decode cleanly")

		pageSchema := w.schemas[key]
		require.NotNil(t, pageSchema, "Generic Page schema must be recorded")
		assert.Equal(t, []string{"page", "size", "total", "items"}, pageSchema.PropertyOrder, "Page fields must preserve struct declaration order")
		assert.Empty(t, pageSchema.Required, "Page fields carry no validate:required tags and must not be marked required")
		assert.Equal(t, "array", pageSchema.Properties["items"].Type, "Page items must be an array")
		assert.Equal(t, SchemaRef(typeKey(reflect.TypeFor[RecursiveNode]())), pageSchema.Properties["items"].Items.Ref,
			"Page items must $ref the element struct")

		raw, err := json.Marshal(pageSchema)
		require.NoError(t, err, "Generic Page schema must marshal cleanly")

		var decoded jsonschema.Schema
		require.NoError(t, json.Unmarshal(raw, &decoded), "Marshaled schema must unmarshal back into jsonschema.Schema")
		assert.Equal(t, "object", decoded.Type, "Round-tripped schema must keep object type")
	})
}
