package recap

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	studentISU = 986001
	adminISU   = 986002
	recapPath  = "/api/recap/2026"
	adminPath  = "/api/admin/system/recap"
)

// world is the module behind the security chain over a real database (the audit) and in-memory fakes of its ports.
// counted is how many figures were asked for: a hidden recap must ask for none.
type world struct {
	t       *testing.T
	srv     *apitest.Server
	m       *Module
	users   map[uuid.UUID]ports.User
	admins  map[uuid.UUID]bool
	setting *ports.AppSetting
	counted int
	from    jsonx.LocalDate
	to      jsonx.LocalDate

	noFaculty bool
	empty     bool
}

func newWorld(t *testing.T) *world {
	d := pgtest.New(t)
	w := &world{t: t, users: map[uuid.UUID]ports.User{}, admins: map[uuid.UUID]bool{}}
	w.m = New(Deps{DB: d, Clock: clock.Default(), Settings: w, Roles: w, Reader: w, Users: w, Sport: w, Schedule: w})
	w.srv = apitest.New(t, w.m)
	for _, isu := range []int{studentISU, adminISU} {
		id := w.srv.Enroll(isu)
		w.users[id] = ports.User{ID: id, ISU: isu}
		w.admins[id] = isu == adminISU
		if _, err := d.Pool().Exec(context.Background(), `INSERT INTO users (id, isu, name) VALUES ($1, $2, 'Synthetic')`, id, isu); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func (w *world) store(mode string) {
	w.setting = &ports.AppSetting{Value: mode, UpdatedAt: clock.Default().Now()}
}

func (w *world) audit() []string {
	w.t.Helper()
	rows, err := w.m.s.DB.Pool().Query(context.Background(), `SELECT action || ' ' || target || ' ' || details FROM admin_audit ORDER BY created_at, details`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// The ports. Settings, roles and users:

func (w *world) Find(_ context.Context, key string) (*ports.AppSetting, error) {
	if key != "recap.2026.mode" {
		return nil, fmt.Errorf("key %s", key)
	}
	return w.setting, nil
}

func (w *world) Store(_ context.Context, key, value string, _ uuid.UUID, at time.Time) error {
	if key != "recap.2026.mode" {
		return fmt.Errorf("key %s", key)
	}
	w.setting = &ports.AppSetting{Value: value, UpdatedAt: at}
	return nil
}

func (w *world) RolesOf(_ context.Context, id uuid.UUID) ([]wire.UserRole, error) {
	if w.admins[id] {
		return []wire.UserRole{wire.UserRoleAdmin}, nil
	}
	return []wire.UserRole{wire.UserRoleModerator}, nil
}

func (w *world) RequireModerator(context.Context, uuid.UUID) error { panic("unused") }

func (w *world) RequireAdmin(_ context.Context, id uuid.UUID) error {
	if !w.admins[id] {
		return apierr.PermissionDeniedf("Admin role required")
	}
	return nil
}

func (w *world) User(_ context.Context, id uuid.UUID) (ports.User, error) { return w.users[id], nil }

func (w *world) UserByISU(context.Context, int) (ports.User, error)       { panic("unused") }
func (w *world) FindByID(context.Context, uuid.UUID) (*ports.User, error) { panic("unused") }
func (w *world) FindByISU(context.Context, int) (*ports.User, error)      { panic("unused") }
func (w *world) ISUOf(context.Context, uuid.UUID) (int, error)            { panic("unused") }
func (w *world) FindISUByID(context.Context, uuid.UUID) (int, bool, error) {
	panic("unused")
}
func (w *world) UsersByISUs(context.Context, []int) ([]ports.User, error) { panic("unused") }

// The figures of the fixture recap2026.json:

func (w *world) AccountNumber(context.Context, uuid.UUID) (int64, error) {
	w.counted++
	return 42, nil
}

func (w *world) FacultyAccounts(context.Context, uuid.UUID) (*int64, error) {
	if w.noFaculty {
		return nil, nil
	}
	n := int64(137)
	return &n, nil
}

func (w *world) Accounts(context.Context) (int64, error) { return 905, nil }

func (w *world) SignUpsOf(_ context.Context, _ uuid.UUID, p stats.Period) ([]ports.SectionSignUps, error) {
	days := p.Days()
	w.from, w.to = days[0], days[len(days)-1]
	if w.empty {
		return nil, nil
	}
	return []ports.SectionSignUps{{SectionName: "Синтетическое плавание", AutoSign: 21, FreeSign: 3},
		{SectionName: "Синтетический теннис", FreeSign: 5}}, nil
}

func (w *world) SignUps(context.Context, stats.Period) (int64, error) { return 1255, nil }

func (w *world) CommonLessons(_ context.Context, viewer ports.User, from, to jsonx.LocalDate) ([]ports.FriendLessons, error) {
	if from != w.from || to != w.to {
		return nil, fmt.Errorf("lessons of %v..%v, sport of %v..%v", from, to, w.from, w.to)
	}
	if w.empty {
		return nil, nil
	}
	s := func(v string) *string { return &v }
	return []ports.FriendLessons{
		{Friend: ports.User{Name: s("Синтетический Друг Первый"), FamilyName: s("Синтетический"), GivenName: s("Друг")}, Lessons: 118},
		{Friend: ports.User{Name: s("Синтетический Друг Второй")}, Lessons: 7},
	}, nil
}

func (w *world) get(isu int) *apitest.Result {
	return w.srv.Do(w.t, "GET", recapPath, nil, apitest.Bearer(isu))
}

func (w *world) expect(r *apitest.Result, file string) {
	w.t.Helper()
	if r.Status != http.StatusOK {
		w.t.Fatalf("%d %s", r.Status, r.Body)
	}
	if err := contract.Equal(contract.Read(w.t, file), r.Body); err != nil {
		w.t.Fatal(err)
	}
}

func TestRecapGolden(t *testing.T) {
	w := newWorld(t)
	w.expect(w.get(studentISU), "http/recap/recap2026Hidden.json")
	w.store("ALL")
	w.expect(w.get(studentISU), "http/recap/recap2026.json")
	if (w.from != jsonx.LocalDate{Year: 2026, Month: 1, Day: 1}) || (w.to != jsonx.LocalDate{Year: 2026, Month: 12, Day: 23}) {
		t.Fatalf("period %v..%v", w.from, w.to)
	}
}

func TestVisibility(t *testing.T) {
	for _, c := range []struct {
		mode           string
		student, admin bool
	}{{"", false, false}, {"OFF", false, false}, {"ADMINS", false, true}, {"ALL", true, true}, {"NONSENSE", false, false}} {
		t.Run("mode "+c.mode, func(t *testing.T) {
			w := newWorld(t)
			if c.mode != "" {
				w.store(c.mode)
			}
			for isu, want := range map[int]bool{studentISU: c.student, adminISU: c.admin} {
				w.counted = 0
				var got wire.Recap
				w.get(isu).Data(t, &got)
				if got.Visible != want || (got.Me != nil) != want || (got.Totals != nil) != want || (w.counted > 0) != want {
					t.Errorf("%d: %+v, counted %d", isu, got, w.counted)
				}
			}
		})
	}
}

// A new account has nothing yet: the lists are empty, never null.
func TestRecapOfNewAccount(t *testing.T) {
	w := newWorld(t)
	w.store("ALL")
	w.noFaculty, w.empty = true, true
	var got wire.Recap
	w.get(studentISU).Data(t, &got)
	want := wire.RecapMe{Number: 42, Sport: []wire.RecapSection{}, Friends: []wire.RecapFriend{}}
	if got.Me == nil || !reflect.DeepEqual(*got.Me, want) {
		t.Fatalf("me %+v", got.Me)
	}
}

func TestSettings(t *testing.T) {
	w := newWorld(t)
	admin := apitest.Bearer(adminISU)
	w.expect(w.srv.Do(t, "GET", adminPath, nil, admin), "http/admin/adminSystem_recapSettings.json")
	put := func(body string) *apitest.Result { return w.srv.Do(t, "PUT", adminPath, body, admin) }
	w.expect(put(`{"mode":"ADMINS"}`), "http/admin/adminSystem_updateRecapSettings.json")
	w.expect(w.srv.Do(t, "GET", adminPath, nil, admin), "http/admin/adminSystem_updateRecapSettings.json")
	if r := put(`{"mode":"ADMINS"}`); r.Status != http.StatusOK {
		t.Fatalf("same mode: %d", r.Status)
	}
	if got, want := w.audit(), []string{"RECAP_MODE_CHANGED recap-2026 mode OFF -> ADMINS"}; !slices.Equal(got, want) {
		t.Fatalf("audit %q", got)
	}
	for _, body := range []string{`{}`, `{"mode":null}`, `{"mode":"all"}`, `{"mode":"EVERYONE"}`, ``} {
		if r := put(body); r.Status != http.StatusBadRequest {
			t.Errorf("%s: %d", body, r.Status)
		}
	}
	if w.setting.Value != "ADMINS" {
		t.Fatalf("a refused request stored %s", w.setting.Value)
	}
}

func TestDenied(t *testing.T) {
	w := newWorld(t)
	w.store("ALL")
	for _, c := range []struct {
		name, method, path string
		with               []apitest.With
		status             int
	}{
		{"anonymous recap", "GET", recapPath, nil, http.StatusUnauthorized},
		{"anonymous settings", "GET", adminPath, nil, http.StatusUnauthorized},
		{"student reads settings", "GET", adminPath, []apitest.With{apitest.Bearer(studentISU)}, http.StatusForbidden},
		{"student changes settings", "PUT", adminPath, []apitest.With{apitest.Bearer(studentISU)}, http.StatusForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			var body any
			if c.method == "PUT" {
				body = `{"mode":"OFF"}`
			}
			if r := w.srv.Do(t, c.method, c.path, body, c.with...); r.Status != c.status {
				t.Fatalf("%d %s", r.Status, r.Body)
			}
		})
	}
	if w.setting.Value != "ALL" || w.counted != 0 || len(w.audit()) != 0 {
		t.Fatalf("a denied request changed or read something: %+v, %d", w.setting, w.counted)
	}
}
