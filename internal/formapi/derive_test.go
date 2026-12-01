package formapi

import (
	"reflect"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/crud"
	"github.com/coldsmirk/vef-framework-go/formapi"
	"github.com/coldsmirk/vef-framework-go/internal/api/shared"
	"github.com/coldsmirk/vef-framework-go/internal/apidesc"
	"github.com/coldsmirk/vef-framework-go/page"
	"github.com/coldsmirk/vef-framework-go/timex"
)

type TestHandlerFunc struct {
	Factory bool
	Value   reflect.Value
}

func (h *TestHandlerFunc) IsFactory() bool { return h.Factory }

func (h *TestHandlerFunc) H() reflect.Value { return h.Value }

type TestAddress struct {
	City   string `json:"city" label:"城市"`
	Street string `json:"street"`
}

type TestOwner struct {
	ID   string `json:"id" label:"负责人ID"`
	Name string `json:"name" label:"负责人"`
}

type TestRecord struct {
	ID              string         `json:"id" label:"主键"`
	Name            string         `json:"name" label:"名称"`
	Active          bool           `json:"active" label:"是否启用"`
	CreatedAt       timex.DateTime `json:"createdAt" label:"创建时间"`
	Owner           TestOwner      `json:"owner"`
	BillingAddress  TestAddress    `json:"billingAddress"`
	ShippingAddress TestAddress    `json:"shippingAddress"`
	Tags            []string       `json:"tags"`
	Extra           map[string]any `json:"extra"`
}

type TestCyclicNode struct {
	ID       string           `json:"id" label:"节点ID"`
	Name     string           `json:"name" label:"节点名称"`
	Parent   *TestCyclicNode  `json:"parent,omitempty"`
	Children []TestCyclicNode `json:"children,omitempty"`
}

type TestMutualA struct {
	Code string       `json:"code" label:"编码"`
	B    *TestMutualB `json:"b,omitempty"`
}

type TestMutualB struct {
	Label string       `json:"label" label:"标签"`
	A     *TestMutualA `json:"a,omitempty"`
}

type TestQueryParams struct {
	api.P

	TenantID string `json:"tenantId" validate:"required" label:"租户ID"`
	Code     string `json:"code"`
}

type TestExtraParams struct {
	api.P

	Code  string `json:"code" validate:"required"`
	Scope string `json:"scope" label:"范围"`
}

type TestFilterMeta struct {
	crud.Sortable

	Keyword string `json:"keyword" label:"关键字"`
	DeptID  string `json:"deptId" validate:"required" label:"部门"`
}

func makeTestOp(resource, action string, kind api.Kind, readOnly bool, resultType reflect.Type, h any, perm string) *api.Operation {
	res := api.NewRPCResource(resource)
	if kind == api.KindREST {
		res = api.NewRESTResource(resource)
	}

	op := &api.Operation{
		Resource: resource,
		Action:   action,
		Version:  api.VersionV1,
		ReadOnly: readOnly,
		Result:   resultType,
		Handler:  &TestHandlerFunc{Value: reflect.ValueOf(h)},
		Meta: map[string]any{
			shared.MetaKeyResource: res,
		},
	}
	if perm != "" {
		op.Auth = &api.AuthConfig{
			Strategy: api.AuthStrategyBearer,
			Options:  map[string]any{shared.AuthOptionRequiredPermission: perm},
		}
	}

	return op
}

