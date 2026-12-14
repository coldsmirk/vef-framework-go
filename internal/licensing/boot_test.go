package licensing

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/testx"
	"github.com/coldsmirk/vef-framework-go/licensing"
	"github.com/coldsmirk/vef-framework-go/monitor"
	"github.com/coldsmirk/vef-framework-go/orm"
)

// resetLicenseTable gives each scenario an empty sys_license.
func resetLicenseTable(t *testing.T, env *testx.DBEnv) {
	t.Helper()

	_, err := env.DB.NewRaw("DROP TABLE IF EXISTS sys_license").Exec(env.Ctx)
	require.NoError(t, err, "Should drop sys_license on %s", env.DS.Kind)
}

// writeLicenseFile writes content where a deployment would drop it.
func writeLicenseFile(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "license.lic")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600), "Should write the license file")

	return path
}

func loadRecord(t *testing.T, env *testx.DBEnv, product string) *record {
	t.Helper()

	rec, err := (&store{db: env.DB, product: product}).load(env.Ctx)
	require.NoError(t, err, "Should read the sys_license row")
	require.NotNil(t, rec, "The sys_license row should exist")

	return rec
}

func TestLoad(t *testing.T) {
	product, signer := newTestProduct(t)

	testx.ForEachDB(t, func(t *testing.T, env *testx.DBEnv) {
		missingFile := filepath.Join(t.TempDir(), "absent.lic")

		t.Run("FirstBootCreatesTheDeployment", func(t *testing.T) {
			resetLicenseTable(t, env)

			boot, err := Load(env.Ctx, env.DB, env.DS.Kind, product, &config.LicenseConfig{AutoMigrate: true, File: missingFile}, "", testNow)
			require.NoError(t, err, "A first boot without a license should succeed on %s", env.DS.Kind)

			_, err = uuid.Parse(boot.deploymentCode)
			require.NoError(t, err, "The deployment code should default to a UUID, the form issuing systems accept")
			assert.Empty(t, boot.assembled, "Nothing is assembled without a license")
			assert.Equal(t, licensing.StateMissing, boot.snapshot.state(testNow), "The license should read missing")

			again, err := Load(env.Ctx, env.DB, env.DS.Kind, product, &config.LicenseConfig{File: missingFile}, "", testNow.Add(time.Hour))
			require.NoError(t, err, "A second boot should succeed")
			assert.Equal(t, boot.deploymentCode, again.deploymentCode, "The deployment code must survive restarts")

			assert.Equal(t, testNow.Add(time.Hour).UnixMilli(), loadRecord(t, env, "smp").ObservedAtUnixMs, "Each boot should advance the clock watermark")
		})

		t.Run("SchemaRequiredWithoutAutoMigrate", func(t *testing.T) {
			resetLicenseTable(t, env)

			_, err := Load(env.Ctx, env.DB, env.DS.Kind, product, &config.LicenseConfig{File: missingFile}, "", testNow)
			require.ErrorIs(t, err, ErrSchemaOutdated, "A missing table without auto-migration must stop the boot")
		})

		t.Run("ImportsTheFileBesideTheConfiguration", func(t *testing.T) {
			resetLicenseTable(t, env)

			first, err := Load(env.Ctx, env.DB, env.DS.Kind, product, &config.LicenseConfig{AutoMigrate: true, File: missingFile}, "", testNow)
			require.NoError(t, err, "Should provision the deployment")

			content := signLicense(t, signer, func(l *licensing.License) { l.DeploymentCode = first.deploymentCode })
			file := writeLicenseFile(t, content)

			boot, err := Load(env.Ctx, env.DB, env.DS.Kind, product, &config.LicenseConfig{File: file}, "", testNow)
			require.NoError(t, err, "A boot with a license file should succeed")
			assert.Equal(t, licensing.StateActive, boot.snapshot.state(testNow), "The bound license should apply")
			assert.True(t, boot.assembled["sch"], "Licensed modules should be assembled")
			assert.False(t, boot.assembled["scp"], "Unlicensed modules should not")

			rec := loadRecord(t, env, "smp")
			require.NotNil(t, rec.Content, "The license should be stored")
			assert.Equal(t, orm.OperatorSystem, *rec.ImportedBy, "A file import is attributed to the system")

			importedAt := *rec.ImportedAt

			_, err = Load(env.Ctx, env.DB, env.DS.Kind, product, &config.LicenseConfig{File: file}, "", testNow.Add(time.Hour))
			require.NoError(t, err, "Booting again with the same file should succeed")
			assert.True(t, time.Time(*loadRecord(t, env, "smp").ImportedAt).Equal(time.Time(importedAt)), "The same file must not be imported twice")
		})

		t.Run("KeepsTheStoredLicenseOverABadFile", func(t *testing.T) {
			resetLicenseTable(t, env)

			newer := writeLicenseFile(t, signLicense(t, signer, func(l *licensing.License) { l.ID = "LIC-NEW" }))
			_, err := Load(env.Ctx, env.DB, env.DS.Kind, product, &config.LicenseConfig{AutoMigrate: true, File: newer}, "", testNow)
			require.NoError(t, err, "Should import the newer license")

			for name, content := range map[string]string{
				"Older":           signLicense(t, signer, func(l *licensing.License) { l.ID, l.IssuedAt = "LIC-OLD", testNow.Add(-48*time.Hour) }),
				"OtherDeployment": signLicense(t, signer, func(l *licensing.License) { l.ID, l.DeploymentCode = "LIC-ELSEWHERE", "dep-x" }),
				"Garbage":         "garbage",
			} {
				boot, err := Load(env.Ctx, env.DB, env.DS.Kind, product, &config.LicenseConfig{File: writeLicenseFile(t, content)}, "", testNow)
				require.NoErrorf(t, err, "A %s file must not stop the boot", name)
				assert.Equalf(t, "LIC-NEW", boot.snapshot.license.ID, "A %s file must not replace the stored license", name)
			}
		})

		t.Run("ProductDerivesTheDeploymentCode", func(t *testing.T) {
			resetLicenseTable(t, env)

			p := *product
			p.DeploymentCode = func(_ context.Context, _ orm.DB, id string) (string, error) { return "derived-" + id, nil }

			boot, err := Load(env.Ctx, env.DB, env.DS.Kind, &p, &config.LicenseConfig{AutoMigrate: true, File: missingFile}, "", testNow)
			require.NoError(t, err, "Should boot with a derived deployment code")
			assert.Equal(t, "derived-"+loadRecord(t, env, "smp").DeploymentID, boot.deploymentCode, "The product's derivation should apply to the stored ID")
		})
	})
}

