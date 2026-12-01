package formapi_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	vef "github.com/coldsmirk/vef-framework-go"
	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/crud"
	"github.com/coldsmirk/vef-framework-go/internal/apidesc"
	"github.com/coldsmirk/vef-framework-go/internal/apptest"
	iformapi "github.com/coldsmirk/vef-framework-go/internal/formapi"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/result"
	"github.com/coldsmirk/vef-framework-go/security"
)

type FormAPIPermissionChecker struct{}

func (FormAPIPermissionChecker) HasPermission(_ context.Context, p *security.Principal, permission string) (bool, error) {
	switch p.ID {
	case "admin":
		return permission == "sys.form_api.query" || permission == "sys.form_api.manage", nil
	case "designer":
		return permission == "sys.form_api.query", nil
	default:
		return false, nil
	}
}

type DemoDeptRef struct {
	ID   string `json:"id" label:"部门ID"`
	Name string `json:"name" label:"部门名称"`
}

type DemoEmployee struct {
	orm.BaseModel `bun:"table:demo_employee,alias:de"`
	orm.Model

	Name       string      `json:"name" label:"姓名"`
	EmployeeNo string      `json:"employeeNo" label:"工号"`
	Disabled   bool        `json:"disabled" label:"是否停用"`
	Dept       DemoDeptRef `json:"dept"`
}

type DemoEmployeeSearch struct {
	crud.Sortable

	Keyword string `json:"keyword" label:"关键字"`
	DeptID  string `json:"deptId" label:"部门ID"`
}

type DemoEmployeeCreateParams struct {
	api.P

	Name string `json:"name" validate:"required" label:"姓名"`
}

type DemoEmployeeResource struct {
	api.Resource

	crud.FindPage[DemoEmployee, DemoEmployeeSearch]
	crud.FindOptions[DemoEmployee, DemoEmployeeSearch]
	crud.Create[DemoEmployee, DemoEmployeeCreateParams]
}

func newDemoEmployeeResource() api.Resource {
	return &DemoEmployeeResource{
		Resource: api.NewRPCResource("demo/employee"),
		FindPage: crud.NewFindPage[DemoEmployee, DemoEmployeeSearch]().
			RequiredPermission("demo.employee.query"),
		FindOptions: crud.NewFindOptions[DemoEmployee, DemoEmployeeSearch]().
			RequiredPermission("demo.employee.query"),
		Create: crud.NewCreate[DemoEmployee, DemoEmployeeCreateParams]().
			RequiredPermission("demo.employee.create"),
	}
}

type DemoDepartment struct {
	orm.BaseModel `bun:"table:demo_department,alias:dd"`
	orm.Model

	Name     string           `json:"name" label:"部门名称"`
	ParentID string           `json:"parentId" label:"上级部门ID"`
	Children []DemoDepartment `json:"children,omitempty" bun:"-" label:"下级部门"`
}

type DemoDepartmentSearch struct {
	crud.Sortable

	Keyword string `json:"keyword" search:"contains,column=name" label:"关键字"`
}

type DemoDepartmentResource struct {
	api.Resource

	crud.FindTree[DemoDepartment, DemoDepartmentSearch]
}

func newDemoDepartmentResource() api.Resource {
	return &DemoDepartmentResource{
		Resource: api.NewRPCResource("demo/department"),
		FindTree: crud.NewFindTree[DemoDepartment, DemoDepartmentSearch](func(flat []DemoDepartment) []DemoDepartment { return flat }).
			RequiredPermission("demo.department.query"),
	}
}

type DemoLookupParams struct {
	api.P

	Code            string `json:"code" validate:"required" label:"编码"`
	IncludeInactive bool   `json:"includeInactive" label:"包含停用"`
}

type DemoLookupMeta struct {
	api.M

	DepartmentID string `json:"departmentId" label:"所属部门"`
}

type DemoLookupRecord struct {
	ID    string      `json:"id" label:"主键"`
	Title string      `json:"title" label:"标题"`
	Dept  DemoDeptRef `json:"dept"`
}

type DemoLookupResource struct {
	api.Resource
}

func newDemoLookupResource() api.Resource {
	return &DemoLookupResource{
		Resource: api.NewRPCResource(
			"demo/lookup",
			api.WithOperations(
				api.OperationSpec{
					Action:             "get_detail",
					RequiredPermission: "demo.lookup.query",
					ReadOnly:           true,
					Result:             reflect.TypeFor[DemoLookupRecord](),
				},
				api.OperationSpec{
					Action:             "raw_query",
					RequiredPermission: "demo.lookup.query",
					ReadOnly:           true,
				},
			),
		),
	}
}

