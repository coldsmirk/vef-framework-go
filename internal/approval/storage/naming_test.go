package storage

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/coldsmirk/vef-framework-go/approval"
)

func TestValidateTableName(t *testing.T) {
	valid := []string{"leave", "leave_request", "a1", "x", strings.Repeat("a", tableNameMaxLen), "purchase_2026"}
	for _, name := range valid {
		assert.NoError(t, ValidateTableName(name), "%q should be a valid storage table name", name)
	}

	invalid := map[string]string{
		"":                                     "empty",
		strings.Repeat("a", tableNameMaxLen+1): "one past the length budget",
		"Leave":                                "uppercase",
		"1leave":                               "leading digit",
		"_leave":                               "leading underscore",
		"leave_":                               "trailing underscore",
		"leave__request":                       "the child separator",
		"leave-request":                        "a hyphen",
		"leave request":                        "a space",
		"请假":                                   "non-ASCII letters",
	}
	for name, reason := range invalid {
		assert.ErrorIs(t, ValidateTableName(name), approval.ErrFormTableNameInvalid, "%q must be refused: %s", name, reason)
	}
}

func TestTableNames(t *testing.T) {
	t.Run("Main", func(t *testing.T) {
		assert.Equal(t, "apv_form_leave", MainTableName("leave"), "The main table is the prefixed storage name")
	})

	t.Run("Child", func(t *testing.T) {
		assert.Equal(t, "apv_form_leave__line_items", childTableName("leave", "Line-Items"),
			"A child table joins the sanitized field key with the separator")
	})

	t.Run("FieldSegmentTakesWhatTheNameLeaves", func(t *testing.T) {
		// Up to 24 characters the segment keeps the 28 it always had, so the
		// tables existing flows have keep their names.
		for length, room := range map[int]int{1: 28, 24: 28, 25: 27, 28: 24, tableNameMaxLen: 20} {
			name := childTableName(strings.Repeat("a", length), strings.Repeat("b", 100))
			assert.Equal(t, physicalTablePrefix+strings.Repeat("a", length)+childSeparator+strings.Repeat("b", room), name,
				"A name of %d characters leaves a field segment %d", length, room)
			assert.NoError(t, approval.ValidateBusinessIdentifier(name), "The truncated name must be a safe identifier")
		}
	})

	t.Run("TruncationDropsTrailingUnderscores", func(t *testing.T) {
		for _, name := range []string{"leave", strings.Repeat("a", tableNameMaxLen)} {
			head := strings.Repeat("b", childSuffixRoom(name)-1)
			assert.Equal(t, head, childTableSuffix(name, head+"_tail"), "A cut landing after an underscore must not leave it dangling")
		}
	})
}

func TestSanitizeForIdentifier(t *testing.T) {
	cases := map[string]string{
		"reason":         "reason",
		"Start Date":     "start_date",
		"  a.b-c  ":      "a_b_c",
		"x;DROP TABLE y": "x_drop_table_y",
		"已":              "_",
	}
	for in, want := range cases {
		assert.Equal(t, want, sanitizeForIdentifier(in), "Sanitizing %q", in)
	}
}

func TestSQLiteIndexName(t *testing.T) {
	a := sqliteIndexName("apv_form_leave__items")
	b := sqliteIndexName("apv_form_leave__lines")

	assert.Equal(t, a, sqliteIndexName("apv_form_leave__items"), "The name is deterministic")
	assert.NotEqual(t, a, b, "Different tables get different index names")
	assert.Len(t, a, len("idx_")+16, "The name is the prefix and eight hashed bytes")
}
