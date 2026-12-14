package license

import "errors"

var (
	// ErrSchemaOutdated reports a sys_license table that is missing or shaped
	// differently from what this version reads and writes.
	ErrSchemaOutdated = errors.New("license: schema outdated")
	// ErrUnknownEntitlement reports a gate naming a code the catalog lacks.
	ErrUnknownEntitlement = errors.New("license: entitlement is not in the product catalog")
)
