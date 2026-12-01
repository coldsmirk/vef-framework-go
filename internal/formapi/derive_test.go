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
	Children []TestCyclicNode `json:"children,omitempty" label:"子节点"`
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
	var res api.Resource
	if kind == api.KindREST {
		res = api.NewRESTResource(resource)
	} else {
		res = api.NewRPCResource(resource)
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

			sets := deriveRecordFieldSets(catalog, op.Result)
			assert.Equal(t, expectedRecordFields, sets.fields,
				"Record fields must unwrap array/page, include nested objects and sibling type reuse, skip arrays/maps, and fall back label to name")
			assert.Equal(t, []RecordField{
				{Path: "tags", Label: "tags"},
			}, sets.arrayFields, "Untitled array fields must be emitted with path fallback label")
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
		assert.Equal(t, []RecordField{
			{Path: "children", Label: "子节点"},
		}, sets.arrayFields, "Array field children must be emitted with its label for describe_operation")
		assert.True(t, sets.arrayKeys.Contains("children"), "Array field children must be recorded for childrenKey validation")

		desc := describeOperation(catalog, op)
		assert.Equal(t, sets.fields, desc.Fields, "describeOperation must expose derived scalar fields")
		assert.Equal(t, sets.arrayFields, desc.ArrayFields, "describeOperation must expose the same derived array fields")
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
				"items":    {Types: []string{"array", "null"}, Title: "Items"},
				"empty":    {Types: []string{"null"}},
			},
			PropertyOrder: []string{"nickname", "items", "empty"},
		}
		nullableSets := deriveRecordFieldSets(nil, nullableSchema)
		assert.Equal(t, []RecordField{
			{Path: "nickname", Label: "Nickname"},
		}, nullableSets.fields, "Nullable scalar type array must emit scalar field while null-only is skipped")
		assert.Equal(t, []RecordField{
			{Path: "items", Label: "Items"},
		}, nullableSets.arrayFields, "Nullable array type must emit array field alongside arrayKeys")
		assert.True(t, nullableSets.arrayKeys.Contains("items"), "Nullable array type must populate arrayKeys for childrenKey validation")

		anyListCatalog := apidesc.Describe([]*api.Operation{
			makeTestOp("demo/any", "list", api.KindRPC, true, reflect.TypeFor[[]any](), func(fiber.Ctx) error { return nil }, ""),
		})
		anyOp := anyListCatalog.Lookup(api.Identifier{Resource: "demo/any", Action: "list", Version: api.VersionV1})
		sets := deriveRecordFieldSets(anyListCatalog, anyOp.Result)
		assert.True(t, sets.open, "Array of unconstrained any must mark record field set open")
		assert.Empty(t, sets.fields, "Array of unconstrained any must emit no fields")
	})
}

