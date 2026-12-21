package coachbooking

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/fakes"
)

// Use the normal access-token verifier, but no socket, real identity or issuer.
type testKeys []byte

func (k testKeys) Do(*http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(k)
	return w.Result(), nil
}

func pilot(t *testing.T) (Pilot, *http.Request, func(int, string) string) {
	t.Helper()
	return authenticatedPilot(t, 300001, "first", fakes.Claims)
}

func authenticatedPilot(t *testing.T, owner int, session string, claimsFor func(int, string) jwt.MapClaims) (Pilot, *http.Request, func(int, string) string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	keys, err := json.Marshal(map[string]any{"keys": []map[string]any{{
		"kty": "RSA", "kid": fakes.RealmKeyID, "use": "sig", "alg": "RS256",
		"n": encode(key.N.Bytes()), "e": encode(big.NewInt(int64(key.E)).Bytes()),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := auth.NewClientPolicy([]string{fakes.RealmClient}, "enforce")
	if err != nil {
		t.Fatal(err)
	}
	users := fakes.NewUsers()
	users.Enroll(owner)
	clock := testclock.Default()
	credential := func(isu int, sid string) string {
		claims := claimsFor(isu, sid)
		claims["exp"] = max(claims["exp"].(int64), clock.Now().Add(time.Hour).Unix())
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = fakes.RealmKeyID
		signed, err := token.SignedString(key)
		if err != nil {
			t.Fatal("synthetic signing failed")
		}
		return "Bearer " + signed
	}
	p := Pilot{Clock: clock, Tokens: auth.NewVerifier(auth.NewKeySet("https://realm.invalid/keys", testKeys(keys)), fakes.RealmIssuer, policy),
		Users: users, Sessions: fakes.NewConnections()}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil)
	req.Header.Set("Authorization", credential(owner, session))
	var authenticated *http.Request
	capture := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { authenticated = r })
	auth.JWTAuth(p.Tokens, users, p.Sessions, slog.New(slog.DiscardHandler))(capture).ServeHTTP(httptest.NewRecorder(), req)
	if authenticated == nil || !auth.From(authenticated.Context()).IsBearer() {
		t.Fatal("synthetic login not authenticated")
	}
	return p, authenticated, credential
}

func testProposal(value string) proposal {
	cut := strings.LastIndexByte(value, '.') + 1
	return proposal{"GET", "my.itmo.ru", strings.TrimPrefix(calendarURL, "https://my.itmo.ru"),
		projection(value[:cut], len(value)-cut)}
}

func TestPilotRequiresOneCompletedExchangeForTheAuthenticatedLogin(t *testing.T) {
	p, r, credential := pilot(t)
	calendar, err := os.ReadFile("testdata/calendar.json")
	if err != nil || string(bytes.TrimSpace(calendar)) != body {
		t.Fatal("HTTP/2 fixture differs from the booking cases")
	}
	want := testProposal(r.Header.Get("Authorization"))
	if p.Confirm(r, 200002, day) {
		t.Fatal("missing verifier trusted a caller")
	}
	var late check
	p.exchange = func(admit func(proposal) check) bool {
		late = admit(want)
		return false
	}
	if p.Confirm(r, 200002, day) || late == nil || late(completed{want, 200, bytes.Clone(calendar)}) {
		t.Fatal("an abandoned exchange can still confirm a booking")
	}
	for _, tt := range []struct {
		name    string
		change  func(*proposal)
		allowed bool
	}{
		{"same login", nil, true},
		{"other account", func(q *proposal) { q.login = testProposal(credential(300002, "first")).login }, false},
		{"same student other login", func(q *proposal) { q.login = testProposal(credential(300001, "other")).login }, false},
		{"full token hidden", func(q *proposal) { q.login = projection("Bearer ", 1100) }, false},
		{"partial signature", func(q *proposal) { q.login.hidden-- }, false},
		{"other host", func(q *proposal) { q.authority = "other.invalid" }, false},
		{"other day", func(q *proposal) { q.path = calendarPath("2026-10-03") }, false},
		{"other path", func(q *proposal) { q.path += "#other" }, false},
		{"other method", func(q *proposal) { q.method = "POST" }, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			q := want
			if tt.change != nil {
				tt.change(&q)
			}
			var raw []byte
			p.exchange = func(admit func(proposal) check) bool {
				apply := admit(q)
				if (apply != nil) != tt.allowed {
					t.Fatal("wrong request admission")
				}
				if apply == nil {
					return false
				}
				raw = bytes.Clone(calendar)
				return apply(completed{q, 200, raw})
			}
			if p.Confirm(r, 200002, day) != tt.allowed {
				t.Fatal("wrong proof decision")
			}
			if !bytes.Equal(raw, make([]byte, len(raw))) {
				t.Fatal("body was retained")
			}
		})
	}
	for _, name := range []string{"not admitted", "two proposals", "not complete", "two outcomes", "other result", "different coach", "empty day", "stale", "session changed", "cancelled", "client session"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			request := r.Clone(ctx)
			coach := int64(200002)
			if name == "different coach" {
				coach = 200003
			}
			p.exchange = func(admit func(proposal) check) bool {
				if name == "not admitted" {
					return true
				}
				apply := admit(want)
				if apply == nil {
					t.Fatal("unexpected refusal")
				}
				if name == "not complete" {
					return true
				}
				out := completed{want, 200, bytes.Clone(calendar)}
				switch name {
				case "two proposals":
					admit(want)
				case "two outcomes":
					apply(completed{want, 200, bytes.Clone(calendar)})
				case "other result":
					out.request.login = testProposal(credential(300001, "other")).login
				case "empty day":
					out.body = []byte(strings.Replace(body, booked, "", 1))
				case "stale":
					p.Clock.(*testclock.Fake).Advance(30 * time.Second)
				case "session changed":
					request.Header.Set("Authorization", credential(300001, "second"))
				case "cancelled":
					cancel()
				case "client session":
					p.Sessions.(*fakes.Connections).AddSession("first")
				}
				apply(out)
				return true // A transport's own success is never sufficient.
			}
			if p.Confirm(request, coach, day) {
				t.Fatal("confirmed without fresh, matching evidence")
			}
		})
	}
}

