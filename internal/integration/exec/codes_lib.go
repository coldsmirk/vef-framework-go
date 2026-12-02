package exec

import (
	"fmt"

	"github.com/coldsmirk/vef-framework-go/integration"
	"github.com/coldsmirk/vef-framework-go/internal/integration/codemap"
	"github.com/coldsmirk/vef-framework-go/internal/integration/definition"
	"github.com/coldsmirk/vef-framework-go/js"
	"github.com/coldsmirk/vef-framework-go/result"
)

// codesLibName is the global binding of the code map translation helpers.
const codesLibName = "codes"

// codesLib exposes the system's code maps to adapter scripts:
//
//	codes.toExternal('gender', input.gender)          // canonical → external
//	codes.toCanonical('gender', body.sex)             // external → canonical
//	codes.toExternal('gender', v, { fallback: 'U' })  // per-call unmapped override
//	codes.entries('gender', 'toExternal')             // raw mapping pairs for a direction
//
// null and undefined pass through untranslated — translating absence is not a
// lookup. Loaded maps are memoized per (codeSet, direction) within one
// execution, and compiled lookup indexes are shared across executions by
// content and direction hash.
type codesLib struct {
	loader  integration.CodeMapLoader
	system  *integration.System
	indexes *definition.CodeMapIndexCache
	loaded  map[loadedCodeMapKey]*definition.CodeMapIndex
}

type loadedCodeMapKey struct {
	codeSet   string
	direction integration.CodeMapDirection
}

// newCodesLib builds the codes library scoped to system, reading maps through
// loader and sharing the invoker-wide compiled-index cache.
func newCodesLib(loader integration.CodeMapLoader, system *integration.System, indexes *definition.CodeMapIndexCache) js.Lib {
	return &codesLib{
		loader:  loader,
		system:  system,
		indexes: indexes,
		loaded:  map[loadedCodeMapKey]*definition.CodeMapIndex{},
	}
}

func (*codesLib) Name() string {
	return codesLibName
}

func (l *codesLib) Install(rt *js.Runtime) error {
	return rt.Set(codesLibName, map[string]any{
		"toExternal": func(codeSet string, value any, opts ...map[string]any) (any, error) {
			return l.translate(rt, codeSet, integration.CodeMapToExternal, value, opts)
		},
		"toCanonical": func(codeSet string, value any, opts ...map[string]any) (any, error) {
			return l.translate(rt, codeSet, integration.CodeMapToCanonical, value, opts)
		},
		"entries": func(codeSet string, args ...any) (any, error) {
			direction, err := parseScriptDirection(args)
			if err != nil {
				return nil, err
			}

			idx, err := l.index(rt, codeSet, direction)
			if err != nil {
				return nil, err
			}

			return canonicalize(idx.Entries())
		},
	})
}

// translate performs one lookup. The options argument is validated before the
// lookup so a typo surfaces on every call, not only on the first unmapped
// value.
func (l *codesLib) translate(rt *js.Runtime, codeSet string, direction integration.CodeMapDirection, value any, opts []map[string]any) (any, error) {
	override, err := parseUnmappedOverride(opts)
	if err != nil {
		return nil, err
	}

	if value == nil {
		return nil, nil
	}

	idx, err := l.index(rt, codeSet, direction)
	if err != nil {
		return nil, err
	}

	key, err := codemap.Normalize(value)
	if err != nil {
		return nil, fmt.Errorf("codes: %w", err)
	}

	if target, ok := idx.Lookup(key); ok {
		return target, nil
	}

	return unmappedResult(idx, override, codeSet, value)
}

// index resolves the compiled lookup index for (codeSet, direction): the
// per-execution memo first, then the shared content-and-direction-hash cache
// over a fresh load from the configured CodeMapLoader — saves are live on the
// next invocation while one run stays consistent.
func (l *codesLib) index(rt *js.Runtime, codeSet string, direction integration.CodeMapDirection) (*definition.CodeMapIndex, error) {
	memoKey := loadedCodeMapKey{codeSet: codeSet, direction: direction}
	if idx, ok := l.loaded[memoKey]; ok {
		return idx, nil
	}

	m, err := l.loader.Load(rt.Context(), l.system, codeSet, direction)
	if err != nil {
		if apiErr, ok := asCodeMapAPIError(err); ok {
			return nil, &codeMapError{apiErr: apiErr}
		}

		return nil, err
	}

	if m == nil {
		return nil, &codeMapError{apiErr: integration.ErrMissingCodeMap(codeSet)}
	}

	idx, err := l.indexes.Get(m, direction)
	if err != nil {
		return nil, &codeMapError{apiErr: integration.ErrInvalidCodeMap(err.Error())}
	}

	l.loaded[memoKey] = idx

	return idx, nil
}

