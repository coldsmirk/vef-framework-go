package vef

import (
	"crypto/rand"
	"fmt"
	"io"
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

// gateAssembles reports whether Gate passes its options for code to the graph.
func gateAssembles(t *testing.T, gate *LicenseGate, code string) bool {
	t.Helper()

	return supplyAssembles(t, func(supply fx.Option) fx.Option { return gate.Gate(code, supply) })
}

// gateAnyAssembles reports whether GateAny passes its options for codes to the
// graph.
func gateAnyAssembles(t *testing.T, gate *LicenseGate, codes ...string) bool {
	t.Helper()

	return supplyAssembles(t, func(supply fx.Option) fx.Option { return gate.GateAny(codes, supply) })
}

// supplyAssembles reports whether gated let the supply it wraps reach the
// graph, by asking for the value only that supply provides.
func supplyAssembles(t *testing.T, gated func(supply fx.Option) fx.Option) bool {
	t.Helper()

	type marker struct{}

	var got *marker

	app := fx.New(fx.NopLogger, gated(fx.Supply(&marker{})), fx.Populate(&got))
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

	t.Run("ImportsTheFileBesideTheConfiguration", func(t *testing.T) {
		// The configuration sits in the working directory of a container, not
		// in a configs directory, and names no license file.
		dir := t.TempDir()
		toml := fmt.Sprintf("[vef.data_sources.primary]\ntype = \"sqlite\"\npath = %q\n\n[vef.license]\nauto_migrate = true\n", filepath.Join(dir, "app.db"))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "application.toml"), []byte(toml), 0o600), "Should write the configuration")
		t.Setenv(config.EnvConfigPath, dir)

		content, err := licensing.Sign(licensing.License{
			ID:           "LIC-2",
			Product:      "smp",
			Licensee:     "Second Hospital",
			IssuedAt:     time.Now().Add(-time.Hour),
			Entitlements: []licensing.Entitlement{{Code: "scp"}},
		}, signer)
		require.NoError(t, err, "Should sign the license")
		require.NoError(t, os.WriteFile(filepath.Join(dir, config.DefaultLicenseFileName), []byte(content), 0o600), "Should drop the license beside the configuration")

		gate := LoadLicense(product)
		require.NoError(t, gate.err, "A boot with a license beside the configuration should succeed")
		assert.True(t, gateAssembles(t, gate, "scp"), "The license beside the configuration should be imported")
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

func TestAssumeLicense(t *testing.T) {
	product, _ := testLicenseProduct(t)
	// The self-service leave entry is coded under scp but sold with scheduling.
	product.Catalog = []licensing.Item{
		{Code: "sch", Name: "Scheduling", Children: []licensing.Item{{Code: "scp.my_leave", Name: "My Leave"}}},
		{Code: "scp", Name: "Documents"},
	}

	t.Run("GatesFollowTheGrant", func(t *testing.T) {
		gate := AssumeLicense(product, "sch")

		assert.True(t, gateAssembles(t, gate, "sch"), "The granted item should be assembled")
		assert.True(t, gateAssembles(t, gate, "scp.my_leave"), "A grant should cover the item's catalog descendants")
		assert.False(t, gateAssembles(t, gate, "scp"), "An item the license does not grant should not be assembled")
	})

	t.Run("NoCodesGrantsNothing", func(t *testing.T) {
		gate := AssumeLicense(product)

		assert.False(t, gateAssembles(t, gate, "sch"), "A license granting nothing should assemble nothing gated")
		assert.False(t, gateAssembles(t, gate, "scp"), "A license granting nothing should assemble nothing gated")
	})

	t.Run("ServiceAnswersAsTheLicense", func(t *testing.T) {
		writeConfigProject(t)

		var svc licensing.Service

		gate := AssumeLicense(product, "sch")
		err := ExportAPI(io.Discard, gate.Module(), fx.Populate(&svc))
		require.NoError(t, err, "The runtime half should build from an assumed license without a database")
		require.NotNil(t, svc, "licensing.Service should be injectable")

		assert.Equal(t, licensing.StateActive, svc.Status().State, "An assumed license should read as active")
		assert.True(t, svc.Allows("sch"), "The granted item should be allowed")
		assert.False(t, svc.Allows("scp"), "An item the license does not grant should not be allowed")
		assert.True(t, svc.AllowsPermission("scp.my_leave.create"), "A token owned by a granted descendant should be allowed")
		assert.False(t, svc.AllowsPermission("scp.doc.query"), "A token owned by an ungranted item should be refused")
		assert.True(t, svc.AllowsPermission("sys.user.query"), "A token no item owns should not be license-controlled")
	})

	t.Run("UnknownCodeFailsTheGraph", func(t *testing.T) {
		gate := AssumeLicense(product, "pacs")

		require.ErrorContains(t, fx.New(fx.NopLogger, gate.Module()).Err(), "pacs", "Module must surface the undeclared code")
		require.ErrorContains(t, fx.New(fx.NopLogger, gate.Gate("sch")).Err(), "pacs", "A gate must surface it too")
	})

	t.Run("InvalidProductFailsTheGraph", func(t *testing.T) {
		invalid := product
		invalid.Verifier = nil

		gate := AssumeLicense(invalid, "sch")
		require.ErrorIs(t, fx.New(fx.NopLogger, gate.Gate("sch")).Err(), licensing.ErrInvalidProduct, "The declaration error must stop the application")
	})
}

func TestGateAny(t *testing.T) {
	product, _ := testLicenseProduct(t)

	t.Run("OpensWhenAnyCodeIsGranted", func(t *testing.T) {
		gate := AssumeLicense(product, "scp")

		assert.True(t, gateAnyAssembles(t, gate, "sch", "scp"), "One granted code should open the gate")
		assert.True(t, gateAnyAssembles(t, gate, "scp", "sch"), "The order of the codes should not matter")
	})

	t.Run("StaysClosedWhenNoneIsGranted", func(t *testing.T) {
		gate := AssumeLicense(product)

		assert.False(t, gateAnyAssembles(t, gate, "sch", "scp"), "A gate none of whose codes is granted should stay closed")
	})

	t.Run("UnknownCodeFailsTheGraph", func(t *testing.T) {
		gate := AssumeLicense(product, "sch")

		err := fx.New(fx.NopLogger, gate.GateAny([]string{"sch", "pacs"})).Err()
		require.ErrorContains(t, err, "pacs", "An undeclared code must stop the application even when another code opens the gate")
	})

	t.Run("EmptyListFailsTheGraph", func(t *testing.T) {
		gate := AssumeLicense(product, "sch")

		err := fx.New(fx.NopLogger, gate.GateAny(nil)).Err()
		require.ErrorContains(t, err, "at least one entitlement", "A gate naming no code can never open and must stop the application")
	})
}