func TestPilotRequiresAnEnrolledPhoneBeforeAdmission(t *testing.T) {
	p, r, credential := pilot(t)
	p.exchange = func(func(proposal) check) bool {
		t.Fatal("started an unauthorized exchange")
		return false
	}
	users := p.Users.(*fakes.Users)
	other := users.Enroll(300002)
	for _, change := range []func(*http.Request) *http.Request{
		func(r *http.Request) *http.Request { return r.WithContext(t.Context()) },
		func(r *http.Request) *http.Request {
			return r.WithContext(auth.With(t.Context(), &auth.Principal{UserID: other}))
		},
		func(r *http.Request) *http.Request {
			return r.WithContext(auth.With(t.Context(), &auth.Principal{UserID: other, Connection: &auth.Connection{}}))
		},
		func(r *http.Request) *http.Request { r.Header.Del("Authorization"); return r },
		func(r *http.Request) *http.Request {
			r.Header.Add("Authorization", credential(300002, "other"))
			return r
		},
		func(r *http.Request) *http.Request {
			r.Header.Set("Authorization", credential(300002, "other"))
			return r
		},
		func(r *http.Request) *http.Request {
			r.Header.Set("Authorization", credential(300003, "not-enrolled"))
			return r
		},
		func(r *http.Request) *http.Request { r.Header.Set("Authorization", "Bearer iwc_synthetic"); return r },
	} {
		if p.Confirm(change(r.Clone(r.Context())), 200002, day) {
			t.Fatal("accepted a non-owner")
		}
	}
	if p.Confirm(r, 200002, "2026-10-05") || p.Confirm(r, 0, day) {
		t.Fatal("bad question")
	}
}
