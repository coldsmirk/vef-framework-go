package licensing

import (
	"fmt"
	"maps"
	"time"

	"github.com/coldsmirk/vef-framework-go/licensing"
	"github.com/coldsmirk/vef-framework-go/timex"
)

// clockRollbackTolerance is how far the clock may read behind the latest
// instant this deployment observed before expiry stops being trusted. It is
// generous on purpose: correcting a clock that ran a few hours fast must not
// stop a hospital, while winding it back far enough to stretch a trial gains
// at most this much.
const clockRollbackTolerance = 24 * time.Hour

// stored is what the database holds for a product.
type stored struct {
	content    string
	importedAt *time.Time
	watermark  time.Time
}

// snapshot is one evaluation of the stored license. Expiries are kept as
// instants and resolved against the clock on every question, so a grant ends
// the moment it passes rather than at the next refresh; everything else — the
// signature, the product, the deployment, maintenance, the clock watermark —
// is settled when the snapshot is built.
type snapshot struct {
	product        *licensing.Product
	catalog        *catalog
	deploymentCode string
	// raw is the stored license file as it was imported.
	raw        string
	license    *licensing.License
	importedAt *time.Time
	// problem is a state that makes the license unusable regardless of time;
	// empty when the license itself is sound.
	problem licensing.State
	reason  string
	// grants maps each listed code to the end of its grant: the earlier of its
	// own expiry and the license's, nil meaning perpetual.
	grants map[string]*time.Time
}

func evaluate(product *licensing.Product, cat *catalog, deploymentCode string, st stored, now time.Time) *snapshot {
	s := &snapshot{product: product, catalog: cat, deploymentCode: deploymentCode, raw: st.content, importedAt: st.importedAt}

	if st.content == "" {
		s.problem, s.reason = licensing.StateMissing, "no license has been imported"

		return s
	}

	lic, err := licensing.Parse(st.content, product.Verifier)
	if err != nil {
		s.problem, s.reason = licensing.StateInvalid, err.Error()

		return s
	}

	s.license, s.grants = lic, grantsOf(lic)

	if s.problem, s.reason = applicability(product, deploymentCode, lic); s.problem != "" {
		return s
	}

	if isTimeLimited(lic) && !st.watermark.IsZero() && now.Before(st.watermark.Add(-clockRollbackTolerance)) {
		s.problem = licensing.StateClockRollback
		s.reason = fmt.Sprintf("the clock reads %s, before %s already observed", now.Format(time.RFC3339), st.watermark.Format(time.RFC3339))
	}

	return s
}

// applicability reports why a sound license does not apply to this build and
// deployment, or an empty state when it does.
func applicability(product *licensing.Product, deploymentCode string, lic *licensing.License) (licensing.State, string) {
	if lic.Product != product.Code {
		return licensing.StateProductMismatch, fmt.Sprintf("issued for product %q, this is %q", lic.Product, product.Code)
	}

	if lic.DeploymentCode != "" && lic.DeploymentCode != deploymentCode {
		return licensing.StateDeploymentMismatch, fmt.Sprintf("bound to deployment %s, this is %s", lic.DeploymentCode, deploymentCode)
	}

	if builtAt, ok := buildTime(product); ok && lic.MaintenanceExpiresAt != nil && builtAt.After(*lic.MaintenanceExpiresAt) {
		return licensing.StateMaintenanceExpired, fmt.Sprintf(
			"maintenance ended %s, this build was made %s",
			lic.MaintenanceExpiresAt.Format(time.RFC3339), builtAt.Format(time.RFC3339),
		)
	}

	return "", ""
}

// buildTime reads the running build's time, reporting false when the product
// declares none that parses.
func buildTime(product *licensing.Product) (time.Time, bool) {
	if product.Build == nil || product.Build.BuildTime == "" {
		return time.Time{}, false
	}

	parsed, err := timex.Parse(product.Build.BuildTime)
	if err != nil {
		return time.Time{}, false
	}

	return time.Time(parsed), true
}

func grantsOf(lic *licensing.License) map[string]*time.Time {
	grants := make(map[string]*time.Time, len(lic.Entitlements))
	for _, entitlement := range lic.Entitlements {
		grants[entitlement.Code] = earliest(lic.ExpiresAt, entitlement.ExpiresAt)
	}

	return grants
}

