package config

import "path/filepath"

// DefaultLicenseFileName is the license file looked for beside the loaded
// configuration file when vef.license.file is not set.
const DefaultLicenseFileName = "license.lic"

// LicenseConfig configures offline product licensing (vef.license), read at
// boot by vef.LoadLicense.
type LicenseConfig struct {
	// AutoMigrate provisions the sys_license table on startup when missing.
	// Schema verification always runs on boot regardless of this setting.
	AutoMigrate bool `config:"auto_migrate"`
	// File is a license file imported at boot when it is newer than the stored
	// license. Empty means DefaultLicenseFileName beside the configuration file.
	// A missing file is not an error: importing through the license page stores
	// the license in the database.
	File string `config:"file"`
}

// EffectiveFile returns the license file path in force: File as configured,
// or DefaultLicenseFileName in configDir, the directory the configuration file
// was read from.
func (c *LicenseConfig) EffectiveFile(configDir string) string {
	if c.File != "" {
		return c.File
	}

	return filepath.Join(configDir, DefaultLicenseFileName)
}
