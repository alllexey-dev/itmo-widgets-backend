package push

import (
	"context"
	"errors"
	"slices"
	"time"

	"firebase.google.com/go/v4/messaging"
	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const checkTTL = 5 * time.Minute

var errCheckKinds = errors.New("push: invalid check kinds")

// SendCheckRequest is the only background push path. Validate the entire batch before selecting
// devices or sending anything. The caller supplies neither alert text nor arbitrary payload fields.
func (s *Service) SendCheckRequest(ctx context.Context, userID uuid.UUID, kinds []wire.CheckKind) error {
	allowed := wire.CheckKind("").EnumValues()
	if len(kinds) == 0 || len(kinds) > len(allowed) {
		return errCheckKinds
	}
	unique := make([]wire.CheckKind, 0, len(kinds))
	for _, kind := range kinds {
		if !slices.Contains(allowed, string(kind)) {
			return errCheckKinds
		}
		if !slices.Contains(unique, kind) {
			unique = append(unique, kind)
		}
	}

	body, err := jsonx.MarshalOmitNull(wire.FcmTypedWrapper[wire.CheckRequestPayload]{
		Type: wire.CheckRequestPayloadType, Payload: wire.CheckRequestPayload{Kinds: unique},
	})
	if err != nil {
		return err
	}
	envelope := string(body)
	expiresAt := s.clock.Now().Add(checkTTL)
	qrOnly := len(unique) == 1 && unique[0] == wire.CheckKindQR
	return s.sendToUser(ctx, userID, wire.CheckRequestPayloadType, func(t target, isu int) (*messaging.Message, error) {
		if t.platform == client.AppPlatformIOS {
			return s.messages.backgroundCheck(t.token, envelope, isu, expiresAt), nil
		}
		m, err := s.messages.data(t.token, envelope, isu, expiresAt, nil)
		if err == nil && qrOnly {
			m.Android.Priority = "normal"
		}
		return m, err
	})
}

// Only a fixed list of up to five short labels can reach here. No alert, sound, mutable-content
// or collapse id: replacing an earlier, different set of checks would lose a signal.
func (f messages) backgroundCheck(token, envelope string, recipientISU int, expiresAt time.Time) *messaging.Message {
	return &messaging.Message{
		Token: token,
		Data:  messageData(envelope, recipientISU, nil),
		APNS: &messaging.APNSConfig{
			Headers: map[string]string{
				"apns-push-type":  "background",
				"apns-priority":   "5",
				"apns-expiration": f.apnsExpiration(expiresAt),
			},
			Payload: &messaging.APNSPayload{Aps: &messaging.Aps{ContentAvailable: true}},
		},
	}
}
