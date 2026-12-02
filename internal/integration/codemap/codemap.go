package codemap

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
)

// Direction and policy constants mirror integration.CodeMapDirection and
// integration.UnmappedPolicy so integration and internal/integration/definition
// share one validation and compilation engine without an import cycle.
const (
	DirectionToExternal  = "to_external"
	DirectionToCanonical = "to_canonical"

	PolicyReject      = "reject"
	PolicyPassthrough = "passthrough"
	PolicyFallback    = "fallback"
)

var (
	// ErrNilCodeMap rejects a nil *CodeMap passed to save-time validation or
	// runtime index compilation.
	ErrNilCodeMap = errors.New("code map must not be nil")

	// ErrEmptyValue rejects an empty-string value in a code map entry or fallback.
	ErrEmptyValue = errors.New("code value must not be empty")

	// ErrNonScalarValue rejects a code map value outside the JSON scalar types
	// lookups can normalize.
	ErrNonScalarValue = errors.New("code value must be a JSON string, number, or boolean")

	// ErrDuplicateValue rejects a code map side reaching the same lookup value
	// through two entries — lookups would turn order-dependent.
	ErrDuplicateValue = errors.New("duplicate code value")

	// ErrInvalidDirection rejects a code map direction outside to_external and
	// to_canonical.
	ErrInvalidDirection = errors.New("unknown code map direction")

	// ErrInvalidPolicy rejects an unmapped policy outside reject, passthrough,
	// fallback, and empty (which resolves to reject).
	ErrInvalidPolicy = errors.New("unknown unmapped policy")

	// ErrFallbackRequired rejects the fallback policy when the direction's
	// fallback value is nil.
	ErrFallbackRequired = errors.New("the fallback policy requires a fallback value")

	// ErrFallbackUnexpected rejects a direction's fallback value under a
	// non-fallback policy.
	ErrFallbackUnexpected = errors.New("fallback values require the fallback policy")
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

// Spec carries the map-level inputs NewBuilder validates for one direction.
type Spec struct {
	Direction         string
	OnUnmapped        string
	FallbackCanonical any
	FallbackExternal  any
	Capacity          int
}

// Builder validates a single direction of a code map — direction, unmapped
// policy, that direction's fallback, and each entry's matched and emitted
// values — while accumulating its normalized lookup table.
type Builder struct {
	toExternal bool
	policy     string
	fallback   any
	lookup     map[string]any
}

// NewBuilder validates direction, policy, and the direction's fallback value,
// returning a builder ready to index entries for that direction.
func NewBuilder(spec Spec) (*Builder, error) {
	var (
		toExternal bool
		fallback   any
	)

	switch spec.Direction {
	case DirectionToExternal:
		toExternal = true
		fallback = spec.FallbackExternal
	case DirectionToCanonical:
		toExternal = false
		fallback = spec.FallbackCanonical
	default:
		return nil, fmt.Errorf("%w %q", ErrInvalidDirection, spec.Direction)
	}

	policy, err := resolvePolicy(spec.OnUnmapped)
	if err != nil {
		return nil, err
	}

	if err := validateFallback(spec.Direction, policy, fallback); err != nil {
		return nil, err
	}

	return &Builder{
		toExternal: toExternal,
		policy:     policy,
		fallback:   fallback,
		lookup:     make(map[string]any, max(spec.Capacity, 0)),
	}, nil
}

// Add validates and indexes one mapping entry at zero-based position index for
// the builder's direction: the matched side's primary and aliases must be
// non-empty JSON scalars with no duplicates, and the emitted side's primary
// must be a non-empty JSON scalar (duplicates across entries are legal and
// emitted-side aliases are not examined).
func (b *Builder) Add(index int, canonical, external any, canonicalAliases, externalAliases []any) error {
	var (
		matchedSide    string
		emittedSide    string
		matchedPrimary any
		matchedAliases []any
		emittedPrimary any
	)

	if b.toExternal {
		matchedSide, emittedSide = "canonical", "external"
		matchedPrimary, matchedAliases = canonical, canonicalAliases
		emittedPrimary = external
	} else {
		matchedSide, emittedSide = "external", "canonical"
		matchedPrimary, matchedAliases = external, externalAliases
		emittedPrimary = canonical
	}

	if _, err := Normalize(emittedPrimary); err != nil {
		return fmt.Errorf("entry %d %s side: %w", index+1, emittedSide, err)
	}

	if err := indexSide(b.lookup, emittedPrimary, matchedPrimary, matchedAliases); err != nil {
		return fmt.Errorf("entry %d %s side: %w", index+1, matchedSide, err)
	}

	return nil
}

// Result returns the resolved policy (empty normalized to reject), the
// direction's fallback value, and the compiled matched-to-emitted lookup table.
func (b *Builder) Result() (policy string, fallback any, lookup map[string]any) {
	return b.policy, b.fallback, b.lookup
}

func resolvePolicy(policy string) (string, error) {
	switch policy {
	case "", PolicyReject:
		return PolicyReject, nil
	case PolicyPassthrough, PolicyFallback:
		return policy, nil
	default:
		return "", fmt.Errorf("%w %q", ErrInvalidPolicy, policy)
	}
}

func validateFallback(direction, policy string, fallback any) error {
	if policy == PolicyFallback {
		if fallback == nil {
			return fmt.Errorf("%w for %s", ErrFallbackRequired, direction)
		}

		if _, err := Normalize(fallback); err != nil {
			return fmt.Errorf("fallback value (%s): %w", direction, err)
		}

		return nil
	}

	if fallback != nil {
		return fmt.Errorf("%w (%s)", ErrFallbackUnexpected, direction)
	}

	return nil
}

// indexSide folds the matched side's primary and aliases into the lookup table
// that yields target for each of them.
func indexSide(table map[string]any, target, primary any, aliases []any) error {
	if err := addKey(table, target, primary); err != nil {
		return err
	}

	for _, alias := range aliases {
		if err := addKey(table, target, alias); err != nil {
			return err
		}
	}

	return nil
}

func addKey(table map[string]any, target, value any) error {
	key, err := Normalize(value)
	if err != nil {
		return err
	}

	if _, exists := table[key]; exists {
		return fmt.Errorf("%w: %q", ErrDuplicateValue, key)
	}

	table[key] = target

	return nil
}