func TestResolveChannelInfo(t *testing.T) {
	catalog := apidesc.Describe([]*api.Operation{
		makeTestOp(
			"demo/merged", "query", api.KindRPC, true, reflect.TypeFor[TestRecord](),
			func(fiber.Ctx, TestQueryParams, TestExtraParams, page.Pageable, TestFilterMeta) error { return nil },
			"demo.merged.query",
		),
		makeTestOp(
			"demo/open", "query", api.KindRPC, true, nil,
			func(fiber.Ctx, api.Params, api.Meta) error { return nil },
			"",
		),
	})

	t.Run("MergesAllOfAndUnionsRequiredAcrossChannels", func(t *testing.T) {
		op := catalog.Lookup(api.Identifier{Resource: "demo/merged", Action: "query", Version: api.VersionV1})
		require.NotNil(t, op, "demo/merged.query must exist")

		paramsInfo := resolveChannelInfo(catalog, channelParams, op.Params)
		assert.False(t, paramsInfo.open, "Typed params channel must not be open")
		require.Len(t, paramsInfo.params, 3, "Merged allOf params must deduplicate overlapping code property")
		assert.Equal(
			t,
			OperationParam{In: "params", Name: "tenantId", Title: "租户ID", Required: true, Type: "string"},
			paramsInfo.params[0],
			"First param must preserve title, required, and type",
		)
		assert.Equal(
			t,
			OperationParam{In: "params", Name: "code", Title: "", Required: true, Type: "string"},
			paramsInfo.params[1],
			"Required from second allOf member must union onto shared property",
		)
		assert.Equal(
			t,
			OperationParam{In: "params", Name: "scope", Title: "范围", Required: false, Type: "string"},
			paramsInfo.params[2],
			"Unique property from second allOf member must be included",
		)

		metaInfo := resolveChannelInfo(catalog, channelMeta, op.Meta)
		assert.False(t, metaInfo.open, "Typed meta channel must not be open")
		assert.Contains(t, metaInfo.byName, "page", "Pageable must contribute page to meta")
		assert.Contains(t, metaInfo.byName, "size", "Pageable must contribute size to meta")
		assert.Contains(t, metaInfo.byName, "sort", "crud.Sortable must contribute sort to meta")
		assert.Equal(t, "关键字", metaInfo.byName["keyword"].Title, "Meta field title must be preserved")
		assert.True(t, metaInfo.byName["deptId"].Required, "Meta field required must reflect validate:required")
	})

	t.Run("DetectsOpenChannels", func(t *testing.T) {
		op := catalog.Lookup(api.Identifier{Resource: "demo/open", Action: "query", Version: api.VersionV1})
		require.NotNil(t, op, "demo/open.query must exist")

		paramsInfo := resolveChannelInfo(catalog, channelParams, op.Params)
		assert.True(t, paramsInfo.open, "Untyped api.Params must mark params channel open")
		assert.Empty(t, paramsInfo.params, "Open params channel has no fixed properties")

		metaInfo := resolveChannelInfo(catalog, channelMeta, op.Meta)
		assert.True(t, metaInfo.open, "Untyped api.Meta must mark meta channel open")
		assert.Empty(t, metaInfo.params, "Open meta channel has no fixed properties")
	})

	t.Run("PreservesKnownPropertiesOnPartiallyOpenChannel", func(t *testing.T) {
		mixedSchema := &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"tenantId": {Type: "string", Title: "Tenant ID"},
			},
			Required:             []string{"tenantId"},
			AdditionalProperties: new(jsonschema.Schema),
		}

		info := resolveChannelInfo(nil, channelParams, mixedSchema)
		assert.True(t, info.open, "Schema with permissive additionalProperties must be marked open")
		require.Len(t, info.params, 1, "Declared property must still be extracted")
		assert.Equal(t, OperationParam{In: "params", Name: "tenantId", Title: "Tenant ID", Required: true, Type: "string"}, info.byName["tenantId"],
			"Known property on an open schema must preserve title and required")
	})
}

