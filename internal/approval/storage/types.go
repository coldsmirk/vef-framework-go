package storage

import (
	"fmt"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/config"
)

// sqlTypes holds the dialect-specific SQL fragments the DDL generator needs.
// Length- and scale-parameterized types are rendered by varcharType and
// decimalType, since they depend on the column's shape.
type sqlTypes struct {
	// pk is the type of a table's own primary key (id).
	pk string
	// id is the type of foreign-key-shaped columns (instance_id,
	// flow_version_id), mirroring the VARCHAR(32) ids of the apv_* schema.
	id string
	// text backs text columns.
	text string
	// integer backs integer columns and row_index.
	integer string
	// boolean backs boolean columns.
	boolean string
	// date backs date columns (no time component).
	date string
	// datetime backs datetime columns.
	datetime string
	// json backs JSON columns.
	json string
	// timestamp is the type of projected_at.
	timestamp string
	// now is the dialect's default expression for projected_at.
	now string
}

var (
	postgresTypes = sqlTypes{
		pk:        "VARCHAR(32)",
		id:        "VARCHAR(32)",
		text:      "TEXT",
		integer:   "BIGINT",
		boolean:   "BOOLEAN",
		date:      "DATE",
		datetime:  "TIMESTAMP",
		json:      "JSONB",
		timestamp: "TIMESTAMP",
		now:       "LOCALTIMESTAMP",
	}

	mysqlTypes = sqlTypes{
		pk:        "VARCHAR(32)",
		id:        "VARCHAR(32)",
		text:      "TEXT",
		integer:   "BIGINT",
		boolean:   "BOOLEAN",
		date:      "DATE",
		datetime:  "DATETIME",
		json:      "JSON",
		timestamp: "DATETIME",
		now:       "CURRENT_TIMESTAMP",
	}

	sqliteTypes = sqlTypes{
		pk:      "TEXT",
		id:      "TEXT",
		text:    "TEXT",
		integer: "INTEGER",
		boolean: "INTEGER",
		// SQLite has no native date/time/json types; values are stored as ISO
		// strings / JSON text, so these project into TEXT.
		date:      "TEXT",
		datetime:  "TEXT",
		json:      "TEXT",
		timestamp: "TIMESTAMP",
		// SQLite's CURRENT_TIMESTAMP yields UTC; the static apv_* tables default
		// to local time, so match them with datetime('now','localtime').
		now: "(datetime('now', 'localtime'))",
	}
)

// typesFor returns the SQL type set for a dialect, or the zero sqlTypes for an
// unsupported one (callers treat the zero value as "unsupported").
func typesFor(kind config.DBKind) sqlTypes {
	switch kind {
	case config.Postgres:
		return postgresTypes
	case config.MySQL:
		return mysqlTypes
	case config.SQLite:
		return sqliteTypes
	default:
		return sqlTypes{}
	}
}

// sqlType renders a data column's shape as the dialect's column type.
func sqlType(kind config.DBKind, t sqlTypes, shape ColumnShape) string {
	switch shape.Type {
	case approval.ColumnString:
		return varcharType(kind, shape.Length)
	case approval.ColumnInteger:
		return t.integer
	case approval.ColumnDecimal:
		return decimalType(kind, shape.Scale)
	case approval.ColumnBoolean:
		return t.boolean
	case approval.ColumnDate:
		return t.date
	case approval.ColumnDatetime:
		return t.datetime
	case approval.ColumnJSON:
		return t.json
	default:
		return t.text
	}
}

// maxMySQLVarcharChars is the largest VARCHAR length MySQL can declare for a
// single column — 65535 bytes ÷ 4 bytes/char (utf8mb4). maxPostgresVarcharChars
// is PostgreSQL's hard VARCHAR(n) ceiling.
const (
	maxMySQLVarcharChars    = 16383
	maxPostgresVarcharChars = 10485760
)

// varcharType renders a bounded string column. SQLite ignores VARCHAR bounds,
// so a bounded string maps to TEXT there. A length beyond the dialect's
// ceiling also degrades to TEXT rather than emitting DDL the dialect would
// reject; the form's MaxLength check still enforces the bound.
func varcharType(kind config.DBKind, length int) string {
	if kind == config.SQLite {
		return "TEXT"
	}

	ceiling := maxPostgresVarcharChars
	if kind == config.MySQL {
		ceiling = maxMySQLVarcharChars
	}

	if length > ceiling {
		return "TEXT"
	}

	return fmt.Sprintf("VARCHAR(%d)", length)
}

// maxDecimalScale caps the fractional digits of a generated DECIMAL/NUMERIC
// column. MySQL rejects a scale above 30; clamping keeps the column shape
// identical across dialects.
const maxDecimalScale = 30

// decimalType renders a fixed-point column with the given scale. SQLite has no
// exact decimal type, so it falls back to NUMERIC affinity.
func decimalType(kind config.DBKind, scale int) string {
	if scale > maxDecimalScale {
		scale = maxDecimalScale
	}

	switch kind {
	case config.SQLite:
		return "NUMERIC"
	case config.MySQL:
		return fmt.Sprintf("DECIMAL(38,%d)", scale)
	default:
		return fmt.Sprintf("NUMERIC(38,%d)", scale)
	}
}
