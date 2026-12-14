package licensing

import (
	"crypto/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tjfoc/gmsm/sm2"

	"github.com/coldsmirk/vef-framework-go/cryptox"
	"github.com/coldsmirk/vef-framework-go/licensing"
	"github.com/coldsmirk/vef-framework-go/monitor"
)

// testNow is the instant every evaluation in these tests is made at.
var testNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// testCatalog sells two sub-trees and an add-on: the roster export is coded
// under the scheduling module but packaged on its own, so a scheduling grant
// must not include it.
func testCatalog() []licensing.Item {
	return []licensing.Item{
		{Code: "medical_affairs", Name: "Medical Affairs", Children: []licensing.Item{
			{Code: "mqm", Name: "Quality"},
			{Code: "sch", Name: "Scheduling", Children: []licensing.Item{
				{Code: "sch.roster", Name: "Rosters"},
			}},
		}},
		{Code: "scp", Name: "Documents"},
		{Code: "addons", Name: "Add-ons", Children: []licensing.Item{
			{Code: "sch.roster.export", Name: "Roster Export"},
		}},
	}
}

// newTestProduct returns a product verifying with a fresh SM2 key, and the
// vendor's signer for that key.
func newTestProduct(t *testing.T) (*licensing.Product, cryptox.Signer) {
	t.Helper()

	key, err := sm2.GenerateKey(rand.Reader)
	require.NoError(t, err, "Should generate an SM2 key")

	signer, err := cryptox.NewSM2(key, nil)
	require.NoError(t, err, "Should build the vendor signer")

	verifier, err := cryptox.NewSM2(nil, &key.PublicKey)
	require.NoError(t, err, "Should build the product verifier")

	product := &licensing.Product{Code: "smp", Name: "Hospital Management", Verifier: verifier, Catalog: testCatalog()}
	require.NoError(t, product.Validate(), "The test product should be valid")

	return product, signer
}

// signLicense signs a perpetual, unbound license for the medical affairs
// sub-application, adjusted by mutate.
func signLicense(t *testing.T, signer cryptox.Signer, mutate func(*licensing.License)) string {
	t.Helper()

	lic := licensing.License{
		ID:           "LIC-1",
		Product:      "smp",
		Licensee:     "First Hospital",
		IssuedAt:     testNow.Add(-24 * time.Hour),
		Entitlements: []licensing.Entitlement{{Code: "medical_affairs"}},
	}
	if mutate != nil {
		mutate(&lic)
	}

	text, err := licensing.Sign(lic, signer)
	require.NoError(t, err, "Should sign the test license")

	return text
}

func at(offset time.Duration) *time.Time {
	instant := testNow.Add(offset)

	return &instant
}

const day = 24 * time.Hour

func TestEvaluateStates(t *testing.T) {
	product, signer := newTestProduct(t)
	cat := newCatalog(product.Catalog)

	tests := []struct {
		name    string
		content string
		code    string
		build   *monitor.BuildInfo
		want    licensing.State
	}{
		{"Missing", "", "dep-1", nil, licensing.StateMissing},
		{"Invalid", "garbage", "dep-1", nil, licensing.StateInvalid},
		{"ProductMismatch", signLicense(t, signer, func(l *licensing.License) { l.Product = "pmrm" }), "dep-1", nil, licensing.StateProductMismatch},
		{"DeploymentMismatch", signLicense(t, signer, func(l *licensing.License) { l.DeploymentCode = "dep-2" }), "dep-1", nil, licensing.StateDeploymentMismatch},
		{"BoundToThisDeployment", signLicense(t, signer, func(l *licensing.License) { l.DeploymentCode = "dep-1" }), "dep-1", nil, licensing.StateActive},
		{"Unbound", signLicense(t, signer, nil), "dep-1", nil, licensing.StateActive},
		{
			"BuiltAfterMaintenance",
			signLicense(t, signer, func(l *licensing.License) { l.MaintenanceExpiresAt = at(-10 * day) }),
			"dep-1", &monitor.BuildInfo{BuildTime: testNow.Local().Format(time.DateTime)}, licensing.StateMaintenanceExpired,
		},
		{
			"BuiltWithinMaintenance",
			signLicense(t, signer, func(l *licensing.License) { l.MaintenanceExpiresAt = at(10 * day) }),
			"dep-1", &monitor.BuildInfo{BuildTime: testNow.Local().Format(time.DateTime)}, licensing.StateActive,
		},
		{
			"UnknownBuildTime",
			signLicense(t, signer, func(l *licensing.License) { l.MaintenanceExpiresAt = at(-10 * day) }),
			"dep-1", &monitor.BuildInfo{BuildTime: "unknown"}, licensing.StateActive,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := *product
			p.Build = tt.build

			snap := evaluate(&p, cat, tt.code, stored{content: tt.content}, testNow)
			assert.Equal(t, tt.want, snap.state(testNow), "The license should evaluate to the expected state")

			if !tt.want.Usable() {
				assert.NotEmpty(t, snap.reason, "An unusable state should carry its reason")
				assert.False(t, snap.allows("sch", testNow), "Nothing is licensed while the license is unusable")
				assert.True(t, snap.allowsPermission("sys.user.query", testNow), "A token no item owns stays allowed")
			}
		})
	}
}

