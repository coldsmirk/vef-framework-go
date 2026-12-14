package licensing

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/coldsmirk/vef-framework-go/cryptox"
	"github.com/coldsmirk/vef-framework-go/monitor"
	"github.com/coldsmirk/vef-framework-go/orm"
)

const (
	// DefaultReminderPeriod is how long before an expiry the license reads as
	// expiring, so administrators see the renewal coming.
	DefaultReminderPeriod = 30 * 24 * time.Hour
	// DefaultGracePeriod is how long after an expiry the licensed features keep
	// working, so a late renewal does not stop a hospital mid-shift.
	DefaultGracePeriod = 15 * 24 * time.Hour
)

// codePattern is the permission-token grammar: entitlement codes share the
// token namespace so a token is owned by the catalog item its leading segments
// name.
var codePattern = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)*$`)

// Product declares a licensable product: the code a license must name, the key
// that verifies it, and the entitlement catalog it can grant. A product is
// declared in code, so everything here is under the vendor's control — the
// reminder and grace periods deliberately are not configuration a deployment
// could edit.
type Product struct {
	// Code identifies the product. A license applies only when its product field
	// equals it. It follows the permission-token grammar.
	Code string
	// Name is the product's display name.
	Name string
	// Verifier checks license signatures. Build it from the vendor's public key
	// alone, for example cryptox.NewSM2FromPEM(nil, publicKeyPEM); the private
	// key never ships with the product.
	Verifier cryptox.Signer
	// Catalog is the entitlement tree. A license that lists an item grants that
	// item and every item beneath it, so the tree decides how features are
	// packaged for sale: a sub-application, a module, a menu and a button are
	// items at different depths.
	Catalog []Item
	// Build describes the running build. A license whose maintenanceExpiresAt
	// precedes Build.BuildTime does not apply to this build. Nil, or a build time
	// that does not parse, skips that check.
	Build *monitor.BuildInfo
	// DeploymentCode derives the code a license is bound to from this
	// deployment's ID, which the framework generates once and keeps in the
	// primary database. Nil uses the ID itself. It runs inside vef.LoadLicense
	// on a connection that closes when the license is decided, so db must not
	// be retained.
	DeploymentCode func(ctx context.Context, db orm.DB, deploymentID string) (string, error)
	// ReminderPeriod overrides DefaultReminderPeriod when positive.
	ReminderPeriod time.Duration
	// GracePeriod overrides DefaultGracePeriod when positive.
	GracePeriod time.Duration
}

// Item is one entitlement in a product's catalog.
type Item struct {
	// Code identifies the item and follows the permission-token grammar. A
	// permission token belongs to the item whose code is its longest
	// segment-wise prefix; a token no item claims is not license-controlled.
	Code string `json:"code"`
	// Name is the item's display name.
	Name string `json:"name"`
	// Children are the items a grant of this one includes.
	Children []Item `json:"children,omitempty"`
}

// EffectiveReminderPeriod returns the reminder period in force.
func (p *Product) EffectiveReminderPeriod() time.Duration {
	if p.ReminderPeriod > 0 {
		return p.ReminderPeriod
	}

	return DefaultReminderPeriod
}

// EffectiveGracePeriod returns the grace period in force.
func (p *Product) EffectiveGracePeriod() time.Duration {
	if p.GracePeriod > 0 {
		return p.GracePeriod
	}

	return DefaultGracePeriod
}

// Validate reports a declaration the framework cannot enforce: a malformed
// product code, a missing verifier, or a catalog item without a well-formed,
// unique code and a name.
func (p *Product) Validate() error {
	if !IsValidCode(p.Code) {
		return fmt.Errorf("%w: product code %q", ErrInvalidProduct, p.Code)
	}

	if p.Name == "" {
		return fmt.Errorf("%w: product %q has no name", ErrInvalidProduct, p.Code)
	}

	if p.Verifier == nil {
		return fmt.Errorf("%w: product %q has no verifier", ErrInvalidProduct, p.Code)
	}

	seen := make(map[string]bool)

	var walk func(items []Item) error

	walk = func(items []Item) error {
		for _, item := range items {
			if !IsValidCode(item.Code) {
				return fmt.Errorf("%w: catalog code %q", ErrInvalidProduct, item.Code)
			}

			if seen[item.Code] {
				return fmt.Errorf("%w: catalog code %q appears twice", ErrInvalidProduct, item.Code)
			}

			if item.Name == "" {
				return fmt.Errorf("%w: catalog item %q has no name", ErrInvalidProduct, item.Code)
			}

			seen[item.Code] = true

			if err := walk(item.Children); err != nil {
				return err
			}
		}

		return nil
	}

	return walk(p.Catalog)
}

// IsValidCode reports whether code follows the dot-separated grammar product
// and entitlement codes share with permission tokens.
func IsValidCode(code string) bool {
	return codePattern.MatchString(code)
}
