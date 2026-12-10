package storage

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/coldsmirk/vef-framework-go/approval"
)

func TestFit(t *testing.T) {
	text := ColumnShape{Type: approval.ColumnText}
	str := ColumnShape{Type: approval.ColumnString, Length: 3}
	integer := ColumnShape{Type: approval.ColumnInteger}
	decimal := ColumnShape{Type: approval.ColumnDecimal, Scale: 2}
	boolean := ColumnShape{Type: approval.ColumnBoolean}
	date := ColumnShape{Type: approval.ColumnDate}
	datetime := ColumnShape{Type: approval.ColumnDatetime}
	jsonShape := ColumnShape{Type: approval.ColumnJSON}
	at := time.Date(2026, 6, 22, 9, 30, 0, 0, time.UTC)

	cases := []struct {
		name  string
		shape ColumnShape
		value any
		want  any
		fits  bool
	}{
		{"NilIsNull", integer, nil, nil, true},
		{"EmptyStringNullsNonText", date, "", nil, true},
		{"EmptyStringStaysText", text, "", "", true},
		{"EmptyStringStaysString", str, "", "", true},
		{"TextString", text, "hello", "hello", true},
		{"TextNumber", text, 12.5, "12.5", true},
		{"TextBool", text, true, "true", true},
		{"TextList", text, []any{"x", "y"}, `["x","y"]`, true},
		{"TextTime", text, at, "2026-06-22 09:30:00", true},
		{"StringWithinBound", str, "abc", "abc", true},
		{"StringCountsRunes", str, "审批单", "审批单", true},
		{"StringPastBound", str, "abcd", nil, false},
		{"IntegerFromIntegralFloat", integer, 3.0, int64(3), true},
		{"IntegerFromInt", integer, 7, int64(7), true},
		{"IntegerRejectsFraction", integer, 3.5, nil, false},
		{"IntegerRejectsString", integer, "3", nil, false},
		{"DecimalFromFloat", decimal, 3.25, 3.25, true},
		{"DecimalFromInt", decimal, 4, 4, true},
		{"DecimalRejectsString", decimal, "3.25", nil, false},
		{"Boolean", boolean, false, false, true},
		{"BooleanRejectsString", boolean, "true", false, false},
		{"DateString", date, "2026-06-22", "2026-06-22", true},
		{"DateRejectsOtherLayout", date, "2026/06/22", nil, false},
		{"DateFromTime", date, at, "2026-06-22", true},
		{"DatetimeString", datetime, "2026-06-22 09:30:00", "2026-06-22 09:30:00", true},
		{"DatetimeFromTimeKeepsReading", datetime, at.In(time.FixedZone("UTC+8", 8*3600)), "2026-06-22 17:30:00", true},
		{"DatetimeRejectsDate", datetime, "2026-06-22", nil, false},
		{"JSONObject", jsonShape, map[string]any{"a": 1.0}, `{"a":1}`, true},
		{"JSONString", jsonShape, "x", `"x"`, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, fits := fit(tc.shape, tc.value)
			assert.Equal(t, tc.fits, fits, "Whether %v fits %v", tc.value, tc.shape)
			assert.Equal(t, tc.want, got, "The value bound for %v", tc.value)
		})
	}
}
