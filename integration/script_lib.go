package integration

import "github.com/coldsmirk/vef-framework-go/js"

// ScriptScope carries the per-execution context passed to a host ScriptLib
// when it installs into an adapter runtime.
type ScriptScope struct {
	// System is the external system the adapter is executing for. Callers and
	// libraries share this pointer across the run; implementations must treat
	// it as read-only and never mutate it.
	System *System
}

// ScriptLib is a host-provided library installed into integration adapter
// runtimes (outbound, inbound, dry-run, and replay) — never into the zero-IO
// outbound/inbound script auth runtimes. It mirrors js.Lib with the
// execution's ScriptScope added so a host library can scope lookups to the
// current external system.
//
// Register implementations with vef.ProvideIntegrationScriptLib. Names must be
// valid JavaScript identifiers, unique among host libraries, and must not
// collide with any adapter runtime binding or engine baseline global; any
// violation fails boot.
//
// Implementations must be safe for concurrent use across executions: hold only
// shared, goroutine-safe dependencies on the receiver and bind per-execution
// state inside Install. Any IO performed by exposed functions must use
// rt.Context() so run timeouts and caller cancellation reach blocking calls.
type ScriptLib interface {
	// Name returns the global JavaScript identifier the library binds.
	Name() string
	// Install binds the library into rt for one execution under scope.
	// Exposed functions must issue IO through rt.Context() and must not mutate
	// scope.System.
	Install(rt *js.Runtime, scope ScriptScope) error
}
