package app

import (
	adminstats "github.com/alllexey-dev/itmo-widgets-backend/internal/feature/admin/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// adminStatsDeps are the dependencies of the statistics half of admin (internal/feature/admin/stats); only the admin
// stats unit edits this file. Admin is built last, so every provider is built already and its port is bound
// directly; a module that is switched off still provides its read ports (provide.go). The feature-use rows are complete here too: two rows of one feature fail the start, as in Kotlin.
func adminStatsDeps(a *App) adminstats.Deps {
	if err := adminstats.ValidateUsage(usageSources(a)); err != nil {
		panic("app: " + err.Error())
	}
	return adminstats.Deps{
		DB:           a.db,
		Clock:        a.clock,
		Usage:        func() []stats.UsageSource { return usageSources(a) },
		Roles:        provided[ports.Roles](a),
		Users:        provided[ports.UserStatistics](a),
		UserAdmin:    provided[ports.UserAdmin](a),
		People:       provided[ports.PeopleStatistics](a),
		Social:       provided[ports.SocialAdmin](a),
		Connections:  provided[ports.ConnectionsAdmin](a),
		Push:         provided[ports.PushAdmin](a),
		Credentials:  provided[ports.CredentialsAdmin](a),
		Links:        provided[ports.LinksAdmin](a),
		Moderation:   provided[ports.ModerationReads](a),
		Reviews:      provided[ports.ReviewsAdmin](a),
		Sport:        provided[ports.SportQueueAdmin](a),
		TeacherNames: provided[ports.TeacherNames](a),
		Counters:     metrics.NewDailyCounterReader(a.db),
		HTTP:         metrics.NewHTTPStatistics(a.db),
	}
}
