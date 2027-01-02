//go:build ignore

// Built only as the test child of the Rust fixture.
package coachbooking

import (
	"bytes"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/fakes"
)

// This test certificate is for example.com, never My ITMO. The normal
// package instead includes host.go and does not compile this file.
const calendarHost = "example.com"

// Only fixture metadata is fixed. The real test signer uses a fresh key
// per child and never shares the token or signature with the Rust process.
func fixtureClaims(isu int, sid string) jwt.MapClaims {
	c := fakes.Claims(isu, sid)
	c["auth_time"] = int64(1700000000)
	c["iat"] = int64(1700000000)
	c["exp"] = int64(4102444800)
	return c
}

func decision(ok bool) bool {
	var bit byte
	if ok {
		bit = 1
	}
	_, err := os.Stdout.Write([]byte{bit})
	return err == nil
}

// Read the calendar only after admission. The Rust test parent can reach
// this point only through the completed VerifierSession callback.
func fromVerifier(admit func(proposal) check) bool {
	request, ok := readProposal(os.Stdin)
	if !ok {
		return false
	}
	apply := admit(request)
	if apply == nil || !decision(true) {
		return false
	}
	request, ok = readProposal(os.Stdin)
	var status uint16
	var size uint32
	if !ok || binary.Read(os.Stdin, binary.BigEndian, &status) != nil ||
		binary.Read(os.Stdin, binary.BigEndian, &size) != nil || size == 0 || size > 1<<20 {
		return false
	}
	raw := make([]byte, size)
	defer clear(raw)
	if _, err := io.ReadFull(os.Stdin, raw); err != nil {
		return false
	}
	return apply(completed{request, int(status), raw})
}

func synthetic(t *testing.T) (int, string, int64) {
	owner, sid, coach := 300001, "first", int64(200002)
	mode := os.Getenv("COACH_FIXTURE_CASE")
	switch mode {
	case "other-owner":
		owner = 300002
	case "same-owner-other-session":
		sid = "second"
	case "other-coach":
		coach = 200003
	case "owner", "session-replaced", "interrupted", "other-receipt", "regular-worker":
	default:
		t.Fatal("unknown synthetic identity")
	}
	return owner, sid, coach
}

func TestOfflinePolicy(t *testing.T) {
	owner, sid, coach := synthetic(t)
	mode := os.Getenv("COACH_FIXTURE_CASE")
	p, r, credential := authenticatedPilot(t, owner, sid, fixtureClaims)
	p.exchange = func(admit func(proposal) check) bool {
		return fromVerifier(func(q proposal) check {
			apply := admit(q)
			if mode == "session-replaced" && apply != nil {
				r.Header.Set("Authorization", credential(owner, "after-admission"))
			}
			return apply
		})
	}
	if !decision(p.Confirm(r, coach, day)) {
		t.Fatal("fixture channel closed")
	}
}

func TestOfflineStream(t *testing.T) {
	owner, sid, coach := synthetic(t)
	p, r, _ := authenticatedPilot(t, owner, sid, fixtureClaims)
	mode := os.Getenv("COACH_FIXTURE_CASE")
	receipt := "ping"
	if mode == "other-receipt" {
		receipt = "key-update"
	}
	probe := NewDevStream(p, receipt)
	if mode != "regular-worker" {
		probe.binary += "-fixture"
	}
	if _, err := os.Stat(probe.binary); err != nil {
		t.Fatal("worker missing")
	}
	handler := testHandler(probe, p, io.Discard)
	server := httptest.NewUnstartedServer(handler)
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()

	body, sink := io.Pipe()
	defer body.Close()
	go func() {
		_, _ = io.Copy(sink, os.Stdin)
		_ = sink.Close()
	}()
	header := binary.BigEndian.AppendUint64([]byte(day), uint64(coach))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+probePath,
		io.MultiReader(bytes.NewReader(header), body))
	if err != nil {
		t.Fatal("request setup")
	}
	req.Host = "dev.widgets.alllexey.dev"
	req.Header.Set("Authorization", r.Header.Get("Authorization"))
	req.Header.Set("Content-Type", probeType)
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal("test connection failed")
	}
	defer resp.Body.Close()
	if resp.ProtoMajor != 2 || resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" ||
		resp.Header.Get("Content-Type") != probeType {
		t.Fatal("unexpected response headers")
	}
	if _, err := io.Copy(os.Stdout, resp.Body); err != nil {
		t.Fatal("test stream failed")
	}
}
