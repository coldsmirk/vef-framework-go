package vef

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tjfoc/gmsm/sm2"
	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/cryptox"
	"github.com/coldsmirk/vef-framework-go/licensing"
)

// testLicenseProduct returns a two-item product and the vendor signer for it.
func testLicenseProduct(t *testing.T) (licensing.Product, cryptox.Signer) {
	t.Helper()

	key, err := sm2.GenerateKey(rand.Reader)
	require.NoError(t, err, "Should generate the vendor key")

	signer, err := cryptox.NewSM2(key, nil)
	require.NoError(t, err, "Should build the vendor signer")

	verifier, err := cryptox.NewSM2(nil, &key.PublicKey)
	require.NoError(t, err, "Should build the product verifier")

	return licensing.Product{
		Code:     "smp",
		Name:     "Hospital Management",
		Verifier: verifier,
		Catalog:  []licensing.Item{{Code: "sch", Name: "Scheduling"}, {Code: "scp", Name: "Documents"}},
	}, signer
}

// gateAssembles reports whether the gate's options reached the graph, by
// asking for a value only the gated option supplies.
func gateAssembles(t *testing.T, gate *LicenseGate, code string) bool {
	t.Helper()

	type marker struct{}

	var got *marker

	app := fx.New(fx.NopLogger, gate.Gate(code, fx.Supply(&marker{})), fx.Populate(&got))
	if err := app.Err(); err != nil {
		require.ErrorContains(t, err, "missing type", "Only the gated supply may be missing: %v", err)

		return false
	}

	return got != nil
}

func TestLoadLicense(t *testing.T) {
	product, signer := testLicenseProduct(t)

	t.Run("BootsFromTheConfiguration", func(t *testing.T) {
		dir := t.TempDir()
		licenseFile := filepath.Join(dir, "license.lic")

		toml := fmt.Sprintf(
			"[vef.data_sources.primary]\ntype = \"sqlite\"\npath = %q\n\n[vef.license]\nauto_migrate = true\nfile = %q\n",
			filepath.Join(dir, "app.db"), licenseFile,
		)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "application.toml"), []byte(toml), 0o600), "Should write the configuration")
		t.Setenv(config.EnvConfigPath, dir)

		gate := LoadLicense(product)
		require.NoError(t, gate.err, "An unlicensed first boot should not fail")
		assert.False(t, gateAssembles(t, gate, "sch"), "Nothing is assembled before a license exists")

		content, err := licensing.Sign(licensing.License{
			ID:           "LIC-1",
			Product:      "smp",
			Licensee:     "First Hospital",
			IssuedAt:     time.Now().Add(-time.Hour),
			Entitlements: []licensing.Entitlement{{Code: "sch"}},
		}, signer)
		require.NoError(t, err, "Should sign the license")
		require.NoError(t, os.WriteFile(licenseFile, []byte(content), 0o600), "Should drop the license file")

		gate = LoadLicense(product)
		require.NoError(t, gate.err, "A boot with a license file should succeed")
		assert.True(t, gateAssembles(t, gate, "sch"), "The licensed module should be assembled")
		assert.False(t, gateAssembles(t, gate, "scp"), "The unlicensed module should not")
	})

	t.Run("ExportModeOpensEveryGate", func(t *testing.T) {
		t.Setenv(EnvExportAPI, "-")
		t.Setenv(config.EnvConfigPath, t.TempDir())

		gate := LoadLicense(product)
		require.NoError(t, gate.err, "Export mode must not need a configuration or a database")
		assert.True(t, gateAssembles(t, gate, "sch"), "The manifest should describe every licensable module")
		assert.True(t, gateAssembles(t, gate, "scp"), "The manifest should describe every licensable module")
	})

	t.Run("UnknownCodeFailsTheGraph", func(t *testing.T) {
		t.Setenv(EnvExportAPI, "-")

		err := fx.New(fx.NopLogger, LoadLicense(product).Gate("pacs")).Err()
		require.ErrorContains(t, err, "pacs", "A gate naming an undeclared code must stop the application")
	})

	t.Run("InvalidProductFailsTheGraph", func(t *testing.T) {
		invalid := product
		invalid.Verifier = nil

		gate := LoadLicense(invalid)
		require.ErrorIs(t, fx.New(fx.NopLogger, gate.Module()).Err(), licensing.ErrInvalidProduct, "Module must surface the declaration error")
		require.ErrorIs(t, fx.New(fx.NopLogger, gate.Gate("sch")).Err(), licensing.ErrInvalidProduct, "Gate must surface it too, even without Module")
	})

	t.Run("UnreachableConfigurationFailsTheGraph", func(t *testing.T) {
		t.Setenv(config.EnvConfigPath, t.TempDir())

		gate := LoadLicense(product)
		require.Error(t, fx.New(fx.NopLogger, gate.Module()).Err(), "A boot that cannot read its configuration must stop")
	})
}
