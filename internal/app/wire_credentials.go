package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/credentials"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireCredentials builds the credentials module (internal/feature/credentials) from the app's dependencies. It is the
// only place that binds this module's internal/ports providers to their consumers; only the credentials unit edits this
// file.
//
// Provides My ITMO and the service credentials to sport, reviews and admin, and the guarded rotation to the ISU login.
func wireCredentials(a *App) module.Module {
	m := credentials.New(credentials.Deps{
		DB:               a.db,
		Clock:            a.clock,
		Counters:         a.counters,
		RefreshTokenSeed: a.cfg.MyItmo.RefreshToken,
		MyItmoBaseURL:    a.opt.Upstreams.MyItmoBaseURL,
		ItmoIDIssuer:     a.opt.Upstreams.ItmoIDIssuer,
		// The listener (isu_verification) is built after this module, so it is looked up at each replacement; none
		// bound means nobody to notify.
		Listeners: func() []ports.CredentialReplacedListener {
			if l := provided[ports.CredentialReplacedListener](a); l != nil {
				return []ports.CredentialReplacedListener{l}
			}
			return nil
		},
	})
	provide[ports.MyItmo](a, m.MyItmo())
	provide[ports.MyItmoAuthFailures](a, m.AuthFailures())
	provide[ports.CredentialStore](a, m.Store())
	provide[ports.CredentialRotation](a, m.Rotation())
	provide[ports.CredentialsAdmin](a, m.Admin())
	return m
}