func TestEvaluateCoverage(t *testing.T) {
	product, signer := newTestProduct(t)
	snap := evaluate(product, newCatalog(product.Catalog), "dep-1", stored{content: signLicense(t, signer, nil)}, testNow)

	for code, want := range map[string]bool{
		"medical_affairs":   true,
		"mqm":               true,
		"sch":               true,
		"sch.roster":        true,
		"scp":               false,
		"sch.roster.export": false,
		"addons":            false,
		"undeclared":        false,
	} {
		assert.Equalf(t, want, snap.allows(code, testNow), "Grant of %s under a medical_affairs license", code)
	}

	for token, want := range map[string]bool{
		"sch.roster.query":  true,
		"sch.roster.export": false,
		"scp.doc.query":     false,
		"mqm.audit.create":  true,
		"sys.user.query":    true,
	} {
		assert.Equalf(t, want, snap.allowsPermission(token, testNow), "Permission %s under a medical_affairs license", token)
	}

	assert.Equal(t,
		map[string]bool{"medical_affairs": true, "mqm": true, "sch": true, "sch.roster": true},
		snap.granted(testNow),
		"The granted set should hold the listed item and its catalog descendants only",
	)
}

func TestEvaluatePhases(t *testing.T) {
	product, signer := newTestProduct(t)
	cat := newCatalog(product.Catalog)

	tests := []struct {
		name      string
		expiresAt *time.Time
		want      licensing.State
	}{
		{"Perpetual", nil, licensing.StateActive},
		{"FarFromExpiry", at(40 * day), licensing.StateActive},
		{"InsideReminder", at(10 * day), licensing.StateExpiring},
		{"InsideGrace", at(-5 * day), licensing.StateGrace},
		{"PastGrace", at(-20 * day), licensing.StateExpired},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content := signLicense(t, signer, func(l *licensing.License) { l.ExpiresAt = tt.expiresAt })
			snap := evaluate(product, cat, "dep-1", stored{content: content}, testNow)

			status := snap.status(testNow, nil)
			assert.Equal(t, tt.want, status.State, "The license should be in the expected phase")
			assert.Equal(t, tt.want.Usable(), snap.allows("sch", testNow), "Grants should follow the license's usability")

			if tt.expiresAt == nil {
				assert.Nil(t, status.GraceEndsAt, "A perpetual license has no grace end")

				return
			}

			require.NotNil(t, status.GraceEndsAt, "A time-limited license reports its grace end")
			assert.True(t, status.GraceEndsAt.Equal(tt.expiresAt.Add(licensing.DefaultGracePeriod)), "Grace should end one grace period after expiry")
		})
	}

	t.Run("ExpiryTakesEffectWithoutRefresh", func(t *testing.T) {
		content := signLicense(t, signer, func(l *licensing.License) { l.ExpiresAt = at(day) })
		snap := evaluate(product, cat, "dep-1", stored{content: content}, testNow)

		assert.True(t, snap.allows("sch", testNow), "Licensed before expiry")
		assert.False(t, snap.allows("sch", testNow.Add(day+licensing.DefaultGracePeriod)), "The same snapshot stops granting once grace passes")
	})

	t.Run("ProductPeriods", func(t *testing.T) {
		p := *product
		p.GracePeriod = time.Hour

		content := signLicense(t, signer, func(l *licensing.License) { l.ExpiresAt = at(-2 * time.Hour) })
		snap := evaluate(&p, cat, "dep-1", stored{content: content}, testNow)
		assert.Equal(t, licensing.StateExpired, snap.state(testNow), "A product's own grace period should apply")
	})
}

