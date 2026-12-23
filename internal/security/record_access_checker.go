package security

import (
	"context"
	"fmt"

	"github.com/coldsmirk/vef-framework-go/orm"
	"github.com/coldsmirk/vef-framework-go/security"
)

// RecordAccessChecker composes the permission check and the data scope that the
// API middlewares apply to a list, for one record outside a request to it.
type RecordAccessChecker struct {
	permissions security.PermissionChecker
	scopes      security.DataPermissionResolver
}

// NewRecordAccessChecker creates a record access checker over the application's
// permission checker and data permission resolver.
func NewRecordAccessChecker(permissions security.PermissionChecker, scopes security.DataPermissionResolver) security.RecordAccessChecker {
	return &RecordAccessChecker{permissions: permissions, scopes: scopes}
}

func (c *RecordAccessChecker) CanRead(ctx context.Context, principal *security.Principal, permission string, query orm.SelectQuery) (bool, error) {
	granted, err := c.permissions.HasPermission(ctx, principal, permission)
	if err != nil {
		return false, fmt.Errorf("check permission %q: %w", permission, err)
	}

	if !granted {
		return false, nil
	}

	scope, err := c.scopes.ResolveDataScope(ctx, principal, permission)
	if err != nil {
		return false, fmt.Errorf("resolve data scope of %q: %w", permission, err)
	}

	if err := security.NewRequestScopedDataPermApplier(principal, scope, logger).Apply(query); err != nil {
		return false, err
	}

	return query.Exists(ctx)
}