func TestResolveEntry(t *testing.T) {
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
			"demo/rest-item", "get", api.KindREST, true, reflect.TypeFor[TestOwner](),
			func(fiber.Ctx) error { return nil },
			"demo.rest.query",
		),
		makeTestOp(
			"demo/open", "query", api.KindRPC, true, nil,
			func(fiber.Ctx, api.Params) error { return nil },
			"",
		),
	})

	t.Run("EligibilityPredicateAndMissingOrIneligibleOperations", func(t *testing.T) {
		missing := resolveEntry(catalog, Entry{Resource: "demo/missing", Action: "get", Version: api.VersionV1})
		assert.Equal(t, StatusOperationMissing, missing.status, "Missing op must resolve to operation_missing")
		assert.Nil(t, missing.op, "Missing op must leave op nil")
		assert.Empty(t, missing.params, "Missing op must not resolve params")
		assert.False(t, isCatalogableOperation(missing.op), "Nil op must not be catalogable")
		assert.ErrorIs(t, catalogEligibilityError(missing.op), ErrOperationNotFound, "Nil op error must be ErrOperationNotFound")

		rest := resolveEntry(catalog, Entry{Resource: "demo/rest-item", Action: "get", Version: api.VersionV1})
		assert.Equal(t, StatusNotReadOnly, rest.status, "REST op must resolve to not_read_only status")
		require.NotNil(t, rest.op, "REST op must still be returned for permission inspection")
		assert.False(t, isCatalogableOperation(rest.op), "REST op must not be catalogable")
		assert.ErrorIs(t, catalogEligibilityError(rest.op), ErrOperationNotRPC, "REST op error must be ErrOperationNotRPC")

		write := resolveEntry(catalog, Entry{Resource: "demo/employee", Action: "create", Version: api.VersionV1})
		assert.Equal(t, StatusNotReadOnly, write.status, "Non-read-only RPC op must resolve to not_read_only status")
		require.NotNil(t, write.op, "Non-read-only op must still be returned")
		assert.False(t, isCatalogableOperation(write.op), "Non-read-only op must not be catalogable")
		assert.ErrorIs(t, catalogEligibilityError(write.op), ErrOperationNotReadOnly, "Non-read-only op error must be ErrOperationNotReadOnly")

		healthy := resolveEntry(catalog, Entry{Resource: "demo/employee", Action: "find_page", Version: api.VersionV1})
		assert.Equal(t, StatusOK, healthy.status, "Catalogable op without params must resolve to ok")
		require.NotNil(t, healthy.op, "Catalogable op must be returned")
		assert.True(t, isCatalogableOperation(healthy.op), "Read-only RPC op must be catalogable")
		assert.NoError(t, catalogEligibilityError(healthy.op), "Read-only RPC op must produce nil eligibility error")
	})

	t.Run("MatchesAndClassifiesEachParamInOrder", func(t *testing.T) {
		entry := Entry{
			Resource: "demo/employee",
			Action:   "find_page",
			Version:  api.VersionV1,
			Params: []ParamConfig{
				{In: "params", Name: "tenantId", Label: "Custom Tenant"},
				{In: "meta", Name: "deptId"},
				{In: "body", Name: "tenantId"},
				{In: "params", Name: "   "},
				{In: "meta", Name: "removed_param"},
			},
		}

		res := resolveEntry(catalog, entry)
		assert.Equal(t, StatusParamsStale, res.status, "Any unmatched param must mark entry params_stale")
		require.Len(t, res.params, 5, "Every configured param must produce a resolution entry in order")

		assert.Equal(t, paramMatched, res.params[0].status, "Declared params field must match")
		assert.Equal(t, OperationParam{In: "params", Name: "tenantId", Title: "租户ID", Required: true, Type: "string"}, res.params[0].schema,
			"Matched param must carry its resolved schema metadata")

		assert.Equal(t, paramMatched, res.params[1].status, "Declared meta field must match")
		assert.Equal(t, OperationParam{In: "meta", Name: "deptId", Title: "部门", Required: true, Type: "string"}, res.params[1].schema,
			"Matched meta param must carry its resolved schema metadata")

		assert.Equal(t, paramChannelInvalid, res.params[2].status, "Unsupported channel must classify as paramChannelInvalid")
		assert.Equal(t, paramNameEmpty, res.params[3].status, "Blank name must classify as paramNameEmpty")
		assert.Equal(t, paramNotFound, res.params[4].status, "Unknown name on closed channel must classify as paramNotFound")
	})

	t.Run("HandlesOpenChannelsAndRejectsBlankParamNames", func(t *testing.T) {
		okRes := resolveEntry(catalog, Entry{
			Resource: "demo/open",
			Action:   "query",
			Version:  api.VersionV1,
			Params:   []ParamConfig{{In: "params", Name: "scene"}},
		})
		assert.Equal(t, StatusOK, okRes.status, "Non-empty param on open channel must resolve ok")
		require.Len(t, okRes.params, 1, "Single param must produce one resolution entry")
		assert.Equal(t, paramMatched, okRes.params[0].status, "Non-empty param on open channel must match")

		blankRes := resolveEntry(catalog, Entry{
			Resource: "demo/open",
			Action:   "query",
			Version:  api.VersionV1,
			Params:   []ParamConfig{{In: "params", Name: ""}},
		})
		assert.Equal(t, StatusParamsStale, blankRes.status, "Empty param name even on open channel must mark params_stale")
		require.Len(t, blankRes.params, 1, "Single param must produce one resolution entry")
		assert.Equal(t, paramNameEmpty, blankRes.params[0].status, "Empty param name on open channel must classify as paramNameEmpty")
	})
}

func TestDeriveCatalogAPI(t *testing.T) {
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

		res := resolveEntry(catalog, entry)
		assert.Equal(t, StatusParamsStale, res.status, "Missing param on closed channel must mark entry params_stale")
		require.NotNil(t, res.op, "Operation must be returned alongside stale status")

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
		res = resolveEntry(catalog, entry)
		assert.Equal(t, StatusOK, res.status, "Removing stale param must yield status ok")
	})

	t.Run("MissingAndNonReadOnlyEntriesAreSkippedInCatalog", func(t *testing.T) {
		missing := Entry{Resource: "demo/gone", Action: "find_all", Version: api.VersionV1, Label: "Gone"}
		assert.Equal(t, StatusOperationMissing, resolveEntry(catalog, missing).status, "Missing operation must report operation_missing")

		_, ok := deriveCatalogAPI(catalog, missing)
		assert.False(t, ok, "Missing operation must be omitted from find_catalog")

		writeOp := Entry{Resource: "demo/employee", Action: "create", Version: api.VersionV1, Label: "Create"}
		assert.Equal(t, StatusNotReadOnly, resolveEntry(catalog, writeOp).status, "Non-read-only operation must report not_read_only")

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

		assert.Equal(t, StatusOK, resolveEntry(catalog, entry).status, "Open params channel must accept arbitrary param names without marking stale")

		derived, ok := deriveCatalogAPI(catalog, entry)
		require.True(t, ok, "Healthy entry with undeclared result must appear in catalog")
		assert.Nil(t, derived.Fields, "Undeclared result must omit fields")
		require.Len(t, derived.Params, 1, "Open channel param must be emitted")
		assert.Equal(t, "customKey", derived.Params[0].Label, "Open channel param label falls back to name")
	})
}
