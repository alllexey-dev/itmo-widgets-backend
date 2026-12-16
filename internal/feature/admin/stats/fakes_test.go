package adminstats

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// reads records which figures a request read, so a test can say that a refused request read none. The role checks
// are not figures and are not recorded.
type reads struct {
	mu    sync.Mutex
	names []string
}

func (r *reads) add(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.names = append(r.names, name)
}

func (r *reads) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.names...)
}

func (r *reads) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.names = nil
}

// fakeRoles knows the admins and the moderators by id.
type fakeRoles struct {
	ports.Roles
	admins     map[uuid.UUID]bool
	moderators map[uuid.UUID]bool
	// checks counts the role checks.
	checks int
}

func (f *fakeRoles) RequireAdmin(_ context.Context, id uuid.UUID) error {
	f.checks++
	if !f.admins[id] {
		return apierr.PermissionDeniedf("Admin role required")
	}
	return nil
}

func (f *fakeRoles) RequireModerator(_ context.Context, id uuid.UUID) error {
	if !f.admins[id] && !f.moderators[id] {
		return apierr.PermissionDeniedf("Moderator role required")
	}
	return nil
}

// figures is one fake of every statistics port; each answers the value of its field and records the read.
type figures struct {
	reads *reads

	userStats     ports.UserStats
	accounts      int64
	createdSince  int64
	growth        ports.UserGrowth
	groups        ports.AccountGroups
	accountsAmong func(map[uuid.UUID]struct{}) map[uuid.UUID]struct{}
	people        ports.PeopleStats
	social        ports.SocialStats
	friendships   int64
	connections   ports.ConnectionStats
	pairing       []ports.PairingFunnel
	webSessions   int64
	push          ports.PushStats
	platforms     []ports.LabelCount
	lastLogin     func(since time.Time) int64
	lastLoginDays []ports.LabelCount
	myItmo        ports.MyItmoStats
	linkVotes     []stats.DayCount
	linkStatuses  []ports.LabelCount
	createdLinks  []ports.LabelCount
	moderation    ports.ModerationStats
	openCases     int64
	reviews       ports.ReviewStats
	sport         ports.SportStats
	activeAuto    int64
	activeFree    int64
	firstDay      *jsonx.LocalDate
	http          metrics.HTTPStats
	teachers      map[int]string
	sources       []stats.UsageSource
	summaries     []ports.UserSummaryRow

	// fillDays makes the daily series that are unset one zero row per day of the asked period, as the real
	// providers answer.
	fillDays bool

	// asked are the arguments the figures were asked with.
	periods    []stats.Period
	selected   map[uuid.UUID]struct{}
	since      []time.Time
	zones      []string
	teacherISU []int
}

func (f *figures) read(name string) {
	if f.reads != nil {
		f.reads.add(name)
	}
}

func (f *figures) period(name string, p stats.Period) {
	f.read(name)
	f.periods = append(f.periods, p)
}

// deps are the Deps over these fakes, without a database.
func (f *figures) deps(roles ports.Roles, c interface{ Now() time.Time }) Deps {
	return Deps{
		Clock:        c,
		Usage:        func() []stats.UsageSource { return f.sources },
		Roles:        roles,
		Users:        fakeUsers{f},
		UserAdmin:    fakeUserAdmin{f: f},
		People:       fakePeople{f},
		Social:       fakeSocial{f: f},
		Connections:  fakeConnections{f: f},
		Push:         fakePush{f: f},
		Credentials:  fakeCredentials{f: f},
		Links:        fakeLinks{f},
		Moderation:   fakeModeration{f: f},
		Reviews:      fakeReviews{f: f},
		Sport:        fakeSport{f: f},
		TeacherNames: fakeTeachers{f},
		Counters:     fakeCounters{f},
		HTTP:         fakeHTTP{f},
	}
}

type fakeUsers struct{ f *figures }

func (u fakeUsers) Stats(context.Context) (ports.UserStats, error) {
	u.f.read("users.stats")
	return u.f.userStats, nil
}

func (u fakeUsers) Accounts(context.Context) (int64, error) {
	u.f.read("users.accounts")
	return u.f.accounts, nil
}

func (u fakeUsers) CreatedSince(_ context.Context, since time.Time) (int64, error) {
	u.f.read("users.createdSince")
	u.f.since = append(u.f.since, since)
	return u.f.createdSince, nil
}

func (u fakeUsers) Growth(_ context.Context, p stats.Period) (ports.UserGrowth, error) {
	u.f.period("users.growth", p)
	return u.f.growth, nil
}

