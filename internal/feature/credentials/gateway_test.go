package credentials

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	secret        = "synthetic-upstream-private-response"
	rotatedTokens = `{"access_token":"synthetic-rotated-access","expires_in":3600,
		"refresh_token":"synthetic-rotated-refresh","refresh_expires_in":86400,"id_token":"synthetic-rotated-id"}`
	firstLesson = `{"id":101,"date":"2026-09-10T10:00:00+03:00","date_end":"2026-09-10T11:00:00+03:00",
		"section_id":1,"section_name":" Section ","section_level":2,"lesson_level":3,"type_id":4,"building_id":5,
		"room_id":6,"room_name":"Room","available":7,"time_slot_id":8,"time_slot_start":"10:00","time_slot_end":"11:30",
		"teacher_isu":9,"teacher_fio":"Teacher"}`
)

// gatewayNow is midnight in Moscow, so the calls count on the Moscow day after the UTC one.
var gatewayNow = time.Date(2026, 9, 8, 21, 0, 0, 0, time.UTC)

type recorded struct {
	host   string // "my" or "id"
	path   string
	query  url.Values
	header http.Header
	form   url.Values
}

type gatewayHarness struct {
	t        *testing.T
	db       *db.DB
	clock    *testclock.Fake
	counters *metrics.DailyCounters
	module   *Module
	gateway  *Gateway

	mu       sync.Mutex
	requests []recorded
	myItmo   http.HandlerFunc
	token    http.HandlerFunc
	idURL    string
	myURL    string
}

func newGatewayHarness(t *testing.T) *gatewayHarness {
	h := &gatewayHarness{t: t, db: pgtest.New(t), clock: testclock.At(gatewayNow)}
	h.myItmo = func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected My ITMO call %s", r.URL.Path) }
	h.token = func(w http.ResponseWriter, r *http.Request) { respondJSON(w, 200, rotatedTokens) }
	my := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.record("my", r)
		h.handler("my")(w, r)
	}))
	t.Cleanup(my.Close)
	id := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.record("id", r)
		h.handler("id")(w, r)
	}))
	t.Cleanup(id.Close)
	h.myURL, h.idURL = my.URL, id.URL+"/auth/realms/itmo"
	h.counters = metrics.NewDailyCounters(h.clock)
	h.module = h.newModule(h.counters, "")
	h.gateway = h.module.gateway
	// What Kotlin's store mock holds at the start: a session valid for an hour.
	h.setSession(sp("synthetic-access"), gatewayNow.Add(time.Hour), sp("synthetic-refresh"), gatewayNow.Add(30*24*time.Hour), sp("synthetic-id"))
	return h
}

// newModule is another process on the same database and the same upstreams.
func (h *gatewayHarness) newModule(counters *metrics.DailyCounters, seed string) *Module {
	return New(Deps{
		DB: h.db, Clock: h.clock, Counters: counters, RefreshTokenSeed: seed,
		MyItmoBaseURL: h.myURL, ItmoIDIssuer: h.idURL,
		HTTP: NewHTTPClient(),
	})
}

func (h *gatewayHarness) handler(host string) http.HandlerFunc {
	h.mu.Lock()
	defer h.mu.Unlock()
	if host == "id" {
		return h.token
	}
	return h.myItmo
}

func (h *gatewayHarness) setMyItmo(f http.HandlerFunc) { h.mu.Lock(); h.myItmo = f; h.mu.Unlock() }

func (h *gatewayHarness) setToken(f http.HandlerFunc) { h.mu.Lock(); h.token = f; h.mu.Unlock() }

func (h *gatewayHarness) record(host string, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	rec := recorded{host: host, path: r.URL.Path, query: r.URL.Query(), header: r.Header.Clone()}
	if host == "id" {
		rec.form, _ = url.ParseQuery(string(body))
	}
	h.mu.Lock()
	h.requests = append(h.requests, rec)
	h.mu.Unlock()
}

func (h *gatewayHarness) calls() []recorded {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]recorded(nil), h.requests...)
}

func (h *gatewayHarness) setSession(access *string, accessExpires time.Time, refresh *string, refreshExpires time.Time, id *string) {
	h.t.Helper()
	ctx := context.Background()
	set := func(key wire.ServiceCredential, value *string, expires *time.Time) {
		status := "MISSING"
		var source *string
		if value != nil {
			status, source = "OK", sp("ROTATION")
		} else {
			expires = nil
		}
		if _, err := h.db.Q(ctx).Exec(ctx, `UPDATE service_credentials SET value = $2, expires_at = $3, status = $4,
			updated_source = $5, updated_at = now() WHERE key = $1`, string(key), value, expires, status, source); err != nil {
			h.t.Fatal(err)
		}
	}
	set(wire.ServiceCredentialMyItmoAccessToken, access, &accessExpires)
	set(wire.ServiceCredentialMyItmoRefreshToken, refresh, &refreshExpires)
	set(wire.ServiceCredentialMyItmoIdToken, id, nil)
}

func respondJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func answer(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { respondJSON(w, 200, body) }
}

func counted(operation, outcome string) metrics.DailyCounterKey {
	return metrics.DailyCounterKey{Day: jsonx.LocalDate{Year: 2026, Month: 9, Day: 9}, Metric: myItmoMetric, Dim1: operation, Dim2: outcome}
}

func (h *gatewayHarness) assertCounted(want map[metrics.DailyCounterKey]int64) {
	h.t.Helper()
	if got := h.counters.Drain(); !reflect.DeepEqual(got, want) {
		h.t.Fatalf("counted %v, want %v", got, want)
	}
}

var (
	scheduleFrom = jsonx.LocalDate{Year: 2026, Month: 9, Day: 9}
	scheduleTo   = scheduleFrom.AddDays(21)
)

func (h *gatewayHarness) schedule() ports.MyItmoResult[[]*ports.MyItmoSportLesson] {
	h.t.Helper()
	r, err := h.gateway.SportSchedule(context.Background(), scheduleFrom, scheduleTo)
	if err != nil {
		h.t.Fatalf("schedule: %v", err)
	}
	return r
}

func failureText(f *ports.MyItmoFailure) string {
	if f == nil {
		return "success"
	}
	return fmt.Sprintf("%s/%s/%v/%d", f.Reason, f.Kind, f.Temporary, f.Status)
}

func assertFailure(t *testing.T, f *ports.MyItmoFailure, reason ports.MyItmoFailureReason, kind wire.MyItmoFailureKind, temporary bool) {
	t.Helper()
	if f == nil || f.Reason != reason || f.Kind != kind || f.Temporary != temporary {
		t.Fatalf("failure %s, want %s/%s/%v", failureText(f), reason, kind, temporary)
	}
	if f.Cause != nil && strings.Contains(fmt.Sprintf("%v %+v", f.Cause, f.Cause), secret) {
		t.Fatal("the cause shows the answer")
	}
}

