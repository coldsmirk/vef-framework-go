package exec

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/integration"
	"github.com/coldsmirk/vef-framework-go/internal/integration/definition"
	"github.com/coldsmirk/vef-framework-go/js"
)

// TestHostLevel stands in for a host's own named code type.
type TestHostLevel int

type TestCodeMapLoader struct {
	load func(ctx context.Context, system *integration.System, codeSet string) (*integration.CodeMap, error)
}

func (f *TestCodeMapLoader) Load(ctx context.Context, system *integration.System, codeSet string) (*integration.CodeMap, error) {
	return f.load(ctx, system, codeSet)
}

// newCodesRuntime builds a bare runtime carrying only the codes library wired
// to loader for system.
func newCodesRuntime(t *testing.T, loader integration.CodeMapLoader, system *integration.System) *js.Runtime {
	t.Helper()

	engine, err := js.NewEngine(js.WithoutStdLibs())
	require.NoError(t, err, "engine construction should succeed")

	rt, err := engine.NewRuntime()
	require.NoError(t, err, "runtime construction should succeed")

	require.NoError(t, newCodesLib(loader, system, definition.NewCodeMapIndexCache()).Install(rt), "codes lib should install")

	return rt
}

func TestCodesLib(t *testing.T) {
	system := &integration.System{Code: "his-1", Name: "HIS 1"}
	system.ID = "sys-1"

	genderMap := &integration.CodeMap{
		CodeSet: "gender",
		Entries: []integration.CodeMapEntry{
			{Canonical: "1", External: "M", CanonicalAliases: []any{"male"}, ExternalAliases: []any{"Male", "m"}},
			{Canonical: float64(2), External: "F"},
			{Canonical: "0", External: "U", CanonicalAliases: []any{"9"}},
		},
		// Deliberately false: the loader is responsible for returning only
		// enabled maps, so host loaders need not populate IsEnabled.
		IsEnabled: false,
	}

	t.Run("TranslationAndAliasHits", func(t *testing.T) {
		var seenSystem *integration.System

		loader := &TestCodeMapLoader{
			load: func(_ context.Context, sys *integration.System, codeSet string) (*integration.CodeMap, error) {
				seenSystem = sys

				if codeSet == "gender" {
					return genderMap, nil
				}

				return nil, integration.ErrMissingCodeMap(codeSet)
			},
		}

		rt := newCodesRuntime(t, loader, system)
		val, err := rt.RunString(t.Context(), `
			(function() {
				return {
					primaryOut: codes.toExternal('gender', '1'),
					aliasOut: codes.toExternal('gender', 'male'),
					numericAliasOut: codes.toExternal('gender', 9),
					primaryIn: codes.toCanonical('gender', 'F'),
					aliasIn: codes.toCanonical('gender', 'Male'),
					nullPassthrough: codes.toExternal('gender', null),
					entryCount: codes.entries('gender').length,
				}
			})()
		`)
		require.NoError(t, err, "script translation against fake loader should succeed")

		got, ok := val.Export().(map[string]any)
		require.True(t, ok, "script should return an object")
		assert.Same(t, system, seenSystem, "loader should receive the execution's system")
		assert.Equal(t, "M", got["primaryOut"], "canonical primary should emit external primary")
		assert.Equal(t, "M", got["aliasOut"], "canonical alias should match and emit external primary")
		assert.Equal(t, "U", got["numericAliasOut"], "numeric input should match string alias by normalized form")
		assert.Equal(t, int64(2), got["primaryIn"], "emitted canonical value should preserve its numeric type")
		assert.Equal(t, "1", got["aliasIn"], "external alias should match and emit canonical primary")
		assert.Nil(t, got["nullPassthrough"], "null should pass through untranslated")
		assert.Equal(t, int64(3), got["entryCount"], "entries should return all mapping pairs")
	})

	t.Run("HostMapWithGoValueKindsTranslates", func(t *testing.T) {
		// A host loader builds entries from its own Go values: plain ints
		// scanned from integer columns and named code types.
		levelMap := &integration.CodeMap{
			CodeSet: "level",
			Entries: []integration.CodeMapEntry{
				{Canonical: 1, External: TestHostLevel(10)},
				{Canonical: int32(2), External: TestHostLevel(20), ExternalAliases: []any{uint8(21)}},
			},
		}

		loader := &TestCodeMapLoader{
			load: func(context.Context, *integration.System, string) (*integration.CodeMap, error) {
				return levelMap, nil
			},
		}

		rt := newCodesRuntime(t, loader, system)
		val, err := rt.RunString(t.Context(), `
			(function() {
				return {
					out: codes.toExternal('level', 1),
					outFromString: codes.toExternal('level', '2'),
					in: codes.toCanonical('level', 20),
					inFromAlias: codes.toCanonical('level', '21'),
				}
			})()
		`)
		require.NoError(t, err, "a host map holding Go integer kinds should build and translate")

		got, ok := val.Export().(map[string]any)
		require.True(t, ok, "script should return an object")
		assert.EqualValues(t, 10, got["out"], "an int canonical should match a script number and emit the external value")
		assert.EqualValues(t, 20, got["outFromString"], "an int32 canonical should match its string form")
		assert.EqualValues(t, 2, got["in"], "a named-type external should match a script number")
		assert.EqualValues(t, 2, got["inFromAlias"], "a uint8 alias should match its string form")
	})

	t.Run("MissingMapClassifiesConfig", func(t *testing.T) {
		cases := []struct {
			name string
			load func(ctx context.Context, system *integration.System, codeSet string) (*integration.CodeMap, error)
		}{
			{
				name: "DirectSentinel",
				load: func(_ context.Context, _ *integration.System, codeSet string) (*integration.CodeMap, error) {
					return nil, integration.ErrMissingCodeMap(codeSet)
				},
			},
			{
				name: "WrappedSentinel",
				load: func(_ context.Context, _ *integration.System, codeSet string) (*integration.CodeMap, error) {
					return nil, fmt.Errorf("custom table: %w", integration.ErrMissingCodeMap(codeSet))
				},
			},
			{
				name: "NilMapWithoutError",
				load: func(context.Context, *integration.System, string) (*integration.CodeMap, error) {
					return nil, nil
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rt := newCodesRuntime(t, &TestCodeMapLoader{load: tc.load}, system)

				_, err := rt.RunString(t.Context(), `codes.toExternal('ghost', '1')`)
				require.Error(t, err, "missing code set should fail the script")

				kind, apiErr := classify(t.Context(), err)
				assert.Equal(t, integration.FailureConfig, kind, "a missing map should classify as a config failure")
				assert.ErrorIs(t, apiErr, integration.ErrMissingCodeMap("ghost"), "classified error should be ErrMissingCodeMap")
			})
		}
	})

	t.Run("CollidingHostMapClassifiesConfig", func(t *testing.T) {
		loader := &TestCodeMapLoader{
			load: func(context.Context, *integration.System, string) (*integration.CodeMap, error) {
				return &integration.CodeMap{
					CodeSet: "broken",
					Entries: []integration.CodeMapEntry{
						{Canonical: "1", External: "M"},
						{Canonical: float64(1), External: "X"},
					},
				}, nil
			},
		}

		rt := newCodesRuntime(t, loader, system)
		_, err := rt.RunString(t.Context(), `codes.toExternal('broken', '1')`)
		require.Error(t, err, "a colliding host map should fail")

		kind, apiErr := classify(t.Context(), err)
		assert.Equal(t, integration.FailureConfig, kind, "an unbuildable host map should classify as a config failure")
		assert.ErrorIs(t, apiErr, integration.ErrInvalidCodeMap(""), "classified error should be ErrInvalidCodeMap")
	})

	t.Run("LoaderInvalidCodeMapClassifiesConfig", func(t *testing.T) {
		loader := &TestCodeMapLoader{
			load: func(context.Context, *integration.System, string) (*integration.CodeMap, error) {
				return nil, integration.ErrInvalidCodeMap("malformed host entry")
			},
		}

		rt := newCodesRuntime(t, loader, system)
		_, err := rt.RunString(t.Context(), `codes.toExternal('broken', '1')`)
		require.Error(t, err, "an invalid-code-map loader error should fail")

		kind, apiErr := classify(t.Context(), err)
		assert.Equal(t, integration.FailureConfig, kind, "a loader ErrInvalidCodeMap should classify as a config failure")
		assert.ErrorIs(t, apiErr, integration.ErrInvalidCodeMap(""), "classified error should preserve ErrInvalidCodeMap")
	})

	t.Run("NonCodeMapLoaderErrorPropagates", func(t *testing.T) {
		storeErr := errors.New("host translation database unavailable")
		loader := &TestCodeMapLoader{
			load: func(context.Context, *integration.System, string) (*integration.CodeMap, error) {
				return nil, storeErr
			},
		}

		rt := newCodesRuntime(t, loader, system)
		_, err := rt.RunString(t.Context(), `codes.toExternal('gender', '1')`)
		require.Error(t, err, "a non-code-map loader error should fail the script")
		assert.ErrorIs(t, err, storeErr, "the underlying loader error should propagate unchanged")

		kind, apiErr := classify(t.Context(), err)
		assert.Equal(t, integration.FailureScript, kind, "a non-code-map loader error should classify identically to a DB error")
		assert.ErrorIs(t, apiErr, integration.ErrScriptFailed(""), "classified error should be ErrScriptFailed, not a code-map config error")
	})

	t.Run("PerExecutionMemoLoadsEachCodeSetOnce", func(t *testing.T) {
		calls := map[string]int{}
		loader := &TestCodeMapLoader{
			load: func(_ context.Context, _ *integration.System, codeSet string) (*integration.CodeMap, error) {
				calls[codeSet]++

				switch codeSet {
				case "gender":
					return genderMap, nil
				case "marital":
					return &integration.CodeMap{
						CodeSet: "marital",
						Entries: []integration.CodeMapEntry{{Canonical: "10", External: "MARRIED"}},
					}, nil

				default:
					return nil, integration.ErrMissingCodeMap(codeSet)
				}
			},
		}

		rt := newCodesRuntime(t, loader, system)
		val, err := rt.RunString(t.Context(), `
			(function() {
				const a = codes.toExternal('gender', '1')
				const b = codes.toCanonical('gender', 'Male')
				const c = codes.entries('gender').length
				const d = codes.toExternal('marital', '10')
				const e = codes.toCanonical('marital', 'MARRIED')
				return { a, b, c, d, e }
			})()
		`)
		require.NoError(t, err, "repeated lookups in one run should succeed")

		got, ok := val.Export().(map[string]any)
		require.True(t, ok, "script should return an object")
		assert.Equal(t, "M", got["a"], "first gender lookup should translate")
		assert.Equal(t, "1", got["b"], "second gender lookup should translate")
		assert.Equal(t, int64(3), got["c"], "entries lookup should reuse the memoized index")
		assert.Equal(t, "MARRIED", got["d"], "marital lookup should translate")
		assert.Equal(t, "10", got["e"], "reverse marital lookup should translate")
		assert.Equal(t, 1, calls["gender"], "gender should be loaded exactly once per execution")
		assert.Equal(t, 1, calls["marital"], "marital should be loaded exactly once per execution")
	})
}

