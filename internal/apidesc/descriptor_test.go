package apidesc

import (
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/crud"
	"github.com/coldsmirk/vef-framework-go/internal/api/shared"
	"github.com/coldsmirk/vef-framework-go/mold"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/page"
)

// TestHandlerFunc mimics the resolver's handler.Func wrapper for unit tests.
type TestHandlerFunc struct {
	Factory bool
	Value   reflect.Value
}

func (h *TestHandlerFunc) IsFactory() bool { return h.Factory }

func (h *TestHandlerFunc) H() reflect.Value { return h.Value }

// ScheduleSpec is a nested struct shared across test payloads.
type ScheduleSpec struct {
	StartsAt time.Time `json:"startsAt" validate:"required"`
	EveryMs  int64     `json:"everyMs"`
}

// HolidayParams is a request payload embedding api.P.
type HolidayParams struct {
	api.P

	ID       string       `json:"id"`
	Name     string       `json:"name" validate:"required,max=128" label:"名称"`
	Remark   *string      `json:"remark,omitempty" validate:"omitempty" label:"备注"`
	Schedule ScheduleSpec `json:"schedule"`
	Tags     []string     `json:"tags,omitempty"`
	Ignored  string       `json:"-"`
	//nolint:unused // verifies unexported fields are excluded
	internal string
}

// ExtraParams is a second api.P struct used to verify allOf composition on params.
type ExtraParams struct {
	api.P

	Reason string `json:"reason" validate:"required" label:"原因"`
}

// HolidaySearch embeds crud.Sortable (which embeds api.M), matching real CRUD search structs.
type HolidaySearch struct {
	crud.Sortable

	Keyword string `json:"keyword" label:"关键字"`
	Enabled *bool  `json:"enabled" label:"是否启用"`
}

// HolidayView is a model/view returned by read endpoints.
type HolidayView struct {
	ID       string       `json:"id" label:"主键"`
	Name     string       `json:"name" label:"名称"`
	Schedule ScheduleSpec `json:"schedule"`
	Remark   *string      `json:"remark,omitempty"`
}

func directParamsHandler(fiber.Ctx, HolidayParams) error { return nil }

func multiParamsHandler(fiber.Ctx, HolidayParams, ExtraParams) error { return nil }

func rawParamsHandler(fiber.Ctx, api.Params) error { return nil }

func rawMetaHandler(fiber.Ctx, HolidayParams, api.Meta) error { return nil }

func findPageFactoryHandler(orm.DB) (func(fiber.Ctx, orm.DB, mold.Transformer, page.Pageable, HolidaySearch, api.Meta) error, error) {
	return nil, nil
}

func findOptionsFactoryHandler(orm.DB) (func(fiber.Ctx, orm.DB, crud.DataOptionConfig, HolidaySearch, api.Meta) error, error) {
	return nil, nil
}

func testOperation(resource, action string, h any, opts ...func(*api.Operation)) *api.Operation {
	op := &api.Operation{
		Resource: resource,
		Action:   action,
		Version:  api.VersionV1,
		Auth: &api.AuthConfig{
			Strategy: api.AuthStrategyBearer,
			Options:  map[string]any{shared.AuthOptionRequiredPermission: "md.holiday.query"},
		},
		Timeout:     30 * time.Second,
		RateLimit:   &api.RateLimitConfig{Max: 100, Period: 5 * time.Minute},
		EnableAudit: true,
		Handler:     h,
		Meta: map[string]any{
			shared.MetaKeyResource: api.NewRPCResource(resource),
		},
	}

	for _, opt := range opts {
		opt(op)
	}

	return op
}

