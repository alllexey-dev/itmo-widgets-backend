package push

import (
	"context"
	"errors"
	"fmt"
	"os"

	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/messaging"
	"google.golang.org/api/option"
)

// Sender hands one message to FCM. A token FCM no longer knows is an error that matches ErrUnregistered.
type Sender interface {
	Send(ctx context.Context, m *messaging.Message) error
}

// ErrUnregistered is the FCM answer UNREGISTERED: the app was uninstalled or the token rotated, so the device is
// removed. No other error, a generic "not found" included, is evidence of that.
var ErrUnregistered = errors.New("push: the FCM token is no longer registered")

// NewFCMSender is the Sender over the Firebase Admin SDK with the service-account key at keyPath. It reads the key
// but makes no network call.
func NewFCMSender(ctx context.Context, keyPath string) (Sender, error) {
	if _, err := os.Stat(keyPath); err != nil {
		return nil, err
	}
	app, err := firebase.NewApp(ctx, nil, option.WithAuthCredentialsFile(option.ServiceAccount, keyPath))
	if err != nil {
		return nil, err
	}
	c, err := app.Messaging(ctx)
	if err != nil {
		return nil, err
	}
	return fcmSender{client: c}, nil
}

type fcmSender struct {
	client *messaging.Client
}

func (s fcmSender) Send(ctx context.Context, m *messaging.Message) error {
	_, err := s.client.Send(ctx, m)
	if err != nil && messaging.IsUnregistered(err) {
		return fmt.Errorf("%w: %w", ErrUnregistered, err)
	}
	return err
}
