package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/social"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// wireSocial builds the social module (internal/feature/social) from the app's dependencies. It is the only place that
// binds this module's internal/ports providers to their consumers; only the social unit edits this file.
//
// Provides FriendReader, FriendshipMutator and FriendshipNotifier to users, schedule and sport, and SocialAdmin to
// admin (ports/social.go); admin reads the FRIENDS usage row from social.Module.UsageSources. Users and push are built
// before social; connections after it, so its agent ports are looked up when first called (lateSocialAgents).
func wireSocial(a *App) module.Module {
	m := social.New(social.Deps{
		DB:       a.db,
		Clock:    a.clock,
		Counters: a.counters,
		Locker:   provided[ports.UserLocker](a),
		Users:    provided[ports.UserReader](a),
		Privacy:  provided[ports.Privacy](a),
		Profiles: provided[ports.Profiles](a),
		Push:     provided[ports.PushSender](a),
		Agents:   lateSocialAgents{a},
		Events:   lateSocialAgents{a},
	})
	provide[ports.FriendReader](a, m.Service())
	provide[ports.FriendshipMutator](a, m.Service())
	provide[ports.FriendshipNotifier](a, m.Notifier())
	provide[ports.SocialAdmin](a, m.Statistics())
	provide[ports.SocialAccountDeletion](a, m.AccountDeletion())
	addUsage(a, m.UsageSources()...)
	return m
}

// lateSocialAgents is ports.AgentReachability and ports.AgentEvents of the connections module, looked up at the call.
type lateSocialAgents struct{ a *App }

func (l lateSocialAgents) IsLive(ctx context.Context, userID uuid.UUID, scope wire.ConnectionScope) (bool, error) {
	p := provided[ports.AgentReachability](l.a)
	if p == nil {
		return false, errPortUnbound
	}
	return p.IsLive(ctx, userID, scope)
}

func (l lateSocialAgents) Append(ctx context.Context, userID uuid.UUID, typ, dedupKey string, payload any, expiresAt time.Time) (bool, error) {
	p := provided[ports.AgentEvents](l.a)
	if p == nil {
		return false, errPortUnbound
	}
	return p.Append(ctx, userID, typ, dedupKey, payload, expiresAt)
}
