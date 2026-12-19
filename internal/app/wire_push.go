package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/push"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wirePush builds the push module (internal/feature/push) from the app's dependencies. It is the only place that binds
// this module's internal/ports providers to their consumers; only the push unit edits this file.
//
// Provides to social, sport, moderation, connections, activity and admin (ports/push.go); its client-version recording
// is a hook (module.HookProvider). Users and clients are built after push, so their ports are looked up when first
// called (latePushUsers, latePushSignOut). Without a usable Firebase key push still registers devices and only logs
// the messages it would send.
func wirePush(a *App) module.Module {
	m := push.New(push.Deps{
		DB:             a.db,
		Clock:          a.clock,
		Counters:       a.counters,
		Log:            a.log,
		Users:          latePushUsers{a},
		SignOut:        latePushSignOut{a},
		Sender:         firebaseSender(a),
		VersionRefresh: a.cfg.ClientVersion.Refresh,
	})
	s := m.Service()
	provide[ports.PushSender](a, s)
	provide[ports.CheckRequestSender](a, s)
	provide[ports.Deliverability](a, s)
	provide[ports.InstallDevices](a, s)
	provide[ports.DeviceLastLogin](a, s)
	provide[ports.PushAdmin](a, s)
	provide[ports.PushAccountDeletion](a, m.AccountDeletion())
	return m
}

// firebaseSender is the FCM sender of the configured key, nil when there is none or it cannot be read: a missing key
// turns pushes off, never the start.
func firebaseSender(a *App) push.Sender {
	if a.opt.Upstreams.Push != nil {
		return a.opt.Upstreams.Push
	}
	path := a.cfg.FirebaseKeyPath
	if path == "" {
		a.log.Info("push: Firebase is not configured; pushes are logged, not sent", "variable", "FIREBASE_KEY_PATH")
		return nil
	}
	sender, err := push.NewFCMSender(context.Background(), path)
	if err != nil {
		a.log.Warn("push: the Firebase key cannot be used; pushes are logged, not sent", "variable", "FIREBASE_KEY_PATH",
			"cause", apierr.Describe(err))
		return nil
	}
	return sender
}

// latePushUsers is ports.UserReader and ports.Enrollment of the users module, looked up at the call.
type latePushUsers struct{ a *App }

func (l latePushUsers) ISUOf(ctx context.Context, id uuid.UUID) (int, error) {
	p := provided[ports.UserReader](l.a)
	if p == nil {
		return 0, errPortUnbound
	}
	return p.ISUOf(ctx, id)
}

func (l latePushUsers) FindISUByID(ctx context.Context, id uuid.UUID) (int, bool, error) {
	p := provided[ports.UserReader](l.a)
	if p == nil {
		return 0, false, errPortUnbound
	}
	return p.FindISUByID(ctx, id)
}

func (l latePushUsers) Enroll(ctx context.Context, userID uuid.UUID, consentVersion *int) error {
	p := provided[ports.Enrollment](l.a)
	if p == nil {
		return errPortUnbound
	}
	return p.Enroll(ctx, userID, consentVersion)
}

// latePushSignOut is ports.PushSignOutClearer of the clients module, looked up at the call.
type latePushSignOut struct{ a *App }

func (l latePushSignOut) ClearPushSignedOut(ctx context.Context, userID, instanceID uuid.UUID) error {
	p := provided[ports.PushSignOutClearer](l.a)
	if p == nil {
		return errPortUnbound
	}
	return p.ClearPushSignedOut(ctx, userID, instanceID)
}
