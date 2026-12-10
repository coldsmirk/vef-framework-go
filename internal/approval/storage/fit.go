package storage

import (
	"encoding/json"
	"fmt"
	"math"
	"time"
	"unicode/utf8"

	"github.com/coldsmirk/vef-framework-go/approval"
)

// fit adapts a form value to a column of the given shape. It answers the
// value to bind and whether the column can hold the value at all. nil binds
// NULL, and an empty string binds NULL in every column that is not text: an
// optional field left blank arrives as "".
func fit(shape ColumnShape, value any) (any, bool) {
	if value == nil {
		return nil, true
	}

	if s, ok := value.(string); ok && s == "" && shape.Type != approval.ColumnText && shape.Type != approval.ColumnString {
		return nil, true
	}

	switch shape.Type {
	case approval.ColumnString:
		text, ok := textValue(value)
		if !ok || utf8.RuneCountInString(text) > shape.Length {
			return nil, false
		}

		return text, true

	case approval.ColumnInteger:
		return integerValue(value)

	case approval.ColumnDecimal:
		return decimalValue(value)

	case approval.ColumnBoolean:
		b, ok := value.(bool)

		return b, ok

	case approval.ColumnDate:
		return temporalValue(value, time.DateOnly)

	case approval.ColumnDatetime:
		return temporalValue(value, time.DateTime)

	case approval.ColumnJSON:
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, false
		}

		return string(encoded), true

	default:
		text, ok := textValue(value)

		return text, ok
	}
}

// textValue renders a value as text: a string as is, a scalar in the form the
// submit-time checks compare with, a time as a datetime, and a list or object
// as its JSON encoding.
func textValue(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return fmt.Sprint(v), true
	case time.Time:
		return v.Format(time.DateTime), true
	default:
		encoded, err := json.Marshal(v)
		if err != nil {
			return "", false
		}

		return string(encoded), true
	}
}

// integerValue binds an integer column's value as an int64. A JSON number
// decodes to float64, which a driver may render as "3.0" that an integer
// column rejects, so an integral float is converted exactly.
func integerValue(value any) (any, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int8:
		return int64(v), true
	case int16:
		return int64(v), true
	case int32:
		return int64(v), true
	case int64:
		return v, true
	case uint8:
		return int64(v), true
	case uint16:
		return int64(v), true
	case uint32:
		return int64(v), true
	case float32:
		return integralFloat(float64(v))
	case float64:
		return integralFloat(v)
	default:
		return nil, false
	}
}

func integralFloat(f float64) (any, bool) {
	if math.Trunc(f) != f || f < math.MinInt64 || f >= math.MaxInt64 {
		return nil, false
	}

	return int64(f), true
}

// decimalValue accepts any number.
func decimalValue(value any) (any, bool) {
	switch v := value.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float64:
		return v, true
	case float32:
		return float64(v), true
	default:
		return nil, false
	}
}

// temporalValue accepts a string in the column's layout, or a time.Time
// rendered in that layout from its own reading — the zone is not converted,
// matching how the form holds local wall-clock values.
func temporalValue(value any, layout string) (any, bool) {
	switch v := value.(type) {
	case string:
		if _, err := time.Parse(layout, v); err != nil {
			return nil, false
		}

		return v, true

	case time.Time:
		return v.Format(layout), true
	default:
		return nil, false
	}
}
