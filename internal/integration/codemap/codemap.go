package codemap

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
)

var (
	// ErrEmptyValue rejects an empty-string value in a code map entry or fallback.
	ErrEmptyValue = errors.New("code value must not be empty")

	// ErrNonScalarValue rejects a code map value outside the JSON scalar types
	// lookups can normalize.
	ErrNonScalarValue = errors.New("code value must be a JSON string, number, or boolean")

	// ErrDuplicateValue rejects a code map side reaching the same lookup value
	// through two entries — lookups would turn order-dependent.
	ErrDuplicateValue = errors.New("duplicate code value")
)

// Normalize folds a scalar into the canonical string form lookups compare by,
// so 1 (number) and "1" (string) address the same entry regardless of how the
// value arrived: jsonb and API JSON decode numbers as float64, goja exports
// integral numbers as int64, and a host CodeMapLoader builds maps from Go
// values of any integer, float, string, or bool kind — named types such as a
// host's own code enum included.
func Normalize(v any) (string, error) {
	value := reflect.ValueOf(v)

	switch value.Kind() {
	case reflect.String:
		if value.Len() == 0 {
			return "", ErrEmptyValue
		}

		return value.String(), nil

	case reflect.Bool:
		return strconv.FormatBool(value.Bool()), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(value.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(value.Uint(), 10), nil
	case reflect.Float32:
		return strconv.FormatFloat(value.Float(), 'f', -1, 32), nil
	case reflect.Float64:
		return strconv.FormatFloat(value.Float(), 'f', -1, 64), nil
	default:
		return "", fmt.Errorf("%w, got %T", ErrNonScalarValue, v)
	}
}

// Builder accumulates normalized bidirectional lookup tables for a code map
// while rejecting non-scalar, empty, or colliding values on either side.
type Builder struct {
	external  map[string]any
	canonical map[string]any
}

// NewBuilder creates an empty lookup-table builder sized for capacity entries.
func NewBuilder(capacity int) *Builder {
	return &Builder{
		external:  make(map[string]any, capacity),
		canonical: make(map[string]any, capacity),
	}
}

// Add validates and indexes one mapping entry at zero-based position index.
func (b *Builder) Add(index int, canonical, external any, canonicalAliases, externalAliases []any) error {
	if err := indexSide(b.external, external, canonical, canonicalAliases); err != nil {
		return fmt.Errorf("entry %d canonical side: %w", index+1, err)
	}

	if err := indexSide(b.canonical, canonical, external, externalAliases); err != nil {
		return fmt.Errorf("entry %d external side: %w", index+1, err)
	}

	return nil
}

// Tables returns the compiled canonical-to-external and external-to-canonical
// lookup tables.
func (b *Builder) Tables() (external, canonical map[string]any) {
	return b.external, b.canonical
}

// indexSide folds one side's primary and aliases into the lookup table that
// yields target for each of them.
func indexSide(table map[string]any, target, primary any, aliases []any) error {
	for _, value := range append([]any{primary}, aliases...) {
		key, err := Normalize(value)
		if err != nil {
			return err
		}

		if _, exists := table[key]; exists {
			return fmt.Errorf("%w: %q", ErrDuplicateValue, key)
		}

		table[key] = target
	}

	return nil
}
