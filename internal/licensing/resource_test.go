package licensing_test

import (
	"context"
	"crypto/rand"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tjfoc/gmsm/sm2"
	"github.com/uptrace/bun"
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/api"
	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/cryptox"
	"github.com/coldsmirk/vef-framework-go/internal/apptest"
	"github.com/coldsmirk/vef-framework-go/internal/database"
	ilicensing "github.com/coldsmirk/vef-framework-go/internal/licensing"
	"github.com/coldsmirk/vef-framework-go/internal/orm"
	"github.com/coldsmirk/vef-framework-go/licensing"
	"github.com/coldsmirk/vef-framework-go/result"
	"github.com/coldsmirk/vef-framework-go/security"
)

// AdminOnly grants every permission to the principal "admin" and none to anyone else.
type AdminOnly struct{}

func (AdminOnly) HasPermission(_ context.Context, p *security.Principal, _ string) (bool, error) {
	return p.ID == "admin", nil
}

// FeatureResource stands in for business modules: one operation per catalog
// branch, so the API check is observed through real dispatch.
type FeatureResource struct {
	api.Resource
}

func NewFeatureResource() api.Resource {
	return &FeatureResource{Resource: api.NewRPCResource("test/feature", api.WithOperations(
		api.OperationSpec{Action: "schedule", RequiredPermission: "sch.roster.query"},
		api.OperationSpec{Action: "document", RequiredPermission: "scp.doc.query"},
	))}
}

func (*FeatureResource) Schedule(ctx fiber.Ctx) error { return result.Ok().Response(ctx) }

func (*FeatureResource) Document(ctx fiber.Ctx) error { return result.Ok().Response(ctx) }

func TestLicenseResource(t *testing.T) {
	key, err := sm2.GenerateKey(rand.Reader)
	require.NoError(t, err, "Should generate the vendor key")

	signer, err := cryptox.NewSM2(key, nil)
	require.NoError(t, err, "Should build the vendor signer")

	verifier, err := cryptox.NewSM2(nil, &key.PublicKey)
	require.NoError(t, err, "Should build the product verifier")

	product := &licensing.Product{
		Code:     "smp",
		Name:     "Hospital Management",
		Verifier: verifier,
		Catalog: []licensing.Item{
			{Code: "sch", Name: "Scheduling"},
			{Code: "scp", Name: "Documents"},
		},
	}

	ds := config.DataSourceConfig{Kind: config.SQLite, Path: filepath.Join(t.TempDir(), "app.db")}
	sqlDB, err := database.Open(ds)
	require.NoError(t, err, "Should open the SQLite database")
	t.Cleanup(func() { _ = sqlDB.Close() })

	dialect, err := orm.DialectFor(ds.Kind)
	require.NoError(t, err, "Should resolve the SQLite dialect")

	bunDB := bun.NewDB(sqlDB, dialect, bun.WithDiscardUnknownColumns())
	now := time.Now()

	boot, err := ilicensing.Load(context.Background(), orm.New(bunDB), ds.Kind, product,
		&config.LicenseConfig{AutoMigrate: true, File: filepath.Join(t.TempDir(), "absent.lic")}, "", now)
	require.NoError(t, err, "Should evaluate the license before the graph is built")

	var app apptest.Suite
	app.SetT(t)
	app.SetupAppWithDBConfig(bunDB, ds,
		ilicensing.Module(boot),
		fx.Decorate(func() security.PermissionChecker { return AdminOnly{} }),
		fx.Provide(fx.Annotate(NewFeatureResource, fx.ResultTags(`group:"vef:api:resources"`))),
	)
	t.Cleanup(app.TearDownApp)

	admin := app.GenerateToken(security.NewUser("admin", "Admin"))
	reader := app.GenerateToken(security.NewUser("reader", "Reader"))

	call := func(resource, action, token string, params api.Params) result.Result {
		return app.ReadResult(app.MakeRPCRequestWithToken(api.Request{Resource: resource, Action: action, Version: "v1", Params: params}, token))
	}

	summary := call("sys/license", "get_summary", "", nil)
	require.True(t, summary.IsOk(), "The summary should be public: %s", summary.Message)
	assert.Equal(t, string(licensing.StateMissing), app.ReadDataAsMap(summary.Data)["state"], "A fresh deployment has no license")

	assert.False(t, call("sys/license", "find_granted", "", nil).IsOk(), "The granted items need a signed-in user")

	granted := call("sys/license", "find_granted", reader, nil)
	require.True(t, granted.IsOk(), "Any signed-in user should read the granted items: %s", granted.Message)
	assert.Equal(t, []any{}, granted.Data, "A fresh deployment grants nothing, as an empty list")

	assert.False(t, call("sys/license", "get_status", reader, nil).IsOk(), "The full status needs sys.license.query")

	status := call("sys/license", "get_status", admin, nil)
	require.True(t, status.IsOk(), "An administrator should read the status: %s", status.Message)
	deploymentCode, _ := app.ReadDataAsMap(status.Data)["deploymentCode"].(string)
	require.NotEmpty(t, deploymentCode, "The status should carry the deployment code to apply with")

	assert.Equal(t, licensing.ErrCodeLicenseNotAvailable, call("test/feature", "schedule", admin, nil).Code,
		"Without a license a licensed feature is refused even for an administrator")

	content, err := licensing.Sign(licensing.License{
		ID:             "LIC-1",
		Product:        "smp",
		Licensee:       "First Hospital",
		DeploymentCode: deploymentCode,
		IssuedAt:       now.Add(-time.Hour),
		Entitlements:   []licensing.Entitlement{{Code: "sch"}},
	}, signer)
	require.NoError(t, err, "Should sign the license")

	assert.False(t, call("sys/license", "import", reader, api.Params{"content": content}).IsOk(), "Importing needs sys.license.import")
	assert.Equal(t, licensing.ErrCodeFileInvalid, call("sys/license", "import", admin, api.Params{"content": "garbage"}).Code,
		"A file that is not a license is refused")

	imported := call("sys/license", "import", admin, api.Params{"content": content})
	require.True(t, imported.IsOk(), "The import should succeed: %s", imported.Message)
	importedStatus := app.ReadDataAsMap(imported.Data)
	assert.Equal(t, string(licensing.StateActive), importedStatus["state"], "The imported license should be active")
	assert.Equal(t, true, importedStatus["restartRequired"], "Features licensed after boot need a restart to be assembled")

	assert.True(t, call("test/feature", "schedule", admin, nil).IsOk(), "A licensed feature works right after the import")
	assert.Equal(t, []any{"sch"}, call("sys/license", "find_granted", reader, nil).Data, "The granted items follow the import")
	assert.Equal(t, licensing.ErrCodeNotLicensed, call("test/feature", "document", admin, nil).Code, "An ungranted feature stays refused")

	summary = call("sys/license", "get_summary", "", nil)
	assert.Equal(t, "First Hospital", app.ReadDataAsMap(summary.Data)["licensee"], "The summary should name the licensee")
}
