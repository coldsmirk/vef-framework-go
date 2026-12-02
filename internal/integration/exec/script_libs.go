package exec

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/coldsmirk/go-collections"
	"github.com/dop251/goja/ast"

	"github.com/coldsmirk/vef-framework-go/integration"
	"github.com/coldsmirk/vef-framework-go/js"
	"github.com/coldsmirk/vef-framework-go/js/jssql"
)

// Registration faults raised while validating host script libraries at boot;
// they surface as fx start-up errors.
var (
	// ErrNilScriptLib rejects a nil integration.ScriptLib registered in the
	// script-libs group.
	ErrNilScriptLib = errors.New("integration: script library must not be nil")
	// ErrInvalidScriptLibName rejects a script library whose name is empty or
	// not a valid JavaScript identifier.
	ErrInvalidScriptLibName = errors.New("integration: invalid script library name")
	// ErrReservedScriptLibName rejects a script library whose name collides
	// with an adapter runtime binding or an engine baseline global.
	ErrReservedScriptLibName = errors.New("integration: script library name collides with runtime binding")
	// ErrDuplicateScriptLib rejects two host script libraries claiming the same
	// name.
	ErrDuplicateScriptLib = errors.New("integration: duplicate script library name")
)

// validateScriptLibs validates every registered host script library at boot and
// returns them in deterministic ascending name order.
func validateScriptLibs(engine *js.Engine, libs []integration.ScriptLib) ([]integration.ScriptLib, error) {
	if len(libs) == 0 {
		return nil, nil
	}

	reserved, err := collectReservedBindings(engine)
	if err != nil {
		return nil, err
	}

	seen := collections.NewHashSetWithCapacity[string](len(libs))
	validated := make([]integration.ScriptLib, 0, len(libs))

	for _, lib := range libs {
		if lib == nil {
			return nil, ErrNilScriptLib
		}

		name := lib.Name()
		if !isValidJSIdentifier(name) {
			return nil, fmt.Errorf("%w: %q", ErrInvalidScriptLibName, name)
		}

		if reserved.Contains(name) {
			return nil, fmt.Errorf("%w: %q", ErrReservedScriptLibName, name)
		}

		if seen.Contains(name) {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateScriptLib, name)
		}

		seen.Add(name)

		validated = append(validated, lib)
	}

	slices.SortFunc(validated, func(a, b integration.ScriptLib) int {
		return cmp.Compare(a.Name(), b.Name())
	})

	return validated, nil
}

// collectReservedBindings combines the adapter runtime's own bindings (which
// stay closed across outbound and inbound flows so framework upgrades never
// collide with host libraries) with every global property exposed by a fresh
// runtime from engine (ECMAScript built-ins, the stdlib bundle, and any
// always-on js.Lib) so no hand-maintained baseline list can drift.
func collectReservedBindings(engine *js.Engine) (collections.Set[string], error) {
	reserved := collections.NewHashSetFrom(
		codesLibName,
		errorsLibName,
		httpLibName,
		jssql.Name,
		"input",
		"system",
		"request",
		"dispatch",
	)
	if engine == nil {
		return reserved, nil
	}

	probe, err := engine.NewRuntime()
	if err != nil {
		return nil, fmt.Errorf("integration: probe baseline globals: %w", err)
	}

	for obj := probe.VM().GlobalObject(); obj != nil; obj = obj.Prototype() {
		for _, name := range obj.GetOwnPropertyNames() {
			reserved.Add(name)
		}
	}

	return reserved, nil
}

// isValidJSIdentifier reports whether name is a single, non-reserved
// JavaScript identifier usable as a top-level global binding. Parsing verifies
// name forms one exact identifier token (no whitespace, comments, multi-token
// syntax, or Unicode escapes), and compiling in strict mode inside an async
// function rejects all keywords, strict-mode reserved words, await/yield, and
// eval/arguments.
func isValidJSIdentifier(name string) bool {
	if name == "" || strings.TrimSpace(name) != name {
		return false
	}

	src := "async function _() { const " + name + " = 0; }"

	program, err := js.Parse("identifier", src)
	if err != nil || len(program.Body) != 1 {
		return false
	}

	fnDecl, ok := program.Body[0].(*ast.FunctionDeclaration)
	if !ok || fnDecl.Function == nil || fnDecl.Function.Body == nil || len(fnDecl.Function.Body.List) != 1 {
		return false
	}

	decl, ok := fnDecl.Function.Body.List[0].(*ast.LexicalDeclaration)
	if !ok || len(decl.List) != 1 {
		return false
	}

	ident, ok := decl.List[0].Target.(*ast.Identifier)
	if !ok || ident.Name.String() != name {
		return false
	}

	_, err = js.Compile("identifier", src, true)

	return err == nil
}
