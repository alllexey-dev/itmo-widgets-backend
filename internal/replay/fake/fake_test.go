package fake

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/stand"
)

func TestFakeAnswersRealmStubsHandlersAndRefusesTheRest(t *testing.T) {
	srv := &Server{Realm: &stand.Realm{Key: stand.OtherKey()}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	Handle("my.itmo.ru", "GET", "/api/sport/*", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "handled for "+r.Header.Get(SideHeader))
	})
	ctl := httptest.NewServer(srv.Control())
	defer ctl.Close()
	call := func(host, method, path string) (int, string) {
		req := httptest.NewRequest(method, "https://"+host+path, nil)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	if code, body := call("id.itmo.ru", "GET", stand.RealmJWKS); code != 200 || !strings.Contains(body, stand.RealmKeyID) {
		t.Errorf("realm: %d %s", code, body)
	}
	stub := `{"host":"isu.ifmo.ru","path":"/pls/*","status":302,"body":"moved","times":1}`
	resp, err := http.Post(ctl.URL+"/_stand/stubs", "application/json", strings.NewReader(stub))
	if err != nil || resp.StatusCode != 204 {
		t.Fatalf("stub: %v %v", err, resp)
	}
	if code, body := call("isu.ifmo.ru", "GET", "/pls/apex/f"); code != 302 || body != "moved" {
		t.Errorf("stub: %d %s", code, body)
	}
	if code, _ := call("isu.ifmo.ru", "GET", "/pls/apex/f"); code != 503 {
		t.Errorf("a used-up stub must be gone: %d", code)
	}
	if code, body := call("my.itmo.ru", "GET", "/api/sport/x"); code != 200 || !strings.HasPrefix(body, "handled for ") {
		t.Errorf("handler: %d %s", code, body)
	}
	if code, _ := call("fcm.googleapis.com", "POST", "/v1/send"); code != 503 {
		t.Errorf("refusal: %d", code)
	}
	resp, err = http.Get(ctl.URL + "/_stand/calls?after=1")
	if err != nil {
		t.Fatal(err)
	}
	var calls []Call
	_ = json.NewDecoder(resp.Body).Decode(&calls)
	var answers []string
	for _, c := range calls {
		answers = append(answers, c.Answer)
	}
	if got := strings.Join(answers, ","); got != "stub,refused,handler,refused" {
		t.Errorf("calls after 1: %s", got)
	}
}
