package storage

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/coldsmirk/vef-framework-go/approval"
	"github.com/coldsmirk/vef-framework-go/config"
)

func TestSQLType(t *testing.T) {
	cases := []struct {
		shape                   ColumnShape
		postgres, mysql, sqlite string
	}{
		{ColumnShape{Type: approval.ColumnText}, "TEXT", "TEXT", "TEXT"},
		{ColumnShape{Type: approval.ColumnString, Length: 20}, "VARCHAR(20)", "VARCHAR(20)", "TEXT"},
		{ColumnShape{Type: approval.ColumnString, Length: maxMySQLVarcharChars + 1}, "VARCHAR(16384)", "TEXT", "TEXT"},
		{ColumnShape{Type: approval.ColumnString, Length: maxPostgresVarcharChars + 1}, "TEXT", "TEXT", "TEXT"},
		{ColumnShape{Type: approval.ColumnInteger}, "BIGINT", "BIGINT", "INTEGER"},
		{ColumnShape{Type: approval.ColumnDecimal, Scale: 2}, "NUMERIC(38,2)", "DECIMAL(38,2)", "NUMERIC"},
		{ColumnShape{Type: approval.ColumnDecimal, Scale: 40}, "NUMERIC(38,30)", "DECIMAL(38,30)", "NUMERIC"},
		{ColumnShape{Type: approval.ColumnBoolean}, "BOOLEAN", "BOOLEAN", "INTEGER"},
		{ColumnShape{Type: approval.ColumnDate}, "DATE", "DATE", "TEXT"},
		{ColumnShape{Type: approval.ColumnDatetime}, "TIMESTAMP", "DATETIME", "TEXT"},
		{ColumnShape{Type: approval.ColumnJSON}, "JSONB", "JSON", "TEXT"},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.postgres, sqlType(config.Postgres, typesFor(config.Postgres), tc.shape), "PostgreSQL type of %v", tc.shape)
		assert.Equal(t, tc.mysql, sqlType(config.MySQL, typesFor(config.MySQL), tc.shape), "MySQL type of %v", tc.shape)
		assert.Equal(t, tc.sqlite, sqlType(config.SQLite, typesFor(config.SQLite), tc.shape), "SQLite type of %v", tc.shape)
	}
}
