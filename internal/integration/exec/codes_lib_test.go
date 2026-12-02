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
	load func(ctx context.Context, system *integration.System, codeSet string, direction integration.CodeMapDirection) (*integration.CodeMap, error)
}

func (f *TestCodeMapLoader) Load(ctx context.Context, system *integration.System, codeSet string, direction integration.CodeMapDirection) (*integration.CodeMap, error) {
	return f.load(ctx, system, codeSet, direction)
}

// newCodesRuntime builds a bare runtime carrying only the codes library wired
// to loader for system.
func newCodesRuntime(t *testing.T, loader integration.CodeMapLoader, system *integration.System) *js.Runtime {
	t.Helper()

	return newCodesRuntimeWithCache(t, loader, system, definition.NewCodeMapIndexCache())
}

func newCodesRuntimeWithCache(t *testing.T, loader integration.CodeMapLoader, system *integration.System, cache *definition.CodeMapIndexCache) *js.Runtime {
	t.Helper()

	engine, err := js.NewEngine(js.WithoutStdLibs())
	require.NoError(t, err, "engine construction should succeed")

	rt, err := engine.NewRuntime()
	require.NoError(t, err, "runtime construction should succeed")

	require.NoError(t, newCodesLib(loader, system, cache).Install(rt), "codes lib should install")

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
			load: func(_ context.Context, sys *integration.System, codeSet string, _ integration.CodeMapDirection) (*integration.CodeMap, error) {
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
					entryCountOut: codes.entries('gender', 'toExternal').length,
					entryCountIn: codes.entries('gender', 'toCanonical').length,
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
		assert.Equal(t, int64(3), got["entryCountOut"], "toExternal entries should return all mapping pairs")
		assert.Equal(t, int64(3), got["entryCountIn"], "toCanonical entries should return all mapping pairs")
	})

	t.Run("DirectionalConsumerFixtures", func(t *testing.T) {
		commonGenderSync := &integration.CodeMap{
			CodeSet: "common.gender",
			Entries: []integration.CodeMapEntry{
				{External: "1", Canonical: "M"},
				{External: "2", Canonical: "F"},
				{External: "3", Canonical: "U"},
				{External: "9", Canonical: "U"},
			},
		}
		commonGenderWriteback := &integration.CodeMap{
			CodeSet: "common.gender",
			Entries: []integration.CodeMapEntry{
				{Canonical: "M", External: "1"},
				{Canonical: "F", External: "2"},
				{Canonical: "U", External: "3"},
			},
		}
		paymentWaySync := &integration.CodeMap{
			CodeSet: "mms.pat.payment_way",
			Entries: []integration.CodeMapEntry{
				{External: "1", Canonical: "1.1"},
				{External: "2", Canonical: "2.1"},
				{External: "3", Canonical: "9"},
				{External: "4", Canonical: "4"},
				{External: "5", Canonical: "5"},
				{External: "6", Canonical: "6"},
				{External: "7", Canonical: "7"},
				{External: "8", Canonical: "8"},
				{External: "9", Canonical: "9"},
			},
		}
		paymentWayWriteback := &integration.CodeMap{
			CodeSet: "mms.pat.payment_way",
			Entries: []integration.CodeMapEntry{
				{Canonical: "4", External: "4"},
				{Canonical: "5", External: "5"},
				{Canonical: "6", External: "6"},
				{Canonical: "7", External: "7"},
				{Canonical: "8", External: "8"},
				{Canonical: "9", External: "9"},
			},
		}
		orgWriteback := &integration.CodeMap{
			CodeSet: "sys.organization",
			Entries: []integration.CodeMapEntry{
				{Canonical: "org-01", External: "ORG002"},
				{Canonical: "org-02", External: "ORG002"},
			},
		}

		store := map[loadedCodeMapKey]*integration.CodeMap{
			{codeSet: "common.gender", direction: integration.CodeMapToCanonical}:       commonGenderSync,
			{codeSet: "common.gender", direction: integration.CodeMapToExternal}:        commonGenderWriteback,
			{codeSet: "mms.pat.payment_way", direction: integration.CodeMapToCanonical}: paymentWaySync,
			{codeSet: "mms.pat.payment_way", direction: integration.CodeMapToExternal}:  paymentWayWriteback,
			{codeSet: "sys.organization", direction: integration.CodeMapToExternal}:     orgWriteback,
			// Deliberately return the writeback map on to_canonical too so we
			// prove the runtime rejects duplicate matched keys for that direction.
			{codeSet: "sys.organization", direction: integration.CodeMapToCanonical}: orgWriteback,
		}

		loader := &TestCodeMapLoader{
			load: func(_ context.Context, _ *integration.System, codeSet string, direction integration.CodeMapDirection) (*integration.CodeMap, error) {
				if m, ok := store[loadedCodeMapKey{codeSet: codeSet, direction: direction}]; ok {
					return m, nil
				}

				return nil, integration.ErrMissingCodeMap(codeSet)
			},
		}

		rt := newCodesRuntime(t, loader, system)
		val, err := rt.RunString(t.Context(), `
			(function() {
				return {
					syncM: codes.toCanonical('common.gender', '1'),
					syncF: codes.toCanonical('common.gender', '2'),
					syncU3: codes.toCanonical('common.gender', '3'),
					syncU9: codes.toCanonical('common.gender', '9'),
					wbM: codes.toExternal('common.gender', 'M'),
					wbF: codes.toExternal('common.gender', 'F'),
					wbU: codes.toExternal('common.gender', 'U'),
					syncEntries: codes.entries('common.gender', 'toCanonical').length,
					wbEntries: codes.entries('common.gender', 'toExternal').length,
					payIn1: codes.toCanonical('mms.pat.payment_way', '1'),
					payIn2: codes.toCanonical('mms.pat.payment_way', '2'),
					payIn3: codes.toCanonical('mms.pat.payment_way', '3'),
					payIn4: codes.toCanonical('mms.pat.payment_way', '4'),
					payOut4: codes.toExternal('mms.pat.payment_way', '4'),
					payOut9: codes.toExternal('mms.pat.payment_way', '9'),
					org1: codes.toExternal('sys.organization', 'org-01'),
					org2: codes.toExternal('sys.organization', 'org-02'),
				}
			})()
		`)
		require.NoError(t, err, "per-direction consumer maps should translate cleanly")

		got, ok := val.Export().(map[string]any)
		require.True(t, ok, "script should return an object")
		assert.Equal(t, "M", got["syncM"], "SYNC 1 should map to M")
		assert.Equal(t, "F", got["syncF"], "SYNC 2 should map to F")
		assert.Equal(t, "U", got["syncU3"], "SYNC 3 should map to U")
		assert.Equal(t, "U", got["syncU9"], "SYNC 9 should collapse to U")
		assert.Equal(t, "1", got["wbM"], "WRITEBACK M should map to 1")
		assert.Equal(t, "2", got["wbF"], "WRITEBACK F should map to 2")
		assert.Equal(t, "3", got["wbU"], "WRITEBACK U should map to 3")
		assert.Equal(t, int64(4), got["syncEntries"], "toCanonical entries should return the 4 SYNC pairs")
		assert.Equal(t, int64(3), got["wbEntries"], "toExternal entries should return the 3 WRITEBACK pairs")
		assert.Equal(t, "1.1", got["payIn1"], "SYNC payment way 1 should map to 1.1")
		assert.Equal(t, "2.1", got["payIn2"], "SYNC payment way 2 should map to 2.1")
		assert.Equal(t, "9", got["payIn3"], "SYNC payment way 3 should map to 9")
		assert.Equal(t, "4", got["payIn4"], "SYNC payment way 4 should map to 4")
		assert.Equal(t, "4", got["payOut4"], "WRITEBACK payment way 4 should map to 4")
		assert.Equal(t, "9", got["payOut9"], "WRITEBACK payment way 9 should map to 9")
		assert.Equal(t, "ORG002", got["org1"], "WRITEBACK org-01 should map to ORG002")
		assert.Equal(t, "ORG002", got["org2"], "WRITEBACK org-02 should map to ORG002")

		// One-way entry: 1.1 exists in SYNC but not in WRITEBACK, so toExternal rejects.
		_, err = rt.RunString(t.Context(), `codes.toExternal('mms.pat.payment_way', '1.1')`)
		require.Error(t, err, "one-way SYNC-only payment way must reject on toExternal")
		kind, apiErr := classify(t.Context(), err)
		assert.Equal(t, integration.FailureConfig, kind, "unmapped one-way lookup should classify as config")
		assert.ErrorIs(t, apiErr, integration.ErrUnmappedValue("mms.pat.payment_way", "1.1"), "unmapped error should name code set and value")

		// Many-to-one WRITEBACK map cannot serve toCanonical because external ORG002 duplicates.
		_, err = rt.RunString(t.Context(), `codes.toCanonical('sys.organization', 'ORG002')`)
		require.Error(t, err, "many-to-one writeback map must fail when loaded for toCanonical")
		kind, apiErr = classify(t.Context(), err)
		assert.Equal(t, integration.FailureConfig, kind, "invalid directional map should classify as config")
		assert.ErrorIs(t, apiErr, integration.ErrInvalidCodeMap(""), "invalid directional map should report ErrInvalidCodeMap")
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
			load: func(context.Context, *integration.System, string, integration.CodeMapDirection) (*integration.CodeMap, error) {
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
			load func(ctx context.Context, system *integration.System, codeSet string, direction integration.CodeMapDirection) (*integration.CodeMap, error)
		}{
			{
				name: "DirectSentinel",
				load: func(_ context.Context, _ *integration.System, codeSet string, _ integration.CodeMapDirection) (*integration.CodeMap, error) {
					return nil, integration.ErrMissingCodeMap(codeSet)
				},
			},
			{
				name: "WrappedSentinel",
				load: func(_ context.Context, _ *integration.System, codeSet string, _ integration.CodeMapDirection) (*integration.CodeMap, error) {
					return nil, fmt.Errorf("custom table: %w", integration.ErrMissingCodeMap(codeSet))
				},
			},
			{
				name: "NilMapWithoutError",
				load: func(context.Context, *integration.System, string, integration.CodeMapDirection) (*integration.CodeMap, error) {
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
			load: func(context.Context, *integration.System, string, integration.CodeMapDirection) (*integration.CodeMap, error) {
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

	t.Run("RuntimePolicyAndFallbackRulesEnforced", func(t *testing.T) {
		t.Run("MissingFallbackClassifiesConfig", func(t *testing.T) {
			loader := &TestCodeMapLoader{
				load: func(context.Context, *integration.System, string, integration.CodeMapDirection) (*integration.CodeMap, error) {
					return &integration.CodeMap{
						OnUnmapped:        integration.UnmappedPolicyFallback,
						FallbackCanonical: "0",
					}, nil
				},
			}

			rt := newCodesRuntime(t, loader, system)
			_, err := rt.RunString(t.Context(), `codes.toExternal('gender', '1')`)
			require.Error(t, err, "fallback map missing FallbackExternal must fail at runtime")

			kind, apiErr := classify(t.Context(), err)
			assert.Equal(t, integration.FailureConfig, kind, "runtime fallback violation should classify as config")
			assert.ErrorIs(t, apiErr, integration.ErrInvalidCodeMap(""), "runtime fallback violation should report ErrInvalidCodeMap")
		})

		t.Run("UnexpectedFallbackClassifiesConfig", func(t *testing.T) {
			loader := &TestCodeMapLoader{
				load: func(context.Context, *integration.System, string, integration.CodeMapDirection) (*integration.CodeMap, error) {
					return &integration.CodeMap{
						OnUnmapped:       integration.UnmappedPolicyReject,
						FallbackExternal: "U",
					}, nil
				},
			}

			rt := newCodesRuntime(t, loader, system)
			_, err := rt.RunString(t.Context(), `codes.toExternal('gender', '1')`)
			require.Error(t, err, "reject map carrying FallbackExternal must fail at runtime")

			kind, apiErr := classify(t.Context(), err)
			assert.Equal(t, integration.FailureConfig, kind, "runtime policy/fallback mismatch should classify as config")
			assert.ErrorIs(t, apiErr, integration.ErrInvalidCodeMap(""), "runtime policy/fallback mismatch should report ErrInvalidCodeMap")
		})

		t.Run("BlankCodeSetAllowedAtRuntime", func(t *testing.T) {
			loader := &TestCodeMapLoader{
				load: func(context.Context, *integration.System, string, integration.CodeMapDirection) (*integration.CodeMap, error) {
					return &integration.CodeMap{
						Entries: []integration.CodeMapEntry{{Canonical: "1", External: "M"}},
					}, nil
				},
			}

			rt := newCodesRuntime(t, loader, system)
			val, err := rt.RunString(t.Context(), `codes.toExternal('gender', '1')`)
			require.NoError(t, err, "host map omitting CodeSet must still translate at runtime")
			assert.Equal(t, "M", val.Export(), "translation should emit the external primary")
		})
	})

	t.Run("LoaderInvalidCodeMapClassifiesConfig", func(t *testing.T) {
		loader := &TestCodeMapLoader{
			load: func(context.Context, *integration.System, string, integration.CodeMapDirection) (*integration.CodeMap, error) {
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
			load: func(context.Context, *integration.System, string, integration.CodeMapDirection) (*integration.CodeMap, error) {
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

	t.Run("EntriesInvalidDirectionFailsAsScriptError", func(t *testing.T) {
		loadCalls := 0
		loader := &TestCodeMapLoader{
			load: func(context.Context, *integration.System, string, integration.CodeMapDirection) (*integration.CodeMap, error) {
				loadCalls++

				return genderMap, nil
			},
		}

		rt := newCodesRuntime(t, loader, system)
		scripts := []struct {
			name   string
			script string
		}{
			{name: "MissingDirection", script: `codes.entries('gender')`},
			{name: "UndefinedDirection", script: `codes.entries('gender', undefined)`},
			{name: "NullDirection", script: `codes.entries('gender', null)`},
			{name: "NumericDirection", script: `codes.entries('gender', 1)`},
			{name: "SnakeCaseDirection", script: `codes.entries('gender', 'to_external')`},
			{name: "UnknownDirection", script: `codes.entries('gender', 'both')`},
			{name: "ExtraArgument", script: `codes.entries('gender', 'toExternal', 'extra')`},
		}

		for _, tc := range scripts {
			t.Run(tc.name, func(t *testing.T) {
				_, err := rt.RunString(t.Context(), tc.script)
				require.Error(t, err, "invalid entries direction should fail the script")
				assert.ErrorIs(t, err, ErrInvalidCodesDirection, "error should wrap ErrInvalidCodesDirection")

				kind, apiErr := classify(t.Context(), err)
				assert.Equal(t, integration.FailureScript, kind, "invalid entries direction should classify as a script error")
				assert.ErrorIs(t, apiErr, integration.ErrScriptFailed(""), "classified error should be ErrScriptFailed")
			})
		}

		assert.Zero(t, loadCalls, "direction validation should reject before calling the loader")
	})

	t.Run("PerExecutionMemoLoadsEachPairOnce", func(t *testing.T) {
		calls := map[loadedCodeMapKey]int{}
		loader := &TestCodeMapLoader{
			load: func(_ context.Context, _ *integration.System, codeSet string, direction integration.CodeMapDirection) (*integration.CodeMap, error) {
				calls[loadedCodeMapKey{codeSet: codeSet, direction: direction}]++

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
				const a1 = codes.toExternal('gender', '1')
				const a2 = codes.toExternal('gender', 'male')
				const eOut = codes.entries('gender', 'toExternal').length
				const b1 = codes.toCanonical('gender', 'Male')
				const b2 = codes.toCanonical('gender', 'F')
				const eIn = codes.entries('gender', 'toCanonical').length
				const d1 = codes.toExternal('marital', '10')
				const d2 = codes.toExternal('marital', '10')
				return { a1, a2, eOut, b1, b2, eIn, d1, d2 }
			})()
		`)
		require.NoError(t, err, "repeated lookups in one run should succeed")

		got, ok := val.Export().(map[string]any)
		require.True(t, ok, "script should return an object")
		assert.Equal(t, "M", got["a1"], "first gender toExternal lookup should translate")
		assert.Equal(t, "M", got["a2"], "second gender toExternal lookup should translate")
		assert.Equal(t, int64(3), got["eOut"], "entries(toExternal) should reuse the memoized index")
		assert.Equal(t, "1", got["b1"], "first gender toCanonical lookup should translate")
		assert.Equal(t, int64(2), got["b2"], "second gender toCanonical lookup should translate")
		assert.Equal(t, int64(3), got["eIn"], "entries(toCanonical) should reuse the memoized index")
		assert.Equal(t, "MARRIED", got["d1"], "first marital toExternal lookup should translate")
		assert.Equal(t, "MARRIED", got["d2"], "second marital toExternal lookup should translate")
		assert.Equal(t, 1, calls[loadedCodeMapKey{codeSet: "gender", direction: integration.CodeMapToExternal}], "gender to_external should load once per run")
		assert.Equal(t, 1, calls[loadedCodeMapKey{codeSet: "gender", direction: integration.CodeMapToCanonical}], "gender to_canonical should load once per run")
		assert.Equal(t, 1, calls[loadedCodeMapKey{codeSet: "marital", direction: integration.CodeMapToExternal}], "marital to_external should load once per run")
		assert.Zero(t, calls[loadedCodeMapKey{codeSet: "marital", direction: integration.CodeMapToCanonical}], "unqueried direction should not be loaded")
	})

	t.Run("SharedCacheIsolatesDirectionsAcrossExecutions", func(t *testing.T) {
		sharedCache := definition.NewCodeMapIndexCache()
		loader := &TestCodeMapLoader{
			load: func(context.Context, *integration.System, string, integration.CodeMapDirection) (*integration.CodeMap, error) {
				return genderMap, nil
			},
		}

		rt1 := newCodesRuntimeWithCache(t, loader, system, sharedCache)
		outVal, err := rt1.RunString(t.Context(), `codes.toExternal('gender', '1')`)
		require.NoError(t, err, "first execution toExternal should succeed")
		assert.Equal(t, "M", outVal.Export(), "first execution should emit external primary")

		rt2 := newCodesRuntimeWithCache(t, loader, system, sharedCache)
		inVal, err := rt2.RunString(t.Context(), `codes.toCanonical('gender', 'M')`)
		require.NoError(t, err, "second execution toCanonical sharing the cache should succeed")
		assert.Equal(t, "1", inVal.Export(), "second execution should emit canonical primary without colliding with the toExternal cache entry")
	})
}

func TestParseScriptDirection(t *testing.T) {
	dir, err := parseScriptDirection([]any{"toExternal"})
	require.NoError(t, err, "toExternal should parse cleanly")
	assert.Equal(t, integration.CodeMapToExternal, dir, "toExternal should map to CodeMapToExternal")

	dir, err = parseScriptDirection([]any{"toCanonical"})
	require.NoError(t, err, "toCanonical should parse cleanly")
	assert.Equal(t, integration.CodeMapToCanonical, dir, "toCanonical should map to CodeMapToCanonical")

	invalid := [][]any{
		nil,
		{},
		{nil},
		{123},
		{""},
		{"to_external"},
		{"to_canonical"},
		{"toExternal", "toCanonical"},
	}
	for _, args := range invalid {
		_, err = parseScriptDirection(args)
		require.ErrorIs(t, err, ErrInvalidCodesDirection, "invalid args %v should fail with ErrInvalidCodesDirection", args)
	}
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
	buildIndex := func(direction integration.CodeMapDirection, policy integration.UnmappedPolicy, fallbackCanonical, fallbackExternal any) *definition.CodeMapIndex {
		idx, err := definition.BuildCodeMapIndex(&integration.CodeMap{
			OnUnmapped:        policy,
			FallbackCanonical: fallbackCanonical,
			FallbackExternal:  fallbackExternal,
		}, direction)
		require.NoError(t, err, "the test index should build")

		return idx
	}

	t.Run("DefaultRejects", func(t *testing.T) {
		_, err := unmappedResult(buildIndex(integration.CodeMapToExternal, "", nil, nil), nil, "gender", "X")
		require.Error(t, err, "an empty policy rejects")

		var codeMapErr *codeMapError
		require.ErrorAs(t, err, &codeMapErr, "the reject raises a code map fault")
		assert.ErrorIs(t, codeMapErr.apiErr, integration.ErrUnmappedValue("gender", "X"), "the reject surfaces the unmapped-value error")
	})

	t.Run("PassthroughReturnsInput", func(t *testing.T) {
		value, err := unmappedResult(buildIndex(integration.CodeMapToExternal, integration.UnmappedPolicyPassthrough, nil, nil), nil, "gender", "X")
		require.NoError(t, err, "passthrough succeeds")
		assert.Equal(t, "X", value, "passthrough returns the input unchanged")
	})

	t.Run("FallbackPicksTheTargetSide", func(t *testing.T) {
		outIdx := buildIndex(integration.CodeMapToExternal, integration.UnmappedPolicyFallback, nil, "U")
		inIdx := buildIndex(integration.CodeMapToCanonical, integration.UnmappedPolicyFallback, "0", nil)

		value, err := unmappedResult(outIdx, nil, "gender", "X")
		require.NoError(t, err, "fallback succeeds for to_external")
		assert.Equal(t, "U", value, "toExternal falls back to the external value")

		value, err = unmappedResult(inIdx, nil, "gender", "X")
		require.NoError(t, err, "fallback succeeds for to_canonical")
		assert.Equal(t, "0", value, "toCanonical falls back to the canonical value")
	})

	t.Run("OverrideBeatsStoredPolicy", func(t *testing.T) {
		idx := buildIndex(integration.CodeMapToExternal, integration.UnmappedPolicyPassthrough, nil, nil)

		value, err := unmappedResult(idx, &unmappedOverride{policy: integration.UnmappedPolicyFallback, fallback: "Z"}, "gender", "X")
		require.NoError(t, err, "the override fallback succeeds")
		assert.Equal(t, "Z", value, "the per-call fallback value wins")

		_, err = unmappedResult(idx, &unmappedOverride{policy: integration.UnmappedPolicyReject}, "gender", "X")
		require.Error(t, err, "a reject override beats a lenient stored policy")
	})
}
