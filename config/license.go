package config

// DefaultLicenseFile is where a license file dropped beside the configuration
// is looked for, relative to the working directory.
const DefaultLicenseFile = "configs/license.lic"

// LicenseConfig configures offline product licensing (vef.license), read at
// boot by vef.LoadLicense.
type LicenseConfig struct {
	// AutoMigrate provisions the sys_license table on startup when missing.
	// Schema verification always runs on boot regardless of this setting.
	AutoMigrate bool `config:"auto_migrate"`
	// File is a license file imported at boot when it is newer than the stored
	// license. Empty means DefaultLicenseFile. A missing file is not an error:
	// importing through the license page stores the license in the database.
	File string `config:"file"`
}

// EffectiveFile returns the license file path in force.
func (c *LicenseConfig) EffectiveFile() string {
	if c.File != "" {
		return c.File
	}

	return DefaultLicenseFile
}
