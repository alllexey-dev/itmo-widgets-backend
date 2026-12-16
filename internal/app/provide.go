package app

import (
	"errors"
	"reflect"
	"slices"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
)

// The wire files hand port implementations to each other through the app, keyed by the interface type of
// internal/ports, so no wire file needs a field of its own in App:
//
//	provide[ports.PushSender](a, m.Sender())   // in the provider's wire file
//	Sender: provided[ports.PushSender](a),     // in a consumer's wire file
//
// Modules are built in the order of wirings (modules.go). A consumer built before its provider gets the zero value
// (a nil interface) here; such a pair is bound late by the integration unit of wave 2, so a module must not call a
// port while it is being built.

// provide publishes impl as the implementation of the port T. Publishing the same port twice panics: two modules
// claim it.
func provide[T any](a *App, impl T) {
	key := reflect.TypeFor[T]()
	if a.provided == nil {
		a.provided = map[reflect.Type]any{}
	}
	if _, ok := a.provided[key]; ok {
		panic("app: port " + key.String() + " is provided twice")
	}
	a.provided[key] = impl
}

// provided is the implementation of the port T, or the zero value when no module built so far published it.
func provided[T any](a *App) T {
	impl, _ := a.provided[reflect.TypeFor[T]()].(T)
	return impl
}

// errPortUnbound is the answer of a port looked up late (at the call, because its provider is built after the
// consumer) when no module provides it: the provider is switched off or not ported yet.
var errPortUnbound = errors.New("app: the port is not provided by any module")

// lookupLate is the provider of the port T at the call, errPortUnbound when no module provides it.
func lookupLate[T any](a *App) (T, error) {
	p := provided[T](a)
	if any(p) == nil {
		return p, errPortUnbound
	}
	return p, nil
}

// addUsage registers the feature-use rows of a module (stats.UsageSource) for the admin statistics. A wire file
// calls it for its own module; a module that is switched off still registers them, as its tables still exist.
func addUsage(a *App, sources ...stats.UsageSource) { a.usage = append(a.usage, sources...) }

// usageSources are the registered feature-use rows, in the build order of the modules.
func usageSources(a *App) []stats.UsageSource { return slices.Clone(a.usage) }