func TestDeriveRecordFields(t *testing.T) {
	catalog := apidesc.Describe([]*api.Operation{
		makeTestOp("demo/one", "get", api.KindRPC, true, reflect.TypeFor[TestRecord](), func(fiber.Ctx) error { return nil }, ""),
		makeTestOp("demo/list", "find_all", api.KindRPC, true, reflect.TypeFor[[]TestRecord](), func(fiber.Ctx) error { return nil }, ""),
		makeTestOp("demo/page", "find_page", api.KindRPC, true, reflect.TypeFor[page.Page[TestRecord]](), func(fiber.Ctx) error { return nil }, ""),
		makeTestOp("demo/tree", "find_tree", api.KindRPC, true, reflect.TypeFor[[]TestCyclicNode](), func(fiber.Ctx) error { return nil }, ""),
		makeTestOp("demo/mutual", "get", api.KindRPC, true, reflect.TypeFor[TestMutualA](), func(fiber.Ctx) error { return nil }, ""),
		makeTestOp("demo/prim", "list", api.KindRPC, true, reflect.TypeFor[[]string](), func(fiber.Ctx) error { return nil }, ""),
		makeTestOp("demo/undeclared", "get", api.KindRPC, true, nil, func(fiber.Ctx) error { return nil }, ""),
	})

	expectedRecordFields := []RecordField{
		{Path: "id", Label: "主键"},
		{Path: "name", Label: "名称"},
		{Path: "active", Label: "是否启用"},
		{Path: "createdAt", Label: "创建时间"},
		{Path: "owner.id", Label: "负责人ID"},
		{Path: "owner.name", Label: "负责人"},
		{Path: "billingAddress.city", Label: "城市"},
		{Path: "billingAddress.street", Label: "street"},
		{Path: "shippingAddress.city", Label: "城市"},
		{Path: "shippingAddress.street", Label: "street"},
	}

	for _, tc := range []struct {
		name     string
		resource string
		action   string
	}{
		{"DirectStruct", "demo/one", "get"},
		{"ArrayOfStruct", "demo/list", "find_all"},
		{"PageOfStruct", "demo/page", "find_page"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := catalog.Lookup(api.Identifier{Resource: tc.resource, Action: tc.action, Version: api.VersionV1})
			require.NotNil(t, op, "Operation must exist")

			fields := deriveRecordFields(catalog, op.Result)
			assert.Equal(t, expectedRecordFields, fields,
				"Record fields must unwrap array/page, include nested objects and sibling type reuse, skip arrays/maps, and fall back label to name")
		})
	}

	t.Run("TruncatesSelfReferentialAndRecordsArrayKeys", func(t *testing.T) {
		op := catalog.Lookup(api.Identifier{Resource: "demo/tree", Action: "find_tree", Version: api.VersionV1})
		require.NotNil(t, op, "demo/tree.find_tree must exist")

		sets := deriveRecordFieldSets(catalog, op.Result)
		assert.Equal(t, []RecordField{
			{Path: "id", Label: "节点ID"},
			{Path: "name", Label: "节点名称"},
		}, sets.fields, "Self-referential Parent must truncate and array Children must be excluded from scalar fields")
		assert.True(t, sets.arrayKeys.Contains("children"), "Array field children must be recorded for childrenKey validation")
	})

	t.Run("TruncatesMutualCycles", func(t *testing.T) {
		op := catalog.Lookup(api.Identifier{Resource: "demo/mutual", Action: "get", Version: api.VersionV1})
		require.NotNil(t, op, "demo/mutual.get must exist")

		fields := deriveRecordFields(catalog, op.Result)
		assert.Equal(t, []RecordField{
			{Path: "code", Label: "编码"},
			{Path: "b.label", Label: "标签"},
		}, fields, "Mutual recursion A -> B -> A must emit B's scalars once and truncate back-edge to A")
	})

	t.Run("ReturnsNilForPrimitiveAndUndeclaredResults", func(t *testing.T) {
		primOp := catalog.Lookup(api.Identifier{Resource: "demo/prim", Action: "list", Version: api.VersionV1})
		assert.Empty(t, deriveRecordFields(catalog, primOp.Result), "Primitive element array must produce no record fields")

		undeclaredOp := catalog.Lookup(api.Identifier{Resource: "demo/undeclared", Action: "get", Version: api.VersionV1})
		assert.Nil(t, deriveRecordFields(catalog, undeclaredOp.Result), "Undeclared result must return nil fields")
	})

	t.Run("HandlesNullableScalarTypesAndUnconstrainedRecords", func(t *testing.T) {
		nullableSchema := &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"nickname": {Types: []string{"string", "null"}, Title: "Nickname"},
				"empty":    {Types: []string{"null"}},
			},
			PropertyOrder: []string{"nickname", "empty"},
		}
		assert.Equal(t, []RecordField{
			{Path: "nickname", Label: "Nickname"},
		}, deriveRecordFields(nil, nullableSchema), "Nullable scalar type array must emit scalar field while null-only is skipped")

		anyListCatalog := apidesc.Describe([]*api.Operation{
			makeTestOp("demo/any", "list", api.KindRPC, true, reflect.TypeFor[[]any](), func(fiber.Ctx) error { return nil }, ""),
		})
		anyOp := anyListCatalog.Lookup(api.Identifier{Resource: "demo/any", Action: "list", Version: api.VersionV1})
		sets := deriveRecordFieldSets(anyListCatalog, anyOp.Result)
		assert.True(t, sets.open, "Array of unconstrained any must mark record field set open")
		assert.Empty(t, sets.fields, "Array of unconstrained any must emit no fields")
	})
}