func earliest(a, b *time.Time) *time.Time {
	if a == nil || (b != nil && b.Before(*a)) {
		return b
	}

	return a
}

// isTimeLimited reports whether anything in the license expires, which is the
// only case the clock watermark protects.
func isTimeLimited(lic *licensing.License) bool {
	if lic.ExpiresAt != nil {
		return true
	}

	for _, entitlement := range lic.Entitlements {
		if entitlement.ExpiresAt != nil {
			return true
		}
	}

	return false
}

// phase resolves an expiry against now.
func (s *snapshot) phase(expiresAt *time.Time, now time.Time) licensing.State {
	switch {
	case expiresAt == nil, now.Before(expiresAt.Add(-s.product.EffectiveReminderPeriod())):
		return licensing.StateActive
	case now.Before(*expiresAt):
		return licensing.StateExpiring
	case now.Before(expiresAt.Add(s.product.EffectiveGracePeriod())):
		return licensing.StateGrace
	default:
		return licensing.StateExpired
	}
}

// replaceable returns the license an import would replace when it is one an
// older license must not displace: a license that applies here, even while the
// clock is distrusted. A license for another product or deployment, or one
// that never verified, protects nothing.
func (s *snapshot) replaceable() *licensing.License {
	if s.problem == "" || s.problem == licensing.StateClockRollback {
		return s.license
	}

	return nil
}

func (s *snapshot) allows(code string, now time.Time) bool {
	if s.problem != "" || !s.catalog.has(code) {
		return false
	}

	for _, covering := range s.catalog.lineage(code) {
		if expiresAt, listed := s.grants[covering]; listed && s.phase(expiresAt, now).Usable() {
			return true
		}
	}

	return false
}

func (s *snapshot) allowsPermission(token string, now time.Time) bool {
	owner, controlled := s.catalog.owner(token)
	if !controlled {
		return true
	}

	return s.allows(owner, now)
}

// granted returns the catalog items allowed at now.
func (s *snapshot) granted(now time.Time) map[string]bool {
	granted := make(map[string]bool)
	for code := range s.catalog.parents {
		if s.allows(code, now) {
			granted[code] = true
		}
	}

	return granted
}

func (s *snapshot) state(now time.Time) licensing.State {
	if s.problem != "" {
		return s.problem
	}

	return s.phase(s.license.ExpiresAt, now)
}

func (s *snapshot) limit(name string, now time.Time) (int64, bool) {
	if !s.state(now).Usable() {
		return 0, false
	}

	value, ok := s.license.Limits[name]

	return value, ok
}

// status reports the snapshot at now; assembled is the set the process was
// built with, against which a restart requirement is judged.
func (s *snapshot) status(now time.Time, assembled map[string]bool) licensing.Status {
	status := licensing.Status{
		State:           s.state(now),
		Reason:          s.reason,
		Product:         s.product.Code,
		ProductName:     s.product.Name,
		DeploymentCode:  s.deploymentCode,
		License:         s.license,
		ImportedAt:      s.importedAt,
		Entitlements:    []licensing.EntitlementStatus{},
		RestartRequired: !maps.Equal(s.granted(now), assembled),
		CheckedAt:       now,
	}

	if s.license == nil {
		return status
	}

	if expiresAt := s.license.ExpiresAt; expiresAt != nil {
		graceEndsAt := expiresAt.Add(s.product.EffectiveGracePeriod())
		status.GraceEndsAt = &graceEndsAt

		if status.State == licensing.StateExpired {
			status.Reason = "the license expired " + expiresAt.Format(time.RFC3339)
		}
	}

	for _, entitlement := range s.license.Entitlements {
		expiresAt := s.grants[entitlement.Code]
		status.Entitlements = append(status.Entitlements, licensing.EntitlementStatus{
			Code:      entitlement.Code,
			Name:      s.catalog.names[entitlement.Code],
			Known:     s.catalog.has(entitlement.Code),
			ExpiresAt: expiresAt,
			State:     s.phase(expiresAt, now),
		})
	}

	return status
}
