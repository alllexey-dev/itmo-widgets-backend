package moderation

import (
	"sync"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// registry is the targets of the features that own them, by type (Kotlin ModerationTargets). The wire files of
// links and reviews register after this module is built, so it is read only at a call.
type registry struct {
	mu      sync.RWMutex
	targets map[wire.ModerationTargetType]ports.ModerationTarget
}

func newRegistry() *registry {
	return &registry{targets: map[wire.ModerationTargetType]ports.ModerationTarget{}}
}

// Register makes target the one of its type; a second one of the same type is a wiring bug.
func (r *registry) Register(target ports.ModerationTarget) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := target.TargetType()
	if _, ok := r.targets[t]; ok {
		panic("moderation: a second target of type " + string(t))
	}
	r.targets[t] = target
}

// forType is the target of targetType; 400 when nobody registered one (Kotlin ModerationTargets.forType).
func (r *registry) forType(targetType wire.ModerationTargetType) (ports.ModerationTarget, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.targets[targetType]
	if !ok {
		return nil, apierr.InvalidRequestDataf("Unsupported moderation target")
	}
	return t, nil
}
