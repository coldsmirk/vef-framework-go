package licensing

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/coldsmirk/vef-framework-go/config"
	"github.com/coldsmirk/vef-framework-go/internal/logx"
	"github.com/coldsmirk/vef-framework-go/licensing"
	"github.com/coldsmirk/vef-framework-go/orm"
)

var logger = logx.Named("licensing")

// Boot is the license decision taken before the application graph is built:
// the evaluation the gates read, and the set of catalog items the process
// therefore assembles. The runtime half starts from it.
type Boot struct {
	product        *licensing.Product
	catalog        *catalog
	deploymentCode string
	snapshot       *snapshot
	assembled      map[string]bool
}

// Load evaluates the product's license against the primary database: it
// provisions and verifies sys_license, creates the deployment's row on first
// boot, imports a newer license file when one sits at the configured path or,
// with none configured, beside the configuration file in configDir, and
// advances the clock watermark. Database and schema failures are returned; a
// missing or unusable license is not an error, it yields a Boot that assembles
// nothing gated.
func Load(
	ctx context.Context,
	db orm.DB,
	kind config.DBKind,
	product *licensing.Product,
	cfg *config.LicenseConfig,
	configDir string,
	now time.Time,
) (*Boot, error) {
	if cfg.AutoMigrate {
		if err := Migrate(ctx, db, kind); err != nil {
			return nil, err
		}
	}

	if err := Verify(ctx, db, kind); err != nil {
		return nil, err
	}

	st := &store{db: db, product: product.Code}

	rec, err := st.ensure(ctx, kind)
	if err != nil {
		return nil, err
	}

	deploymentCode, err := resolveDeploymentCode(ctx, db, product, rec.DeploymentID)
	if err != nil {
		return nil, err
	}

	cat := newCatalog(product.Catalog)

	imported, err := importFile(ctx, st, product, deploymentCode, cfg.EffectiveFile(configDir), evaluate(product, cat, deploymentCode, rec.stored(), now), now)
	if err != nil {
		return nil, err
	}

	if imported {
		if rec, err = st.load(ctx); err != nil {
			return nil, err
		}
	}

	snap := evaluate(product, cat, deploymentCode, rec.stored(), now)
	if err := st.observe(ctx, now); err != nil {
		return nil, err
	}

	boot := &Boot{
		product:        product,
		catalog:        cat,
		deploymentCode: deploymentCode,
		snapshot:       snap,
		assembled:      snap.granted(now),
	}
	boot.report(now)

	return boot, nil
}

// Unrestricted returns a Boot that assembles every catalog item without
// touching a database. It serves API manifest export, where the graph is built
// but never started and the manifest must describe the whole product.
func Unrestricted(product *licensing.Product) *Boot {
	cat := newCatalog(product.Catalog)

	assembled := make(map[string]bool, len(cat.parents))
	for code := range cat.parents {
		assembled[code] = true
	}

	return &Boot{
		product:   product,
		catalog:   cat,
		snapshot:  evaluate(product, cat, "", stored{}, time.Now()),
		assembled: assembled,
	}
}

// Assumed returns a Boot decided as a license granting exactly codes would
// decide it, without a database: the gates open for those items and their
// catalog descendants, and the runtime half starts from the same grant. It
// serves tests that build the application under one sale.
func Assumed(product *licensing.Product, codes []string) (*Boot, error) {
	cat := newCatalog(product.Catalog)

	lic := &licensing.License{
		Version:      licensing.FormatVersion,
		Product:      product.Code,
		Entitlements: make([]licensing.Entitlement, 0, len(codes)),
	}
	for _, code := range codes {
		if !cat.has(code) {
			return nil, fmt.Errorf("%w: %q", ErrUnknownEntitlement, code)
		}

		lic.Entitlements = append(lic.Entitlements, licensing.Entitlement{Code: code})
	}

	snap := &snapshot{product: product, catalog: cat, license: lic, grants: grantsOf(lic)}

	return &Boot{
		product:   product,
		catalog:   cat,
		snapshot:  snap,
		assembled: snap.granted(time.Now()),
	}, nil
}