func TestScheduleFlattensTheDaysInOrderAndAsksForTheRangeWithTheStoredToken(t *testing.T) {
	h := newGatewayHarness(t)
	h.setMyItmo(answer(`{"error_code":0,"result":[
		{"date":"2026-09-10","lessons":[` + firstLesson + `]},
		{"date":"2026-09-11","lessons":null},
		{"date":"2026-09-12","lessons":[{"id":102,"date":"2026-09-12T10:00:00+03:00"}]}
	]}`))

	r := h.schedule()

	if r.Failure != nil {
		t.Fatal(failureText(r.Failure))
	}
	start := time.Date(2026, 9, 10, 7, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	want := &ports.MyItmoSportLesson{
		ID: 101, Date: &start, DateEnd: &end, SectionID: ptr[int64](1), SectionName: sp(" Section "),
		SectionLevel: ptr[int64](2), LessonLevel: ptr[int64](3), TypeID: ptr[int64](4), BuildingID: ptr[int64](5),
		RoomID: ptr[int64](6), RoomName: sp("Room"), Available: ptr[int64](7), TimeSlotID: ptr[int64](8),
		TimeSlotStart: sp("10:00"), TimeSlotEnd: sp("11:30"), TeacherISU: ptr[int64](9), TeacherFio: sp("Teacher"),
	}
	if !reflect.DeepEqual(r.Value[0], want) {
		t.Fatalf("lesson %+v", *r.Value[0])
	}
	if len(r.Value) != 2 || r.Value[1].ID != 102 || r.Value[1].BuildingID != nil {
		t.Fatalf("lessons %d", len(r.Value))
	}
	calls := h.calls()
	if len(calls) != 1 {
		t.Fatalf("%d requests", len(calls))
	}
	c := calls[0]
	if c.path != "/api/sport/sign/schedule" || c.query.Get("date_start") != "2026-09-09" || c.query.Get("date_end") != "2026-09-30" {
		t.Fatalf("request %s %v", c.path, c.query)
	}
	if c.header.Get("Authorization") != "Bearer synthetic-access" || c.header.Get("Accept-Language") != "ru" {
		t.Fatalf("headers %v", c.header)
	}
	h.assertCounted(map[metrics.DailyCounterKey]int64{counted(opSportSchedule, "OK"): 1})
}

func TestALessonWithoutItsDatesKeepsThemMissing(t *testing.T) {
	h := newGatewayHarness(t)
	h.setMyItmo(answer(`{"error_code":0,"result":[{"date":"2026-09-10","lessons":[{"id":103,"date":null,"date_end":"1970-01-01T00:00Z"}]}]}`))

	r := h.schedule()

	if r.Failure != nil || len(r.Value) != 1 || r.Value[0].Date != nil || r.Value[0].DateEnd != nil {
		t.Fatalf("result %s %v", failureText(r.Failure), r.Value)
	}
	// Defaults of SportLesson: zero and empty, not missing.
	if *r.Value[0].SectionID != 0 || *r.Value[0].SectionName != "" || *r.Value[0].TeacherISU != 0 {
		t.Fatal("a missing field is not its default")
	}
}

func TestAValidEmptyResultIsASuccess(t *testing.T) {
	h := newGatewayHarness(t)
	h.setMyItmo(answer(`{"error_code":0,"result":[]}`))

	r := h.schedule()

	if r.Failure != nil || r.Value == nil || len(r.Value) != 0 {
		t.Fatalf("result %s %v", failureText(r.Failure), r.Value)
	}
}

func TestAnErrorEnvelopeIsNeverAcceptedEvenWithAnEmptyResult(t *testing.T) {
	for _, code := range []string{"1", "401", "503", `"7"`} {
		t.Run(code, func(t *testing.T) {
			h := newGatewayHarness(t)
			h.setMyItmo(answer(`{"error_code":` + code + `,"error_message":"` + secret + `","result":[]}`))

			assertFailure(t, h.schedule().Failure, ports.MyItmoFailureInvalidEnvelope, wire.MyItmoFailureKindHttp, false)
		})
	}
}

func TestTheLegacyCodeCountsOnlyWithoutAnErrorCode(t *testing.T) {
	h := newGatewayHarness(t)
	h.setMyItmo(answer(`{"code":5,"result":[]}`))
	assertFailure(t, h.schedule().Failure, ports.MyItmoFailureInvalidEnvelope, wire.MyItmoFailureKindHttp, false)

	h.setMyItmo(answer(`{"error_code":0,"code":5,"result":[]}`))
	if r := h.schedule(); r.Failure != nil {
		t.Fatal(failureText(r.Failure))
	}
}

func TestAMissingResultIsAnInvalidEnvelope(t *testing.T) {
	for _, body := range []string{`{"error_code":0}`, `{"error_code":0,"result":null}`} {
		h := newGatewayHarness(t)
		h.setMyItmo(answer(body))

		assertFailure(t, h.schedule().Failure, ports.MyItmoFailureInvalidEnvelope, wire.MyItmoFailureKindHttp, false)
		h.assertCounted(map[metrics.DailyCounterKey]int64{counted(opSportSchedule, "HTTP"): 1})
	}
}

func TestAnUnreadableBodyIsAMalformedBody(t *testing.T) {
	h := newGatewayHarness(t)
	h.setMyItmo(answer("not json " + secret))

	assertFailure(t, h.schedule().Failure, ports.MyItmoFailureMalformedBody, wire.MyItmoFailureKindMapping, true)
}

func TestAnHTTPStatusKeepsOnlyItsCode(t *testing.T) {
	for _, status := range []int{401, 403, 404, 429, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			h := newGatewayHarness(t)
			h.setMyItmo(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, secret)
			})

			f := h.schedule().Failure

			kind := wire.MyItmoFailureKindHttp
			if status == 401 || status == 403 {
				kind = wire.MyItmoFailureKindAuth
			}
			assertFailure(t, f, ports.MyItmoFailureHTTPStatus, kind, status == 429 || status == 503)
			if f.Status != status || f.Cause != nil {
				t.Fatalf("status %d cause %v", f.Status, f.Cause)
			}
			h.assertCounted(map[metrics.DailyCounterKey]int64{counted(opSportSchedule, string(kind)): 1})
		})
	}
}

func TestA401RefreshesOnceAndRetriesWithTheNewToken(t *testing.T) {
	h := newGatewayHarness(t)
	var served atomic.Int32
	h.setMyItmo(func(w http.ResponseWriter, r *http.Request) {
		if served.Add(1) == 1 {
			w.WriteHeader(401)
			return
		}
		respondJSON(w, 200, `{"error_code":0,"result":[]}`)
	})

	if r := h.schedule(); r.Failure != nil {
		t.Fatal(failureText(r.Failure))
	}

	calls := h.calls()
	if len(calls) != 3 || calls[0].header.Get("Authorization") != "Bearer synthetic-access" || calls[1].host != "id" ||
		calls[1].form.Get("refresh_token") != "synthetic-refresh" ||
		calls[2].header.Get("Authorization") != "Bearer synthetic-rotated-access" {
		t.Fatalf("requests %+v", calls)
	}
	// A rejected token is refreshed even while it looks valid; the rotation is stored.
	assertBundle(t, tokenSet{
		accessToken: "synthetic-rotated-access", accessExpiresAt: gatewayNow.Add(time.Hour),
		refreshToken: "synthetic-rotated-refresh", refreshExpiresAt: gatewayNow.Add(24 * time.Hour),
		idToken: "synthetic-rotated-id",
	}, (&storeHarness{t: t, db: h.db}).databaseSnapshot())
}

