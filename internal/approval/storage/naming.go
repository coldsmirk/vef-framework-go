package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/coldsmirk/vef-framework-go/approval"
)

const (
	// identifierMaxLen bounds every generated identifier to 63 characters —
	// PostgreSQL's hard limit and the bound approval.ValidateBusinessIdentifier
	// encodes. MySQL (64) and SQLite tolerate the same cap.
	identifierMaxLen = 63
	// physicalTablePrefix opens every projection table name. The prefix is the
	// framework's namespace: hosts must not create tables under it.
	physicalTablePrefix = "apv_form_"
	// tableNameMaxLen bounds a flow's storage table name so that every child
	// table name still fits identifierMaxLen.
	tableNameMaxLen = 24
	// childSeparator joins the storage table name and a detail-table field in
	// a child table name. Storage table names never contain it, so a main
	// table can never be named like another flow's child table.
	childSeparator = "__"
	// childSuffixBudget is the room left for a child table's field segment.
	// It is fixed against the longest storage table name, so validating a form
	// does not depend on the name the flow happens to use.
	childSuffixBudget = identifierMaxLen - len(physicalTablePrefix) - tableNameMaxLen - len(childSeparator)
)

var (
	// tableNamePattern admits lowercase words joined by single underscores:
	// no leading digit, no trailing underscore and no childSeparator.
	tableNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	// nonIdentifierRune matches any character that is not a lowercase ASCII
	// letter, digit, or underscore.
	nonIdentifierRune = regexp.MustCompile(`[^a-z0-9_]+`)
)

// ValidateTableName reports whether name can serve as a flow's storage table
// name, answering approval.ErrFormTableNameInvalid when it cannot.
func ValidateTableName(name string) error {
	if len(name) > tableNameMaxLen || !tableNamePattern.MatchString(name) {
		return approval.ErrFormTableNameInvalid
	}

	return nil
}

// MainTableName is the physical name of the main projection table of a flow
// whose storage table name is name.
func MainTableName(name string) string {
	return physicalTablePrefix + name
}

// childTableName is the physical name of the child table projecting the
// detail-table field fieldKey.
func childTableName(name, fieldKey string) string {
	return physicalTablePrefix + name + childSeparator + childTableSuffix(fieldKey)
}

// childTableSuffix sanitizes and truncates a detail-table field key into the
// child table's field segment. Validation and generation share it, so what
// validation approves is exactly what generation emits.
func childTableSuffix(fieldKey string) string {
	suffix := sanitizeForIdentifier(fieldKey)
	if len(suffix) > childSuffixBudget {
		suffix = strings.TrimRight(suffix[:childSuffixBudget], "_")
	}

	return suffix
}

// sanitizeForIdentifier lower-cases s and replaces every run of characters
// that are not [a-z0-9_] with a single underscore. The result may still be
// empty or start with a digit; callers validate the composed identifier.
func sanitizeForIdentifier(s string) string {
	return nonIdentifierRune.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "_")
}

// sqliteIndexName names a child table's instance_id index on SQLite, which
// requires an explicit name unique across the database. Hashing the table
// name keeps it short and collision-free where truncation would not.
func sqliteIndexName(table string) string {
	sum := sha256.Sum256([]byte(table))

	return "idx_" + hex.EncodeToString(sum[:8])
}