func TestDescribeCatalog(t *testing.T) {
	catalog := Describe([]*api.Operation{
		testOperation("md/holiday", "create", &TestHandlerFunc{Value: reflect.ValueOf(directParamsHandler)}),
		testOperation("md/holiday", "create_with_reason", &TestHandlerFunc{Value: reflect.ValueOf(multiParamsHandler)}),
		testOperation("md/holiday", "delete", &TestHandlerFunc{Value: reflect.ValueOf(rawParamsHandler)}),
		testOperation("md/holiday", "find_all_raw_meta", &TestHandlerFunc{Value: reflect.ValueOf(rawMetaHandler)}, func(op *api.Operation) {
			op.ReadOnly = true
			op.Result = reflect.TypeFor[[]HolidayView]()
		}),
		testOperation("md/holiday", "find_page", &TestHandlerFunc{Factory: true, Value: reflect.ValueOf(findPageFactoryHandler)}, func(op *api.Operation) {
			op.ReadOnly = true
			op.Result = reflect.TypeFor[page.Page[HolidayView]]()
		}),
		testOperation("md/holiday", "find_options", &TestHandlerFunc{Factory: true, Value: reflect.ValueOf(findOptionsFactoryHandler)}, func(op *api.Operation) {
			op.ReadOnly = true
			op.Result = reflect.TypeFor[[]crud.DataOption]()
		}),
	})

	t.Run("LookupAndOperationsOrder", func(t *testing.T) {
		ops := catalog.Operations()
		require.Len(t, ops, 6, "All registered operations must appear in the catalog")
		assert.Equal(t, "create", ops[0].Action, "Operations must be ordered by identifier")
		assert.Equal(t, "rpc", ops[0].Kind, "Resource kind must be extracted from operation metadata")

		found := catalog.Lookup(api.Identifier{Resource: "md/holiday", Action: "find_page", Version: api.VersionV1})
		require.NotNil(t, found, "Lookup must find an existing operation by identifier")
		assert.True(t, found.ReadOnly, "ReadOnly declaration must be preserved")
		assert.Equal(t, "md.holiday.query", found.Permission, "Permission must be extracted from auth options")

		missing := catalog.Lookup(api.Identifier{Resource: "md/holiday", Action: "unknown", Version: api.VersionV1})
		assert.Nil(t, missing, "Lookup must return nil for unknown identifiers")
	})

	t.Run("ComposesMultipleMetaStructsWithAllOf", func(t *testing.T) {
		op := catalog.Lookup(api.Identifier{Resource: "md/holiday", Action: "find_page", Version: api.VersionV1})
		require.NotNil(t, op, "find_page must exist")
		assert.Nil(t, op.Params, "find_page with api.M search struct must have no params schema")
		require.NotNil(t, op.Meta, "find_page must have a meta schema")
		require.Len(t, op.Meta.AllOf, 2, "Pageable and HolidaySearch must combine via allOf without redundant open object for api.Meta")

		pageableSchema := catalog.ResolveRef(op.Meta.AllOf[0].Ref)
		require.NotNil(t, pageableSchema, "First allOf member must resolve to page.Pageable")
		assert.Contains(t, pageableSchema.Properties, "page", "Pageable must expose page")
		assert.Contains(t, pageableSchema.Properties, "size", "Pageable must expose size")

		searchSchema := catalog.ResolveRef(op.Meta.AllOf[1].Ref)
		require.NotNil(t, searchSchema, "Second allOf member must resolve to HolidaySearch")
		assert.Contains(t, searchSchema.Properties, "sort", "Flattened crud.Sortable must contribute sort")
		assert.Contains(t, searchSchema.Properties, "keyword", "HolidaySearch must contribute keyword")
		assert.Equal(t, "关键字", searchSchema.Properties["keyword"].Title, "Search field label must map to title")
	})

	t.Run("ComposesMultipleParamsStructsWithAllOf", func(t *testing.T) {
		op := catalog.Lookup(api.Identifier{Resource: "md/holiday", Action: "create_with_reason", Version: api.VersionV1})
		require.NotNil(t, op, "create_with_reason must exist")
		require.NotNil(t, op.Params, "Params schema must be present")
		require.Len(t, op.Params.AllOf, 2, "Multiple api.P parameters must combine via allOf")
		assert.NotNil(t, catalog.Resolve(op.Params.AllOf[0]), "First params ref must resolve")
		assert.NotNil(t, catalog.Resolve(op.Params.AllOf[1]), "Second params ref must resolve")
	})

	t.Run("DescribesUntypedParamsAndMetaAsOpenObjects", func(t *testing.T) {
		delOp := catalog.Lookup(api.Identifier{Resource: "md/holiday", Action: "delete", Version: api.VersionV1})
		require.NotNil(t, delOp, "delete must exist")
		require.NotNil(t, delOp.Params, "Untyped api.Params must produce a schema")
		assert.Equal(t, "object", delOp.Params.Type, "Untyped api.Params must be an object")
		assert.NotNil(t, delOp.Params.AdditionalProperties, "Untyped api.Params must be an open object")
		assert.Nil(t, delOp.Meta, "delete reads no meta")

		rawMetaOp := catalog.Lookup(api.Identifier{Resource: "md/holiday", Action: "find_all_raw_meta", Version: api.VersionV1})
		require.NotNil(t, rawMetaOp, "find_all_raw_meta must exist")
		require.NotNil(t, rawMetaOp.Meta, "Untyped api.Meta alone must produce a schema")
		assert.Equal(t, "object", rawMetaOp.Meta.Type, "Untyped api.Meta must be an object")
		assert.NotNil(t, rawMetaOp.Meta.AdditionalProperties, "Untyped api.Meta must be an open object")
	})

	t.Run("DescribesResultSchemasAndOmitsUndeclaredResult", func(t *testing.T) {
		createOp := catalog.Lookup(api.Identifier{Resource: "md/holiday", Action: "create", Version: api.VersionV1})
		assert.Nil(t, createOp.Result, "Operation without declared Result must have nil Result schema")

		pageOp := catalog.Lookup(api.Identifier{Resource: "md/holiday", Action: "find_page", Version: api.VersionV1})
		require.NotNil(t, pageOp.Result, "find_page must describe its Page[HolidayView] result")
		pageSchema := catalog.Resolve(pageOp.Result)
		require.NotNil(t, pageSchema, "Page result ref must resolve in catalog")
		assert.Equal(t, []string{"page", "size", "total", "items"}, pageSchema.PropertyOrder, "Page result must expose page, size, total, and items")
		assert.Empty(t, pageSchema.Required, "Page result has no validate:required tags")

		itemSchema := catalog.Resolve(pageSchema.Properties["items"].Items)
		require.NotNil(t, itemSchema, "Page items ref must resolve to HolidayView")
		assert.Equal(t, []string{"id", "name", "schedule", "remark"}, itemSchema.PropertyOrder, "HolidayView result must expose all JSON fields")
		assert.Empty(t, itemSchema.Required, "HolidayView fields carry no validate:required tags")

		optOp := catalog.Lookup(api.Identifier{Resource: "md/holiday", Action: "find_options", Version: api.VersionV1})
		require.NotNil(t, optOp.Result, "find_options must describe its []DataOption result")
		assert.Equal(t, "array", optOp.Result.Type, "[]DataOption result must be an array")

		optionItem := catalog.Resolve(optOp.Result.Items)
		require.NotNil(t, optionItem, "DataOption item ref must resolve in catalog")
		assert.Contains(t, optionItem.Properties, "label", "DataOption must expose label")
		assert.Contains(t, optionItem.Properties, "value", "DataOption must expose value")
		assert.Empty(t, optionItem.Required, "DataOption fields carry no validate:required tags")
	})

	t.Run("ConcurrentReadOnlyQueriesAreSafe", func(t *testing.T) {
		id := api.Identifier{Resource: "md/holiday", Action: "find_page", Version: api.VersionV1}

		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for range 50 {
					op := catalog.Lookup(id)
					require.NotNil(t, op, "Concurrent Lookup must find find_page")
					require.NotNil(t, catalog.Resolve(op.Result), "Concurrent Resolve must resolve result ref")
				}
			})
		}

		wg.Wait()
	})
}

