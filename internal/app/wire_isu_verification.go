package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/reviews/isu"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireIsuVerification builds the isu_verification module (internal/feature/reviews/isu) from the app's dependencies. It
// is the only place that binds this module's internal/ports providers to their consumers; only the isu_verification
// unit edits this file.
//
// Provides the ISU flows to links and reviews (IsuFlowMembers, IsuFlowTeachers, IsuVerificationKick) and the
// listener of credential replacements to credentials. Reviews (ReviewVerificationQueue) and links (FlowLinkIsuQueue)
// are built later and bound with Module.Bind once every module is built.
func wireIsuVerification(a *App) module.Module {
	m := isu.New(isu.Deps{
		DB:          a.db,
		Clock:       a.clock,
		Log:         a.log,
		Config:      a.cfg.ISU,
		Gate:        activeGate{a},
		Trigger:     a.sched.Trigger,
		Credentials: provided[ports.CredentialStore](a),
		Rotation:    provided[ports.CredentialRotation](a),
		Users:       provided[ports.UserReader](a),
	})
	provide[ports.IsuVerificationKick](a, m.Kick())
	provide[ports.IsuFlowMembers](a, m.FlowMembers())
	provide[ports.IsuFlowTeachers](a, m.FlowTeachers())
	provide[ports.CredentialReplacedListener](a, m.CredentialListener())
	afterBuild(a, func() {
		m.Bind(provided[ports.ReviewVerificationQueue](a), provided[ports.FlowLinkIsuQueue](a))
	})
	return m
}