func TestEvaluateEntryStatusAndDeriveCatalogAPI(t *testing.T) {
	catalog := apidesc.Describe([]*api.Operation{
		makeTestOp(
			"demo/employee", "find_page", api.KindRPC, true, reflect.TypeFor[page.Page[TestOwner]](),
			func(fiber.Ctx, TestQueryParams, TestFilterMeta) error { return nil },
			"demo.employee.query",
		),
		makeTestOp(
			"demo/employee", "create", api.KindRPC, false, nil,
			func(fiber.Ctx, TestQueryParams) error { return nil },
			"demo.employee.create",
		),
		makeTestOp(
			"demo/no_result", "ping", api.KindRPC, true, nil,
			func(fiber.Ctx, api.Params) error { return nil },
			"",
		),
	})

	t.Run("HealthyAndStaleParams", func(t *testing.T) {
		dv := formapi.DynamicValue{Kind: formapi.DynamicValueReference, Path: "$applicant.departmentId"}
		entry := Entry{
			Resource:    "demo/employee",
			Action:      "find_page",
			Version:     api.VersionV1,
			Label:       "员工列表",
			Description: "查询员工",
			GroupName:   "人事",
			Mapping:     &formapi.OptionMapping{LabelKey: " name ", ValueKey: " id "},
			Params: []ParamConfig{
				{In: "params", Name: "tenantId", Label: "自定义租户", DefaultValue: &dv},
				{In: "params", Name: "code"},
				{In: "meta", Name: "deptId"},
				{In: "meta", Name: "removed_param"},
			},
			IsEnabled: true,
		}

		status, op := evaluateEntryStatus(catalog, entry)
		assert.Equal(t, StatusParamsStale, status, "Missing param on closed channel must mark entry params_stale")
		require.NotNil(t, op, "Operation must be returned alongside stale status")

		derived, ok := deriveCatalogAPI(catalog, entry)
		require.True(t, ok, "Stale params must still emit the catalog entry while dropping stale parameters")
		assert.Equal(t, "员工列表", derived.Label, "Label must match entry")
		assert.Equal(t, "人事", derived.Group, "Group must map from GroupName")
		assert.Equal(t, &formapi.OptionMapping{LabelKey: "name", ValueKey: "id"}, derived.Mapping, "Mapping must be normalized")
		require.Len(t, derived.Params, 3, "Stale parameter must be dropped from derived catalog params")
		assert.Equal(t, CatalogParam{In: "params", Name: "tenantId", Label: "自定义租户", Required: true, DefaultValue: &dv}, derived.Params[0], "Entry label overrides schema title")
		assert.Equal(t, CatalogParam{In: "params", Name: "code", Label: "code", Required: false}, derived.Params[1], "Untitled param falls back to name")
		assert.Equal(t, CatalogParam{In: "meta", Name: "deptId", Label: "部门", Required: true}, derived.Params[2], "Blank entry label falls back to schema title and preserves required")
		assert.Equal(t, []RecordField{
			{Path: "id", Label: "负责人ID"},
			{Path: "name", Label: "负责人"},
		}, derived.Fields, "Derived fields must match record schema")

		entry.Params = entry.Params[:3]
		status, _ = evaluateEntryStatus(catalog, entry)
		assert.Equal(t, StatusOK, status, "Removing stale param must yield status ok")
	})

	t.Run("MissingAndNonReadOnlyEntriesAreSkippedInCatalog", func(t *testing.T) {
		missing := Entry{Resource: "demo/gone", Action: "find_all", Version: api.VersionV1, Label: "Gone"}
		status, _ := evaluateEntryStatus(catalog, missing)
		assert.Equal(t, StatusOperationMissing, status, "Missing operation must report operation_missing")

		_, ok := deriveCatalogAPI(catalog, missing)
		assert.False(t, ok, "Missing operation must be omitted from find_catalog")

		writeOp := Entry{Resource: "demo/employee", Action: "create", Version: api.VersionV1, Label: "Create"}
		status, _ = evaluateEntryStatus(catalog, writeOp)
		assert.Equal(t, StatusNotReadOnly, status, "Non-read-only operation must report not_read_only")

		_, ok = deriveCatalogAPI(catalog, writeOp)
		assert.False(t, ok, "Non-read-only operation must be omitted from find_catalog")
	})

	t.Run("OpenChannelAndUndeclaredResult", func(t *testing.T) {
		entry := Entry{
			Resource: "demo/no_result",
			Action:   "ping",
			Version:  api.VersionV1,
			Label:    "开放查询",
			Params:   []ParamConfig{{In: "params", Name: "customKey"}},
		}

		status, _ := evaluateEntryStatus(catalog, entry)
		assert.Equal(t, StatusOK, status, "Open params channel must accept arbitrary param names without marking stale")

		derived, ok := deriveCatalogAPI(catalog, entry)
		require.True(t, ok, "Healthy entry with undeclared result must appear in catalog")
		assert.Nil(t, derived.Fields, "Undeclared result must omit fields")
		require.Len(t, derived.Params, 1, "Open channel param must be emitted")
		assert.Equal(t, "customKey", derived.Params[0].Label, "Open channel param label falls back to name")
	})
}