func TestUnrestricted(t *testing.T) {
	product, _ := newTestProduct(t)
	boot := Unrestricted(product)

	for _, code := range []string{"medical_affairs", "sch.roster", "scp", "sch.roster.export"} {
		assembles, err := boot.Assembles(code)
		require.NoErrorf(t, err, "%s is a catalog code", code)
		assert.Truef(t, assembles, "An unrestricted boot should assemble %s", code)
	}

	_, err := boot.Assembles("pacs")
	require.ErrorIs(t, err, ErrUnknownEntitlement, "A gate naming an undeclared code is a typo, unrestricted or not")
}

func TestAssumed(t *testing.T) {
	product, _ := newTestProduct(t)

	t.Run("GrantCoversDescendantsOnly", func(t *testing.T) {
		boot, err := Assumed(product, []string{"sch"})
		require.NoError(t, err, "sch is a catalog code")

		for code, want := range map[string]bool{
			"sch":               true,
			"sch.roster":        true,
			"sch.roster.export": false,
			"medical_affairs":   false,
			"scp":               false,
		} {
			assembles, err := boot.Assembles(code)
			require.NoErrorf(t, err, "%s is a catalog code", code)
			assert.Equalf(t, want, assembles, "Assembling %s under a grant of sch", code)
		}
	})

	t.Run("SnapshotAgreesWithTheGates", func(t *testing.T) {
		boot, err := Assumed(product, []string{"sch"})
		require.NoError(t, err, "sch is a catalog code")

		assert.Equal(t, licensing.StateActive, boot.snapshot.state(testNow), "An assumed license should read as active")
		assert.True(t, boot.snapshot.allowsPermission("sch.roster.query", testNow), "A token of a granted item should be allowed")
		assert.False(t, boot.snapshot.allowsPermission("sch.roster.export.run", testNow), "A token owned by an add-on outside the grant should be refused")
		assert.False(t, boot.snapshot.status(testNow, boot.assembled).RestartRequired, "The runtime half should start in step with the gates")
	})

	t.Run("UnknownCodeIsRefused", func(t *testing.T) {
		_, err := Assumed(product, []string{"sch", "pacs"})
		require.ErrorIs(t, err, ErrUnknownEntitlement, "Assuming an undeclared code is a typo")
	})
}

