package licensing

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/cryptox"
	"github.com/coldsmirk/vef-framework-go/licensing"
)

// execute runs the license command with args, returning stdout and the error.
func execute(t *testing.T, args ...string) (string, error) {
	t.Helper()

	cmd := Command()

	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)

	err := cmd.Execute()

	return stdout.String(), err
}

func writePayload(t *testing.T, dir, payload string) string {
	t.Helper()

	path := filepath.Join(dir, "payload.json")
	require.NoError(t, os.WriteFile(path, []byte(payload), 0o600), "Should write the payload")

	return path
}

const payload = `{
  "id": "LIC-2026-0137",
  "product": "smp",
  "licensee": "某市第一人民医院",
  "deploymentCode": "6f1d2c1e-8f43-4a1b-9c55-0a9f4c1d2e3f",
  "expiresAt": "2027-12-31T23:59:59+08:00",
  "entitlements": [{"code": "scp"}, {"code": "sch"}],
  "limits": {"maxUsers": 800}
}`

func TestLicenseCommands(t *testing.T) {
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	privateKey, publicKey := filepath.Join(keys, privateKeyFile), filepath.Join(keys, publicKeyFile)

	_, err := execute(t, "keygen", "--out", keys)
	require.NoError(t, err, "keygen should write a key pair")

	info, err := os.Stat(privateKey)
	require.NoError(t, err, "The private key should exist")
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "The private key should be readable by its owner only")

	t.Run("KeygenNeverOverwrites", func(t *testing.T) {
		before, err := os.ReadFile(privateKey)
		require.NoError(t, err, "Should read the private key")

		_, err = execute(t, "keygen", "--out", keys)
		require.ErrorIs(t, err, ErrKeyExists, "keygen must refuse to replace a key")

		after, err := os.ReadFile(privateKey)
		require.NoError(t, err, "Should read the private key again")
		assert.Equal(t, before, after, "The existing private key must be untouched")
	})

	t.Run("KeysWorkWithTheFrameworkCipher", func(t *testing.T) {
		privatePEM, err := os.ReadFile(privateKey)
		require.NoError(t, err, "Should read the private key")

		publicPEM, err := os.ReadFile(publicKey)
		require.NoError(t, err, "Should read the public key")

		_, err = cryptox.NewSM2FromPEM(privatePEM, publicPEM)
		require.NoError(t, err, "Products load the generated keys through cryptox")
	})

	t.Run("SignThenInspect", func(t *testing.T) {
		licenseFile := filepath.Join(dir, "license.lic")

		_, err := execute(t, "sign", "--key", privateKey, "--in", writePayload(t, dir, payload), "-o", licenseFile)
		require.NoError(t, err, "sign should issue the license")

		stdout, err := execute(t, "inspect", "--key", publicKey, licenseFile)
		require.NoError(t, err, "inspect should verify the license")

		var lic licensing.License
		require.NoError(t, json.Unmarshal([]byte(stdout), &lic), "inspect should print the payload as JSON")
		assert.Equal(t, "某市第一人民医院", lic.Licensee, "The licensee should be printed unescaped")
		assert.False(t, lic.IssuedAt.IsZero(), "An omitted issue time should be filled in")
		assert.Equal(t, int64(800), lic.Limits["maxUsers"], "Limits should be signed")
	})

	t.Run("SignToStdout", func(t *testing.T) {
		stdout, err := execute(t, "sign", "--key", privateKey, "--in", writePayload(t, dir, payload), "-o", "-")
		require.NoError(t, err, "sign should write to stdout")
		assert.True(t, strings.HasPrefix(stdout, "-----BEGIN VEF LICENSE-----"), "stdout should carry the license file only")
	})

	t.Run("SignRefusesUnknownFields", func(t *testing.T) {
		misspelled := strings.Replace(payload, `"expiresAt"`, `"expireAt"`, 1)

		_, err := execute(t, "sign", "--key", privateKey, "--in", writePayload(t, dir, misspelled), "-o", "-")
		require.ErrorContains(t, err, "expireAt", "A misspelled expiry must not issue a perpetual license")
	})

	t.Run("SignRefusesAnInvalidLicense", func(t *testing.T) {
		noGrants := strings.Replace(payload, `[{"code": "scp"}, {"code": "sch"}]`, `[]`, 1)

		_, err := execute(t, "sign", "--key", privateKey, "--in", writePayload(t, dir, noGrants), "-o", "-")
		require.ErrorIs(t, err, licensing.ErrInvalidLicense, "A license granting nothing must not be issued")
	})

	t.Run("InspectRefusesAnotherKey", func(t *testing.T) {
		otherKeys := filepath.Join(dir, "other")
		_, err := execute(t, "keygen", "--out", otherKeys)
		require.NoError(t, err, "Should generate a second key pair")

		licenseFile := filepath.Join(dir, "license.lic")
		_, err = execute(t, "sign", "--key", privateKey, "--in", writePayload(t, dir, payload), "-o", licenseFile)
		require.NoError(t, err, "Should sign the license")

		_, err = execute(t, "inspect", "--key", filepath.Join(otherKeys, publicKeyFile), licenseFile)
		require.ErrorIs(t, err, licensing.ErrSignatureInvalid, "A license must not verify against another product's key")
	})
}
