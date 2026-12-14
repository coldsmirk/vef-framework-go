package licensing

import (
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tjfoc/gmsm/sm2"

	"github.com/coldsmirk/vef-framework-go/cryptox"
)

// newKeyPair returns a signer holding a fresh SM2 private key and a verifier
// holding only its public key, the way vendor and product hold them.
func newKeyPair(t *testing.T) (signer, verifier cryptox.Signer) {
	t.Helper()

	key, err := sm2.GenerateKey(rand.Reader)
	require.NoError(t, err, "Should generate an SM2 key")

	signer, err = cryptox.NewSM2(key, nil)
	require.NoError(t, err, "Should build the signer")

	verifier, err = cryptox.NewSM2(nil, &key.PublicKey)
	require.NoError(t, err, "Should build the verifier")

	return signer, verifier
}

func sampleLicense() License {
	expiresAt := time.Date(2027, 12, 31, 23, 59, 59, 0, time.FixedZone("CST", 8*3600))

	return License{
		ID:             "LIC-2026-0137",
		Product:        "smp",
		Licensee:       "某市第一人民医院",
		DeploymentCode: "6f1d2c1e-8f43-4a1b-9c55-0a9f4c1d2e3f",
		IssuedAt:       time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC),
		ExpiresAt:      &expiresAt,
		Entitlements: []Entitlement{
			{Code: "scp"},
			{Code: "sch.roster.export", ExpiresAt: &expiresAt},
		},
		Limits: map[string]int64{"maxUsers": 800},
	}
}

func TestSignAndParse(t *testing.T) {
	signer, verifier := newKeyPair(t)

	t.Run("RoundTrip", func(t *testing.T) {
		text, err := Sign(sampleLicense(), signer)
		require.NoError(t, err, "Should sign a valid license")
		assert.True(t, strings.HasPrefix(text, "-----BEGIN VEF LICENSE-----"), "A license file should be a VEF LICENSE PEM block")

		parsed, err := Parse(text, verifier)
		require.NoError(t, err, "Should parse a license it signed")

		want := sampleLicense()
		assert.Equal(t, want.ID, parsed.ID, "ID should survive the round trip")
		assert.Equal(t, want.Licensee, parsed.Licensee, "Licensee should survive the round trip, Chinese included")
		assert.True(t, want.IssuedAt.Equal(parsed.IssuedAt), "IssuedAt should survive the round trip")
		assert.True(t, want.ExpiresAt.Equal(*parsed.ExpiresAt), "ExpiresAt should survive the round trip")
		assert.Equal(t, want.Entitlements[0], parsed.Entitlements[0], "A perpetual grant should keep a nil expiry")
		assert.Equal(t, int64(800), parsed.Limits["maxUsers"], "Limits should survive the round trip")
		assert.Equal(t, FormatVersion, parsed.Version, "Sign should stamp the format version")
	})

	t.Run("SurroundingWhitespace", func(t *testing.T) {
		text, err := Sign(sampleLicense(), signer)
		require.NoError(t, err, "Should sign a valid license")

		_, err = Parse("\n\n  "+text+"\n\n", verifier)
		require.NoError(t, err, "Whitespace around a pasted license should not matter")
	})

	t.Run("TamperedPayload", func(t *testing.T) {
		text, err := Sign(sampleLicense(), signer)
		require.NoError(t, err, "Should sign a valid license")

		block, _ := pem.Decode([]byte(text))
		block.Bytes = []byte(strings.Replace(string(block.Bytes), `"scp"`, `"hrm"`, 1))

		_, err = Parse(string(pem.EncodeToMemory(block)), verifier)
		require.ErrorIs(t, err, ErrSignatureInvalid, "An edited grant must fail verification")
	})

	t.Run("OtherVendorKey", func(t *testing.T) {
		otherSigner, _ := newKeyPair(t)

		text, err := Sign(sampleLicense(), otherSigner)
		require.NoError(t, err, "Should sign with another key")

		_, err = Parse(text, verifier)
		require.ErrorIs(t, err, ErrSignatureInvalid, "A license signed by another key must be refused")
	})

	t.Run("NotPEM", func(t *testing.T) {
		_, err := Parse("not a license", verifier)
		require.ErrorIs(t, err, ErrMalformed, "Arbitrary text must be refused as malformed")
	})

	t.Run("WrongBlockType", func(t *testing.T) {
		text := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("{}")}))

		_, err := Parse(text, verifier)
		require.ErrorIs(t, err, ErrMalformed, "Another PEM block type must be refused as malformed")
	})

	t.Run("MissingSignature", func(t *testing.T) {
		text, err := Sign(sampleLicense(), signer)
		require.NoError(t, err, "Should sign a valid license")

		block, _ := pem.Decode([]byte(text))
		delete(block.Headers, signatureHeader)

		_, err = Parse(string(pem.EncodeToMemory(block)), verifier)
		require.ErrorIs(t, err, ErrMalformed, "A block without a signature must be refused as malformed")
	})

	t.Run("NewerFormatVersion", func(t *testing.T) {
		lic := sampleLicense()
		lic.Version = FormatVersion + 1

		payload, err := json.Marshal(lic)
		require.NoError(t, err, "Should encode the payload")

		signature, err := signer.Sign(string(payload))
		require.NoError(t, err, "Should sign the payload")

		text := string(pem.EncodeToMemory(&pem.Block{Type: pemType, Headers: map[string]string{signatureHeader: signature}, Bytes: payload}))

		_, err = Parse(text, verifier)
		require.ErrorIs(t, err, ErrUnsupportedVersion, "A newer format must be refused rather than half-read")
	})

	t.Run("SignRefusesInvalidPayload", func(t *testing.T) {
		lic := sampleLicense()
		lic.Licensee = "  "

		_, err := Sign(lic, signer)
		require.ErrorIs(t, err, ErrInvalidLicense, "Sign must not produce a license no product could enforce")
	})

	t.Run("VerifierWithoutPublicKey", func(t *testing.T) {
		text, err := Sign(sampleLicense(), signer)
		require.NoError(t, err, "Should sign a valid license")

		_, err = Parse(text, signer)
		require.NoError(t, err, "A signer holding the private key derives its public key and verifies too")
	})
}

