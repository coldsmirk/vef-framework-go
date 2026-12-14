package vef

import (
	"context"
	"fmt"
	"os"
	"time"

	"go.uber.org/fx"

	"github.com/coldsmirk/vef-framework-go/config"
	iconfig "github.com/coldsmirk/vef-framework-go/internal/config"
	"github.com/coldsmirk/vef-framework-go/internal/database"
	ilicensing "github.com/coldsmirk/vef-framework-go/internal/licensing"
	iorm "github.com/coldsmirk/vef-framework-go/internal/orm"
	"github.com/coldsmirk/vef-framework-go/licensing"
)

// LicenseGate is a product's license as decided before the application graph
// is built. Gate assembles a licensed feature's modules and leaves an
// unlicensed one out entirely — its API resources, jobs, subscribers and
// handlers never exist in the process — and Module adds the runtime half:
// licensing.Service, the API check that follows expiries and imports while the
// process runs, and the sys/license resource behind the license page.
//
//	func main() {
//	    lic := vef.LoadLicense(product)
//	    vef.Run(
//	        lic.Module(),
//	        auth.Module, sys.Module, md.Module, // base modules, always assembled
//	        lic.Gate("scp", scp.Module),
//	        lic.Gate("approval", vef.ApprovalModule, approvalx.Module),
//	    )
//	}
//
// A missing or unusable license does not stop the application: it starts with
// its base modules and the license page, so the deployment can import a
// license and restart. A failure to read the configuration or reach the
// primary database does stop it, through the options Gate and Module return.
type LicenseGate struct {
	boot *ilicensing.Boot
	err  error
}

// LoadLicense evaluates product's license against the primary database before
// Run builds the graph: it provisions and verifies sys_license, creates the
// deployment's ID on first boot, and imports a newer license file found at
// vef.license.file. Under VEF_EXPORT_API it connects to nothing and gates
// every feature open, so the manifest describes the whole product.
func LoadLicense(product licensing.Product) *LicenseGate {
	if err := product.Validate(); err != nil {
		return &LicenseGate{err: err}
	}

	if os.Getenv(EnvExportAPI) != "" {
		return &LicenseGate{boot: ilicensing.Unrestricted(&product)}
	}

	boot, err := loadLicense(&product)

	return &LicenseGate{boot: boot, err: err}
}

func loadLicense(product *licensing.Product) (*ilicensing.Boot, error) {
	cfg, err := iconfig.Load()
	if err != nil {
		return nil, err
	}

	var licenseConfig config.LicenseConfig
	if err := cfg.Unmarshal("vef.license", &licenseConfig); err != nil {
		return nil, fmt.Errorf("unmarshal vef.license: %w", err)
	}

	sources, err := iconfig.NewDataSourcesConfig(cfg)
	if err != nil {
		return nil, err
	}

	primary := sources.Primary()

	sqlDB, err := database.Open(primary)
	if err != nil {
		return nil, fmt.Errorf("connect to the primary data source: %w", err)
	}

	defer func() { _ = sqlDB.Close() }()

	db, err := iorm.Open(sqlDB, primary.Kind)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
	defer cancel()

	return ilicensing.Load(ctx, db, primary.Kind, product, &licenseConfig, time.Now())
}

// Gate assembles options only when the license grants the catalog item code.
// A code the product catalog does not declare fails the application, since a
// gate that can never open is a typo rather than a decision.
func (g *LicenseGate) Gate(code string, options ...fx.Option) fx.Option {
	if g.err != nil {
		return fx.Error(fmt.Errorf("load license: %w", g.err))
	}

	assembles, err := g.boot.Assembles(code)
	if err != nil {
		return fx.Error(err)
	}

	if !assembles {
		return fx.Options()
	}

	return fx.Options(options...)
}

// Module returns the runtime half of licensing; pass it to Run once.
func (g *LicenseGate) Module() fx.Option {
	if g.err != nil {
		return fx.Error(fmt.Errorf("load license: %w", g.err))
	}

	return ilicensing.Module(g.boot)
}
