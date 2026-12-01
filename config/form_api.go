package config

// FormAPIConfig configures the optional form API catalog module (vef.form_api).
type FormAPIConfig struct {
	// AutoMigrate provisions the sys_form_api table on startup when missing.
	// Schema verification always runs on boot regardless of this setting.
	AutoMigrate bool `config:"auto_migrate"`
}