func (u fakeUsers) Groups(_ context.Context, selected map[uuid.UUID]struct{}) (ports.AccountGroups, error) {
	u.f.read("users.groups")
	u.f.selected = selected
	return u.f.groups, nil
}

func (u fakeUsers) AccountsAmong(_ context.Context, ids map[uuid.UUID]struct{}) (map[uuid.UUID]struct{}, error) {
	u.f.read("users.accountsAmong")
	if u.f.accountsAmong != nil {
		return u.f.accountsAmong(ids), nil
	}
	return ids, nil
}

// fakeUserAdmin knows the users of the figures by id and ISU.
type fakeUserAdmin struct {
	ports.UserAdmin
	f *figures
}

func (u fakeUserAdmin) SummaryRows(_ context.Context, ids []uuid.UUID) ([]ports.UserSummaryRow, error) {
	var out []ports.UserSummaryRow
	for _, row := range u.f.summaries {
		for _, id := range ids {
			if row.ID == id {
				out = append(out, row)
			}
		}
	}
	return out, nil
}

func (u fakeUserAdmin) SummaryRowsByISU(_ context.Context, isus []int) ([]ports.UserSummaryRow, error) {
	var out []ports.UserSummaryRow
	for _, row := range u.f.summaries {
		for _, isu := range isus {
			if row.ISU == isu {
				out = append(out, row)
			}
		}
	}
	return out, nil
}

func (u fakeUserAdmin) IDByISU(_ context.Context, isu int) (uuid.UUID, bool, error) {
	for _, row := range u.f.summaries {
		if row.ISU == isu {
			return row.ID, true, nil
		}
	}
	return uuid.Nil, false, nil
}

type fakePeople struct{ f *figures }

func (p fakePeople) People(_ context.Context, period stats.Period) (ports.PeopleStats, error) {
	p.f.period("people", period)
	return p.f.people, nil
}

type fakeSocial struct {
	ports.SocialAdmin
	f *figures
}

func (s fakeSocial) Stats(_ context.Context, p stats.Period) (ports.SocialStats, error) {
	s.f.period("social.stats", p)
	return s.f.social, nil
}

func (s fakeSocial) CountByStatus(_ context.Context, status ports.FriendshipStatus) (int64, error) {
	s.f.read("social.countByStatus " + string(status))
	return s.f.friendships, nil
}

type fakeConnections struct {
	ports.ConnectionsAdmin
	f *figures
}

func (c fakeConnections) Stats(_ context.Context, p stats.Period) (ports.ConnectionStats, error) {
	c.f.period("connections.stats", p)
	return c.f.connections, nil
}

func (c fakeConnections) Pairing(_ context.Context, p stats.Period) ([]ports.PairingFunnel, error) {
	c.f.period("connections.pairing", p)
	return c.f.pairing, nil
}

func (c fakeConnections) CountCreatedSince(_ context.Context, client wire.ClientType, since time.Time) (int64, error) {
	c.f.read("connections.countCreatedSince " + string(client))
	c.f.since = append(c.f.since, since)
	return c.f.webSessions, nil
}

type fakePush struct {
	ports.PushAdmin
	f *figures
}

func (p fakePush) Stats(_ context.Context, period stats.Period) (ports.PushStats, error) {
	p.f.period("push.stats", period)
	return p.f.push, nil
}

func (p fakePush) CountByLastLoginSince(_ context.Context, since time.Time) (int64, error) {
	p.f.read("push.countByLastLoginSince")
	p.f.since = append(p.f.since, since)
	if p.f.lastLogin == nil {
		return 0, nil
	}
	return p.f.lastLogin(since), nil
}

func (p fakePush) CountByPlatform(context.Context) ([]ports.LabelCount, error) {
	p.f.read("push.countByPlatform")
	return p.f.platforms, nil
}

func (p fakePush) CountLastLoginPerDay(_ context.Context, from time.Time, zone string) ([]ports.LabelCount, error) {
	p.f.read("push.countLastLoginPerDay")
	p.f.since = append(p.f.since, from)
	p.f.zones = append(p.f.zones, zone)
	return p.f.lastLoginDays, nil
}

type fakeCredentials struct {
	ports.CredentialsAdmin
	f *figures
}

func (c fakeCredentials) MyItmoStats(_ context.Context, p stats.Period) (ports.MyItmoStats, error) {
	c.f.period("credentials.myItmoStats", p)
	return c.f.myItmo, nil
}

type fakeLinks struct{ f *figures }

func (l fakeLinks) VotesPerDay(_ context.Context, p stats.Period) ([]stats.DayCount, error) {
	l.f.period("links.votesPerDay", p)
	if l.f.linkVotes == nil && l.f.fillDays {
		return p.ZeroFilled(nil)
	}
	return l.f.linkVotes, nil
}