func TestDescribeCanonicalSchemaAcrossChannelsAndOrder(t *testing.T) {
	// ScheduleSpec appears in HolidayParams (request) and HolidayView (result).
	// Every Go type must produce the exact same schema whether it appears only in
	// a result, only in a request, or in both regardless of registration order.
	resultOnlyOp := testOperation("a/first", "read", &TestHandlerFunc{Value: reflect.ValueOf(func(fiber.Ctx) error { return nil })}, func(op *api.Operation) {
		op.ReadOnly = true
		op.Result = reflect.TypeFor[HolidayView]()
	})
	requestOnlyOp := testOperation("z/last", "write", &TestHandlerFunc{Value: reflect.ValueOf(directParamsHandler)})

	resultOnly := Describe([]*api.Operation{resultOnlyOp})
	requestOnly := Describe([]*api.Operation{requestOnlyOp})
	resultThenRequest := Describe([]*api.Operation{resultOnlyOp, requestOnlyOp})
	requestThenResult := Describe([]*api.Operation{requestOnlyOp, resultOnlyOp})

	specKey := typeKey(reflect.TypeFor[ScheduleSpec]())
	expected := resultOnly.Schema(specKey)
	require.NotNil(t, expected, "ScheduleSpec schema must be present")
	assert.Equal(t, []string{"startsAt"}, expected.Required,
		"Required must derive strictly from validate:required even when ScheduleSpec appears only in a result")
	assert.Equal(t, expected, requestOnly.Schema(specKey), "Request-only catalog must produce identical ScheduleSpec schema")
	assert.Equal(t, expected, resultThenRequest.Schema(specKey), "Result-then-request catalog must produce identical ScheduleSpec schema")
	assert.Equal(t, expected, requestThenResult.Schema(specKey), "Request-then-result catalog must produce identical ScheduleSpec schema")
}
