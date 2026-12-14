package config

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLicenseConfigEffectiveFile(t *testing.T) {
	tests := []struct {
		name      string
		file      string
		configDir string
		want      string
	}{
		{"DefaultsBesideTheConfiguration", "", filepath.Join("srv", "app"), filepath.Join("srv", "app", "license.lic")},
		{"DefaultsInTheWorkingDirectory", "", ".", "license.lic"},
		{"ConfiguredFileWins", filepath.Join("keys", "site.lic"), filepath.Join("srv", "app"), filepath.Join("keys", "site.lic")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := LicenseConfig{File: tt.file}

			assert.Equal(t, tt.want, cfg.EffectiveFile(tt.configDir), "EffectiveFile should resolve the license file in force")
		})
	}
}