func TestParseUnmappedOverride(t *testing.T) {
	t.Run("NoOptions", func(t *testing.T) {
		override, err := parseUnmappedOverride(nil)
		require.NoError(t, err, "absent options are valid")
		assert.Nil(t, override, "absent options yield no override")
	})

	t.Run("Fallback", func(t *testing.T) {
		override, err := parseUnmappedOverride([]map[string]any{{"fallback": "U"}})
		require.NoError(t, err, "a fallback option is valid")
		assert.Equal(t, integration.UnmappedPolicyFallback, override.policy, "fallback selects the fallback policy")
		assert.Equal(t, "U", override.fallback, "the fallback value is carried")
	})

	t.Run("PassthroughAndReject", func(t *testing.T) {
		override, err := parseUnmappedOverride([]map[string]any{{"passthrough": true}})
		require.NoError(t, err, "passthrough: true is valid")
		assert.Equal(t, integration.UnmappedPolicyPassthrough, override.policy, "passthrough selects the passthrough policy")

		override, err = parseUnmappedOverride([]map[string]any{{"reject": true}})
		require.NoError(t, err, "reject: true is valid")
		assert.Equal(t, integration.UnmappedPolicyReject, override.policy, "reject selects the reject policy")
	})

	t.Run("InvalidShapes", func(t *testing.T) {
		_, err := parseUnmappedOverride([]map[string]any{{}, {}})
		require.Error(t, err, "two options objects are rejected")

		_, err = parseUnmappedOverride([]map[string]any{{}})
		require.Error(t, err, "an empty options object is rejected")

		_, err = parseUnmappedOverride([]map[string]any{{"fallback": "U", "passthrough": true}})
		require.Error(t, err, "two option keys are rejected")

		_, err = parseUnmappedOverride([]map[string]any{{"passthrough": false}})
		require.Error(t, err, "passthrough: false is rejected")

		_, err = parseUnmappedOverride([]map[string]any{{"reject": "yes"}})
		require.Error(t, err, "a non-boolean reject is rejected")

		_, err = parseUnmappedOverride([]map[string]any{{"bogus": true}})
		require.Error(t, err, "an unknown option key is rejected")
	})
}

