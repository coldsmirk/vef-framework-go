package exec

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coldsmirk/vef-framework-go/integration"
	"github.com/coldsmirk/vef-framework-go/js"
	"github.com/coldsmirk/vef-framework-go/js/jscache"
	"github.com/coldsmirk/vef-framework-go/js/jsconsole"
	"github.com/coldsmirk/vef-framework-go/js/jscrypto"
)

// StubScriptLib is a test double for integration.ScriptLib.
type StubScriptLib struct {
	name    string
	install func(rt *js.Runtime, scope integration.ScriptScope) error
}

func (l *StubScriptLib) Name() string {
	return l.name
}

func (l *StubScriptLib) Install(rt *js.Runtime, scope integration.ScriptScope) error {
	if l.install != nil {
		return l.install(rt, scope)
	}

	return rt.Set(l.name, map[string]any{})
}

// StubBaseJSLib stands in for a custom always-on js.Lib registered via WithBaseLibs.
type StubBaseJSLib struct {
	name   string
	global string
}

func (l *StubBaseJSLib) Name() string {
	return l.name
}

func (l *StubBaseJSLib) Install(rt *js.Runtime) error {
	return rt.Set(l.global, map[string]any{})
}

func TestIsValidJSIdentifier(t *testing.T) {
	valid := []string{
		"displayNames",
		"_helper",
		"$util",
		"his_v2",
		"a",
		"_1",
		"$",
		"名称",
	}
	for _, name := range valid {
		t.Run("Valid/"+name, func(t *testing.T) {
			assert.True(t, isValidJSIdentifier(name), "%q should be accepted as a valid JS identifier", name)
		})
	}

	invalid := []struct {
		label string
		name  string
	}{
		{"Empty", ""},
		{"SpacesOnly", "   "},
		{"LeadingSpace", " helper"},
		{"TrailingSpace", "helper "},
		{"StartsWithDigit", "1abc"},
		{"Hyphen", "foo-bar"},
		{"Dot", "foo.bar"},
		{"EmbeddedSpace", "foo bar"},
		{"CommaInjection", "a,b"},
		{"SemicolonInjection", "a;b"},
		{"CommentInjection", "a/*x*/"},
		{"UnicodeEscape", `\u0061`},
		{"KeywordClass", "class"},
		{"KeywordReturn", "return"},
		{"KeywordConst", "const"},
		{"KeywordLet", "let"},
		{"KeywordFunction", "function"},
		{"LiteralNull", "null"},
		{"LiteralTrue", "true"},
		{"LiteralFalse", "false"},
		{"KeywordYield", "yield"},
		{"KeywordAwait", "await"},
		{"StrictReservedImplements", "implements"},
		{"StrictBindingEval", "eval"},
		{"StrictBindingArguments", "arguments"},
	}
	for _, tc := range invalid {
		t.Run("Invalid/"+tc.label, func(t *testing.T) {
			assert.False(t, isValidJSIdentifier(tc.name), "%q must be rejected as a JS identifier", tc.name)
		})
	}
}