// asCodeMapAPIError extracts the code-map API errors a loader can report
// (missing or invalid) by business code, so a custom loader's answer
// classifies as a configuration fault while unrelated errors propagate
// unchanged.
func asCodeMapAPIError(err error) (result.Error, bool) {
	apiErr, ok := result.AsErr(err)
	if !ok {
		return result.Error{}, false
	}

	switch apiErr.Code {
	case integration.ErrCodeMissingCodeMap, integration.ErrCodeInvalidCodeMap:
		return apiErr, true
	default:
		return result.Error{}, false
	}
}

// unmappedOverride is a per-call unmapped policy override parsed from the
// options argument.
type unmappedOverride struct {
	policy   integration.UnmappedPolicy
	fallback any
}

// parseUnmappedOverride validates the options argument: at most one options
// object carrying exactly one of fallback, passthrough, or reject.
func parseUnmappedOverride(opts []map[string]any) (*unmappedOverride, error) {
	if len(opts) == 0 {
		return nil, nil
	}

	if len(opts) > 1 {
		return nil, fmt.Errorf("%w: at most one options object is allowed", ErrInvalidCodesOption)
	}

	opt := opts[0]
	if len(opt) != 1 {
		return nil, fmt.Errorf(`%w: carry exactly one of "fallback", "passthrough", or "reject"`, ErrInvalidCodesOption)
	}

	for name, value := range opt {
		switch name {
		case "fallback":
			return &unmappedOverride{policy: integration.UnmappedPolicyFallback, fallback: value}, nil
		case "passthrough", "reject":
			enabled, ok := value.(bool)
			if !ok || !enabled {
				return nil, fmt.Errorf("%w: option %q must be true", ErrInvalidCodesOption, name)
			}

			policy := integration.UnmappedPolicyPassthrough
			if name == "reject" {
				policy = integration.UnmappedPolicyReject
			}

			return &unmappedOverride{policy: policy}, nil

		default:
			return nil, fmt.Errorf("%w: unknown option %q", ErrInvalidCodesOption, name)
		}
	}

	return nil, nil
}

// parseScriptDirection validates the required direction argument to
// codes.entries, mapping the JS-spelled function names onto CodeMapDirection.
func parseScriptDirection(args []any) (integration.CodeMapDirection, error) {
	if len(args) != 1 {
		return "", fmt.Errorf(`%w: expected "toExternal" or "toCanonical"`, ErrInvalidCodesDirection)
	}

	raw, ok := args[0].(string)
	if !ok {
		return "", fmt.Errorf(`%w: expected "toExternal" or "toCanonical", got %T`, ErrInvalidCodesDirection, args[0])
	}

	switch raw {
	case "toExternal":
		return integration.CodeMapToExternal, nil
	case "toCanonical":
		return integration.CodeMapToCanonical, nil
	default:
		return "", fmt.Errorf(`%w: %q (expected "toExternal" or "toCanonical")`, ErrInvalidCodesDirection, raw)
	}
}

// unmappedResult resolves a lookup no entry matched: the per-call override
// wins over the map's stored policy; reject raises a config-classified fault.
func unmappedResult(idx *definition.CodeMapIndex, override *unmappedOverride, codeSet string, value any) (any, error) {
	policy := idx.Policy()
	fallback := idx.Fallback()

	if override != nil {
		policy = override.policy
		fallback = override.fallback
	}

	switch policy {
	case integration.UnmappedPolicyPassthrough:
		return value, nil
	case integration.UnmappedPolicyFallback:
		return fallback, nil
	default:
		return nil, &codeMapError{apiErr: integration.ErrUnmappedValue(codeSet, value)}
	}
}
