package licensing

import "time"

// State is the condition of a deployment's license, or of one grant in it.
type State string

const (
	// StateMissing means no license has been imported.
	StateMissing State = "missing"
	// StateInvalid means the stored license is malformed or its signature fails.
	StateInvalid State = "invalid"
	// StateProductMismatch means the license was issued for another product.
	StateProductMismatch State = "product_mismatch"
	// StateDeploymentMismatch means the license is bound to another deployment.
	StateDeploymentMismatch State = "deployment_mismatch"
	// StateMaintenanceExpired means this build was made after the license's
	// maintenance ended.
	StateMaintenanceExpired State = "maintenance_expired"
	// StateClockRollback means the clock reads well behind a time this
	// deployment has already observed, so expiry cannot be trusted.
	StateClockRollback State = "clock_rollback"
	// StateActive means licensed and not near expiry.
	StateActive State = "active"
	// StateExpiring means licensed, with expiry inside the reminder period.
	StateExpiring State = "expiring"
	// StateGrace means expired but still inside the grace period, so usable.
	StateGrace State = "grace"
	// StateExpired means expired past the grace period.
	StateExpired State = "expired"
)

// Usable reports whether licensed features work in this state.
func (s State) Usable() bool {
	return s == StateActive || s == StateExpiring || s == StateGrace
}

// Status describes a deployment's license as evaluated at CheckedAt.
type Status struct {
	// State is the license's overall state.
	State State `json:"state"`
	// Reason explains a state that is not usable, for operators and logs.
	Reason string `json:"reason,omitempty"`
	// Product is the running product's code.
	Product string `json:"product"`
	// ProductName is the running product's display name.
	ProductName string `json:"productName"`
	// DeploymentCode is the code a license for this deployment must carry when
	// it is bound; it is what a deployment hands the vendor when applying.
	DeploymentCode string `json:"deploymentCode"`
	// License is the stored license as signed, present whenever it parsed,
	// including when it does not apply to this deployment.
	License *License `json:"license,omitempty"`
	// ImportedAt is when the stored license was imported.
	ImportedAt *time.Time `json:"importedAt,omitempty"`
	// GraceEndsAt is when an expired license stops working.
	GraceEndsAt *time.Time `json:"graceEndsAt,omitempty"`
	// Entitlements reports each grant of the license.
	Entitlements []EntitlementStatus `json:"entitlements"`
	// RestartRequired reports that the licensed features differ from those the
	// running process assembled at boot, which only a restart applies in full.
	RestartRequired bool `json:"restartRequired"`
	// CheckedAt is the instant the status describes.
	CheckedAt time.Time `json:"checkedAt"`
}

// EntitlementStatus reports one grant of a license.
type EntitlementStatus struct {
	// Code names the granted catalog item.
	Code string `json:"code"`
	// Name is the item's display name; empty when this build's catalog has no
	// such item, as for a license issued for a newer release.
	Name string `json:"name"`
	// Known reports whether this build's catalog has the item.
	Known bool `json:"known"`
	// ExpiresAt is when the grant ends: the earlier of its own expiry and the
	// license's. Nil means perpetual.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// State is the grant's own expiry state.
	State State `json:"state"`
}
