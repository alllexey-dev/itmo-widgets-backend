package fake

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
)

// FCM as both backends reach it with the stand's made-up service-account key (stand.MakeFirebaseKey): the OAuth
// token exchange at oauth2.googleapis.com and the HTTP v1 send at fcm.googleapis.com. Every send is recorded like
// any outside call, with its body, so a scenario can compare the messages of the two sides.
//
// The device token decides the answer, so a scenario can reach the error paths by registering such a token:
//
//	replay-fcm-unregistered...  404 UNREGISTERED (the backends drop the device)
//	replay-fcm-invalid...       400 INVALID_ARGUMENT
//	anything else               200 {"name": "projects/<project>/messages/<n>"}
const (
	FCMUnregisteredPrefix = "replay-fcm-unregistered"
	FCMInvalidPrefix      = "replay-fcm-invalid"
)

var fcmSeq atomic.Int64

func init() {
	Handle("oauth2.googleapis.com", http.MethodPost, "/token", fcmToken)
	Handle("fcm.googleapis.com", http.MethodPost, "/v1/projects/*/messages:send", fcmSend)
}

func fcmToken(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"access_token":"replay-fcm-access-token","expires_in":3600,"token_type":"Bearer"}`)
}

func fcmSend(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Message struct {
			Token string `json:"token"`
		} `json:"message"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	project := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/projects/"), "/messages:send")
	switch t := req.Message.Token; {
	case strings.HasPrefix(t, FCMUnregisteredPrefix):
		fcmError(w, http.StatusNotFound, "NOT_FOUND", "Requested entity was not found.", "UNREGISTERED")
	case strings.HasPrefix(t, FCMInvalidPrefix):
		fcmError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "The registration token is not a valid FCM registration token",
			"INVALID_ARGUMENT")
	default:
		_, _ = fmt.Fprintf(w, `{"name":"projects/%s/messages/%d"}`, project, fcmSeq.Add(1))
	}
}

func fcmError(w http.ResponseWriter, status int, grpcStatus, message, fcmCode string) {
	w.WriteHeader(status)
	b, _ := json.Marshal(map[string]any{"error": map[string]any{
		"code": status, "message": message, "status": grpcStatus,
		"details": []map[string]any{{"@type": "type.googleapis.com/google.firebase.fcm.v1.FcmError", "errorCode": fcmCode}},
	}})
	_, _ = w.Write(b)
}