func TestAnErrorEnvelopeWithAnErrorStatusStaysThatStatus(t *testing.T) {
	h := newGatewayHarness(t)
	h.setMyItmo(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, 400, `{"error_code":100,"error_message":"`+secret+`","result":null}`)
	})

	r, err := h.gateway.Personality(context.Background(), 100001)
	if err != nil {
		t.Fatal(err)
	}
	assertFailure(t, r.Failure, ports.MyItmoFailureHTTPStatus, wire.MyItmoFailureKindHttp, false)
	if r.Failure.Status != 400 {
		t.Fatal(r.Failure.Status)
	}
}

func TestTransportAndMappingFailuresAreTemporaryAndKeepACauseWithoutTheAnswer(t *testing.T) {
	h := newGatewayHarness(t)
	h.setMyItmo(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	})
	assertFailure(t, h.schedule().Failure, ports.MyItmoFailureTransport, wire.MyItmoFailureKindNetwork, true)

	h.setMyItmo(answer(`{"error_code":0,"result":[{"date":"2026-09-10","lessons":[{"id":1,"date":"` + secret + `"}]}]}`))
	assertFailure(t, h.schedule().Failure, ports.MyItmoFailureMalformedBody, wire.MyItmoFailureKindMapping, true)

	h.assertCounted(map[metrics.DailyCounterKey]int64{
		counted(opSportSchedule, "NETWORK"): 1,
		counted(opSportSchedule, "MAPPING"): 1,
	})
}

