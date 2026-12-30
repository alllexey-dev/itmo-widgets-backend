package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/schedule"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireSchedule builds the schedule module (internal/feature/schedule) from the app's dependencies. It is the only place
// that binds this module's internal/ports providers to their consumers; only the schedule unit edits this file.
//
// Provides lessons and flows to links and reviews. Users and social are built after this module, so their ports are
// looked up at each call.
func wireSchedule(a *App) module.Module {
	m := schedule.New(schedule.Deps{
		DB:       a.db,
		Clock:    a.clock,
		Users:    func() ports.UserReader { return provided[ports.UserReader](a) },
		Locker:   func() ports.UserLocker { return provided[ports.UserLocker](a) },
		Privacy:  func() ports.Privacy { return provided[ports.Privacy](a) },
		Friends:  func() ports.FriendReader { return provided[ports.FriendReader](a) },
		Accounts: func() ports.UserAccounts { return provided[ports.UserAccounts](a) },
		Log:      a.log,
	})
	provide[ports.FlowMembership](a, m.FlowMembership())
	provide[ports.TeacherLessons](a, m.TeacherLessons())
	provide[ports.ScheduleAccountDeletion](a, m.AccountDeletion())
	provide[ports.RecapSchedule](a, m.Recap())
	addUsage(a, m.Usage())
	return m
}
