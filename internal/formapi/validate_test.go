package formapi

import (
	"reflect"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/formapi"
	"github.com/coldsmirk/vef-framework-go/internal/apidesc"
	"github.com/coldsmirk/vef-framework-go/page"
	"github.com/coldsmirk/vef-framework-go/result"
)

func assertErrCode(t *testing.T, err error, code int, msgAndArgs ...any) {
	t.Helper()

	require.Error(t, err, msgAndArgs...)

	resErr, ok := result.AsErr(err)
	require.True(t, ok, "Error must be a result.Error: %v", err)
	assert.Equal(t, code, resErr.Code, msgAndArgs...)
}

func TestValidateEntry(t *testing.T) {
	catalog := apidesc.Describe([]*api.Operation{
		makeTestOp(
			"demo/employee", "find_page", api.KindRPC, true, reflect.TypeFor[page.Page[TestRecord]](),
			func(fiber.Ctx, TestQueryParams, TestFilterMeta) error { return nil },
			"demo.employee.query",
		),
		makeTestOp(
			"demo/tree", "find_tree", api.KindRPC, true, reflect.TypeFor[[]TestCyclicNode](),
			func(fiber.Ctx, TestFilterMeta) error { return nil },
			"demo.tree.query",
		),
		makeTestOp(
			"demo/employee", "create", api.KindRPC, false, nil,
			func(fiber.Ctx, TestQueryParams) error { return nil },
			"demo.employee.create",
		),
		makeTestOp(
			"demo/rest", "find_all", api.KindREST, true, reflect.TypeFor[[]TestRecord](),
			func(fiber.Ctx) error { return nil },
			"demo.rest.query",
		),
		makeTestOp(
			"demo/open", "query", api.KindRPC, true, nil,
			func(fiber.Ctx, api.Params, api.Meta) error { return nil },
			"",
		),
		makeTestOp(
			"demo/dynamic_result", "query", api.KindRPC, true, reflect.TypeFor[[]map[string]any](),
			func(fiber.Ctx) error { return nil },
			"",
		),
	})

	t.Run("ValidatesOperationAndLabel", func(t *testing.T) {
		assertErrCode(t, validateEntry(catalog, &Entry{
			Resource: "demo/employee", Action: "find_page", Label: "   ",
		}), ErrCodeLabelRequired, "Blank or whitespace-only label must be rejected")

		assertErrCode(t, validateEntry(catalog, &Entry{
			Resource: "demo/missing", Action: "find_page", Label: "Missing",
		}), ErrCodeOperationNotFound, "Unregistered operation must be rejected")

		assertErrCode(t, validateEntry(catalog, &Entry{
			Resource: "demo/rest", Action: "find_all", Label: "REST",
		}), ErrCodeOperationNotRPC, "REST operation must be rejected")

		assertErrCode(t, validateEntry(catalog, &Entry{
			Resource: "demo/employee", Action: "create", Label: "Create",
		}), ErrCodeOperationNotReadOnly, "Non-read-only RPC operation must be rejected")
	})

	t.Run("ValidatesParamsChannelExistenceAndDuplicates", func(t *testing.T) {
		assertErrCode(t, validateEntry(catalog, &Entry{
			Resource: "demo/employee", Action: "find_page", Label: "员工",
			Params: []ParamConfig{{In: "body", Name: "tenantId"}},
		}), ErrCodeParamChannelInvalid, "Unsupported channel must be rejected")

		assertErrCode(t, validateEntry(catalog, &Entry{
			Resource: "demo/employee", Action: "find_page", Label: "员工",
			Params: []ParamConfig{{In: "", Name: "tenantId"}},
		}), ErrCodeParamChannelInvalid, "Empty channel must be rejected")

		assertErrCode(t, validateEntry(catalog, &Entry{
			Resource: "demo/open", Action: "query", Label: "开放",
			Params: []ParamConfig{{In: "params", Name: "  "}},
		}), ErrCodeParamNameRequired, "Empty parameter name must be rejected even on open channel")

		assertErrCode(t, validateEntry(catalog, &Entry{
			Resource: "demo/employee", Action: "find_page", Label: "员工",
			Params: []ParamConfig{
				{In: "params", Name: "tenantId"},
				{In: "params", Name: "tenantId"},
			},
		}), ErrCodeParamDuplicate, "Duplicate (in, name) pair must be rejected")

		assertErrCode(t, validateEntry(catalog, &Entry{
			Resource: "demo/employee", Action: "find_page", Label: "员工",
			Params: []ParamConfig{{In: "params", Name: "keyword"}},
		}), ErrCodeParamNotFound, "Meta-only property referenced under params channel must be rejected")

		// Open channel accepts arbitrary non-empty names on both params and meta,
		// and identical names across distinct channels do not collide.
		openEntry := Entry{
			Resource: "demo/open", Action: "query", Label: "开放",
			Params: []ParamConfig{
				{In: "params", Name: "filter"},
				{In: "meta", Name: "filter"},
			},
		}
		require.NoError(t, validateEntry(catalog, &openEntry), "Open channels must accept arbitrary names across both channels")
		assert.Equal(t, api.VersionV1, openEntry.Version, "Blank version must normalize to v1")
	})

	t.Run("ValidatesDefaultValues", func(t *testing.T) {
		validDefaults := []formapi.DynamicValue{
			{Kind: formapi.DynamicValueLiteral, Value: false},
			{Kind: formapi.DynamicValueLiteral, Value: 0},
			{Kind: formapi.DynamicValueLiteral, Value: ""},
			{Kind: formapi.DynamicValueReference, Path: "$user.id"},
			{Kind: formapi.DynamicValueReference, Path: "$applicant.departmentId"},
			{Kind: formapi.DynamicValueReference, Path: "$globals.org.tenantId"},
			{Kind: formapi.DynamicValueReference, Path: "$node.key"},
			{Kind: formapi.DynamicValueExpression, Source: "$applicant.departmentId || 'root'"},
		}

		for _, dv := range validDefaults {
			entry := Entry{
				Resource: "demo/employee", Action: "find_page", Label: "员工",
				Params: []ParamConfig{{In: "params", Name: "tenantId", DefaultValue: &dv}},
			}
			assert.NoError(t, validateEntry(catalog, &entry), "DefaultValue %+v must be accepted", dv)
		}

		// Stale payload fields from another kind are stripped during normalization.
		dirtyRef := formapi.DynamicValue{
			Kind:   formapi.DynamicValueReference,
			Value:  "stale",
			Path:   "  $user.id  ",
			Source: "stale_expr",
		}
		refEntry := Entry{
			Resource: "demo/employee", Action: "find_page", Label: "员工",
			Params: []ParamConfig{{In: "params", Name: "tenantId", DefaultValue: &dirtyRef}},
		}
		require.NoError(t, validateEntry(catalog, &refEntry), "Dirty reference value should normalize cleanly")
		assert.Equal(t, &formapi.DynamicValue{
			Kind: formapi.DynamicValueReference,
			Path: "$user.id",
		}, refEntry.Params[0].DefaultValue, "Non-matching default value fields must be cleared")

		invalidDefaults := []formapi.DynamicValue{
			{Kind: ""},
			{Kind: "script"},
			{Kind: formapi.DynamicValueReference, Path: ""},
			{Kind: formapi.DynamicValueReference, Path: "$user"},
			{Kind: formapi.DynamicValueReference, Path: "$user."},
			{Kind: formapi.DynamicValueReference, Path: "$user..id"},
			{Kind: formapi.DynamicValueReference, Path: "$user. bad"},
			{Kind: formapi.DynamicValueReference, Path: "$user.bad path"},
			{Kind: formapi.DynamicValueReference, Path: "$applicant.dept.sub name"},
			{Kind: formapi.DynamicValueReference, Path: "$node.a\tb"},
			{Kind: formapi.DynamicValueReference, Path: "$globals.a\nb"},
			{Kind: formapi.DynamicValueReference, Path: "$user.a\u3000b"},
			{Kind: formapi.DynamicValueReference, Path: "$userExtra.id"},
			{Kind: formapi.DynamicValueReference, Path: "$form.deptId"},
			{Kind: formapi.DynamicValueReference, Path: "$vars.deptId"},
			{Kind: formapi.DynamicValueReference, Path: "$steps.step1.id"},
			{Kind: formapi.DynamicValueReference, Path: "deptId"},
			{Kind: formapi.DynamicValueExpression, Source: ""},
			{Kind: formapi.DynamicValueExpression, Source: "   "},
		}

		for _, dv := range invalidDefaults {
			entry := Entry{
				Resource: "demo/employee", Action: "find_page", Label: "员工",
				Params: []ParamConfig{{In: "params", Name: "tenantId", DefaultValue: &dv}},
			}
			assertErrCode(t, validateEntry(catalog, &entry), ErrCodeDefaultValueInvalid, "Invalid DefaultValue %+v must be rejected", dv)
		}
	})

	t.Run("ValidatesOptionMappingAgainstDeclaredRecordFields", func(t *testing.T) {
		validEntry := Entry{
			Resource: "demo/employee", Action: "find_page", Label: "员工",
			Mapping: &formapi.OptionMapping{
				LabelKey:       " name ",
				ValueKey:       "id",
				DisabledKey:    "active",
				DescriptionKey: "owner.name",
				ParentKey:      "billingAddress.city",
			},
		}
		require.NoError(t, validateEntry(catalog, &validEntry), "Valid scalar and nested dot-path mapping keys must pass")
		assert.Equal(t, "name", validEntry.Mapping.LabelKey, "Mapping keys must be normalized on validation")

		assertErrCode(t, validateEntry(catalog, &Entry{
			Resource: "demo/employee", Action: "find_page", Label: "员工",
			Mapping: &formapi.OptionMapping{LabelKey: "unknownField"},
		}), ErrCodeMappingKeyNotFound, "Unknown scalar mapping key must be rejected")

		assertErrCode(t, validateEntry(catalog, &Entry{
			Resource: "demo/employee", Action: "find_page", Label: "员工",
			Mapping: &formapi.OptionMapping{LabelKey: "tags"},
		}), ErrCodeMappingKeyNotFound, "Array field used as scalar labelKey must be rejected")

		treeEntry := Entry{
			Resource: "demo/tree", Action: "find_tree", Label: "树",
			Mapping: &formapi.OptionMapping{
				LabelKey:    "name",
				ValueKey:    "id",
				ChildrenKey: "children",
			},
		}
		assert.NoError(t, validateEntry(catalog, &treeEntry), "Array field children must be accepted for childrenKey")

		assertErrCode(t, validateEntry(catalog, &Entry{
			Resource: "demo/tree", Action: "find_tree", Label: "树",
			Mapping: &formapi.OptionMapping{ChildrenKey: "name"},
		}), ErrCodeMappingKeyNotFound, "Scalar field used as childrenKey must be rejected")

		undeclared := Entry{
			Resource: "demo/open", Action: "query", Label: "无返回结构",
			Mapping: &formapi.OptionMapping{LabelKey: "anything", ValueKey: "id"},
		}
		assert.NoError(t, validateEntry(catalog, &undeclared), "Mapping keys must not be restricted when Result is undeclared")

		dynamicResult := Entry{
			Resource: "demo/dynamic_result", Action: "query", Label: "动态记录",
			Mapping: &formapi.OptionMapping{LabelKey: "title", ValueKey: "code"},
		}
		assert.NoError(t, validateEntry(catalog, &dynamicResult), "Mapping keys must not be restricted when record schema is an open map")

		blankMapping := Entry{
			Resource: "demo/employee", Action: "find_page", Label: "空白映射",
			Mapping: &formapi.OptionMapping{LabelKey: "  "},
		}
		require.NoError(t, validateEntry(catalog, &blankMapping), "Whitespace-only mapping must normalize to nil and pass")
		assert.Nil(t, blankMapping.Mapping, "Whitespace-only mapping must become nil")
	})
}
