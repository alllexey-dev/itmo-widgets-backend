package push

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"firebase.google.com/go/v4/messaging"
	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Metric is the push counter: dim1 the FCM type, dim2 the ports.PushOutcome of one device.
var Metric = metrics.MustDailyMetric("push")

// Users is what push reads and writes of users: the ISU a push is addressed to and the enrollment a registration
// makes. ports.UserReader and ports.Enrollment provide it.
type Users interface {
	// ISUOf is the ISU of id; 404 not_found when there is none.
	ISUOf(ctx context.Context, id uuid.UUID) (int, error)
	// FindISUByID is the ISU of id, false when there is none.
	FindISUByID(ctx context.Context, id uuid.UUID) (int, bool, error)
	// Enroll sets enrolled_at once; nil consentVersion keeps the stored one.
	Enroll(ctx context.Context, userID uuid.UUID, consentVersion *int) error
}

var errNoRecipient = errors.New("push: an FCM recipient must have a positive ISU")

// Service is the push registrations of users and the pushes sent to them. It implements ports.PushSender, ports.CheckRequestSender,
// ports.Deliverability, ports.InstallDevices, ports.DeviceLastLogin and ports.PushAdmin.
type Service struct {
	db       *db.DB
	store    *store
	clock    clock.Clock
	users    Users
	signOut  ports.PushSignOutClearer
	messages messages
	// sender is nil without a Firebase key: messages are then only logged.
	sender   Sender
	outcomes *metrics.DailyCounter
	reader   *metrics.DailyCounterReader
	log      *slog.Logger
}

// Register applies every field of req to the device of its token, also when the token is known: an iOS build that
// registered against a Backend without these fields left an ANDROID row, and its next registration heals it. A new
// token takes over the device installID registered before, or else the user's device of that platform without a
// token, created from its reports. version is the request's X-App-Version, stored on this device; nil keeps the
// device's last one. installID (X-Client `install`) ties the device to its install, and the install is no longer
// signed out from elsewhere. Registering enrolls the user (docs/contracts/connections.md#enrollment).
func (s *Service) Register(ctx context.Context, userID uuid.UUID, req wire.RegisterDeviceRequest, version *client.ClientVersion, installID *uuid.UUID) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.users.ISUOf(ctx, userID); err != nil {
			return err
		}
		token := strings.TrimSpace(req.FCMToken)
		platform := client.AppPlatformAndroid
		if req.Platform != nil {
			platform = *req.Platform
		}
		now := s.clock.Now()
		if err := s.users.Enroll(ctx, userID, nil); err != nil {
			return err
		}

		d, err := s.store.byToken(ctx, token)
		if err == nil && d == nil && installID != nil {
			d, err = s.store.ofInstall(ctx, userID, *installID)
		}
		if err == nil && d == nil {
			d, err = s.store.withoutToken(ctx, userID, platform)
		}
		if err != nil {
			return err
		}
		created := d == nil
		if created {
			d = &device{ID: uuid.New()}
		}
		d.UserID, d.Name, d.LastLogin = userID, req.DeviceName, now
		d.usePushToken(token)
		if installID != nil {
			id := *installID
			d.InstallID = &id
		}
		d.Platform = platform
		d.AlertsAllowed = req.AlertsAllowed == nil || *req.AlertsAllowed
		// Absent keeps the stored name: a build reported through the header must never lose its version.
		if v := req.AppVersion; v != nil && strings.TrimSpace(*v) != "" && utf8.RuneCountInString(*v) <= client.MaxClientVersionLength {
			name := *v
			d.AppVersion = &name
		}
		if version != nil {
			d.reportClientVersion(*version, now)
		}
		if created {
			err = s.store.insert(ctx, d, now)
		} else {
			err = s.store.update(ctx, d)
		}
		if err != nil {
			return err
		}
		if installID != nil {
			return s.signOut.ClearPushSignedOut(ctx, userID, *installID)
		}
		return nil
	})
}

// Unregister removes only a device the user owns. A missing and a foreign token are treated alike, so the route
// cannot tell whether another user registered a token.
func (s *Service) Unregister(ctx context.Context, userID uuid.UUID, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	return s.db.InTx(ctx, func(ctx context.Context) error {
		_, err := s.store.deleteOwned(ctx, userID, token)
		return err
	})
}

// SendData implements ports.PushSender.
func (s *Service) SendData(ctx context.Context, userID uuid.UUID, data wire.FcmPayload, expiresAt time.Time, alert wire.PushAlert, extraData map[string]string) error {
	return s.send(ctx, userID, wire.FcmTypedWrapper[any]{Type: data.FcmType(), Payload: data}, expiresAt, alert, extraData)
}

// SendTyped implements ports.PushSender.
func (s *Service) SendTyped(ctx context.Context, userID uuid.UUID, typ string, payload any, expiresAt time.Time, alert wire.PushAlert) error {
	return s.send(ctx, userID, wire.FcmTypedWrapper[any]{Type: typ, Payload: payload}, expiresAt, alert, nil)
}

// The existing senders always need an iOS alert, even when a caller supplies its own type.
// Do not let an unvalidated payload impersonate a background check.
func (s *Service) send(ctx context.Context, userID uuid.UUID, envelope wire.FcmTypedWrapper[any], expiresAt time.Time, alert wire.PushAlert, extra map[string]string) error {
	if envelope.Type == wire.CheckRequestPayloadType {
		return errors.New("push: check requests require SendCheckRequest")
	}
	return s.sendToUser(ctx, userID, envelope.Type, func(t target, isu int) (*messaging.Message, error) {
		// Released clients expect absent keys, not nulls, inside data.
		body, err := jsonx.MarshalOmitNull(envelope)
		if err != nil {
			return nil, err
		}
		if t.platform == client.AppPlatformIOS {
			return s.messages.alert(t.token, string(body), isu, expiresAt, alert, extra)
		}
		return s.messages.data(t.token, string(body), isu, expiresAt, extra)
	})
}

