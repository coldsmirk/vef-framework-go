package licensing

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"strings"
	"time"

	"github.com/coldsmirk/vef-framework-go/cryptox"
)

const (
	// FormatVersion is the license payload version this framework reads and
	// writes. A license carrying a newer version is refused rather than read
	// with fields it does not know.
	FormatVersion = 1

	// pemType labels the PEM block that carries a license.
	pemType = "VEF LICENSE"
	// signatureHeader names the PEM header holding the payload's signature.
	signatureHeader = "Signature"
)

// License is the signed payload of a license file: who may run which
// entitlements of which product, on which deployment, until when.
type License struct {
	// Version is the payload format version; Sign sets it to FormatVersion.
	Version int `json:"version"`
	// ID identifies the license in the vendor's records.
	ID string `json:"id"`
	// Product is the code of the product the license applies to.
	Product string `json:"product"`
	// Licensee names the organization the license was issued to; it is shown to
	// every user of the deployment.
	Licensee string `json:"licensee"`
	// DeploymentCode binds the license to one deployment. Empty leaves it
	// unbound, bound by licensee and contract alone.
	DeploymentCode string `json:"deploymentCode,omitempty"`
	// IssuedAt is when the license was signed. An import never replaces a license
	// with one issued earlier.
	IssuedAt time.Time `json:"issuedAt"`
	// ExpiresAt ends the whole license; nil means perpetual.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// MaintenanceExpiresAt ends the maintenance contract: builds made after it
	// do not run under this license, so upgrading requires renewed maintenance.
	// Nil means unlimited.
	MaintenanceExpiresAt *time.Time `json:"maintenanceExpiresAt,omitempty"`
	// Entitlements lists the catalog items granted.
	Entitlements []Entitlement `json:"entitlements"`
	// Limits carries numeric quantities business code enforces itself, such as
	// a user count.
	Limits map[string]int64 `json:"limits,omitempty"`
}

// Entitlement grants one catalog item, with everything beneath it.
type Entitlement struct {
	// Code names the catalog item.
	Code string `json:"code"`
	// ExpiresAt ends this grant alone, as for a trial; nil follows the license.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// Validate reports a payload no product could enforce.
func (l *License) Validate() error {
	switch {
	case l.Version != FormatVersion:
		return fmt.Errorf("%w: version %d, this build reads %d", ErrUnsupportedVersion, l.Version, FormatVersion)
	case strings.TrimSpace(l.ID) == "":
		return fmt.Errorf("%w: id is empty", ErrInvalidLicense)
	case !IsValidCode(l.Product):
		return fmt.Errorf("%w: product code %q", ErrInvalidLicense, l.Product)
	case strings.TrimSpace(l.Licensee) == "":
		return fmt.Errorf("%w: licensee is empty", ErrInvalidLicense)
	case l.IssuedAt.IsZero():
		return fmt.Errorf("%w: issuedAt is missing", ErrInvalidLicense)
	case len(l.Entitlements) == 0:
		return fmt.Errorf("%w: no entitlements", ErrInvalidLicense)
	}

	seen := make(map[string]bool, len(l.Entitlements))
	for _, entitlement := range l.Entitlements {
		if !IsValidCode(entitlement.Code) {
			return fmt.Errorf("%w: entitlement code %q", ErrInvalidLicense, entitlement.Code)
		}

		if seen[entitlement.Code] {
			return fmt.Errorf("%w: entitlement %q appears twice", ErrInvalidLicense, entitlement.Code)
		}

		seen[entitlement.Code] = true
	}

	for name := range l.Limits {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("%w: a limit has no name", ErrInvalidLicense)
		}
	}

	return nil
}

// Sign validates l and returns it as a license file: a PEM block whose body is
// the JSON payload and whose Signature header is signer's signature over
// exactly those bytes. signer must hold the vendor's private key.
func Sign(l License, signer cryptox.Signer) (string, error) {
	l.Version = FormatVersion
	if err := l.Validate(); err != nil {
		return "", err
	}

	payload, err := json.Marshal(l)
	if err != nil {
		return "", fmt.Errorf("encode license: %w", err)
	}

	signature, err := signer.Sign(string(payload))
	if err != nil {
		return "", fmt.Errorf("sign license: %w", err)
	}

	return string(pem.EncodeToMemory(&pem.Block{
		Type:    pemType,
		Headers: map[string]string{signatureHeader: signature},
		Bytes:   payload,
	})), nil
}

// Parse verifies a license file against verifier and returns its payload. The
// signature is checked over the payload bytes as they arrived, never over a
// re-encoding, so nothing the vendor signed can be reinterpreted.
func Parse(text string, verifier cryptox.Signer) (*License, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(text)))
	if block == nil || block.Type != pemType {
		return nil, fmt.Errorf("%w: no %q block", ErrMalformed, pemType)
	}

	signature := block.Headers[signatureHeader]
	if signature == "" {
		return nil, fmt.Errorf("%w: no signature", ErrMalformed)
	}

	valid, err := verifier.Verify(string(block.Bytes), signature)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSignatureInvalid, err)
	}

	if !valid {
		return nil, ErrSignatureInvalid
	}

	var l License
	if err := json.Unmarshal(block.Bytes, &l); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
	}

	if err := l.Validate(); err != nil {
		return nil, err
	}

	return &l, nil
}
