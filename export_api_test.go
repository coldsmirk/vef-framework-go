package vef

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/crud"
	"github.com/coldsmirk/vef-framework-go/internal/apidesc"
	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/timex"
)

type exportSampleRecord struct {
	orm.BaseModel `bun:"table:export_sample"`
	orm.Model

	Name      string         `json:"name" label:"名称"`
	Active    bool           `json:"active" label:"是否启用"`
	CreatedAt timex.DateTime `json:"createdAt" label:"创建时间"`
	Note      *string        `json:"note,omitempty" label:"备注"`
}

type exportSampleSearch struct {
	crud.Sortable

	Keyword string `json:"keyword" label:"关键字"`
	Status  string `json:"status" validate:"omitempty,oneof=active inactive" label:"状态"`
}

type exportSampleResource struct {
	api.Resource

	crud.FindPage[exportSampleRecord, exportSampleSearch]
}

func newExportSampleResource() api.Resource {
	return &exportSampleResource{
		Resource: api.NewRPCResource("sample/item"),
		FindPage: crud.NewFindPage[exportSampleRecord, exportSampleSearch]().
			RequiredPermission("sample.item.query"),
	}
}

// unreachableDataSourceConfig points the primary at a port nothing listens on.
// That is the whole point of the test below: describing the API surface must
// not require the database to be up, so a build pipeline or a laptop with no
// containers running can produce the manifest.
const unreachableDataSourceConfig = `[vef.app]
name = "export-test"

[vef.data_sources.primary]
type = "postgres"
host = "127.0.0.1"
port = 1
user = "nobody"
password = ""
database = "nothing"
`

// writeConfigProject lays out a directory the framework's config loader finds
// and makes it the working directory for the test.
func writeConfigProject(t *testing.T) {
	t.Helper()

	root := t.TempDir()
	configs := filepath.Join(root, "configs")

	require.NoError(t, os.MkdirAll(configs, 0o755), "creating the config directory must succeed")
	require.NoError(t, os.WriteFile(filepath.Join(configs, "application.toml"),
		[]byte(unreachableDataSourceConfig), 0o644), "writing the config must succeed")

	t.Chdir(root)
}

func TestExportAPI(t *testing.T) {
	writeConfigProject(t)

	var out bytes.Buffer
	require.NoError(t, ExportAPI(&out, ProvideAPIResource(newExportSampleResource)),
		"exporting the API surface must succeed without a reachable database")

	var manifest struct {
		Framework string                        `json:"framework"`
		Resources []apidesc.ManifestResource    `json:"resources"`
		Schemas   map[string]*jsonschema.Schema `json:"schemas"`
	}

	require.NoError(t, json.Unmarshal(out.Bytes(), &manifest), "the manifest must be valid JSON")

	t.Run("ReportsTheFrameworkVersion", func(t *testing.T) {
		require.NotEmpty(t, manifest.Framework, "the manifest must name the framework that produced it")
	})

	t.Run("IncludesTheBuiltInResources", func(t *testing.T) {
		names := make([]string, 0, len(manifest.Resources))
		for _, resource := range manifest.Resources {
			names = append(names, resource.Name)
		}

		require.Contains(t, names, "security/auth", "the core auth resource must be described")
		require.Contains(t, names, "sys/monitor", "the core monitor resource must be described")
		require.Contains(t, names, "sample/item", "the provided CRUD resource must be described")
	})

	t.Run("DescribesOperationsAndTheirPayloads", func(t *testing.T) {
		for _, resource := range manifest.Resources {
			if resource.Name != "security/auth" {
				continue
			}

			require.Equal(t, "rpc", resource.Kind, "a core resource is RPC")

			for _, op := range resource.Operations {
				if op.Action != "login" {
					continue
				}

				require.Equal(t, "none", op.Auth, "login must be reported as unauthenticated")
				require.NotNil(t, op.Params, "login's payload schema must be resolved from its handler")
				require.NotEmpty(t, op.Params.Ref, "login's payload schema must reference the shared schemas table")

				key, ok := apidesc.SchemaKeyFromRef(op.Params.Ref)
				require.True(t, ok, "login's params $ref must be a valid local schemas pointer")
				require.Contains(t, manifest.Schemas, key, "login's referenced schema must exist in manifest.schemas")

				return
			}
		}

		t.Fatal("the login operation must appear in the manifest")
	})

	t.Run("DescribesCRUDFindPageWithAllOfMetaAndResultSchema", func(t *testing.T) {
		for _, resource := range manifest.Resources {
			if resource.Name != "sample/item" {
				continue
			}

			require.Len(t, resource.Operations, 1, "sample/item registers find_page")

			op := resource.Operations[0]
			assert.Equal(t, "find_page", op.Action, "action must be find_page")
			assert.True(t, op.ReadOnly, "CRUD find_page must declare readOnly")
			assert.Equal(t, "sample.item.query", op.Permission, "permission must be preserved")
			assert.Nil(t, op.Params, "find_page with Sortable search reads no params")

			require.NotNil(t, op.Meta, "find_page must describe meta")
			require.Len(t, op.Meta.AllOf, 2, "find_page meta must compose Pageable and search struct via allOf")

			for _, part := range op.Meta.AllOf {
				key, ok := apidesc.SchemaKeyFromRef(part.Ref)
				require.True(t, ok, "each allOf entry must be a local schemas $ref")
				require.Contains(t, manifest.Schemas, key, "each meta $ref must resolve in manifest.schemas")
			}

			require.NotNil(t, op.Result, "find_page must describe its Page[T] result")
			resultKey, ok := apidesc.SchemaKeyFromRef(op.Result.Ref)
			require.True(t, ok, "result $ref must be a valid local schemas pointer")

			pageSchema := manifest.Schemas[resultKey]
			require.NotNil(t, pageSchema, "Page schema must exist in manifest.schemas")
			assert.Contains(t, pageSchema.Properties, "items", "Page schema must expose items")

			return
		}

		t.Fatal("the sample/item resource must appear in the manifest")
	})
}

// TestExportAPIIsStable pins the property the whole format is designed around:
// the manifest is committed, so two runs of an unchanged application must
// produce identical bytes or every diff is noise.
func TestExportAPIIsStable(t *testing.T) {
	writeConfigProject(t)

	var first, second bytes.Buffer

	require.NoError(t, ExportAPI(&first), "the first export must succeed")
	require.NoError(t, ExportAPI(&second), "the second export must succeed")

	require.Equal(t, first.String(), second.String(), "two exports of one application must be byte-identical")
}
