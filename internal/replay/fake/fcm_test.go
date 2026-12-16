package fake

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/stand"
)

func TestFCMAnswersByDeviceToken(t *testing.T) {
	srv := &Server{Realm: &stand.Realm{Key: stand.OtherKey()}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	call := func(host, path, body string) (int, string) {
		req := httptest.NewRequest("POST", "https://"+host+path, strings.NewReader(body))
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	if code, body := call("oauth2.googleapis.com", "/token", "grant_type=x"); code != 200 || !strings.Contains(body, `"access_token"`) {
		t.Errorf("token: %d %s", code, body)
	}
	send := "/v1/projects/" + stand.FirebaseProject + "/messages:send"
	if code, body := call("fcm.googleapis.com", send, `{"message":{"token":"replay-fcm-1"}}`); code != 200 ||
		!strings.HasPrefix(body, `{"name":"projects/replay-stand/messages/`) {
		t.Errorf("send: %d %s", code, body)
	}
	if code, body := call("fcm.googleapis.com", send, `{"message":{"token":"`+FCMUnregisteredPrefix+`-1"}}`); code != 404 ||
		!strings.Contains(body, `"errorCode":"UNREGISTERED"`) {
		t.Errorf("unregistered: %d %s", code, body)
	}
	if code, body := call("fcm.googleapis.com", send, `{"message":{"token":"`+FCMInvalidPrefix+`-1"}}`); code != 400 ||
		!strings.Contains(body, `"INVALID_ARGUMENT"`) {
		t.Errorf("invalid: %d %s", code, body)
	}
}
