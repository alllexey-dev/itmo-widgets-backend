//go:build ignore

// Built only as the test child of the Rust fixture. No HTTP handler, address
// option, service or public proof-decoding API is involved.
package coachbooking

import (
	"encoding/binary"
	"io"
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

func readProposal(in io.Reader) (proposal, bool) {
	var q proposal
	for _, dest := range []*string{&q.method, &q.authority, &q.path} {
		var size uint16
		if binary.Read(in, binary.BigEndian, &size) != nil || size == 0 || size > 256 {
			return proposal{}, false
		}
		b := make([]byte, size)
		if _, err := io.ReadFull(in, b); err != nil {
			return proposal{}, false
		}
		*dest = string(b)
	}
	var hidden uint16
	if _, err := io.ReadFull(in, q.login.prefix[:]); err != nil || binary.Read(in, binary.BigEndian, &hidden) != nil {
		return proposal{}, false
	}
	q.login.hidden = int(hidden)
	return q, true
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

func TestOfflinePolicy(t *testing.T) {
	owner, sid, coach := 300001, "first", int64(200002)
	mode := os.Getenv("COACH_FIXTURE_CASE")
	switch mode {
	case "other-owner":
		owner = 300002
	case "same-owner-other-session":
		sid = "second"
	case "other-coach":
		coach = 200003
	case "owner", "session-replaced":
	default:
		t.Fatal("unknown synthetic identity")
	}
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
