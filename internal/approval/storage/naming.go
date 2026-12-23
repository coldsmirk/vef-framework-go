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
	// tableNameMaxLen bounds a flow's storage table name, leaving a child
	// table name room for its field segment within identifierMaxLen.
	tableNameMaxLen = 32
	// childSeparator joins the storage table name and a detail-table field in
	// a child table name. Storage table names never contain it, so a main
	// table can never be named like another flow's child table.
	childSeparator = "__"
	// childSuffixMaxLen bounds a child table's field segment however short the
	// storage table name is. Raising it would rename the child tables of longer
	// field keys that existing flows have.
	childSuffixMaxLen = 28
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
	return physicalTablePrefix + name + childSeparator + childTableSuffix(name, fieldKey)
}

// childSuffixRoom is how long a child table's field segment can be beside the
// storage table name: what the name leaves of identifierMaxLen, up to
// childSuffixMaxLen.
func childSuffixRoom(name string) int {
	return min(childSuffixMaxLen, identifierMaxLen-len(physicalTablePrefix)-len(name)-len(childSeparator))
}

// childTableSuffix sanitizes a detail-table field key into the child table's
// field segment, cut to the room the storage table name leaves. Validation and
// generation share it, so what validation approves is exactly what generation
// emits.
func childTableSuffix(name, fieldKey string) string {
	suffix := sanitizeForIdentifier(fieldKey)
	if room := childSuffixRoom(name); len(suffix) > room {
		suffix = strings.TrimRight(suffix[:room], "_")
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