func TestKotlinxScalarRules(t *testing.T) {
	for _, c := range []struct {
		name   string
		lesson string
		ok     bool
	}{
		{"quoted numbers are numbers", `{"id":"5","section_id":"6"}`, true},
		{"null reads as the default", `{"id":5,"section_name":null,"room_id":null}`, true},
		{"unknown fields are ignored", `{"id":5,"can_sign_in":{"x":[1]},"whatever":true}`, true},
		{"a number is no string", `{"id":5,"section_name":5}`, false},
		{"a fraction is no Long", `{"id":5.5}`, false},
		{"a boolean is no Long", `{"id":true}`, false},
		{"a date is a string", `{"id":5,"date":1}`, false},
		{"a date without an offset", `{"id":5,"date":"2026-09-10T10:00"}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newGatewayHarness(t)
			h.setMyItmo(answer(`{"error_code":0,"result":[{"lessons":[` + c.lesson + `]}]}`))
			r := h.schedule()
			if c.ok != (r.Failure == nil) {
				t.Fatalf("result %s", failureText(r.Failure))
			}
			if !c.ok {
				assertFailure(t, r.Failure, ports.MyItmoFailureMalformedBody, wire.MyItmoFailureKindMapping, true)
			}
		})
	}
}

func TestANullRowFailsTheWholeAnswer(t *testing.T) {
	h := newGatewayHarness(t)
	h.setMyItmo(answer(`{"error_code":0,"result":[{"lessons":[{"id":1},null]}]}`))
	assertFailure(t, h.schedule().Failure, ports.MyItmoFailureMalformedBody, wire.MyItmoFailureKindMapping, true)

	h.setMyItmo(answer(`{"error_code":0,"result":[{"id":1},null]}`))
	r, err := h.gateway.SportTimeSlots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	assertFailure(t, r.Failure, ports.MyItmoFailureMalformedBody, wire.MyItmoFailureKindMapping, true)
}

func TestASeededRefreshTokenIsRefreshedBeforeTheFirstRequestAndTheWholeRotationIsStored(t *testing.T) {
	h := newGatewayHarness(t)
	h.setSession(nil, time.Time{}, nil, time.Time{}, nil)
	// The configured seed fills the empty row before the first read.
	h.module = h.newModule(metrics.NewDailyCounters(h.clock), "synthetic-seed")
	h.gateway = h.module.gateway
	h.setMyItmo(answer(`{"error_code":0,"result":[]}`))

	if r := h.schedule(); r.Failure != nil {
		t.Fatal(failureText(r.Failure))
	}

	calls := h.calls()
	refresh := calls[0]
	if refresh.host != "id" || refresh.path != "/auth/realms/itmo/protocol/openid-connect/token" {
		t.Fatalf("first request %s %s", refresh.host, refresh.path)
	}
	want := url.Values{
		"refresh_token": {"synthetic-seed"}, "scopes": {"openid profile"},
		"client_id": {"student-personal-cabinet"}, "grant_type": {"refresh_token"},
	}
	if !reflect.DeepEqual(refresh.form, want) || !strings.HasPrefix(refresh.header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		t.Fatalf("refresh form %v %v", refresh.form, refresh.header)
	}
	if refresh.header.Get("Authorization") != "" {
		t.Fatal("ITMO.ID got a bearer token")
	}
	if calls[len(calls)-1].header.Get("Authorization") != "Bearer synthetic-rotated-access" {
		t.Fatal("the call did not use the rotated token")
	}
	assertBundle(t, tokenSet{
		accessToken: "synthetic-rotated-access", accessExpiresAt: gatewayNow.Add(time.Hour),
		refreshToken: "synthetic-rotated-refresh", refreshExpiresAt: gatewayNow.Add(24 * time.Hour),
		idToken: "synthetic-rotated-id",
	}, (&storeHarness{t: t, db: h.db}).databaseSnapshot())
}

func TestARejectedRefreshIsACredentialFailureAndNeverTouchesTheStoredRefreshToken(t *testing.T) {
	h := newGatewayHarness(t)
	h.setSession(sp("synthetic-access"), gatewayNow.Add(-time.Second), sp("synthetic-refresh"), gatewayNow.Add(30*24*time.Hour), sp("synthetic-id"))
	h.setToken(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, 400, `{"error":"invalid_grant","error_description":"`+secret+`"}`)
	})

	assertFailure(t, h.schedule().Failure, ports.MyItmoFailureCredentialRefresh, wire.MyItmoFailureKindAuth, true)

	for _, c := range h.calls() {
		if c.host == "my" {
			t.Fatal("My ITMO was called without a token")
		}
	}
	if snap := (&storeHarness{t: t, db: h.db}).databaseSnapshot(); deref(snap.refreshToken) != "synthetic-refresh" {
		t.Fatal("the refresh token changed")
	}
	h.assertCounted(map[metrics.DailyCounterKey]int64{counted(opSportSchedule, "AUTH"): 1})
}

func TestAnExpiredRefreshTokenIsACredentialFailureWithoutARefreshRequest(t *testing.T) {
	h := newGatewayHarness(t)
	h.setSession(nil, time.Time{}, sp("synthetic-refresh"), gatewayNow, nil)

	assertFailure(t, h.schedule().Failure, ports.MyItmoFailureCredentialRefresh, wire.MyItmoFailureKindAuth, true)
	if len(h.calls()) != 0 {
		t.Fatal("a request was sent")
	}
}

func TestRefreshFailuresOtherThanARejectionKeepTheirKind(t *testing.T) {
	for _, c := range []struct {
		name   string
		token  http.HandlerFunc
		reason ports.MyItmoFailureReason
		kind   wire.MyItmoFailureKind
	}{
		{"an outage", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(502) }, ports.MyItmoFailureHTTPStatus, wire.MyItmoFailureKindHttp},
		{"a status without an OAuth error", func(w http.ResponseWriter, r *http.Request) { respondJSON(w, 404, `{}`) }, ports.MyItmoFailureHTTPStatus, wire.MyItmoFailureKindHttp},
		{"a blank token", answer(strings.Replace(rotatedTokens, "synthetic-rotated-id", " ", 1)), ports.MyItmoFailureMalformedBody, wire.MyItmoFailureKindMapping},
		{"a negative lifetime", answer(strings.Replace(rotatedTokens, "3600", "-1", 1)), ports.MyItmoFailureMalformedBody, wire.MyItmoFailureKindMapping},
		{"a missing field", answer(`{"access_token":"a","expires_in":1,"refresh_token":"b","refresh_expires_in":1}`), ports.MyItmoFailureMalformedBody, wire.MyItmoFailureKindMapping},
		{"not JSON", answer("<html>"), ports.MyItmoFailureMalformedBody, wire.MyItmoFailureKindMapping},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newGatewayHarness(t)
			h.setSession(nil, time.Time{}, sp("synthetic-refresh"), gatewayNow.Add(time.Hour), nil)
			h.setToken(c.token)

			f := h.schedule().Failure

			if f == nil || f.Reason != c.reason || f.Kind != c.kind {
				t.Fatalf("failure %s", failureText(f))
			}
			if snap := (&storeHarness{t: t, db: h.db}).databaseSnapshot(); deref(snap.refreshToken) != "synthetic-refresh" {
				t.Fatal("the refresh token changed")
			}
		})
	}
}

func TestBackendsOwnFailuresAreErrorsEvenInsideATokenRefresh(t *testing.T) {
	h := newGatewayHarness(t)
	h.setSession(sp("synthetic-access"), gatewayNow.Add(-time.Second), sp("synthetic-refresh"), gatewayNow.Add(30*24*time.Hour), sp("synthetic-id"))
	sh := &storeHarness{t: t, db: h.db}
	sh.rejectCommits()

	_, err := h.gateway.SportSchedule(context.Background(), scheduleFrom, scheduleTo)
	assertCheckViolation(t, err)

	sh.exec(`ALTER TABLE service_credentials RENAME TO service_credentials_gone`)
	if _, err := h.gateway.SportSchedule(context.Background(), scheduleFrom, scheduleTo); err == nil {
		t.Fatal("a failed read is a result")
	}
	// Neither is a My ITMO outcome.
	h.assertCounted(map[metrics.DailyCounterKey]int64{})
}

func TestARefreshWhoseCommitFailsDoesNotAskITMOIDAgain(t *testing.T) {
	h := newGatewayHarness(t)
	h.setSession(sp("synthetic-access"), gatewayNow.Add(-time.Second), sp("synthetic-refresh"), gatewayNow.Add(30*24*time.Hour), sp("synthetic-id"))
	(&storeHarness{t: t, db: h.db}).rejectCommits()

	_, err := h.module.gateway.tokens.validAccessToken(context.Background())

	assertCheckViolation(t, err)
	if calls := h.calls(); len(calls) != 1 || calls[0].form.Get("refresh_token") != "synthetic-refresh" {
		t.Fatalf("requests %+v", calls)
	}
}

func TestDictionariesMapEveryRowAndEveryFilterList(t *testing.T) {
	h := newGatewayHarness(t)
	h.setMyItmo(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/sport/time_slots" {
			respondJSON(w, 200, `{"error_code":0,"result":[{"id":1,"time_start":"08:20","time_end":"09:50"}]}`)
			return
		}
		respondJSON(w, 200, `{"error_code":0,"result":{"building_id":[{"id":2,"value":" Building "}],"section_id":[],
			"teacher_isu":[{"id":3,"value":"Teacher"}]}}`)
	})
	ctx := context.Background()

	slots, err := h.gateway.SportTimeSlots(ctx)
	if err != nil || slots.Failure != nil {
		t.Fatal(err, failureText(slots.Failure))
	}
	if !reflect.DeepEqual(slots.Value, []*ports.MyItmoTimeSlot{{ID: 1, TimeStart: sp("08:20"), TimeEnd: sp("09:50")}}) {
		t.Fatalf("slots %+v", slots.Value)
	}
	filters, err := h.gateway.SportFilters(ctx)
	if err != nil || filters.Failure != nil {
		t.Fatal(err, failureText(filters.Failure))
	}
	want := ports.MyItmoSportFilters{
		Buildings: []*ports.MyItmoCatalogEntry{{ID: 2, Value: sp(" Building ")}},
		Sections:  []*ports.MyItmoCatalogEntry{},
		Teachers:  []*ports.MyItmoCatalogEntry{{ID: 3, Value: sp("Teacher")}},
	}
	if !reflect.DeepEqual(filters.Value, want) {
		t.Fatalf("filters %+v", filters.Value)
	}
	if calls := h.calls(); calls[1].path != "/api/sport/sign/schedule/filters" {
		t.Fatal(calls[1].path)
	}
}

func TestTheCurrentSemesterReadsItsDates(t *testing.T) {
	h := newGatewayHarness(t)
	h.setMyItmo(answer(`{"error_code":0,"result":{"id":12,"date_start":"2026-09-01T00:00:00+03:00",
		"date_end":"2026-12-30T00:00:00+03:00","choice_start":"0001-01-01T00:00:00+03:00"}}`))

	r, err := h.gateway.SportSemester(context.Background())

	if err != nil || r.Failure != nil {
		t.Fatal(err, failureText(r.Failure))
	}
	start, end := time.Date(2026, 8, 31, 21, 0, 0, 0, time.UTC), time.Date(2026, 12, 29, 21, 0, 0, 0, time.UTC)
	if want := (ports.MyItmoSportSemester{ID: 12, Start: &start, End: &end}); !reflect.DeepEqual(r.Value, want) {
		t.Fatalf("semester %+v", r.Value)
	}
	if calls := h.calls(); calls[0].path != "/api/sport/semesters/current" {
		t.Fatal(calls[0].path)
	}
}

func TestSignLimitsAreKeyedByLessonIDAcrossTheGroups(t *testing.T) {
	h := newGatewayHarness(t)
	h.setMyItmo(answer(`{"error_code":0,"result":{"1":{"101":{"limit":20,"available":0},"103":{"limit":1,"available":1}},
		"2":{"102":{"limit":10,"available":3},"103":{"limit":5,"available":"2"}}}}`))

	r, err := h.gateway.SportSignLimits(context.Background())

	if err != nil || r.Failure != nil {
		t.Fatal(err, failureText(r.Failure))
	}
	want := map[int64]ports.MyItmoSportSignLimit{101: {Limit: 20, Available: 0}, 102: {Limit: 10, Available: 3}, 103: {Limit: 5, Available: 2}}
	if !reflect.DeepEqual(r.Value, want) {
		t.Fatalf("limits %v", r.Value)
	}
	if calls := h.calls(); calls[0].path != "/api/sport/sign/schedule/limits" {
		t.Fatal(calls[0].path)
	}
}

func TestPersonalityReadsTheName(t *testing.T) {
	h := newGatewayHarness(t)
	h.setMyItmo(answer(`{"error_code":0,"result":{"isu":100001,"fio":" Synthetic Person ","contacts":[],
		"education":[{"group":"NEW","course":"2","faculty_name":"Faculty"}]}}`))

	r, err := h.gateway.Personality(context.Background(), 100001)

	if err != nil || r.Failure != nil {
		t.Fatal(err, failureText(r.Failure))
	}
	if r.Value.ISU != 100001 || *r.Value.Fio != " Synthetic Person " {
		t.Fatalf("personality %+v", r.Value)
	}
	if calls := h.calls(); len(calls) != 1 || calls[0].path != "/api/personalities/persons/100001" {
		t.Fatalf("requests %+v", calls)
	}
	h.assertCounted(map[metrics.DailyCounterKey]int64{counted(opPersonality, "OK"): 1})
}

func TestPersonalityGivesUpAfterThreeSeconds(t *testing.T) {
	h := newGatewayHarness(t)
	release := make(chan struct{})
	defer close(release)
	h.setMyItmo(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-time.After(30 * time.Second):
		}
		respondJSON(w, 200, `{"error_code":0,"result":{"isu":100001}}`)
	})

	started := time.Now()
	r, err := h.gateway.Personality(context.Background(), 100001)

	if err != nil {
		t.Fatal(err)
	}
	assertFailure(t, r.Failure, ports.MyItmoFailureTransport, wire.MyItmoFailureKindNetwork, true)
	if elapsed := time.Since(started); elapsed < 3*time.Second || elapsed > 10*time.Second {
		t.Fatalf("gave up after %v", elapsed)
	}
}

func TestACallerThatGoesAwayGetsAnErrorAndCountsNothing(t *testing.T) {
	h := newGatewayHarness(t)
	release := make(chan struct{})
	defer close(release)
	h.setMyItmo(func(w http.ResponseWriter, r *http.Request) { <-release })
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	if _, err := h.gateway.SportSchedule(ctx, scheduleFrom, scheduleTo); err == nil {
		t.Fatal("a cancelled call is a result")
	}
	h.assertCounted(map[metrics.DailyCounterKey]int64{})
}

func TestTwoProcessesRotateTheTokenOnce(t *testing.T) {
	h := newGatewayHarness(t)
	h.setSession(sp("synthetic-access"), gatewayNow.Add(-time.Second), sp("synthetic-refresh"), gatewayNow.Add(30*24*time.Hour), sp("synthetic-id"))
	var refreshes atomic.Int32
	h.setToken(func(w http.ResponseWriter, r *http.Request) {
		refreshes.Add(1)
		time.Sleep(200 * time.Millisecond)
		respondJSON(w, 200, rotatedTokens)
	})
	other := h.newModule(metrics.NewDailyCounters(h.clock), "")
	managers := []*tokenManager{h.module.gateway.tokens, other.gateway.tokens, h.module.gateway.tokens, other.gateway.tokens}

	var wg sync.WaitGroup
	got := make([]string, len(managers))
	errs := make([]error, len(managers))
	for i, m := range managers {
		wg.Go(func() { got[i], errs[i] = m.validAccessToken(context.Background()) })
	}
	wg.Wait()

	for i := range managers {
		if errs[i] != nil || got[i] != "synthetic-rotated-access" {
			t.Fatalf("manager %d: %q, %v", i, got[i], errs[i])
		}
	}
	if n := refreshes.Load(); n != 1 {
		t.Fatalf("%d refreshes", n)
	}
}

func TestARotationThatLostTheRaceKeepsTheNewerBundle(t *testing.T) {
	h := newGatewayHarness(t)
	sh := &storeHarness{t: t, db: h.db, clock: &pausingClock{now: gatewayNow}}
	sh.store = NewStore(h.db, sh.clock, nil, nil)
	newer := tokens("newer")
	// An admin replaced the token while this refresh was in flight.
	sh.rotate(newer)

	err := h.module.store.rotateMyItmo(context.Background(), tokens("older"), sp("synthetic-refresh"))

	if err != errRotatedElsewhere {
		t.Fatalf("error %v", err)
	}
	assertBundle(t, newer, sh.databaseSnapshot())
}

func TestWireInstants(t *testing.T) {
	for in, want := range map[string]string{
		"2026-09-10T10:00+03:00":              "2026-09-10T07:00:00Z",
		"2026-09-10T10:00:05Z":                "2026-09-10T10:00:05Z",
		"2026-09-10T10:00:05.5z":              "2026-09-10T10:00:05.5Z",
		"2026-09-10T10:00:05.123456789-01:30": "2026-09-10T11:30:05.123456789Z",
		"2026-09-10T10:00+03:00:30":           "2026-09-10T06:59:30Z",
	} {
		got, ok := parseWireInstant(in)
		if !ok || got.Format(time.RFC3339Nano) != want {
			t.Fatalf("%s: %v %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "2026-09-10", "2026-09-10T10:00", "2026-09-10 10:00Z", "2026-02-30T10:00Z",
		"2026-09-10T24:00Z", "2026-09-10T10:00:05.Z", "2026-09-10T10:00:05.1234567890Z", "2026-09-10T10:00+0300"} {
		if _, ok := parseWireInstant(in); ok {
			t.Fatalf("%q parsed", in)
		}
	}
}

func TestStatistics(t *testing.T) {
	d := pgtest.New(t)
	ctx := context.Background()
	day := func(s string) jsonx.LocalDate {
		v, err := jsonx.ParseLocalDate(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	key := func(s, op, result string) metrics.DailyCounterKey {
		return metrics.DailyCounterKey{Day: day(s), Metric: myItmoMetric, Dim1: op, Dim2: result}
	}
	if err := metrics.NewDailyCounterStore(d).Add(ctx, map[metrics.DailyCounterKey]int64{
		key("2032-02-29", opSportSchedule, "AUTH"):    100,
		key("2032-03-01", opSportSchedule, "OK"):      10,
		key("2032-03-01", opSportSchedule, "NETWORK"): 2,
		key("2032-03-01", opPersonality, "AUTH"):      1,
		key("2032-03-03", opPersonality, "OK"):        3,
		key("2032-03-03", opPersonality, "TIMEOUT"):   1, // a result this build does not know is a call, not a failure
	}); err != nil {
		t.Fatal(err)
	}
	s := statistics{reader: metrics.NewDailyCounterReader(d)}
	failures := func(given map[wire.MyItmoFailureKind]int64) map[wire.MyItmoFailureKind]int64 {
		out := map[wire.MyItmoFailureKind]int64{}
		for _, k := range failureKinds {
			out[k] = given[k]
		}
		return out
	}
	period := func(from, to string) (out ports.MyItmoStats) {
		p, err := stats.NewPeriod(day(from), day(to))
		if err != nil {
			t.Fatal(err)
		}
		if err := d.InReadTx(ctx, func(ctx context.Context) error {
			var err error
			out, err = s.stats(ctx, p)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}

	got := period("2032-03-01", "2032-03-03")

	want := ports.MyItmoStats{
		Calls:    []stats.DayCount{{Day: day("2032-03-01"), Count: 13}, {Day: day("2032-03-03"), Count: 4}},
		Failures: []stats.DayCount{{Day: day("2032-03-01"), Count: 3}},
		Operations: []ports.MyItmoOperationStats{
			{Operation: "sportSchedule", Calls: 12, Failures: failures(map[wire.MyItmoFailureKind]int64{wire.MyItmoFailureKindNetwork: 2})},
			{Operation: "personality", Calls: 5, Failures: failures(map[wire.MyItmoFailureKind]int64{wire.MyItmoFailureKindAuth: 1})},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("stats %+v", got)
	}
	empty := period("2032-07-01", "2032-07-02")
	if len(empty.Calls) != 0 || len(empty.Failures) != 0 || len(empty.Operations) != 0 || empty.Calls == nil {
		t.Fatalf("empty stats %+v", empty)
	}
}
