//go:build sportqueue

package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/sport/noqueue"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/sport/queue"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireSportAutomation builds the sport_automation module from the app's dependencies: the closed queues, checked out at
// internal/feature/sport/queue and built with the tag sportqueue (docs/development.md, "Sport queues"). A build
// without the tag has wire_sport_automation_off.go instead. It is the only place that binds this module's internal/ports providers to their consumers; only the sport_automation
// unit edits this file.
//
// Provides the queue passes and entries to the sport catalog (built earlier, so bound late) and the queue statistics
// to admin. Its feature-use rows are queue.Module.UsageSources.
func wireSportAutomation(a *App) module.Module {
	m := queue.New(queue.Deps{
		DB:                   a.db,
		Clock:                a.clock,
		Log:                  a.log,
		Counters:             a.counters,
		Lease:                a.lease,
		QueueOrder:           queue.QueueOrder(a.cfg.SportSections.QueueOrder),
		CapShare:             a.cfg.SportSections.CapShare,
		RetentionBatchSize:   a.cfg.Retention.BatchSize,
		AttemptRetentionDays: a.cfg.Retention.SportAttemptDays,
		Lessons:              provided[ports.SportLessons](a),
		Users:                provided[ports.UserReader](a),
		Locker:               provided[ports.UserLocker](a),
		Settings:             provided[ports.AppSettingStore](a),
		Devices:              provided[ports.Deliverability](a),
		Agents:               provided[ports.AgentReachability](a),
		AgentReports:         provided[ports.AgentSportReports](a),
		Push:                 provided[ports.PushSender](a),
		Events:               provided[ports.AgentEvents](a),
	})
	provide[ports.SportQueueRuns](a, m.Runs())
	provide[ports.SportQueueEntries](a, m.Entries())
	provide[ports.SportQueueAdmin](a, m.Admin())
	provide[ports.SportQueueAccountDeletion](a, noqueue.AccountDeletion{DB: a.db})
	provide[ports.RecapSport](a, m.Recap())
	addUsage(a, m.UsageSources()...)
	return m
}
