package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/recap"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireRecap builds the recap module (internal/feature/recap): the year recap of 2026, temporary. It provides nothing.
func wireRecap(a *App) module.Module {
	return recap.New(recap.Deps{
		DB:       a.db,
		Clock:    a.clock,
		Settings: provided[ports.AppSettingStore](a),
		Roles:    provided[ports.Roles](a),
		Reader:   provided[ports.UserReader](a),
		Users:    provided[ports.RecapUsers](a),
		Sport:    provided[ports.RecapSport](a),
		Schedule: provided[ports.RecapSchedule](a),
	})
}