func TestBootAssembles(t *testing.T) {
	product, _ := newTestProduct(t)

	boot, err := Assumed(product, []string{"scp"})
	require.NoError(t, err, "scp is a catalog code")

	t.Run("AnyGrantedCodeOpens", func(t *testing.T) {
		assembles, err := boot.Assembles("sch", "scp")
		require.NoError(t, err, "Both codes are declared")
		assert.True(t, assembles, "One granted code should open the gate")
	})

	t.Run("NoGrantedCodeStaysClosed", func(t *testing.T) {
		assembles, err := boot.Assembles("sch", "mqm")
		require.NoError(t, err, "Both codes are declared")
		assert.False(t, assembles, "A gate none of whose codes is granted should stay closed")
	})

	t.Run("EveryCodeMustBeDeclared", func(t *testing.T) {
		_, err := boot.Assembles("scp", "pacs")
		require.ErrorIs(t, err, ErrUnknownEntitlement, "A typo must not hide behind a code that opens the gate")
	})

	t.Run("NoCodeIsRefused", func(t *testing.T) {
		_, err := boot.Assembles()
		require.ErrorIs(t, err, ErrGateWithoutEntitlement, "A gate naming nothing can never open")
	})
}

func TestAdmit(t *testing.T) {
	product, signer := newTestProduct(t)
	cat := newCatalog(product.Catalog)

	current := evaluate(product, cat, "dep-1", stored{content: signLicense(t, signer, nil)}, testNow)
	none := evaluate(product, cat, "dep-1", stored{}, testNow)

	tests := []struct {
		name    string
		current *snapshot
		build   *monitor.BuildInfo
		content string
		want    error
	}{
		{"Newer", current, nil, signLicense(t, signer, func(l *licensing.License) { l.IssuedAt = testNow }), nil},
		{"SameIssueTime", current, nil, signLicense(t, signer, func(l *licensing.License) { l.ID = "LIC-2" }), nil},
		{"FirstLicense", none, nil, signLicense(t, signer, nil), nil},
		{"Garbage", current, nil, "garbage", licensing.ErrFileInvalid},
		{"OtherProduct", current, nil, signLicense(t, signer, func(l *licensing.License) { l.Product = "pmrm" }), licensing.ErrProductMismatch},
		{"OtherDeployment", current, nil, signLicense(t, signer, func(l *licensing.License) { l.DeploymentCode = "dep-2" }), licensing.ErrDeploymentMismatch},
		{
			"MaintenanceEndedBeforeThisBuild", current, &monitor.BuildInfo{BuildTime: testNow.Local().Format(time.DateTime)},
			signLicense(t, signer, func(l *licensing.License) { l.MaintenanceExpiresAt = at(-day) }), licensing.ErrMaintenanceExpired,
		},
		{"PastGrace", current, nil, signLicense(t, signer, func(l *licensing.License) { l.ExpiresAt = at(-20 * day) }), licensing.ErrExpired},
		{"InsideGrace", current, nil, signLicense(t, signer, func(l *licensing.License) { l.ExpiresAt = at(-day) }), nil},
		{"Older", current, nil, signLicense(t, signer, func(l *licensing.License) { l.IssuedAt = testNow.Add(-48 * time.Hour) }), licensing.ErrOutdated},
		{
			"OlderThanALicenseForAnotherDeployment",
			evaluate(product, cat, "dep-1", stored{content: signLicense(t, signer, func(l *licensing.License) { l.DeploymentCode = "dep-2" })}, testNow),
			nil, signLicense(t, signer, func(l *licensing.License) { l.IssuedAt = testNow.Add(-48 * time.Hour) }), nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := *product
			p.Build = tt.build

			_, err := admit(&p, "dep-1", tt.current, tt.content, testNow)
			if tt.want == nil {
				require.NoError(t, err, "The license should be admitted")

				return
			}

			require.ErrorIs(t, err, tt.want, "The import should be refused with the expected error")
		})
	}
}