func TestUnmappedResult(t *testing.T) {
	buildIndex := func(policy integration.UnmappedPolicy, fallbackCanonical, fallbackExternal any) *definition.CodeMapIndex {
		idx, err := definition.BuildCodeMapIndex(&integration.CodeMap{
			OnUnmapped:        policy,
			FallbackCanonical: fallbackCanonical,
			FallbackExternal:  fallbackExternal,
		})
		require.NoError(t, err, "the test index should build")

		return idx
	}

	t.Run("DefaultRejects", func(t *testing.T) {
		_, err := unmappedResult(buildIndex("", nil, nil), nil, "gender", "X", true)
		require.Error(t, err, "an empty policy rejects")

		var codeMapErr *codeMapError
		require.ErrorAs(t, err, &codeMapErr, "the reject raises a code map fault")
		assert.ErrorIs(t, codeMapErr.apiErr, integration.ErrUnmappedValue("gender", "X"), "the reject surfaces the unmapped-value error")
	})

	t.Run("PassthroughReturnsInput", func(t *testing.T) {
		value, err := unmappedResult(buildIndex(integration.UnmappedPolicyPassthrough, nil, nil), nil, "gender", "X", true)
		require.NoError(t, err, "passthrough succeeds")
		assert.Equal(t, "X", value, "passthrough returns the input unchanged")
	})

	t.Run("FallbackPicksTheTargetSide", func(t *testing.T) {
		idx := buildIndex(integration.UnmappedPolicyFallback, "0", "U")

		value, err := unmappedResult(idx, nil, "gender", "X", true)
		require.NoError(t, err, "fallback succeeds")
		assert.Equal(t, "U", value, "toExternal falls back to the external value")

		value, err = unmappedResult(idx, nil, "gender", "X", false)
		require.NoError(t, err, "fallback succeeds")
		assert.Equal(t, "0", value, "toCanonical falls back to the canonical value")
	})

	t.Run("OverrideBeatsStoredPolicy", func(t *testing.T) {
		idx := buildIndex(integration.UnmappedPolicyPassthrough, nil, nil)

		value, err := unmappedResult(idx, &unmappedOverride{policy: integration.UnmappedPolicyFallback, fallback: "Z"}, "gender", "X", true)
		require.NoError(t, err, "the override fallback succeeds")
		assert.Equal(t, "Z", value, "the per-call fallback value wins")

		_, err = unmappedResult(idx, &unmappedOverride{policy: integration.UnmappedPolicyReject}, "gender", "X", true)
		require.Error(t, err, "a reject override beats a lenient stored policy")
	})
}
