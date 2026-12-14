package licensing

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/muesli/termenv"
	"github.com/spf13/cobra"
	"github.com/tjfoc/gmsm/sm2"
	"github.com/tjfoc/gmsm/x509"

	"github.com/coldsmirk/vef-framework-go/cmd/vef-cli/cmd/internal/cliout"
	"github.com/coldsmirk/vef-framework-go/cryptox"
	"github.com/coldsmirk/vef-framework-go/licensing"
)

const (
	privateKeyFile = "license-private.pem"
	publicKeyFile  = "license-public.pem"
)

// ErrKeyExists refuses to overwrite a key pair: losing the private key means
// every license issued with it can never be renewed under the same product
// key, so keygen never replaces one.
var ErrKeyExists = errors.New("a license key already exists there; move it away first")

// Command returns the license cobra command, the vendor-side tools for
// offline product licensing.
func Command() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "license",
		Short: "Issue and inspect offline product licenses",
		Long: `Vendor-side tools for offline product licensing.

A license is a SM2-signed file naming a product, a licensee, optionally the
deployment code a hospital reads off its license page, and the catalog items it
grants. The private key stays with the issuer; the product embeds the public
key and verifies every license against it, so a license cannot be edited or
forged by whoever holds it.`,
	}

	cmd.AddCommand(keygenCommand(), signCommand(), inspectCommand())

	return cmd
}

func keygenCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "keygen",
		Short: "Generate the vendor's SM2 key pair",
		Long: `Generate the SM2 key pair licenses are signed and verified with.

license-private.pem (PKCS#8) belongs on the issuing machine only and must never
be committed. license-public.pem is what the product embeds, typically with
//go:embed, to build licensing.Product.Verifier through cryptox.NewSM2FromPEM.

Example:
  vef-cli license keygen --out ./keys`,
		RunE: runKeygen,
	}

	cmd.Flags().String("out", ".", "Directory to write the key pair to")

	return cmd
}

func signCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sign",
		Short: "Sign a license payload into a license file",
		Long: `Sign a license payload, given as JSON, into a license file.

The payload carries the fields of licensing.License. issuedAt defaults to now;
expiresAt omitted means perpetual; deploymentCode omitted leaves the license
unbound. Unknown fields are refused, so a misspelled expiry cannot silently
issue a perpetual license.

Example payload:
  {
    "id": "LIC-2026-0137",
    "product": "smp",
    "licensee": "某市第一人民医院",
    "deploymentCode": "6f1d2c1e-8f43-4a1b-9c55-0a9f4c1d2e3f",
    "maintenanceExpiresAt": "2027-12-31T23:59:59+08:00",
    "entitlements": [{"code": "scp"}, {"code": "sch", "expiresAt": "2027-03-31T23:59:59+08:00"}],
    "limits": {"maxUsers": 800}
  }

Example:
  vef-cli license sign --key ./keys/license-private.pem --in payload.json -o license.lic`,
		RunE: runSign,
	}

	cmd.Flags().String("key", privateKeyFile, "The vendor's private key")
	cmd.Flags().String("in", "", "License payload JSON")
	cmd.Flags().StringP("output", "o", "license.lic", "License file to write, or - for stdout")
	_ = cmd.MarkFlagRequired("in")

	return cmd
}

func inspectCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "inspect <license-file>",
		Short: "Verify a license file and print its payload",
		Long: `Verify a license file against the public key and print its payload as JSON.

Example:
  vef-cli license inspect --key ./keys/license-public.pem license.lic`,
		Args: cobra.ExactArgs(1),
		RunE: runInspect,
	}

	cmd.Flags().String("key", publicKeyFile, "The product's public key")

	return cmd
}

