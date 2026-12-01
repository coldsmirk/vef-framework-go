package apidesc

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/page"
	"github.com/coldsmirk/vef-framework-go/timex"
)

// StampedParams carries self-marshaling and cyclic embedded types to verify
// manifest serialization handles every edge case safely.
type StampedParams struct {
	api.P

	Stamp   timex.DateTime `json:"stamp"`
	Nested  SelfEmbedding  `json:"nested"`
	Mutual  MutualA        `json:"mutual"`
	Comment string         `json:"comment"`
}

func stampedHandler(fiber.Ctx, StampedParams) error { return nil }

func TestBuildManifest(t *testing.T) {
	manifest := Build([]*api.Operation{
		testOperation("md/holiday", "create", &TestHandlerFunc{Value: reflect.ValueOf(directParamsHandler)}),
		testOperation("md/allowance", "find_page", &TestHandlerFunc{Factory: true, Value: reflect.ValueOf(findPageFactoryHandler)}, func(op *api.Operation) {
			op.ReadOnly = true
			op.Result = reflect.TypeFor[page.Page[HolidayView]]()
		}),
	})

	t.Run("DeclaresJSONSchemaDialect", func(t *testing.T) {
		assert.Equal(t, "https://json-schema.org/draft/2020-12/schema", manifest.JSONSchemaDialect,
			"Manifest must declare JSON Schema 2020-12 dialect at the top level")
	})

	t.Run("SortsResourcesByName", func(t *testing.T) {
		require.Len(t, manifest.Resources, 2, "Each resource must appear once")
		assert.Equal(t, "md/allowance", manifest.Resources[0].Name, "Resources must be ordered by name")
		assert.Equal(t, "md/holiday", manifest.Resources[1].Name, "Resources must be ordered by name")
	})

	t.Run("CarriesOperationContractAndSchemas", func(t *testing.T) {
		findOp := manifest.Resources[0].Operations[0]
		assert.Equal(t, "find_page", findOp.Action, "Action must match")
		assert.True(t, findOp.ReadOnly, "ReadOnly flag must be emitted in manifest")
		assert.Nil(t, findOp.Params, "find_page with meta search has no params schema")
		require.NotNil(t, findOp.Meta, "find_page must emit meta schema")
		require.Len(t, findOp.Meta.AllOf, 2, "find_page meta must combine Pageable and search struct via allOf")
		require.NotNil(t, findOp.Result, "find_page must emit result schema")

		createOp := manifest.Resources[1].Operations[0]
		assert.Equal(t, "create", createOp.Action, "Action must match")
		assert.False(t, createOp.ReadOnly, "Create operation must not be marked readOnly")
		assert.Equal(t, api.AuthStrategyBearer, createOp.Auth, "Auth strategy must match")
		assert.Equal(t, "md.holiday.query", createOp.Permission, "Permission must match")
		assert.True(t, createOp.Audit, "Audit flag must match")
		assert.Equal(t, int64(30000), createOp.TimeoutMs, "Timeout must be reported in milliseconds")
		assert.Equal(t, 100, createOp.RateLimit.Max, "RateLimit max must match")
		assert.Equal(t, int64(300000), createOp.RateLimit.PeriodMs, "RateLimit period must be in milliseconds")
		require.NotNil(t, createOp.Params, "Create operation must emit params schema")
		assert.Equal(t, SchemaRef(typeKey(reflect.TypeFor[HolidayParams]())), createOp.Params.Ref, "Params must $ref HolidayParams")
		assert.Nil(t, createOp.Result, "Undeclared result must be omitted")
	})

	t.Run("MarshalsToValidJSONWithoutLegacyTypesField", func(t *testing.T) {
		raw, err := json.MarshalIndent(manifest, "", "  ")
		require.NoError(t, err, "Manifest must marshal cleanly")

		var doc map[string]any
		require.NoError(t, json.Unmarshal(raw, &doc), "Marshaled manifest must be valid JSON")
		assert.Equal(t, JSONSchemaDialect, doc["jsonSchemaDialect"], "Manifest JSON must declare jsonSchemaDialect")
		assert.Contains(t, doc, "schemas", "Manifest must expose shared JSON Schemas under schemas")
		assert.NotContains(t, doc, "types", "Legacy types map must be completely removed")
	})
}

func TestBuildManifestIsByteStable(t *testing.T) {
	ops := []*api.Operation{
		testOperation("md/holiday", "update", &TestHandlerFunc{Value: reflect.ValueOf(directParamsHandler)}),
		testOperation("md/holiday", "create", &TestHandlerFunc{Value: reflect.ValueOf(directParamsHandler)}),
		testOperation("md/holiday", "find_page", &TestHandlerFunc{Factory: true, Value: reflect.ValueOf(findPageFactoryHandler)}, func(op *api.Operation) {
			op.ReadOnly = true
			op.Result = reflect.TypeFor[page.Page[HolidayView]]()
		}),
	}

	first, err := json.MarshalIndent(Build(ops), "", "  ")
	require.NoError(t, err, "First manifest marshal must succeed")

	second, err := json.MarshalIndent(Build([]*api.Operation{ops[2], ops[0], ops[1]}), "", "  ")
	require.NoError(t, err, "Second manifest marshal must succeed")

	assert.Equal(t, string(first), string(second), "Reordering input operations must produce byte-identical JSON")
}

func TestBuildManifestWithoutPayloads(t *testing.T) {
	manifest := Build([]*api.Operation{
		testOperation("sys/monitor", "get_cpu", &TestHandlerFunc{Value: reflect.ValueOf(func(fiber.Ctx) error { return nil })}),
	})

	op := manifest.Resources[0].Operations[0]
	assert.Nil(t, op.Params, "Operation with no params must omit params")
	assert.Nil(t, op.Meta, "Operation with no meta must omit meta")
	assert.Nil(t, op.Result, "Operation with no result must omit result")
	assert.Empty(t, manifest.Schemas, "Operation with no struct payloads must contribute no schemas")
}

func TestBuildManifestTerminatesOnEmbeddedCycles(t *testing.T) {
	manifest := Build([]*api.Operation{
		testOperation("md/stamped", "create", &TestHandlerFunc{Value: reflect.ValueOf(stampedHandler)}),
	})

	key := typeKey(reflect.TypeFor[StampedParams]())
	described := manifest.Schemas[key]
	require.NotNil(t, described, "StampedParams schema must be recorded")
	assert.Equal(t, `^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$`, described.Properties["stamp"].Pattern,
		"timex.DateTime must be described with its wire pattern instead of expanded")
	assert.NotContains(t, manifest.Schemas, typeKey(reflect.TypeFor[timex.DateTime]()),
		"Self-marshaling timex.DateTime must not appear in schemas table")

	_, err := json.Marshal(manifest)
	require.NoError(t, err, "Manifest with cyclic embedded structs must marshal cleanly")
}
