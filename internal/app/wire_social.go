package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/social"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireSocial builds the social module (internal/feature/social) from the app's dependencies. It is the only place that
// binds this module's internal/ports providers to their consumers; only the social unit edits this file.
//
// Provides FriendReader, FriendshipMutator and FriendshipNotifier to users, schedule and sport, and SocialAdmin to
// admin (ports/social.go); admin reads the FRIENDS usage row from social.Module.UsageSources. Users and push are built
// before social.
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
	})
	provide[ports.FriendReader](a, m.Service())
	provide[ports.FriendshipMutator](a, m.Service())
	provide[ports.FriendshipNotifier](a, m.Notifier())
	provide[ports.SocialAdmin](a, m.Statistics())
	provide[ports.SocialAccountDeletion](a, m.AccountDeletion())
	addUsage(a, m.UsageSources()...)
	return m
}