func runKeygen(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true

	dir, _ := cmd.Flags().GetString("out")
	privatePath, publicPath := filepath.Join(dir, privateKeyFile), filepath.Join(dir, publicKeyFile)

	for _, path := range []string{privatePath, publicPath} {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrKeyExists, path)
		}
	}

	key, err := sm2.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("generate SM2 key: %w", err)
	}

	privatePEM, err := x509.WritePrivateKeyToPem(key, nil)
	if err != nil {
		return fmt.Errorf("encode private key: %w", err)
	}

	publicPEM, err := x509.WritePublicKeyToPem(&key.PublicKey)
	if err != nil {
		return fmt.Errorf("encode public key: %w", err)
	}

	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}

	if err := os.WriteFile(privatePath, privatePEM, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", privatePath, err)
	}

	if err := os.WriteFile(publicPath, publicPEM, 0o644); err != nil { //nolint:gosec // a public key is meant to be read
		return fmt.Errorf("write %s: %w", publicPath, err)
	}

	out := termenv.NewOutput(cmd.ErrOrStderr())
	cliout.PrintLabeledLine(cmd.ErrOrStderr(), out, "Private key (keep on the issuing machine): ", privatePath, termenv.ANSIYellow)
	cliout.PrintLabeledLine(cmd.ErrOrStderr(), out, "Public key (embed in the product): ", publicPath, termenv.ANSIGreen)

	return nil
}

func runSign(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true

	keyPath, _ := cmd.Flags().GetString("key")
	inPath, _ := cmd.Flags().GetString("in")
	output, _ := cmd.Flags().GetString("output")

	privatePEM, err := os.ReadFile(keyPath) //nolint:gosec // operator-supplied path
	if err != nil {
		return fmt.Errorf("read %s: %w", keyPath, err)
	}

	signer, err := cryptox.NewSM2FromPEM(privatePEM, nil)
	if err != nil {
		return fmt.Errorf("load private key %s: %w", keyPath, err)
	}

	payload, err := os.ReadFile(inPath) //nolint:gosec // operator-supplied path
	if err != nil {
		return fmt.Errorf("read %s: %w", inPath, err)
	}

	lic, err := decodePayload(payload)
	if err != nil {
		return fmt.Errorf("decode %s: %w", inPath, err)
	}

	text, err := licensing.Sign(lic, signer)
	if err != nil {
		return err
	}

	if output == "-" {
		_, err := fmt.Fprint(cmd.OutOrStdout(), text)

		return err
	}

	if err := os.WriteFile(output, []byte(text), 0o644); err != nil { //nolint:gosec // a license file is handed to the customer
		return fmt.Errorf("write %s: %w", output, err)
	}

	cliout.PrintLabeledLine(cmd.ErrOrStderr(), termenv.NewOutput(cmd.ErrOrStderr()), "Signed license "+lic.ID+": ", output, termenv.ANSIGreen)

	return nil
}

// decodePayload reads a license payload, refusing unknown fields and filling
// an omitted issue time with now.
func decodePayload(data []byte) (licensing.License, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var lic licensing.License
	if err := decoder.Decode(&lic); err != nil {
		return licensing.License{}, err
	}

	if lic.IssuedAt.IsZero() {
		lic.IssuedAt = time.Now()
	}

	return lic, nil
}

func runInspect(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true

	keyPath, _ := cmd.Flags().GetString("key")

	publicPEM, err := os.ReadFile(keyPath) //nolint:gosec // operator-supplied path
	if err != nil {
		return fmt.Errorf("read %s: %w", keyPath, err)
	}

	verifier, err := cryptox.NewSM2FromPEM(nil, publicPEM)
	if err != nil {
		return fmt.Errorf("load public key %s: %w", keyPath, err)
	}

	text, err := os.ReadFile(args[0])
	if err != nil {
		return fmt.Errorf("read %s: %w", args[0], err)
	}

	lic, err := licensing.Parse(string(text), verifier)
	if err != nil {
		return err
	}

	encoder := json.NewEncoder(cmd.OutOrStdout())
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)

	return encoder.Encode(lic)
}
