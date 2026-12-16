package ops

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The system page (Kotlin AdminSystemService and AdminSheetRulesService): the sport catalog refresh health and the
// sport automation settings, the per-platform version metadata, the app builds of active devices, the clients of
// signed-in users, the sheet rules and the service credentials. Admin only.

const (
	week        = 7 * 24 * time.Hour
	month       = 30 * 24 * time.Hour
	day         = 24 * time.Hour
	historyDays = 90
	noteLength  = 500
)

var versionPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,3}(-[0-9A-Za-z.]{1,20})?$`)

// validCredential: printable ASCII without cookie and header separators, 20 to 8192 characters.
func validCredential(value string) bool {
	if len(value) < 20 || len(value) > 8192 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c < 0x21 || c > 0x7E || c == ';' || c == ',' || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

// sportStatus is the last 50 catalog refreshes, the seven-day totals and the live queue sizes.
func (s *service) sportStatus(ctx context.Context, adminID uuid.UUID) (wire.AdminSportStatus, error) {
	var out wire.AdminSportStatus
	err := s.readOnly(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		since := s.Clock.Now().Add(-week)
		outcomes, err := s.SportCatalog.CountOutcomesSince(ctx, since)
		if err != nil {
			return err
		}
		errorRows, err := s.SportCatalog.CountErrorsSince(ctx, since)
		if err != nil {
			return err
		}
		latest, err := s.SportCatalog.Latest(ctx)
		if err != nil {
			return err
		}
		lastSuccess, err := s.SportCatalog.LastAt(ctx, wire.SportUpdateOutcomeSuccess)
		if err != nil {
			return err
		}
		auto, err := s.SportQueue.CountActiveAuto(ctx)
		if err != nil {
			return err
		}
		free, err := s.SportQueue.CountActiveFree(ctx)
		if err != nil {
			return err
		}
		var runs, duration int64
		byOutcome := map[wire.SportUpdateOutcome]int64{}
		for _, o := range outcomes {
			runs += o.Count
			duration += o.TotalDurationMillis
			if _, seen := byOutcome[o.Outcome]; !seen {
				byOutcome[o.Outcome] = o.Count
			}
		}
		out = wire.AdminSportStatus{
			Runs:                  make([]wire.AdminSportRun, len(latest)),
			Outcomes7d:            map[wire.SportUpdateOutcome]int64{},
			Errors7d:              map[wire.SportUpdateErrorCategory]int64{},
			LastSuccessAt:         jsonx.InstantPtr(lastSuccess),
			ActiveAutoSignEntries: auto,
			ActiveFreeSignEntries: free,
		}
		for i, l := range latest {
			out.Runs[i] = wire.AdminSportRun{
				ID: l.ID, Timestamp: jsonx.NewInstant(l.UpdateTimestamp), Outcome: l.Outcome, DurationMillis: l.DurationMillis,
				ReceivedLessons: l.ReceivedLessons, NewLessonsAdded: l.NewLessonsAdded, UpdatedLessons: l.UpdatedLessons,
				SkippedLessons: l.SkippedLessons, ErrorCategory: l.ErrorCategory,
			}
		}
		for _, o := range wire.SportUpdateOutcome("").EnumValues() {
			out.Outcomes7d[wire.SportUpdateOutcome(o)] = byOutcome[wire.SportUpdateOutcome(o)]
		}
		for _, c := range wire.SportUpdateErrorCategory("").EnumValues() {
			out.Errors7d[wire.SportUpdateErrorCategory(c)] = 0
		}
		for _, e := range errorRows {
			out.Errors7d[e.Category] = e.Count
		}
		if runs != 0 {
			out.AverageDurationMillis7d = ptr(duration / runs)
		}
		return nil
	})
	return out, err
}

// sportSettings is the auto-sign limit for everybody, and whether and when an admin stored it.
func (s *service) sportSettings(ctx context.Context, adminID uuid.UUID) (wire.AdminSportSettings, error) {
	if err := s.requireAdmin(ctx, adminID); err != nil {
		return wire.AdminSportSettings{}, err
	}
	limit, err := s.SportQueue.AutoSignLimit(ctx)
	if err != nil {
		return wire.AdminSportSettings{}, err
	}
	return wire.AdminSportSettings{AutoSignLimit: limit.Limit, Overridden: limit.Overridden, UpdatedAt: jsonx.InstantPtr(limit.UpdatedAt)}, nil
}

// updateSportSettings applies to every user at once; an unchanged limit writes nothing, a changed one is audited
// with both values.
func (s *service) updateSportSettings(ctx context.Context, adminID uuid.UUID,
	request wire.AdminSportSettingsRequest) (wire.AdminSportSettings, error) {
	var out wire.AdminSportSettings
	err := s.DB.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		before, err := s.SportQueue.AutoSignLimit(ctx)
		if err != nil {
			return err
		}
		if before.Limit != request.AutoSignLimit {
			if err := s.SportQueue.StoreAutoSignLimit(ctx, request.AutoSignLimit, adminID, s.Clock.Now()); err != nil {
				return err
			}
			details := fmt.Sprintf("autoSignLimit %d -> %d", before.Limit, request.AutoSignLimit)
			if err := s.record(ctx, adminID, audit.SportSettingsChanged, "sport-settings", &details); err != nil {
				return err
			}
		}
		out, err = s.sportSettings(ctx, adminID)
		return err
	})
	return out, err
}

// appVersion is the version metadata of platform, served by `/api/app/version-info`.
func (s *service) appVersion(ctx context.Context, adminID uuid.UUID, platform client.AppPlatform) (wire.AdminAppVersion, error) {
	if err := s.requireAdmin(ctx, adminID); err != nil {
		return wire.AdminAppVersion{}, err
	}
	return s.AppVersions.View(ctx, platform)
}

// updateAppVersion stores all three values of platform; the audit lists only the ones that changed, and an unchanged
// request writes nothing. iOS details start with `IOS: `, Android ones keep their pre-iOS form.
func (s *service) updateAppVersion(ctx context.Context, adminID uuid.UUID, platform client.AppPlatform,
	request wire.AdminAppVersionRequest) (wire.AdminAppVersion, error) {
	var out wire.AdminAppVersion
	err := s.DB.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		next, err := validatedVersion(request)
		if err != nil {
			return err
		}
		before, err := s.AppVersions.Current(ctx, platform)
		if err != nil {
			return err
		}
		var changes []string
		if before.Latest != next.Latest {
			changes = append(changes, fmt.Sprintf("latest %s -> %s", before.Latest, next.Latest))
		}
		if before.Minimum != next.Minimum {
			changes = append(changes, fmt.Sprintf("minimum %s -> %s", before.Minimum, next.Minimum))
		}
		if before.Note != next.Note {
			changes = append(changes, "note changed")
		}
		if len(changes) > 0 {
			if err := s.AppVersions.Store(ctx, platform, next, adminID, s.Clock.Now()); err != nil {
				return err
			}
			prefix := ""
			if platform != client.AppPlatformAndroid {
				prefix = string(platform) + ": "
			}
			details := prefix + strings.Join(changes, "; ")
			if err := s.record(ctx, adminID, audit.AppVersionChanged, "app-version", &details); err != nil {
				return err
			}
		}
		out, err = s.AppVersions.View(ctx, platform)
		return err
	})
	return out, err
}

func validatedVersion(request wire.AdminAppVersionRequest) (ports.AppVersion, error) {
	latest := strings.TrimSpace(request.Latest)
	minimum := strings.TrimSpace(request.Minimum)
	note := strings.TrimSpace(request.Note)
	if !versionPattern.MatchString(latest) || !versionPattern.MatchString(minimum) || utf16Length(note) > noteLength ||
		compareVersions(minimum, latest) > 0 {
		return ports.AppVersion{}, apierr.InvalidRequestDataf("Invalid app version")
	}
	return ports.AppVersion{Latest: latest, Minimum: minimum, Note: note}, nil
}

// compareVersions compares dotted numeric versions by number; the leading number run decides for suffixed ones like
// `2.2-beta`. A part that is no 32-bit number counts as 0.
func compareVersions(first, second string) int {
	parts := func(version string) []int {
		head, _, _ := strings.Cut(version, "-")
		fields := strings.Split(head, ".")
		out := make([]int, len(fields))
		for i, f := range fields {
			if n, err := strconv.ParseInt(f, 10, 32); err == nil {
				out[i] = int(n)
			}
		}
		return out
	}
	a, b := parts(first), parts(second)
	at := func(list []int, i int) int {
		if i < len(list) {
			return list[i]
		}
		return 0
	}
	for i := range max(len(a), len(b)) {
		if diff := cmp.Compare(at(a, i), at(b, i)); diff != 0 {
			return diff
		}
	}
	return 0
}

// clientVersions is the active devices by the app build they last reported, over the last 7 and 30 days.
func (s *service) clientVersions(ctx context.Context, adminID uuid.UUID) (wire.AdminClientVersions, error) {
	var out wire.AdminClientVersions
	err := s.readOnly(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		now := s.Clock.Now()
		last7d, err := s.clientVersionWindow(ctx, now.Add(-week))
		if err != nil {
			return err
		}
		last30d, err := s.clientVersionWindow(ctx, now.Add(-month))
		if err != nil {
			return err
		}
		out = wire.AdminClientVersions{Last7d: last7d, Last30d: last30d}
		return nil
	})
	return out, err
}

func (s *service) clientVersionWindow(ctx context.Context, since time.Time) (wire.AdminClientVersionWindow, error) {
	rows, err := s.Push.CountActiveByClientBuild(ctx, since)
	if err != nil {
		return wire.AdminClientVersionWindow{}, err
	}
	builds := []wire.AdminClientBuild{}
	var reported, unknown int64
	for _, r := range rows {
		if r.Platform == nil || r.Version == nil {
			unknown += r.Devices
			continue
		}
		if r.Distribution == nil || r.Build == nil {
			return wire.AdminClientVersionWindow{}, fmt.Errorf("admin: a reported build without distribution or build")
		}
		platform := client.AppPlatform(*r.Platform)
		if !slices.Contains(platform.EnumValues(), *r.Platform) {
			return wire.AdminClientVersionWindow{}, fmt.Errorf("admin: unknown app platform %q", *r.Platform)
		}
		builds = append(builds, wire.AdminClientBuild{Platform: platform, Distribution: *r.Distribution, Version: *r.Version,
			Build: *r.Build, Devices: r.Devices})
		reported += r.Devices
	}
	platforms := client.AppPlatform("").EnumValues()
	slices.SortStableFunc(builds, func(a, b wire.AdminClientBuild) int {
		return cmp.Or(cmp.Compare(b.Devices, a.Devices), cmp.Compare(b.Build, a.Build),
			cmp.Compare(slices.Index(platforms, string(a.Platform)), slices.Index(platforms, string(b.Platform))),
			strings.Compare(a.Distribution, b.Distribution), strings.Compare(a.Version, b.Version))
	})
	return wire.AdminClientVersionWindow{ActiveDevices: reported + unknown, UnknownDevices: unknown, Builds: builds}, nil
}

// clients is the clients of signed-in users per kind over the last 1, 7 and 30 days, and the nightly totals of the
// last 90 days.
func (s *service) clients(ctx context.Context, adminID uuid.UUID) (wire.AdminClients, error) {
	var out wire.AdminClients
	err := s.readOnly(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		now := s.Clock.Now()
		weekAgo, monthAgo := now.Add(-week), now.Add(-month)
		groupRows, err := s.Clients.CountActiveByBuildGroup(ctx, weekAgo, monthAgo)
		if err != nil {
			return err
		}
		platformRows, err := s.Clients.CountActiveByPlatform(ctx, monthAgo)
		if err != nil {
			return err
		}
		kindRows, err := s.Clients.CountActiveByKind(ctx, now.Add(-day), weekAgo, monthAgo)
		if err != nil {
			return err
		}
		history, err := s.Clients.Daily(ctx, jsonx.DateOf(now.UTC()).AddDays(-historyDays))
		if err != nil {
			return err
		}
		kinds := client.ClientKind("").EnumValues()
		kindOf := func(name string) (client.ClientKind, error) {
			if !slices.Contains(kinds, name) {
				return "", fmt.Errorf("admin: unknown client kind %q", name)
			}
			return client.ClientKind(name), nil
		}
		groups := map[client.ClientKind][]wire.AdminClientBuildGroup{}
		for _, g := range groupRows {
			kind, err := kindOf(g.Kind)
			if err != nil {
				return err
			}
			groups[kind] = append(groups[kind], wire.AdminClientBuildGroup{Custom: g.Custom, Version: g.Version,
				Channel: g.Channel, Source: g.Source, Active7d: g.Active7d, Active30d: g.Active30d})
		}
		platforms := map[client.ClientKind][]wire.AdminClientCount{}
		for _, p := range platformRows {
			kind, err := kindOf(p.Kind)
			if err != nil {
				return err
			}
			platforms[kind] = append(platforms[kind], wire.AdminClientCount{Name: p.Name, Active30d: p.Active30d})
		}
		out = wire.AdminClients{Kinds: make([]wire.AdminClientKind, 0, len(kindRows)), History: make([]wire.AdminClientDay, 0, len(history))}
		for _, k := range kindRows {
			kind, err := kindOf(k.Kind)
			if err != nil {
				return err
			}
			builds := orEmpty(groups[kind])
			slices.SortStableFunc(builds, func(a, b wire.AdminClientBuildGroup) int {
				return cmp.Or(compareBool(a.Custom, b.Custom), cmp.Compare(b.Active30d, a.Active30d),
					strings.Compare(a.Version, b.Version))
			})
			counts := orEmpty(platforms[kind])
			slices.SortStableFunc(counts, func(a, b wire.AdminClientCount) int { return cmp.Compare(b.Active30d, a.Active30d) })
			out.Kinds = append(out.Kinds, wire.AdminClientKind{Kind: kind, Active1d: k.Active1d, Active7d: k.Active7d,
				Active30d: k.Active30d, Builds: builds, Platforms: counts})
		}
		slices.SortStableFunc(out.Kinds, func(a, b wire.AdminClientKind) int {
			return cmp.Compare(slices.Index(kinds, string(a.Kind)), slices.Index(kinds, string(b.Kind)))
		})
		for _, h := range history {
			kind, err := kindOf(h.Kind)
			if err != nil {
				return err
			}
			out.History = append(out.History, wire.AdminClientDay{Day: h.Day, Kind: kind, Custom: h.Custom, Version: h.Version,
				Active1d: h.Active1d, Active7d: h.Active7d, Active30d: h.Active30d})
		}
		return nil
	})
	return out, err
}

// compareBool orders false before true.
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	}
	return 1
}

// sheetRules is the sheet rules now: no sheet id, URL or rule.
func (s *service) sheetRules(ctx context.Context, adminID uuid.UUID) (wire.AdminSheetRules, error) {
	var out wire.AdminSheetRules
	err := s.readOnly(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		st, err := s.SheetRules.Stats(ctx)
		if err != nil {
			return err
		}
		errs := make([]wire.AdminSheetRuleError, len(st.Errors))
		for i, e := range st.Errors {
			errs[i] = wire.AdminSheetRuleError{Error: e.Error, Sheets: e.Sheets}
		}
		statuses := st.Statuses
		if statuses == nil {
			statuses = map[wire.SheetRuleStatus]int64{}
		}
		out = wire.AdminSheetRules{
			Enabled: st.Enabled, Running: st.RunningSince != nil, RunningSince: jsonx.InstantPtr(st.RunningSince),
			Statuses: statuses, Attempts: st.Attempts, LastAnalyzedAt: jsonx.InstantPtr(st.LastAnalyzedAt), Errors: errs,
			BudgetDay: st.BudgetDay, BudgetUsed: st.BudgetUsed, DailyBudget: st.DailyBudget,
		}
		return nil
	})
	return out, err
}

// credentials is everything an admin sees about the service credentials; the values never leave Backend.
func (s *service) credentials(ctx context.Context, adminID uuid.UUID) ([]wire.AdminServiceCredential, error) {
	if err := s.requireAdmin(ctx, adminID); err != nil {
		return nil, err
	}
	states, err := s.Credentials.States(ctx)
	if err != nil {
		return nil, err
	}
	var by []uuid.UUID
	for _, st := range states {
		if st.UpdatedBy != nil {
			by = append(by, *st.UpdatedBy)
		}
	}
	admins, err := s.summariesOf(ctx, by)
	if err != nil {
		return nil, err
	}
	now := s.Clock.Now()
	out := make([]wire.AdminServiceCredential, len(states))
	for i, st := range states {
		var isu *int
		var name *string
		if st.UpdatedBy != nil {
			if admin, ok := admins[*st.UpdatedBy]; ok {
				isu, name = ptr(admin.ISU), ptr(admin.Name)
			}
		}
		soon := st.ExpiresSoonWithin > 0 && st.ExpiresAt != nil && st.ExpiresAt.Before(now.Add(st.ExpiresSoonWithin))
		out[i] = wire.AdminServiceCredential{
			Key: st.Credential, Kind: st.Kind, Replaceable: st.Replaceable, Present: st.Present, Status: st.Status,
			ExpiresAt: jsonx.InstantPtr(st.ExpiresAt), ExpiresSoon: soon, LastUsedAt: jsonx.InstantPtr(st.LastUsedAt),
			LastRenewedAt: jsonx.InstantPtr(st.LastRenewedAt), LastErrorAt: jsonx.InstantPtr(st.LastErrorAt),
			LastError: st.LastError, UpdatedAt: jsonx.NewInstant(st.UpdatedAt), UpdatedSource: st.UpdatedSource,
			UpdatedByISU: isu, UpdatedByName: name,
		}
	}
	return out, nil
}

// replaceCredential stores an admin's value; not in a transaction of its own here: the credentials store commits the
// value with its audit row, then tells its listeners. No message ever carries the value.
func (s *service) replaceCredential(ctx context.Context, adminID uuid.UUID, key wire.ServiceCredential,
	value string) ([]wire.AdminServiceCredential, error) {
	if err := s.requireAdmin(ctx, adminID); err != nil {
		return nil, err
	}
	state, err := s.Credentials.State(ctx, key)
	if err != nil {
		return nil, err
	}
	if !state.Replaceable {
		return nil, apierr.InvalidRequestDataf("Credential is not replaceable")
	}
	value = strings.TrimSpace(value)
	if !validCredential(value) {
		return nil, apierr.InvalidRequestDataf("Invalid credential value")
	}
	if err := s.Credentials.Replace(ctx, key, value, adminID); err != nil {
		return nil, err
	}
	return s.credentials(ctx, adminID)
}