// Assembles reports whether a gate naming codes assembles its options, which
// it does when any of them is granted. A code the catalog does not declare,
// or no code at all, is an error, since a gate that can never open is a typo
// rather than a decision.
func (b *Boot) Assembles(codes ...string) (bool, error) {
	if len(codes) == 0 {
		return false, ErrGateWithoutEntitlement
	}

	for _, code := range codes {
		if !b.catalog.has(code) {
			return false, fmt.Errorf("%w: %q", ErrUnknownEntitlement, code)
		}
	}

	for _, code := range codes {
		if b.assembled[code] {
			return true, nil
		}
	}

	features := make([]string, len(codes))
	for i, code := range codes {
		features[i] = fmt.Sprintf("%q (%s)", code, b.catalog.names[code])
	}

	logger.Infof("Modules gated on %s are not assembled: not licensed", strings.Join(features, " or "))

	return false, nil
}

func (b *Boot) report(now time.Time) {
	status := b.snapshot.status(now, b.assembled)
	if !status.State.Usable() {
		logger.Warnf(
			"License for %s is %s (%s); only unlicensed features are available. Deployment code: %s",
			b.product.Code, status.State, status.Reason, b.deploymentCode,
		)

		return
	}

	logger.Infof(
		"License %s for %s is %s, issued to %s; %d of %d catalog items licensed. Deployment code: %s",
		status.License.ID, b.product.Code, status.State, status.License.Licensee,
		len(b.assembled), len(b.catalog.parents), b.deploymentCode,
	)
}

func resolveDeploymentCode(ctx context.Context, db orm.DB, product *licensing.Product, deploymentID string) (string, error) {
	if product.DeploymentCode == nil {
		return deploymentID, nil
	}

	code, err := product.DeploymentCode(ctx, db, deploymentID)
	if err != nil {
		return "", fmt.Errorf("derive deployment code: %w", err)
	}

	return code, nil
}

// importFile stores the license file at path when it is admissible and differs
// from the stored license, reporting whether it did. A file that cannot be
// admitted is logged, not returned: a stale or wrong file beside the
// configuration must not keep a deployment from starting on the license it
// already has.
func importFile(ctx context.Context, st *store, product *licensing.Product, deploymentCode, path string, current *snapshot, now time.Time) (bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // operator-configured path
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		logger.Warnf("License file %s cannot be read: %v", path, err)

		return false, nil
	}

	content := strings.TrimSpace(string(data))
	if content == strings.TrimSpace(current.raw) {
		return false, nil
	}

	lic, err := admit(product, deploymentCode, current, content, now)
	if errors.Is(err, licensing.ErrOutdated) {
		logger.Infof("License file %s was issued before the stored license and is ignored", path)

		return false, nil
	}

	if err != nil {
		logger.Warnf("License file %s is not imported: %v", path, err)

		return false, nil
	}

	if err := st.saveContent(ctx, content, orm.OperatorSystem, now); err != nil {
		return false, err
	}

	logger.Infof("Imported license %s from %s", lic.ID, path)

	return true, nil
}

// admit decides whether content may replace the license current holds,
// returning the API error an import reports when it may not.
func admit(product *licensing.Product, deploymentCode string, current *snapshot, content string, now time.Time) (*licensing.License, error) {
	lic, err := licensing.Parse(content, product.Verifier)
	if err != nil {
		logger.Warnf("Rejected a license: %v", err)

		return nil, licensing.ErrFileInvalid
	}

	switch state, _ := applicability(product, deploymentCode, lic); state {
	case licensing.StateProductMismatch:
		return nil, licensing.ErrProductMismatch
	case licensing.StateDeploymentMismatch:
		return nil, licensing.ErrDeploymentMismatch
	case licensing.StateMaintenanceExpired:
		return nil, licensing.ErrMaintenanceExpired
	}

	if current.phase(lic.ExpiresAt, now) == licensing.StateExpired {
		return nil, licensing.ErrExpired
	}

	if replaced := current.replaceable(); replaced != nil && lic.IssuedAt.Before(replaced.IssuedAt) {
		return nil, licensing.ErrOutdated
	}

	return lic, nil
}
