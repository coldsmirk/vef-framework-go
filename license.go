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
//	        lic.GateAny([]string{"hr", "mms"}, hr.Module), // shared by both
//	    )
//	}
//
// A missing or unusable license does not stop the application: it starts with
// its base modules and the license page, so the deployment can import a
// license and restart. A failure to read the configuration or reach the
// primary database does stop it, through the options the gates and Module
// return.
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
	cfg, err := iconfig.Read()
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

	return ilicensing.Load(ctx, db, primary.Kind, product, &licenseConfig, cfg.Dir(), time.Now())
}

// AssumeLicense returns the gate a license granting exactly codes, and through
// the catalog tree their descendants, would produce, decided in memory: it
// reads no configuration and opens no database. It is for tests that build the
// application under one sale to prove it assembles, typically once per
// combination through ExportAPI, and licensing.Service answers as that license
// would. A started application rereads sys_license like any deployment, so it
// stands in for no license at run time. A code the catalog does not declare
// fails the application, as it does in a gate.
func AssumeLicense(product licensing.Product, codes ...string) *LicenseGate {
	if err := product.Validate(); err != nil {
		return &LicenseGate{err: err}
	}

	boot, err := ilicensing.Assumed(&product, codes)

	return &LicenseGate{boot: boot, err: err}
}

// Gate assembles options only when the license grants the catalog item code.
// A code the product catalog does not declare fails the application, since a
// gate that can never open is a typo rather than a decision.
func (g *LicenseGate) Gate(code string, options ...fx.Option) fx.Option {
	return g.GateAny([]string{code}, options...)
}

// GateAny assembles options when the license grants any of the catalog items
// codes. It is for code that features sold separately share, such as a module
// one feature is built on and another reuses: the code is present whenever
// either is licensed, while each feature's permission tokens still answer to
// its own grant at run time. Every code must be declared in the catalog, and
// an empty list fails the application, since such a gate can never open.
func (g *LicenseGate) GateAny(codes []string, options ...fx.Option) fx.Option {
	if g.err != nil {
		return fx.Error(fmt.Errorf("load license: %w", g.err))
	}

	assembles, err := g.boot.Assembles(codes...)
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