type buildMessage func(target, int) (*messaging.Message, error)

// Both send paths use the same deliverability filter and recipient guard. Count each device
// separately and remove UNREGISTERED tokens only if unchanged. FCM runs outside the caller's tx.
func (s *Service) sendToUser(ctx context.Context, userID uuid.UUID, typ string, build buildMessage) error {
	ctx = db.NoTx(ctx)
	var targets []target
	var isu int
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		var err error
		if targets, err = s.store.deliverable(ctx, userID); err != nil || len(targets) == 0 {
			return err
		}
		isu, _, err = s.users.FindISUByID(ctx, userID)
		return err
	})
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		if typ != wire.CheckRequestPayloadType {
			s.log.Warn("User has no registered devices to send notification to", "user", userID)
		}
		s.outcomes.Inc(ctx, typ, string(ports.PushOutcomeNoDevice))
		return nil
	}

	var gone []target
	for _, t := range targets {
		err := s.deliver(ctx, t, isu, build)
		switch {
		case err == nil:
			s.outcomes.Inc(ctx, typ, string(ports.PushOutcomeSent))
		case errors.Is(err, ErrUnregistered):
			gone = append(gone, t)
			s.outcomes.Inc(ctx, typ, string(ports.PushOutcomeTokenGone))
		default:
			s.warnDelivery("Failed to send notification to device", typ, t.deviceID, err)
			s.outcomes.Inc(ctx, typ, string(ports.PushOutcomeFailed))
		}
	}
	for _, t := range gone {
		err := s.db.InNewTx(ctx, func(ctx context.Context) error {
			_, err := s.store.deleteIfTokenMatches(ctx, t.deviceID, t.token)
			return err
		})
		if err != nil {
			s.warnDelivery("Failed to remove invalid registration for device", typ, t.deviceID, err)
		}
	}
	return nil
}

func (s *Service) warnDelivery(message, typ string, deviceID uuid.UUID, err error) {
	// A provider error may echo a payload. A check must leave no per-device history or source names.
	if typ == wire.CheckRequestPayloadType {
		s.log.Warn(message, "cause", apierr.Describe(err))
		return
	}
	s.log.Warn(message, "device", deviceID, "cause", apierr.Describe(err), "error", err)
}

func (s *Service) deliver(ctx context.Context, t target, isu int, build buildMessage) error {
	if isu <= 0 {
		return errNoRecipient
	}
	m, err := build(t, isu)
	if err != nil {
		return err
	}
	if s.sender == nil {
		s.log.Info("Firebase is not configured; push message not sent")
		return nil
	}
	return s.sender.Send(ctx, m)
}

// HasDeliverableDevice implements ports.Deliverability.
func (s *Service) HasDeliverableDevice(ctx context.Context, userID uuid.UUID) (bool, error) {
	var exists bool
	err := s.db.InReadTx(ctx, func(ctx context.Context) (err error) {
		exists, err = s.store.existsDeliverable(ctx, userID)
		return err
	})
	return exists, err
}

// HasAlertingIOSDevice implements ports.Deliverability.
func (s *Service) HasAlertingIOSDevice(ctx context.Context, userID uuid.UUID) (bool, error) {
	var exists bool
	err := s.db.InReadTx(ctx, func(ctx context.Context) (err error) {
		exists, err = s.store.existsAlertingIOS(ctx, userID)
		return err
	})
	return exists, err
}

// DevicesByInstall implements ports.InstallDevices: the user's latest device per install.
func (s *Service) DevicesByInstall(ctx context.Context, userID uuid.UUID) (map[uuid.UUID]ports.InstallDevice, error) {
	var devices []device
	err := s.db.InReadTx(ctx, func(ctx context.Context) (err error) {
		devices, err = s.store.withInstall(ctx, userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]ports.InstallDevice{}
	for _, d := range devices {
		if prev, ok := out[*d.InstallID]; ok && !d.LastLogin.After(prev.LastLogin) {
			continue
		}
		out[*d.InstallID] = ports.InstallDevice{DeviceName: d.Name, PushProvider: d.Provider, AlertsAllowed: d.AlertsAllowed,
			LastLogin: d.LastLogin}
	}
	return out, nil
}

// UnregisterInstall implements ports.InstallDevices.
func (s *Service) UnregisterInstall(ctx context.Context, userID, installID uuid.UUID) (int, error) {
	var n int64
	err := s.db.InTx(ctx, func(ctx context.Context) (err error) {
		n, err = s.store.deleteByInstall(ctx, userID, installID)
		return err
	})
	return int(n), err
}

// LastLogin implements ports.DeviceLastLogin.
func (s *Service) LastLogin(ctx context.Context, userID uuid.UUID) (time.Time, bool, error) {
	var at *time.Time
	err := s.db.InReadTx(ctx, func(ctx context.Context) (err error) {
		at, err = s.store.lastLogin(ctx, userID)
		return err
	})
	if err != nil || at == nil {
		return time.Time{}, false, err
	}
	return *at, true, nil
}

// LastLoginByUser implements ports.DeviceLastLogin.
func (s *Service) LastLoginByUser(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	var out map[uuid.UUID]time.Time
	err := s.db.InReadTx(ctx, func(ctx context.Context) (err error) {
		out, err = s.store.lastLoginByUser(ctx)
		return err
	})
	return out, err
}
