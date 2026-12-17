package app

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// claimTarget is a target that only knows its type.
type claimTarget struct {
	ports.ModerationTarget
	kind wire.ModerationTargetType
}

func (c claimTarget) TargetType() wire.ModerationTargetType { return c.kind }

// The wire files of links and reviews hand their targets to moderation. The registry refuses a second target of a
// type, so a refused claim proves the type is already taken by the real module.
func TestModerationTargetsAreRegistered(t *testing.T) {
	cfg := testConfig(t, noDatabase, "n-test")
	a := build(t, cfg, newWorld(t).options(cfg, Options{}))
	registry := provided[ports.ModerationTargetRegistry](a)
	if registry == nil {
		t.Fatal("moderation provides no target registry")
	}
	for _, kind := range []wire.ModerationTargetType{
		wire.ModerationTargetTypeSubjectResource,
		wire.ModerationTargetTypeTeacherReview,
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("no module registered a moderation target of type %s", kind)
				}
			}()
			registry.Register(claimTarget{kind: kind})
		}()
	}
}