func TestLicenseValidate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*License)
		want   error
	}{
		{"Valid", func(*License) {}, nil},
		{"WrongVersion", func(l *License) { l.Version = 0 }, ErrUnsupportedVersion},
		{"EmptyID", func(l *License) { l.ID = "" }, ErrInvalidLicense},
		{"MalformedProduct", func(l *License) { l.Product = "smp/server" }, ErrInvalidLicense},
		{"BlankLicensee", func(l *License) { l.Licensee = " " }, ErrInvalidLicense},
		{"NoIssuedAt", func(l *License) { l.IssuedAt = time.Time{} }, ErrInvalidLicense},
		{"NoEntitlements", func(l *License) { l.Entitlements = nil }, ErrInvalidLicense},
		{"MalformedEntitlement", func(l *License) { l.Entitlements[0].Code = "scp-module" }, ErrInvalidLicense},
		{"DuplicateEntitlement", func(l *License) { l.Entitlements[1].Code = "scp" }, ErrInvalidLicense},
		{"UnnamedLimit", func(l *License) { l.Limits[" "] = 1 }, ErrInvalidLicense},
		{"UnboundAndPerpetual", func(l *License) { l.DeploymentCode, l.ExpiresAt = "", nil }, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lic := sampleLicense()
			lic.Version = FormatVersion
			tt.mutate(&lic)

			err := lic.Validate()
			if tt.want == nil {
				require.NoError(t, err, "The license should be valid")

				return
			}

			require.ErrorIs(t, err, tt.want, "Validate should report the expected defect")
		})
	}
}
