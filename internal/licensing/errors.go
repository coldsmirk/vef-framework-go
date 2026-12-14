package licensing

import "errors"

var (
	// ErrSchemaOutdated reports a sys_license table that is missing or shaped
	// differently from what this version reads and writes.
	ErrSchemaOutdated = errors.New("licensing: schema outdated")
	// ErrUnknownEntitlement reports a gate naming a code the catalog lacks.
	ErrUnknownEntitlement = errors.New("licensing: entitlement is not in the product catalog")
	// ErrGateWithoutEntitlement reports a gate naming no code at all, which
	// could never open.
	ErrGateWithoutEntitlement = errors.New("licensing: a gate must name at least one entitlement")
)
