package adminstats

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// audience is the audience tab: the account figures of the users feature with the activity of the people
// statistics (Kotlin AdminAudienceStatsService). The faculties and courses group the accounts active in 30 days by
// asking the users feature about the set the people statistics return; the set itself never leaves.
func (s *service) audience(ctx context.Context, adminID uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminAudienceStats, error) {
	var out wire.AdminAudienceStats
	err := s.readTx(ctx, func(ctx context.Context) error {
		period, err := s.adminPeriod(ctx, adminID, from, to)
		if err != nil {
			return err
		}
		growth, err := s.deps.Users.Growth(ctx, period)
		if err != nil {
			return err
		}
		activity, err := s.deps.People.People(ctx, period)
		if err != nil {
			return err
		}
		groups, err := s.deps.Users.Groups(ctx, activity.ActiveIn30Days)
		if err != nil {
			return err
		}
		created, err := period.ZeroFilled(growth.Created)
		if err != nil {
			return err
		}
		a := activity.Active
		out = wire.AdminAudienceStats{
			From: period.From(), To: period.To(), UsersBefore: growth.Before,
			Days:             make([]wire.AdminAudienceDay, len(created)),
			ActivePeople:     wire.AdminActivePeople{Active1d: a.Active1d, Active7d: a.Active7d, Active30d: a.Active30d},
			PeopleHistory:    make([]wire.AdminPeopleDay, len(activity.History)),
			Retention:        make([]wire.AdminRetentionCohort, len(activity.Retention)),
			RetentionClassic: make([]wire.AdminClassicCohort, len(activity.ClassicRetention)),
			Faculties:        make([]wire.AdminFacultyCount, len(groups.Faculties)),
			Courses:          make([]wire.AdminCourseCount, len(groups.Courses)),
		}
		for i, c := range created {
			out.Days[i] = wire.AdminAudienceDay{Date: c.Day, NewUsers: c.Count}
		}
		for i, h := range activity.History {
			out.PeopleHistory[i] = wire.AdminPeopleDay{
				Day: h.Day, Active1d: h.Active.Active1d, Active7d: h.Active.Active7d, Active30d: h.Active.Active30d,
			}
		}
		for i, c := range activity.Retention {
			out.Retention[i] = wire.AdminRetentionCohort{WeekStart: c.WeekStart, Size: c.Size, Retained: nonNil(c.Retained)}
		}
		for i, c := range activity.ClassicRetention {
			out.RetentionClassic[i] = wire.AdminClassicCohort{WeekStart: c.WeekStart, Size: c.Size, Active: nonNil(c.Active)}
		}
		for i, f := range groups.Faculties {
			out.Faculties[i] = wire.AdminFacultyCount{FacultyShortName: f.ShortName, FacultyName: f.Name, Users: f.Accounts, Active30d: f.Selected}
		}
		for i, c := range groups.Courses {
			out.Courses[i] = wire.AdminCourseCount{Course: c.Course, Users: c.Accounts, Active30d: c.Selected}
		}
		return nil
	})
	return out, err
}

// nonNil is list, or an empty list for nil: a Kotlin list is never null on the wire.
func nonNil[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}