func (l fakeLinks) CountByOwner(context.Context, uuid.UUID) (int64, error) {
	panic("not a statistics read")
}

func (l fakeLinks) CountByOwnerStatus(context.Context) ([]ports.LabelCount, error) {
	l.f.read("links.countByOwnerStatus")
	return l.f.linkStatuses, nil
}

func (l fakeLinks) CountCreatedPerDay(_ context.Context, from time.Time, zone string) ([]ports.LabelCount, error) {
	l.f.read("links.countCreatedPerDay")
	l.f.since = append(l.f.since, from)
	l.f.zones = append(l.f.zones, zone)
	return l.f.createdLinks, nil
}

type fakeModeration struct {
	ports.ModerationReads
	f *figures
}

func (m fakeModeration) Stats(_ context.Context, p stats.Period) (ports.ModerationStats, error) {
	m.f.period("moderation.stats", p)
	out := m.f.moderation
	if out.Days == nil && m.f.fillDays {
		for _, d := range p.Days() {
			out.Days = append(out.Days, ports.ModerationStatsDay{Day: d})
		}
	}
	return out, nil
}

func (m fakeModeration) CountCasesByStatus(_ context.Context, status wire.ModerationCaseStatus) (int64, error) {
	m.f.read("moderation.countCasesByStatus " + string(status))
	return m.f.openCases, nil
}

type fakeReviews struct {
	ports.ReviewsAdmin
	f *figures
}

func (r fakeReviews) Stats(_ context.Context, p stats.Period) (ports.ReviewStats, error) {
	r.f.period("reviews.stats", p)
	out := r.f.reviews
	if out.Days == nil && r.f.fillDays {
		for _, d := range p.Days() {
			out.Days = append(out.Days, ports.ReviewStatsDay{Day: d})
		}
	}
	return out, nil
}

type fakeSport struct {
	ports.SportQueueAdmin
	f *figures
}

func (s fakeSport) Stats(_ context.Context, p stats.Period) (ports.SportStats, error) {
	s.f.period("sport.stats", p)
	out := s.f.sport
	if out.Days == nil && s.f.fillDays {
		for _, d := range p.Days() {
			out.Days = append(out.Days, ports.SportStatsDay{Day: d})
		}
	}
	return out, nil
}

func (s fakeSport) CountActiveAuto(context.Context) (int64, error) {
	s.f.read("sport.countActiveAuto")
	return s.f.activeAuto, nil
}

func (s fakeSport) CountActiveFree(context.Context) (int64, error) {
	s.f.read("sport.countActiveFree")
	return s.f.activeFree, nil
}

type fakeTeachers struct{ f *figures }

func (t fakeTeachers) Of(_ context.Context, isus []int) (map[int]string, error) {
	t.f.read("teachers.of")
	t.f.teacherISU = append(t.f.teacherISU, isus...)
	out := map[int]string{}
	for _, isu := range isus {
		if name, ok := t.f.teachers[isu]; ok {
			out[isu] = name
		}
	}
	return out, nil
}

type fakeCounters struct{ f *figures }

func (c fakeCounters) FirstDay(context.Context) (*jsonx.LocalDate, error) {
	c.f.read("counters.firstDay")
	return c.f.firstDay, nil
}

type fakeHTTP struct{ f *figures }

func (h fakeHTTP) Stats(_ context.Context, p stats.Period) (metrics.HTTPStats, error) {
	h.f.period("http.stats", p)
	return h.f.http, nil
}

// source is a usage source answering a fixed usage.
type source struct {
	feature string
	used    stats.FeatureUsage
	own     bool
	asked   *[]stats.Period
}

func (s source) Feature() string { return s.feature }
func (s source) OwnAction() bool { return s.own }
func (s source) Usage(_ context.Context, p stats.Period) (stats.FeatureUsage, error) {
	if s.asked != nil {
		*s.asked = append(*s.asked, p)
	}
	return s.used, nil
}

func ids(list ...uuid.UUID) map[uuid.UUID]struct{} {
	out := make(map[uuid.UUID]struct{}, len(list))
	for _, id := range list {
		out[id] = struct{}{}
	}
	return out
}

func day(text string) jsonx.LocalDate {
	d, err := jsonx.ParseLocalDate(text)
	if err != nil {
		panic(err)
	}
	return d
}

func ptr[T any](v T) *T { return &v }

func mustTime(text string) jsonx.LocalTime {
	t, err := jsonx.ParseLocalTime(text)
	if err != nil {
		panic(err)
	}
	return t
}
