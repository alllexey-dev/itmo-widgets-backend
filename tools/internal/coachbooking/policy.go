package coachbooking

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// Pilot belongs behind the existing app authentication chain, not on a
// public route. No production verifier or transport is installed here.
type Pilot struct {
	Clock    clock.Clock
	Tokens   *auth.Verifier
	Users    auth.UserIdentity
	Sessions auth.ClientSessions
	exchange exchange
}

// A trusted in-process implementation must use one live verifier session.
// Admit returns the check for that exchange only, nil means refuse. Call it
// synchronously on the actual outcome before releasing terminal messages.
// These are not wire types. A submitted calendar or owner number is not a source.
type exchange func(admit func(proposal) check) bool
type check func(completed) bool

type proposal struct {
	method, authority, path string
	login                   visibleLogin
}

type completed struct {
	request proposal
	status  int
	body    []byte
}

// Equality of the visible request with the independently verified phone
// credential, not verification of a JWT using untrusted visible claims.
// The verifier never receives the phone request, token or signature.
type visibleLogin struct {
	prefix [sha256.Size]byte
	hidden int
}

func projection(visible string, hidden int) visibleLogin {
	return visibleLogin{sha256.Sum256([]byte(visible)), hidden}
}

type caller struct {
	id    uuid.UUID
	isu   int
	login visibleLogin
}

func (p Pilot) identify(r *http.Request) (caller, bool) {
	principal := auth.From(r.Context())
	headers := r.Header.Values("Authorization")
	if !principal.IsBearer() || principal.UserID == uuid.Nil || len(headers) != 1 || r.Context().Err() != nil {
		return caller{}, false
	}
	const bearer = "Bearer "
	raw, ok := strings.CutPrefix(headers[0], bearer)
	if !ok || len(headers[0]) > 16<<10 || strings.Count(raw, ".") != 2 || strings.HasPrefix(raw, auth.TokenPrefix) {
		return caller{}, false
	}
	token, err := p.Tokens.VerifyAccessToken(r.Context(), raw)
	if err != nil || token.ISU == nil || *token.ISU <= 0 || token.SID == nil || *token.SID == "" ||
		token.AZP == nil || *token.AZP != "student-personal-cabinet" {
		return caller{}, false
	}
	exp, _ := token.Claims["exp"].(json.Number)
	end, err := exp.Int64()
	if err != nil || end <= p.Clock.Now().Unix() {
		return caller{}, false
	}
	client, err := p.Sessions.IsClientSession(r.Context(), *token.SID, *token.ISU)
	if err != nil || client {
		return caller{}, false
	}
	id, enrolled, err := p.Users.EnrolledIDByISU(r.Context(), *token.ISU)
	if err != nil || !enrolled || id != principal.UserID {
		return caller{}, false
	}
	cut := strings.LastIndexByte(headers[0], '.') + 1
	return caller{id, *token.ISU, projection(headers[0][:cut], len(headers[0])-cut)}, true
}

// Confirm checks only the requested coach and past day. The binding is
// scoped to this synchronous call, including credential validity on return.
// A new access token, even for the same student, requires a new exchange.
func (p Pilot) Confirm(r *http.Request, coach int64, day string) bool {
	if p.exchange == nil || p.Clock == nil || p.Tokens == nil || p.Users == nil || p.Sessions == nil || r == nil || coach <= 0 {
		return false
	}
	date, err := jsonx.ParseLocalDate(day)
	if err != nil || date.Year < 1 || !date.Before(clock.Today(p.Clock)) {
		return false
	}
	start := p.Clock.Now()
	owner, ok := p.identify(r)
	if !ok {
		return false
	}
	want := proposal{"GET", calendarHost, calendarPath(day), owner.login}
	const (
		waiting = iota
		admitted
		refused
		confirmed
	)
	phase := waiting
	ok = p.exchange(func(q proposal) check {
		if phase != waiting || q != want {
			phase = refused
			return nil
		}
		phase = admitted
		return func(result completed) bool {
			defer clear(result.body)
			allowed := phase == admitted
			phase = refused
			if !allowed || result.request != want || result.status != http.StatusOK {
				return false
			}
			current, ok := p.identify(r)
			if !ok || current != owner || r.Context().Err() != nil {
				return false
			}
			if elapsed := p.Clock.Now().Sub(start); elapsed < 0 || elapsed >= 30*time.Second {
				return false
			}
			got := VerifiedCalendar{
				OwnerISU: current.isu, Method: result.request.method,
				URL: "https://" + result.request.authority + result.request.path, Status: result.status,
			}
			if Matches(p.Clock, Claim{owner.isu, coach, day}, got, result.body) {
				phase = confirmed
			}
			return phase == confirmed
		}
	})
	ok = ok && phase == confirmed
	phase = refused // Invalidate a late callback, even on a transport error.
	return ok
}
