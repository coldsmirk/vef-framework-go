package shared

import (
	"regexp"

	"github.com/coldsmirk/vef-framework-go/api"
)

// permissionTokenPattern enforces the dot-separator convention; case is left
// unconstrained. A token is an opaque key that must match the one a
// RolePermissionsLoader returns, and mixing separators silently splits the same
// permission into two.
var permissionTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)*$`)

// IsValidPermissionToken reports whether a permission token follows the
// framework's dot-separated naming convention.
func IsValidPermissionToken(token string) bool {
	return permissionTokenPattern.MatchString(token)
}

// RequiredPermission returns the permission token the engine folded into an
// operation's auth options, or "" when the operation declares none.
func RequiredPermission(op *api.Operation) string {
	if op.Auth == nil {
		return ""
	}

	token, _ := op.Auth.Options[AuthOptionRequiredPermission].(string)

	return token
}
