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
// (a nil interface) here, so it looks the port up at the call (the late... types of the wire files, lookupLate) or
// is bound after every module is built (bindLate in app.go); a module must not call a port while it is being built.
//
// What a wire file provides is published when its module is built and its switch is known: a module that is on
// publishes its implementations; a module that is off publishes the stand-in of standIns (standins.go) for a port
// that would do the module's work, and its real implementation for the others (its tables still exist).

// pendingPort is a port a module provided while it was being built, published once its switch is known.
type pendingPort struct {
	key  reflect.Type
	impl any
}

// provide publishes impl as the implementation of the port T: at once outside a module's build (tests), else when
// the module's build ends (publishPending). Publishing the same port twice panics: two modules claim it.
func provide[T any](a *App, impl T) {
	key := reflect.TypeFor[T]()
	if a.building {
		a.pending = append(a.pending, pendingPort{key, impl})
		return
	}
	a.publish(key, impl)
}

func (a *App) publish(key reflect.Type, impl any) {
	if a.provided == nil {
		a.provided = map[reflect.Type]any{}
	}
	if _, ok := a.provided[key]; ok {
		panic("app: port " + key.String() + " is provided twice")
	}
	a.provided[key] = impl
}

// publishPending publishes what the module just built provided: the real implementations when it is on; when it is
// off, the stand-in of every port standIns has one for (nil: the port stays unbound, as for the security ports of
// connections), the real implementation of the rest.
func (a *App) publishPending(name string, on bool) {
	pending := a.pending
	a.pending = nil
	for _, p := range pending {
		impl := p.impl
		if !on {
			if standIn, ok := standIns[p.key]; ok {
				impl = standIn
				a.log.Debug("port stands in for a module that is off", "module", name, "port", p.key.String())
			}
		}
		if impl != nil {
			a.publish(p.key, impl)
		}
	}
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

// afterBuild registers bind to run once every module is built: it hands a module the ports of modules built after it
// (isu.Module.Bind, summary.Module.Bind, users.Module.BindDeletion).
func afterBuild(a *App, bind func()) { a.lateBinds = append(a.lateBinds, bind) }