func TestValidateScriptLibs(t *testing.T) {
	engine, err := js.NewEngine(
		js.WithBaseLibs(
			jsconsole.New(nil),
			jscrypto.New(),
			jscache.New(nil),
			&StubBaseJSLib{name: "custom-base", global: "customBaseGlobal"},
		),
	)
	require.NoError(t, err, "test JS engine should construct cleanly")

	t.Run("EmptyListAllowed", func(t *testing.T) {
		got, err := validateScriptLibs(engine, nil)
		require.NoError(t, err, "no host libs should succeed")
		assert.Empty(t, got, "empty input should produce empty result")
	})

	t.Run("NilLibRejected", func(t *testing.T) {
		_, err := validateScriptLibs(engine, []integration.ScriptLib{nil})
		require.ErrorIs(t, err, ErrNilScriptLib, "a nil script lib must fail validation")
	})

	t.Run("InvalidNameRejectedAndNamed", func(t *testing.T) {
		for _, bad := range []string{"", "bad-name", "123lib", "class", "await"} {
			_, err := validateScriptLibs(engine, []integration.ScriptLib{&StubScriptLib{name: bad}})
			require.ErrorIs(t, err, ErrInvalidScriptLibName, "invalid name %q must fail with ErrInvalidScriptLibName", bad)
			assert.Contains(t, err.Error(), bad, "error should name the offending lib %q", bad)
		}
	})

	t.Run("AdapterReservedBindingsRejected", func(t *testing.T) {
		reserved := []string{"codes", "errors", "http", "sql", "input", "system", "request", "dispatch"}
		for _, name := range reserved {
			_, err := validateScriptLibs(engine, []integration.ScriptLib{&StubScriptLib{name: name}})
			require.ErrorIs(t, err, ErrReservedScriptLibName, "adapter binding %q must be rejected", name)
			assert.Contains(t, err.Error(), name, "error should name colliding binding %q", name)
		}
	})

	t.Run("EngineBaselineGlobalsRejected", func(t *testing.T) {
		baselines := []string{
			// ECMAScript built-ins and Object.prototype properties.
			"Object", "JSON", "Math", "Promise", "undefined", "NaN", "Infinity", "globalThis", "toString",
			// Framework stdlib bundle globals.
			"BigNumber", "dayjs", "fxp", "radashi", "z", "URL", "URLSearchParams",
			// Framework always-on js.Lib globals.
			"console", "crypto", "cache",
			// Custom WithBaseLibs global discovered dynamically from the probe runtime.
			"customBaseGlobal",
		}
		for _, name := range baselines {
			_, err := validateScriptLibs(engine, []integration.ScriptLib{&StubScriptLib{name: name}})
			require.ErrorIs(t, err, ErrReservedScriptLibName, "engine baseline global %q must be rejected", name)
			assert.Contains(t, err.Error(), name, "error should name colliding baseline global %q", name)
		}
	})

	t.Run("DuplicateNamesRejectedAndNamed", func(t *testing.T) {
		_, err := validateScriptLibs(engine, []integration.ScriptLib{
			&StubScriptLib{name: "displayNames"},
			&StubScriptLib{name: "displayNames"},
		})
		require.ErrorIs(t, err, ErrDuplicateScriptLib, "duplicate host lib names must be rejected")
		assert.Contains(t, err.Error(), "displayNames", "error should name the duplicate lib")
	})

	t.Run("DeterministicSortedOrder", func(t *testing.T) {
		a := &StubScriptLib{name: "alpha"}
		m := &StubScriptLib{name: "mid"}
		z := &StubScriptLib{name: "zeta"}

		permutations := [][]integration.ScriptLib{
			{z, m, a},
			{m, a, z},
			{a, z, m},
		}
		for _, input := range permutations {
			got, err := validateScriptLibs(engine, input)
			require.NoError(t, err, "distinct valid host libs should validate")
			require.Len(t, got, 3, "all three host libs should be kept")
			assert.Equal(t, []string{"alpha", "mid", "zeta"}, []string{got[0].Name(), got[1].Name(), got[2].Name()},
				"validated host libs must always sort deterministically by name")
		}
	})
}

func TestInstallLibsOrderingAndErrorWrapping(t *testing.T) {
	engine, err := js.NewEngine(js.WithoutStdLibs())
	require.NoError(t, err, "bare engine should construct")

	system := &integration.System{Code: "his-a", Name: "HIS A"}
	system.ID = "sys-a"

	t.Run("InstallsFrameworkLibsBeforeSortedHostLibs", func(t *testing.T) {
		var order []string

		recordHost := func(name string) integration.ScriptLib {
			return &StubScriptLib{
				name: name,
				install: func(rt *js.Runtime, scope integration.ScriptScope) error {
					assert.Same(t, system, scope.System, "host lib %s should receive the execution's system", name)
					assert.NotNil(t, rt.VM().GlobalObject().Get("errors"), "framework libs must already be installed before host lib %s", name)

					order = append(order, name)

					return rt.Set(name, map[string]any{"order": len(order)})
				},
			}
		}

		libs, err := validateScriptLibs(engine, []integration.ScriptLib{
			recordHost("zeta"),
			recordHost("alpha"),
			recordHost("mid"),
		})
		require.NoError(t, err, "host libs should validate")

		inv := &Invoker{engine: engine, scriptLibs: libs}
		rt, err := engine.NewRuntime()
		require.NoError(t, err, "runtime should construct")

		require.NoError(t, inv.installLibs(rt, system, []js.Lib{newErrorsLib()}), "installLibs should succeed")
		assert.Equal(t, []string{"alpha", "mid", "zeta"}, order, "host libs must install in deterministic sorted name order")
	})

	t.Run("InstallErrorWrapsWithLibName", func(t *testing.T) {
		boom := errors.New("broken host setup")
		inv := &Invoker{
			engine: engine,
			scriptLibs: []integration.ScriptLib{
				&StubScriptLib{
					name: "brokenLib",
					install: func(*js.Runtime, integration.ScriptScope) error {
						return boom
					},
				},
			},
		}

		rt, err := engine.NewRuntime()
		require.NoError(t, err, "runtime should construct")

		err = inv.installLibs(rt, system, nil)
		require.ErrorIs(t, err, boom, "install error should wrap the underlying failure")
		assert.Contains(t, err.Error(), "brokenLib", "install error should name the failing script lib")
	})
}