func TestEvaluateEntitlementExpiry(t *testing.T) {
	product, signer := newTestProduct(t)
	cat := newCatalog(product.Catalog)

	content := signLicense(t, signer, func(l *licensing.License) {
		l.ExpiresAt = at(60 * day)
		l.Entitlements = []licensing.Entitlement{
			{Code: "medical_affairs"},
			{Code: "scp", ExpiresAt: at(-20 * day)},
			{Code: "sch.roster.export", ExpiresAt: at(90 * day)},
			{Code: "pacs"},
		}
	})
	snap := evaluate(product, cat, "dep-1", stored{content: content}, testNow)

	assert.True(t, snap.allows("sch", testNow), "A grant following the license should hold")
	assert.False(t, snap.allows("scp", testNow), "A trial past its grace should end on its own")
	assert.True(t, snap.allows("sch.roster.export", testNow), "An add-on grant should hold")

	status := snap.status(testNow, nil)
	require.Len(t, status.Entitlements, 4, "Every listed grant should be reported")

	byCode := make(map[string]licensing.EntitlementStatus)
	for _, entitlement := range status.Entitlements {
		byCode[entitlement.Code] = entitlement
	}

	assert.Equal(t, licensing.StateExpired, byCode["scp"].State, "The expired trial should read expired")
	assert.Equal(t, "Documents", byCode["scp"].Name, "A known grant should carry its catalog name")
	assert.True(t, byCode["sch.roster.export"].ExpiresAt.Equal(*at(60 * day)), "A grant cannot outlive its license")
	assert.False(t, byCode["pacs"].Known, "A grant this build does not know should be flagged")
	assert.Empty(t, byCode["pacs"].Name, "An unknown grant has no name")
	assert.Equal(t, licensing.StateActive, byCode["medical_affairs"].State, "A grant two months from expiry is active")
}

func TestEvaluateClockRollback(t *testing.T) {
	product, signer := newTestProduct(t)
	cat := newCatalog(product.Catalog)

	limited := signLicense(t, signer, func(l *licensing.License) { l.ExpiresAt = at(300 * day) })
	trial := signLicense(t, signer, func(l *licensing.License) {
		l.Entitlements = []licensing.Entitlement{{Code: "scp", ExpiresAt: at(300 * day)}}
	})
	perpetual := signLicense(t, signer, nil)

	tests := []struct {
		name      string
		content   string
		watermark time.Time
		want      licensing.State
	}{
		{"WoundBackOnLimitedLicense", limited, testNow.Add(48 * time.Hour), licensing.StateClockRollback},
		{"WoundBackOnTrialGrant", trial, testNow.Add(48 * time.Hour), licensing.StateClockRollback},
		{"WithinTolerance", limited, testNow.Add(23 * time.Hour), licensing.StateActive},
		{"PerpetualIgnoresTheClock", perpetual, testNow.Add(480 * time.Hour), licensing.StateActive},
		{"NoWatermarkYet", limited, time.Time{}, licensing.StateActive},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := evaluate(product, cat, "dep-1", stored{content: tt.content, watermark: tt.watermark}, testNow)
			assert.Equal(t, tt.want, snap.state(testNow), "The clock check should give the expected state")
		})
	}
}

func TestSnapshotLimit(t *testing.T) {
	product, signer := newTestProduct(t)
	cat := newCatalog(product.Catalog)

	content := signLicense(t, signer, func(l *licensing.License) {
		l.Limits = map[string]int64{"maxUsers": 800}
		l.ExpiresAt = at(-20 * day)
	})

	snap := evaluate(product, cat, "dep-1", stored{content: content}, testNow)
	_, ok := snap.limit("maxUsers", testNow)
	assert.False(t, ok, "Limits are withheld once the license stops working")

	value, ok := snap.limit("maxUsers", testNow.Add(-20*day))
	assert.True(t, ok, "A usable license reports its limit")
	assert.Equal(t, int64(800), value, "The limit should carry its signed value")

	_, ok = snap.limit("campuses", testNow.Add(-20*day))
	assert.False(t, ok, "An absent limit is reported as absent")

	_, ok = evaluate(product, cat, "dep-1", stored{}, testNow).limit("maxUsers", testNow)
	assert.False(t, ok, "Without a license there are no limits")
}

func TestSnapshotStatus(t *testing.T) {
	product, signer := newTestProduct(t)
	cat := newCatalog(product.Catalog)
	importedAt := testNow.Add(-time.Hour)

	snap := evaluate(product, cat, "dep-1", stored{content: signLicense(t, signer, nil), importedAt: &importedAt}, testNow)

	status := snap.status(testNow, snap.granted(testNow))
	assert.Equal(t, "smp", status.Product, "The product code should be reported")
	assert.Equal(t, "Hospital Management", status.ProductName, "The product name should be reported")
	assert.Equal(t, "dep-1", status.DeploymentCode, "The deployment code should be reported for applications")
	assert.Equal(t, &importedAt, status.ImportedAt, "The import time should be reported")
	assert.True(t, status.CheckedAt.Equal(testNow), "The status should say when it was taken")
	assert.False(t, status.RestartRequired, "No restart is needed while the grants match the assembled set")

	assert.True(t, snap.status(testNow, map[string]bool{"scp": true}).RestartRequired,
		"A restart is needed once the grants differ from what the process assembled")

	missing := evaluate(product, cat, "dep-1", stored{}, testNow).status(testNow, map[string]bool{})
	assert.NotNil(t, missing.Entitlements, "Entitlements should serialize as an empty list, not null")
	assert.Nil(t, missing.License, "A missing license reports none")
	assert.False(t, missing.RestartRequired, "Nothing granted and nothing assembled needs no restart")
}
