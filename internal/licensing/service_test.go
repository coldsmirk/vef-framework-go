package licensing

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/licensing"
)

func TestService(t *testing.T) {
	product, signer := newTestProduct(t)

	testx.ForEachDB(t, func(t *testing.T, env *testx.DBEnv) {
		// boot provisions an empty deployment and returns a replica's service on it.
		boot := func(t *testing.T) *service {
			t.Helper()

			b, err := Load(env.Ctx, env.DB, env.DS.Kind, product, &config.LicenseConfig{AutoMigrate: true, File: filepath.Join(t.TempDir(), "absent.lic")}, "", testNow)
			require.NoError(t, err, "Should boot on %s", env.DS.Kind)

			svc := newService(b, env.DB)
			svc.clock = func() time.Time { return testNow }

			return svc
		}

		t.Run("ImportAppliesAtOnceAndAcrossReplicas", func(t *testing.T) {
			resetLicenseTable(t, env)

			first := boot(t)
			second := newService(first.boot, env.DB)
			second.clock = first.clock

			assert.False(t, first.AllowsPermission("sch.roster.query"), "Nothing is licensed before the import")

			status, err := first.importLicense(env.Ctx, signLicense(t, signer, nil), "admin")
			require.NoError(t, err, "The import should succeed on %s", env.DS.Kind)
			assert.Equal(t, licensing.StateActive, status.State, "The imported license should be active")
			assert.True(t, status.RestartRequired, "Modules licensed after boot need a restart to be assembled")
			assert.True(t, first.AllowsPermission("sch.roster.query"), "The importing replica applies the license at once")

			assert.False(t, second.AllowsPermission("sch.roster.query"), "Another replica keeps its view until it refreshes")
			require.NoError(t, second.refresh(env.Ctx), "The refresh should succeed")
			assert.True(t, second.AllowsPermission("sch.roster.query"), "A refresh picks up another replica's import")

			assert.Equal(t, "admin", *loadRecord(t, env, "smp").ImportedBy, "The import should record who made it")
		})

		t.Run("RefusedImportKeepsTheLicense", func(t *testing.T) {
			resetLicenseTable(t, env)

			svc := boot(t)
			_, err := svc.importLicense(env.Ctx, signLicense(t, signer, nil), "admin")
			require.NoError(t, err, "The first import should succeed")

			_, err = svc.importLicense(env.Ctx, signLicense(t, signer, func(l *licensing.License) {
				l.IssuedAt = testNow.Add(-72 * time.Hour)
				l.Entitlements = []licensing.Entitlement{{Code: "scp"}}
			}), "admin")
			require.ErrorIs(t, err, licensing.ErrOutdated, "An older license must be refused")
			assert.True(t, svc.Allows("sch"), "The refused import must leave the license in force")
			assert.False(t, svc.Allows("scp"), "Nothing from the refused license should apply")
		})

		t.Run("RefreshAdvancesTheWatermark", func(t *testing.T) {
			resetLicenseTable(t, env)

			svc := boot(t)
			svc.clock = func() time.Time { return testNow.Add(2 * time.Hour) }
			require.NoError(t, svc.refresh(env.Ctx), "The refresh should succeed")
			assert.Equal(t, testNow.Add(2*time.Hour).UnixMilli(), loadRecord(t, env, "smp").ObservedAtUnixMs, "A refresh should advance the watermark")

			svc.clock = func() time.Time { return testNow }
			require.NoError(t, svc.refresh(env.Ctx), "A refresh with a lagging clock should succeed")
			assert.Equal(t, testNow.Add(2*time.Hour).UnixMilli(), loadRecord(t, env, "smp").ObservedAtUnixMs, "A lagging clock must not pull the watermark back")
		})
	})
}

func TestServiceQueries(t *testing.T) {
	product, signer := newTestProduct(t)
	cat := newCatalog(product.Catalog)

	content := signLicense(t, signer, func(l *licensing.License) { l.Limits = map[string]int64{"maxUsers": 50} })
	snap := evaluate(product, cat, "dep-1", stored{content: content}, testNow)
	svc := newService(&Boot{product: product, catalog: cat, deploymentCode: "dep-1", snapshot: snap, assembled: snap.granted(testNow)}, nil)
	svc.clock = func() time.Time { return testNow }

	assert.True(t, svc.Allows("mqm"), "Allows should answer from the current evaluation")
	assert.False(t, svc.Allows("scp"), "An ungranted item is not allowed")
	assert.True(t, svc.AllowsPermission("sys.role.query"), "A token no item owns is allowed")
	assert.False(t, svc.AllowsPermission("scp.doc.query"), "A token owned by an ungranted item is refused")

	value, ok := svc.Limit("maxUsers")
	assert.True(t, ok, "The limit should be present")
	assert.Equal(t, int64(50), value, "The limit should carry its signed value")

	status := svc.Status()
	assert.Equal(t, licensing.StateActive, status.State, "Status should report the evaluation")
	assert.False(t, status.RestartRequired, "Grants equal to the assembled set need no restart")
}
