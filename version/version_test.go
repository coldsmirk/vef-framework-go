package version

import (
	"testing"

	"github.com/stretchr/testify/require"

	modzip "golang.org/x/mod/zip"
)

// TestModuleZip checks that the module the version names packs into the zip
// the Go toolchain downloads. A path the zip format refuses, such as a license/
// package beside the LICENSE file (paths may not differ in case alone), passes
// every build and test yet leaves the tagged release impossible to download,
// so it has to fail here, before a tag is pushed.
func TestModuleZip(t *testing.T) {
	_, err := modzip.CheckDir("..")
	require.NoError(t, err, "The module should pack into a zip the Go toolchain can download")
}