func (*DemoLookupResource) GetDetail(ctx fiber.Ctx, _ DemoLookupParams, _ DemoLookupMeta) error {
	return result.Ok(DemoLookupRecord{}).Response(ctx)
}

func (*DemoLookupResource) RawQuery(ctx fiber.Ctx, _ api.Params) error {
	return result.Ok([]any{}).Response(ctx)
}

type DemoRESTResource struct {
	api.Resource
}

func newDemoRESTResource() api.Resource {
	return &DemoRESTResource{
		Resource: api.NewRESTResource(
			"demo/rest-item",
			api.WithOperations(api.OperationSpec{
				Action:   "get",
				Handler:  "Get",
				ReadOnly: true,
				Result:   reflect.TypeFor[[]DemoLookupRecord](),
			}),
		),
	}
}

func (*DemoRESTResource) Get(ctx fiber.Ctx) error {
	return result.Ok([]DemoLookupRecord{}).Response(ctx)
}

func TestFormAPIResourceIntegration(t *testing.T) {
	var (
		appSuite  apptest.Suite
		apiEngine api.Engine
		db        orm.DB
	)

	appSuite.SetT(t)
	appSuite.SetupApp(
		vef.FormAPIModule,
		fx.Replace(&config.FormAPIConfig{AutoMigrate: true}),
		fx.Decorate(func() security.PermissionChecker { return FormAPIPermissionChecker{} }),
		vef.ProvideAPIResource(newDemoEmployeeResource),
		vef.ProvideAPIResource(newDemoDepartmentResource),
		vef.ProvideAPIResource(newDemoLookupResource),
		vef.ProvideAPIResource(newDemoRESTResource),
		fx.Populate(&apiEngine, &db),
	)
	t.Cleanup(appSuite.TearDownApp)

	adminToken := appSuite.GenerateToken(security.NewUser("admin", "Admin"))
	designerToken := appSuite.GenerateToken(security.NewUser("designer", "Designer"))
	guestToken := appSuite.GenerateToken(security.NewUser("guest", "Guest"))

	call := func(action, token string, params api.Params, meta api.Meta) result.Result {
		return appSuite.ReadResult(appSuite.MakeRPCRequestWithToken(api.Request{
			Resource: "sys/form_api",
			Action:   action,
			Version:  api.VersionV1,
			Params:   params,
			Meta:     meta,
		}, token))
	}

	t.Run("DeclaresReadOnlyResultAndAuditOnOwnOperations", func(t *testing.T) {
		inspector, ok := apiEngine.(api.EngineInspector)
		require.True(t, ok, "Engine must implement EngineInspector")

		descCatalog := apidesc.Describe(inspector.Operations())

		for _, action := range []string{"find_page", "find_candidates", "describe_operation", "find_catalog"} {
			op := descCatalog.Lookup(api.Identifier{Resource: "sys/form_api", Action: action, Version: api.VersionV1})
			require.NotNil(t, op, "sys/form_api.%s must be registered", action)
			assert.True(t, op.ReadOnly, "sys/form_api.%s must declare ReadOnly", action)
			assert.NotNil(t, op.Result, "sys/form_api.%s must declare Result", action)
		}

		for _, action := range []string{"create", "update", "delete", "toggle_enabled"} {
			op := descCatalog.Lookup(api.Identifier{Resource: "sys/form_api", Action: action, Version: api.VersionV1})
			require.NotNil(t, op, "sys/form_api.%s must be registered", action)
			assert.False(t, op.ReadOnly, "sys/form_api.%s must not declare ReadOnly", action)
			assert.True(t, op.Audit, "sys/form_api.%s must enable audit logging", action)
		}

		updateOp := descCatalog.Lookup(api.Identifier{Resource: "sys/form_api", Action: "update", Version: api.VersionV1})
		require.NotNil(t, updateOp.Params, "sys/form_api.update must preserve its typed SaveParams schema")
		assert.NotEmpty(t, updateOp.Params.Ref, "sys/form_api.update params must reference SaveParams rather than collapsing to an open object")
	})

	t.Run("EnforcesPermissionsAcrossActions", func(t *testing.T) {
		assert.False(t, call("find_catalog", "", nil, nil).IsOk(), "Unauthenticated call must be rejected")
		assert.Equal(t, result.ErrCodeAccessDenied, call("find_catalog", guestToken, nil, nil).Code, "User without query permission cannot call find_catalog")
		assert.Equal(t, result.ErrCodeAccessDenied, call("find_page", guestToken, nil, nil).Code, "User without query permission cannot call find_page")

		assert.True(t, call("find_catalog", designerToken, nil, nil).IsOk(), "Designer with query permission can read find_catalog")
		assert.True(t, call("find_page", designerToken, nil, nil).IsOk(), "Designer with query permission can read find_page")

		for _, manageAction := range []string{"find_candidates", "describe_operation", "create", "update", "delete", "toggle_enabled"} {
			assert.Equal(t, result.ErrCodeAccessDenied, call(manageAction, designerToken, nil, nil).Code,
				"Designer without manage permission must be denied %s", manageAction)
		}
	})

	t.Run("FindCandidatesFiltersAndPaginates", func(t *testing.T) {
		res := call("find_candidates", adminToken, nil, api.Meta{"keyword": "demo/", "page": 1, "size": 10})
		require.True(t, res.IsOk(), "find_candidates must succeed: %s", res.Message)

		pageData := appSuite.ReadDataAsMap(res.Data)
		items := appSuite.ReadDataAsSlice(pageData["items"])

		names := make([]string, 0, len(items))
		for _, item := range items {
			row := appSuite.ReadDataAsMap(item)
			names = append(names, row["resource"].(string)+"."+row["action"].(string))
		}

		assert.Contains(t, names, "demo/employee.find_page", "Read-only RPC find_page must appear in candidates")
		assert.Contains(t, names, "demo/employee.find_options", "Read-only RPC find_options must appear in candidates")
		assert.Contains(t, names, "demo/department.find_tree", "Read-only RPC find_tree must appear in candidates")
		assert.Contains(t, names, "demo/lookup.get_detail", "Read-only custom RPC get_detail must appear in candidates")
		assert.Contains(t, names, "demo/lookup.raw_query", "Read-only open-param RPC raw_query must appear in candidates")
		assert.NotContains(t, names, "demo/employee.create", "Write operation must be excluded from candidates")
		assert.NotContains(t, names, "demo/rest-item.get", "REST operation must be excluded from candidates")

		// Verify meta pagination splits the 5 demo candidates across pages.
		pageOne := call("find_candidates", adminToken, nil, api.Meta{"keyword": "demo/", "page": 1, "size": 2})
		require.True(t, pageOne.IsOk(), "Paginated find_candidates page 1 must succeed")
		pageOneMap := appSuite.ReadDataAsMap(pageOne.Data)
		assert.InDelta(t, float64(5), pageOneMap["total"], 0, "Total demo candidates must be 5")
		assert.Len(t, appSuite.ReadDataAsSlice(pageOneMap["items"]), 2, "Page 1 with size 2 must return 2 items")

		pageThree := call("find_candidates", adminToken, nil, api.Meta{"keyword": "demo/", "page": 3, "size": 2})
		require.True(t, pageThree.IsOk(), "Paginated find_candidates page 3 must succeed")
		assert.Len(t, appSuite.ReadDataAsSlice(appSuite.ReadDataAsMap(pageThree.Data)["items"]), 1, "Page 3 must return the remaining 1 item")
	})

	t.Run("DescribeOperationReturnsFactsAndFields", func(t *testing.T) {
		missing := call("describe_operation", adminToken, api.Params{"resource": "demo/unknown", "action": "get"}, nil)
		assert.Equal(t, iformapi.ErrCodeOperationNotFound, missing.Code, "Unknown operation must return ErrCodeOperationNotFound")

		empRes := call("describe_operation", adminToken, api.Params{
			"resource": "demo/employee",
			"action":   "find_page",
		}, nil)
		require.True(t, empRes.IsOk(), "describe_operation for demo/employee.find_page must succeed: %s", empRes.Message)

		empDesc := appSuite.ReadDataAsMap(empRes.Data)
		assert.Equal(t, "demo.employee.query", empDesc["permission"], "Permission must match operation declaration")
		assert.Equal(t, true, empDesc["readOnly"], "readOnly must be true")
		assert.Equal(t, true, empDesc["resultDeclared"], "resultDeclared must be true for find_page")
		assert.Empty(t, appSuite.ReadDataAsSlice(empDesc["params"]), "CRUD find_page has no params channel fields")

		metaList := appSuite.ReadDataAsSlice(empDesc["meta"])

		metaNames := make([]string, 0, len(metaList))
		for _, raw := range metaList {
			metaNames = append(metaNames, appSuite.ReadDataAsMap(raw)["name"].(string))
		}

		assert.True(t, slices.Contains(metaNames, "page"), "Merged meta must include page from Pageable")
		assert.True(t, slices.Contains(metaNames, "keyword"), "Merged meta must include keyword from DemoEmployeeSearch")
		assert.True(t, slices.Contains(metaNames, "deptId"), "Merged meta must include deptId from DemoEmployeeSearch")

		fieldsList := appSuite.ReadDataAsSlice(empDesc["fields"])

		fieldPaths := make([]string, 0, len(fieldsList))
		for _, raw := range fieldsList {
			fieldPaths = append(fieldPaths, appSuite.ReadDataAsMap(raw)["path"].(string))
		}

		assert.Equal(t, []string{"id", "name", "employeeNo", "disabled", "dept.id", "dept.name"}, fieldPaths,
			"Derived record fields must unwrap page.Page and flatten nested DemoDeptRef")
		assert.Empty(t, appSuite.ReadDataAsSlice(empDesc["arrayFields"]), "Flat employee record must report empty arrayFields")

		deptRes := call("describe_operation", adminToken, api.Params{
			"resource": "demo/department",
			"action":   "find_tree",
		}, nil)
		require.True(t, deptRes.IsOk(), "describe_operation for demo/department.find_tree must succeed")
		deptDesc := appSuite.ReadDataAsMap(deptRes.Data)
		deptArrayFields := appSuite.ReadDataAsSlice(deptDesc["arrayFields"])
		require.Len(t, deptArrayFields, 1, "Tree endpoint must expose its children array field")
		assert.Equal(t, map[string]any{"path": "children", "label": "下级部门"}, appSuite.ReadDataAsMap(deptArrayFields[0]),
			"Tree array field must expose both path and label")

		prettyDesc, err := json.MarshalIndent(empRes.Data, "", "  ")
		require.NoError(t, err, "describe_operation response must marshal")
		t.Logf("describe_operation sample:\n%s", string(prettyDesc))

		rawRes := call("describe_operation", adminToken, api.Params{
			"resource": "demo/lookup",
			"action":   "raw_query",
		}, nil)
		require.True(t, rawRes.IsOk(), "describe_operation for open-param endpoint must succeed")
		rawDesc := appSuite.ReadDataAsMap(rawRes.Data)
		assert.Equal(t, true, rawDesc["paramsOpen"], "Untyped api.Params must report paramsOpen=true")
		assert.Equal(t, false, rawDesc["resultDeclared"], "Undeclared Result must report resultDeclared=false")
		assert.Empty(t, appSuite.ReadDataAsSlice(rawDesc["fields"]), "Undeclared Result must report empty fields")
		assert.Empty(t, appSuite.ReadDataAsSlice(rawDesc["arrayFields"]), "Undeclared Result must report empty arrayFields")
	})

	t.Run("CRUDValidationCatalogDerivationAndStatusDrift", func(t *testing.T) {
		// Reject invalid operations and bad configs before persisting anything.
		assert.Equal(t, iformapi.ErrCodeOperationNotRPC, call("create", adminToken, api.Params{
			"resource": "demo/rest-item", "action": "get", "label": "REST",
		}, nil).Code, "REST endpoint must be rejected")

		assert.Equal(t, iformapi.ErrCodeOperationNotReadOnly, call("create", adminToken, api.Params{
			"resource": "demo/employee", "action": "create", "label": "新增员工",
		}, nil).Code, "Non-read-only endpoint must be rejected")

		assert.Equal(t, iformapi.ErrCodeParamNotFound, call("create", adminToken, api.Params{
			"resource": "demo/employee", "action": "find_page", "label": "员工列表",
			"params": []api.Params{{"in": "params", "name": "keyword"}},
		}, nil).Code, "Wrong channel for meta parameter must be rejected")

		assert.Equal(t, iformapi.ErrCodeDefaultValueInvalid, call("create", adminToken, api.Params{
			"resource": "demo/employee", "action": "find_page", "label": "员工列表",
			"params": []api.Params{{
				"in": "meta", "name": "deptId",
				"defaultValue": api.Params{"kind": "reference", "path": "$form.deptId"},
			}},
		}, nil).Code, "Form-local $form reference must be rejected in catalog defaultValue")

		assert.Equal(t, iformapi.ErrCodeMappingKeyNotFound, call("create", adminToken, api.Params{
			"resource": "demo/employee", "action": "find_page", "label": "员工列表",
			"mapping": api.Params{"labelKey": "missingField", "valueKey": "id"},
		}, nil).Code, "Unknown mapping key must be rejected when Result is declared")

		// Create 3 healthy entries across groups/sort orders (including tree childrenKey and open params).
		createEmp := call("create", adminToken, api.Params{
			"resource":    "demo/employee",
			"action":      "find_page",
			"label":       "员工分页查询",
			"description": "按部门与关键字分页检索员工",
			"groupName":   "组织人事",
			"sortOrder":   20,
			"mapping": api.Params{
				"labelKey":       "name",
				"valueKey":       "id",
				"disabledKey":    "disabled",
				"descriptionKey": "dept.name",
			},
			"params": []api.Params{
				{
					"in":           "meta",
					"name":         "deptId",
					"label":        "所属部门",
					"description":  "默认取发起人所在部门",
					"defaultValue": api.Params{"kind": "reference", "path": "$applicant.departmentId"},
				},
				{
					"in":   "meta",
					"name": "keyword",
				},
				{
					"in":           "meta",
					"name":         "size",
					"label":        "每页条数",
					"defaultValue": api.Params{"kind": "literal", "value": 50},
				},
			},
		}, nil)
		require.True(t, createEmp.IsOk(), "Creating demo/employee.find_page must succeed: %s", createEmp.Message)
		empID := appSuite.ReadDataAsMap(createEmp.Data)["id"].(string)

		// Duplicate (resource, action, version) must return friendly ErrAlreadyExists.
		dupEmp := call("create", adminToken, api.Params{
			"resource": "demo/employee", "action": "find_page", "label": "重复员工",
		}, nil)
		assert.Equal(t, iformapi.ErrCodeAlreadyExists, dupEmp.Code, "Duplicate operation must return ErrCodeAlreadyExists")

		// Candidate list must no longer contain demo/employee.find_page.
		candAfterCreate := call("find_candidates", adminToken, nil, api.Meta{"keyword": "demo/employee.find_page"})
		require.True(t, candAfterCreate.IsOk(), "find_candidates must succeed")
		assert.Empty(t, appSuite.ReadDataAsSlice(appSuite.ReadDataAsMap(candAfterCreate.Data)["items"]),
			"Cataloged operation must disappear from find_candidates")

		createDept := call("create", adminToken, api.Params{
			"resource":  "demo/department",
			"action":    "find_tree",
			"label":     "部门树",
			"groupName": "组织人事",
			"sortOrder": 10,
			"mapping":   api.Params{"labelKey": "name", "valueKey": "id", "childrenKey": "children"},
		}, nil)
		require.True(t, createDept.IsOk(), "Creating tree endpoint with childrenKey must succeed: %s", createDept.Message)

		createRaw := call("create", adminToken, api.Params{
			"resource":  "demo/lookup",
			"action":    "raw_query",
			"label":     "通用自定义查询",
			"groupName": "",
			"sortOrder": 5,
			"params":    []api.Params{{"in": "params", "name": "scene", "label": "场景"}},
		}, nil)
		require.True(t, createRaw.IsOk(), "Creating open-param endpoint with undeclared result must succeed: %s", createRaw.Message)
		rawID := appSuite.ReadDataAsMap(createRaw.Data)["id"].(string)

		// Insert drifted rows directly in DB to verify real-time status detection and catalog filtering.
		driftedRows := []iformapi.Entry{
			{
				Resource: "demo/deleted", Action: "find_all", Version: api.VersionV1,
				Label: "已下线接口", GroupName: "漂移测试", SortOrder: 1, IsEnabled: true,
			},
			{
				Resource: "demo/employee", Action: "create", Version: api.VersionV1,
				Label: "已非只读接口", GroupName: "漂移测试", SortOrder: 2, IsEnabled: true,
			},
			{
				Resource: "demo/lookup", Action: "get_detail", Version: api.VersionV1,
				Label: "参数过期接口", GroupName: "漂移测试", SortOrder: 3, IsEnabled: true,
				Params: []iformapi.ParamConfig{
					{In: "params", Name: "code"},
					{In: "params", Name: "obsolete_param"},
				},
			},
		}
		_, err := db.NewInsert().Model(&driftedRows).Exec(context.Background())
		require.NoError(t, err, "Fixture drifted rows should insert cleanly")

		// Verify find_page real-time statuses and meta filters.
		driftPage := call("find_page", designerToken, nil, api.Meta{"groupName": "漂移测试", "page": 1, "size": 10})
		require.True(t, driftPage.IsOk(), "find_page with groupName filter must succeed")
		driftItems := appSuite.ReadDataAsSlice(appSuite.ReadDataAsMap(driftPage.Data)["items"])
		require.Len(t, driftItems, 3, "All 3 drifted fixture rows must be returned")
		assert.Equal(t, string(iformapi.StatusOperationMissing), appSuite.ReadDataAsMap(driftItems[0])["status"], "Missing op must report operation_missing")
		assert.Equal(t, string(iformapi.StatusNotReadOnly), appSuite.ReadDataAsMap(driftItems[1])["status"], "Non-read-only op must report not_read_only")
		assert.Equal(t, string(iformapi.StatusParamsStale), appSuite.ReadDataAsMap(driftItems[2])["status"], "Stale param must report params_stale")

		// Verify find_catalog ordering, shape, stale param filtering, and omission of missing/non-readonly rows.
		catalogRes := call("find_catalog", designerToken, nil, nil)
		require.True(t, catalogRes.IsOk(), "find_catalog must succeed: %s", catalogRes.Message)

		prettyCatalog, err := json.MarshalIndent(catalogRes.Data, "", "  ")
		require.NoError(t, err, "find_catalog response must marshal")
		t.Logf("find_catalog sample:\n%s", string(prettyCatalog))

		catalogItems := appSuite.ReadDataAsSlice(catalogRes.Data)
		require.Len(t, catalogItems, 4, "find_catalog must include the 3 healthy entries plus the params_stale entry, skipping missing and non-read-only")

		// Order: "" (ungrouped) -> "漂移测试" -> "组织人事" (sortOrder 10 then 20).
		assert.Equal(t, "通用自定义查询", appSuite.ReadDataAsMap(catalogItems[0])["label"], "Ungrouped entry sorts first")
		assert.NotContains(t, appSuite.ReadDataAsMap(catalogItems[0]), "fields", "Undeclared Result must omit fields in find_catalog")

		staleCatalogItem := appSuite.ReadDataAsMap(catalogItems[1])
		assert.Equal(t, "参数过期接口", staleCatalogItem["label"], "Stale-param healthy operation still appears in find_catalog")
		staleParams := appSuite.ReadDataAsSlice(staleCatalogItem["params"])
		require.Len(t, staleParams, 1, "Stale parameter obsolete_param must be omitted from find_catalog")
		assert.Equal(t, "code", appSuite.ReadDataAsMap(staleParams[0])["name"], "Valid parameter must remain")
		assert.Equal(t, true, appSuite.ReadDataAsMap(staleParams[0])["required"], "Required must be derived from schema")
		assert.Equal(t, "编码", appSuite.ReadDataAsMap(staleParams[0])["label"], "Label must fall back to schema title")

		assert.Equal(t, "部门树", appSuite.ReadDataAsMap(catalogItems[2])["label"], "Lower sortOrder within group sorts first")
		empCatalogItem := appSuite.ReadDataAsMap(catalogItems[3])
		assert.Equal(t, "员工分页查询", empCatalogItem["label"], "Higher sortOrder within group sorts next")
		assert.Equal(t, "组织人事", empCatalogItem["group"], "Catalog must expose group matching React DataSourceApi.group")

		// Verify partial update omitting optional fields preserves them (including isEnabled=true).
		partialUpdateRes := call("update", adminToken, api.Params{
			"id":       empID,
			"resource": "demo/employee",
			"action":   "find_page",
			"label":    "员工分页查询（重命名）",
		}, nil)
		require.True(t, partialUpdateRes.IsOk(), "Partial update omitting optional fields must succeed: %s", partialUpdateRes.Message)

		afterPartial := call("find_page", designerToken, nil, api.Meta{"keyword": "员工分页查询（重命名）"})
		require.True(t, afterPartial.IsOk(), "find_page after partial update must succeed")
		partialItems := appSuite.ReadDataAsSlice(appSuite.ReadDataAsMap(afterPartial.Data)["items"])
		require.Len(t, partialItems, 1, "Renamed entry must be found")
		partialRow := appSuite.ReadDataAsMap(partialItems[0])
		assert.Equal(t, true, partialRow["isEnabled"], "Omitted isEnabled must keep its created default true")
		assert.Equal(t, "按部门与关键字分页检索员工", partialRow["description"], "Omitted description must be preserved")
		assert.Equal(t, "组织人事", partialRow["groupName"], "Omitted groupName must be preserved")
		assert.InDelta(t, float64(20), partialRow["sortOrder"], 0, "Omitted sortOrder must be preserved")
		assert.NotNil(t, partialRow["mapping"], "Omitted mapping must be preserved")
		assert.Len(t, appSuite.ReadDataAsSlice(partialRow["params"]), 3, "Omitted params must be preserved")

		// Verify update: disabling (false), zeroing sortOrder, clearing description/mapping/params.
		disabled := false
		updateRes := call("update", adminToken, api.Params{
			"id":          empID,
			"resource":    "demo/employee",
			"action":      "find_page",
			"label":       "员工查询（已停用）",
			"description": "",
			"groupName":   "",
			"sortOrder":   0,
			"mapping":     nil,
			"params":      []api.Params{},
			"isEnabled":   disabled,
		}, nil)
		require.True(t, updateRes.IsOk(), "Updating entry with false/zero/cleared fields must succeed: %s", updateRes.Message)

		// Confirm disabled entry is hidden from find_catalog and zero/cleared values persisted.
		checkDisabled := call("find_page", designerToken, nil, api.Meta{"isEnabled": false})
		require.True(t, checkDisabled.IsOk(), "find_page with isEnabled=false must succeed")
		disabledItems := appSuite.ReadDataAsSlice(appSuite.ReadDataAsMap(checkDisabled.Data)["items"])
		require.Len(t, disabledItems, 1, "Updated disabled entry must be found by isEnabled=false filter")
		updatedRow := appSuite.ReadDataAsMap(disabledItems[0])
		assert.Equal(t, false, updatedRow["isEnabled"], "isEnabled=false must persist")
		assert.InDelta(t, float64(0), updatedRow["sortOrder"], 0, "sortOrder=0 must persist")
		assert.NotContains(t, updatedRow, "description", "Cleared description must persist")
		assert.NotContains(t, updatedRow, "groupName", "Cleared groupName must persist")
		assert.NotContains(t, updatedRow, "mapping", "Cleared mapping must persist")
		assert.NotContains(t, updatedRow, "params", "Cleared params must persist")

		// Updating again while omitting isEnabled must keep isEnabled=false.
		keepDisabledRes := call("update", adminToken, api.Params{
			"id":       empID,
			"resource": "demo/employee",
			"action":   "find_page",
			"label":    "员工查询（仍停用）",
		}, nil)
		require.True(t, keepDisabledRes.IsOk(), "Updating disabled entry without isEnabled must succeed: %s", keepDisabledRes.Message)

		stillDisabled := call("find_page", designerToken, nil, api.Meta{"keyword": "员工查询（仍停用）"})
		require.True(t, stillDisabled.IsOk(), "find_page must find still-disabled entry")
		stillDisabledItems := appSuite.ReadDataAsSlice(appSuite.ReadDataAsMap(stillDisabled.Data)["items"])
		require.Len(t, stillDisabledItems, 1, "Renamed disabled entry must be found")
		assert.Equal(t, false, appSuite.ReadDataAsMap(stillDisabledItems[0])["isEnabled"], "Omitted isEnabled must preserve false")

		// Updating rawID to collide with demo/employee.find_page must return ErrAlreadyExists.
		collideUpdate := call("update", adminToken, api.Params{
			"id":       rawID,
			"resource": "demo/employee",
			"action":   "find_page",
			"label":    "冲突更新",
		}, nil)
		assert.Equal(t, iformapi.ErrCodeAlreadyExists, collideUpdate.Code, "Updating into a duplicate (resource, action, version) must return ErrCodeAlreadyExists")

		// Delete rawID and verify it returns to find_candidates.
		delRes := call("delete", adminToken, api.Params{"id": rawID}, nil)
		require.True(t, delRes.IsOk(), "Deleting entry must succeed: %s", delRes.Message)

		candAfterDelete := call("find_candidates", adminToken, nil, api.Meta{"keyword": "demo/lookup.raw_query"})
		require.True(t, candAfterDelete.IsOk(), "find_candidates after delete must succeed")
		assert.Len(t, appSuite.ReadDataAsSlice(appSuite.ReadDataAsMap(candAfterDelete.Data)["items"]), 1,
			"Deleted entry must reappear in find_candidates")
	})

	t.Run("ToggleEnabledAllowsDisablingDriftedAndRestrictsReEnabling", func(t *testing.T) {
		// Insert a drifted REST row so all catalog-eligibility rejections (2900/2901/2902) are exercised.
		restRow := iformapi.Entry{
			Resource: "demo/rest-item", Action: "get", Version: api.VersionV1,
			Label: "漂移REST接口", GroupName: "漂移测试", SortOrder: 4, IsEnabled: true,
		}
		_, err := db.NewInsert().Model(&restRow).Exec(context.Background())
		require.NoError(t, err, "Fixture REST drifted row should insert cleanly")

		findEntryID := func(resource, action string) string {
			t.Helper()

			res := call("find_page", designerToken, nil, api.Meta{"page": 1, "size": 50})
			require.True(t, res.IsOk(), "find_page must succeed: %s", res.Message)

			for _, raw := range appSuite.ReadDataAsSlice(appSuite.ReadDataAsMap(res.Data)["items"]) {
				row := appSuite.ReadDataAsMap(raw)
				if row["resource"] == resource && row["action"] == action {
					return row["id"].(string)
				}
			}

			t.Fatalf("entry %s.%s not found in find_page", resource, action)

			return ""
		}

		missingID := findEntryID("demo/deleted", "find_all")
		notReadOnlyID := findEntryID("demo/employee", "create")
		restID := restRow.ID
		staleID := findEntryID("demo/lookup", "get_detail")
		healthyID := findEntryID("demo/department", "find_tree")

		// Disabling always succeeds regardless of drift status, and is idempotent.
		for _, tc := range []struct {
			name string
			id   string
		}{
			{"operation_missing", missingID},
			{"not_read_only", notReadOnlyID},
			{"rest_not_rpc", restID},
			{"params_stale", staleID},
			{"ok", healthyID},
		} {
			res := call("toggle_enabled", adminToken, api.Params{"id": tc.id, "isEnabled": false}, nil)
			require.True(t, res.IsOk(), "Disabling %s entry must succeed: %s", tc.name, res.Message)
		}

		assert.True(t, call("toggle_enabled", adminToken, api.Params{"id": missingID, "isEnabled": false}, nil).IsOk(),
			"Idempotent disable on already-disabled drifted entry must succeed")

		// Every entry is now disabled so find_catalog must be empty.
		emptyCatalog := call("find_catalog", designerToken, nil, nil)
		require.True(t, emptyCatalog.IsOk(), "find_catalog must succeed")
		assert.Empty(t, appSuite.ReadDataAsSlice(emptyCatalog.Data), "find_catalog must be empty when all entries are disabled")

		// Re-enabling ineligible operations must fail with the standard eligibility error codes.
		assert.Equal(t, iformapi.ErrCodeOperationNotFound,
			call("toggle_enabled", adminToken, api.Params{"id": missingID, "isEnabled": true}, nil).Code,
			"Enabling operation_missing entry must fail with ErrCodeOperationNotFound")

		assert.Equal(t, iformapi.ErrCodeOperationNotReadOnly,
			call("toggle_enabled", adminToken, api.Params{"id": notReadOnlyID, "isEnabled": true}, nil).Code,
			"Enabling non-read-only RPC entry must fail with ErrCodeOperationNotReadOnly")

		assert.Equal(t, iformapi.ErrCodeOperationNotRPC,
			call("toggle_enabled", adminToken, api.Params{"id": restID, "isEnabled": true}, nil).Code,
			"Enabling REST entry must fail with ErrCodeOperationNotRPC")

		// Re-enabling params_stale and ok entries must succeed and republish them to find_catalog.
		require.True(t, call("toggle_enabled", adminToken, api.Params{"id": staleID, "isEnabled": true}, nil).IsOk(),
			"Enabling params_stale entry must succeed")
		require.True(t, call("toggle_enabled", adminToken, api.Params{"id": healthyID, "isEnabled": true}, nil).IsOk(),
			"Enabling healthy entry must succeed")

		catalogAfterReEnable := call("find_catalog", designerToken, nil, nil)
		require.True(t, catalogAfterReEnable.IsOk(), "find_catalog must succeed after re-enable")

		catalogItems := appSuite.ReadDataAsSlice(catalogAfterReEnable.Data)
		require.Len(t, catalogItems, 2, "Re-enabled params_stale and ok entries must both appear in find_catalog")

		staleCatalogItem := appSuite.ReadDataAsMap(catalogItems[0])
		assert.Equal(t, "参数过期接口", staleCatalogItem["label"], "Re-enabled params_stale entry must appear in find_catalog")
		assert.Len(t, appSuite.ReadDataAsSlice(staleCatalogItem["params"]), 1,
			"Re-enabled params_stale entry must still omit obsolete parameters in find_catalog")

		// Unknown ID must return ErrCodeRecordNotFound and blank ID must be rejected.
		assert.Equal(t, result.ErrCodeRecordNotFound,
			call("toggle_enabled", adminToken, api.Params{"id": "nonexistent-entry-id", "isEnabled": false}, nil).Code,
			"Toggling an unknown entry ID must return ErrCodeRecordNotFound")
		assert.False(t, call("toggle_enabled", adminToken, api.Params{"id": "", "isEnabled": false}, nil).IsOk(),
			"Toggling with blank entry ID must fail validation")
	})
}
