package cmd

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// helpOutput runs the CLI with args and returns what it printed.
func helpOutput(t *testing.T, args ...string) string {
	t.Helper()

	var out bytes.Buffer

	rootCmd.SetOut(&out)
	rootCmd.SetArgs(args)
	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetArgs(nil)
	})

	require.NoError(t, rootCmd.Execute(), "Asking for help should succeed")

	return out.String()
}

func TestHelpDescribesTheCommandAskedAbout(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    string
		notWant string
	}{
		{"NestedLicenseCommand", []string{"license", "keygen", "--help"}, "Generate the SM2 key pair licenses are signed", "Available Commands:"},
		{"NestedScaffoldCommand", []string{"new", "resource", "--help"}, "--table", "Scaffold a project, an API resource, or a service"},
		{"TopLevelCommand", []string{"license", "--help"}, "keygen", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := helpOutput(t, tt.args...)

			assert.Contains(t, out, tt.want, "Help should describe the command asked about")

			if tt.notWant != "" {
				assert.NotContains(t, out, tt.notWant, "Help should not describe the parent command instead")
			}
		})
	}
}
