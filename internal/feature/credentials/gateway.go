package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// myItmoMetric counts every gateway result per day (docs/contracts/server-statistics.md): dim1 is the operation,
// dim2 OK or the failure kind. A call that returns an error instead of a result is not counted.
var myItmoMetric = metrics.MustDailyMetric("myitmo")

const (
	opSportTimeSlots  = "sportTimeSlots"
	opSportFilters    = "sportFilters"
	opSportSemester   = "sportSemester"
	opSportSchedule   = "sportSchedule"
	opSportSignLimits = "sportSignLimits"
	opPersonality     = "personality"
	outcomeOK         = "OK"
)

// personalityTimeout: directory lookups serve a user's request; the deadline covers a token refresh too.
const personalityTimeout = 3 * time.Second

// Gateway is the ports.MyItmo of the technical account (Kotlin MyItmoApiGateway).
type Gateway struct {
	tokens *tokenManager
	api    *myItmoAPI
	calls  *metrics.DailyCounter
}

var _ ports.MyItmo = (*Gateway)(nil)

func newGateway(tokens *tokenManager, api *myItmoAPI, counters *metrics.DailyCounters) *Gateway {
	return &Gateway{tokens: tokens, api: api, calls: counters.Counter(myItmoMetric)}
}

func failureOf(reason ports.MyItmoFailureReason, kind wire.MyItmoFailureKind, temporary bool, cause error) *ports.MyItmoFailure {
	return &ports.MyItmoFailure{Reason: reason, Kind: kind, Temporary: temporary, Cause: cause}
}

func httpStatusFailure(status int) *ports.MyItmoFailure {
	kind := wire.MyItmoFailureKindHttp
	if status == 401 || status == 403 {
		kind = wire.MyItmoFailureKindAuth
	}
	f := failureOf(ports.MyItmoFailureHTTPStatus, kind, status >= 500 || status == 429, nil)
	f.Status = status
	return f
}

func invalidEnvelope() *ports.MyItmoFailure {
	return failureOf(ports.MyItmoFailureInvalidEnvelope, wire.MyItmoFailureKindHttp, false, nil)
}

func malformedBody(cause error) *ports.MyItmoFailure {
	return failureOf(ports.MyItmoFailureMalformedBody, wire.MyItmoFailureKindMapping, true, cause)
}

func transportFailed(cause error) *ports.MyItmoFailure {
	return failureOf(ports.MyItmoFailureTransport, wire.MyItmoFailureKindNetwork, true, cause)
}

// failureFor maps a library failure to a result (MyItmoApiGateway.failure); nil for an error My ITMO cannot be blamed
// for.
func failureFor(err error) *ports.MyItmoFailure {
	var e *itmoError
	if !errors.As(err, &e) {
		return nil
	}
	switch e.kind {
	case kindNetwork:
		return transportFailed(err)
	case kindHTTP, kindAuth:
		return httpStatusFailure(e.status)
	case kindAPI:
		// The envelope is read before the status: a non-2xx answer stays a status.
		if e.status >= 200 && e.status <= 299 {
			return invalidEnvelope()
		}
		return httpStatusFailure(e.status)
	case kindEmpty:
		return invalidEnvelope()
	default:
		return malformedBody(err)
	}
}

type fetchFunc func(ctx context.Context, access string) (json.RawMessage, error)

// call runs one counted gateway operation: the token first (a rejected refresh is the credential's failure), then
// fetch with it, then read the payload. deadline 0 is none.
func call[T any](ctx context.Context, g *Gateway, operation string, deadline time.Duration, fetch fetchFunc, read func(json.RawMessage) (T, error)) (ports.MyItmoResult[T], error) {
	callCtx := ctx
	if deadline > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, deadline)
		defer cancel()
	}
	var result ports.MyItmoResult[T]
	failure, err := g.attempt(ctx, callCtx, fetch, func(payload json.RawMessage) error {
		value, err := read(payload)
		if err != nil {
			return decodeError(err)
		}
		result.Value = value
		return nil
	})
	if err != nil {
		return ports.MyItmoResult[T]{}, err
	}
	outcome := outcomeOK
	if failure != nil {
		result = ports.MyItmoResult[T]{Failure: failure}
		outcome = string(failure.Kind)
	}
	g.calls.Inc(ctx, operation, outcome)
	return result, nil
}

// attempt is MyItmoApiGateway.result: a failure My ITMO is blamed for, or an error it is not (a database failure, a
// bug, the caller gone).
func (g *Gateway) attempt(ctx, callCtx context.Context, fetch fetchFunc, read func(json.RawMessage) error) (*ports.MyItmoFailure, error) {
	classify := func(err error) (*ports.MyItmoFailure, error) {
		if ctx.Err() != nil {
			return nil, err
		}
		if callCtx.Err() != nil {
			// The call's own deadline ran out, wherever it was (Kotlin withTimeout).
			return transportFailed(err), nil
		}
		if f := failureFor(err); f != nil {
			return f, nil
		}
		return nil, err
	}
	access, err := g.tokens.validAccessToken(callCtx)
	if err != nil {
		if isKind(err, kindAuth) && callCtx.Err() == nil {
			return failureOf(ports.MyItmoFailureCredentialRefresh, wire.MyItmoFailureKindAuth, true, err), nil
		}
		return classify(err)
	}
	payload, err := fetch(callCtx, access)
	if err != nil {
		return classify(err)
	}
	if err := read(payload); err != nil {
		return classify(err)
	}
	return nil, nil
}

// Configured tells whether a refresh token is stored, seeding it first.
func (g *Gateway) Configured(ctx context.Context) (bool, error) {
	s, err := g.tokens.session(ctx)
	return s != nil, err
}

// SportTimeSlots is GET api/sport/time_slots.
func (g *Gateway) SportTimeSlots(ctx context.Context) (ports.MyItmoResult[[]*ports.MyItmoTimeSlot], error) {
	return call(ctx, g, opSportTimeSlots, 0, g.get("api/sport/time_slots", ""), func(raw json.RawMessage) ([]*ports.MyItmoTimeSlot, error) {
		var rows []*timeSlotWire
		if err := jsonx.Unmarshal(raw, &rows); err != nil {
			return nil, err
		}
		out := make([]*ports.MyItmoTimeSlot, len(rows))
		for i, r := range rows {
			if r == nil {
				return nil, errNullRow
			}
			start, end := stringOr(r.TimeStart), stringOr(r.TimeEnd)
			out[i] = &ports.MyItmoTimeSlot{ID: longOr(r.ID), TimeStart: &start, TimeEnd: &end}
		}
		return out, nil
	})
}

// SportFilters is GET api/sport/sign/schedule/filters.
func (g *Gateway) SportFilters(ctx context.Context) (ports.MyItmoResult[ports.MyItmoSportFilters], error) {
	return call(ctx, g, opSportFilters, 0, g.get("api/sport/sign/schedule/filters", ""), func(raw json.RawMessage) (ports.MyItmoSportFilters, error) {
		var w sportFiltersWire
		if err := jsonx.Unmarshal(raw, &w); err != nil {
			return ports.MyItmoSportFilters{}, err
		}
		var out ports.MyItmoSportFilters
		var err error
		if out.Buildings, err = entries(w.BuildingID); err != nil {
			return out, err
		}
		if out.Sections, err = entries(w.SectionID); err != nil {
			return out, err
		}
		out.Teachers, err = entries(w.TeacherISU)
		return out, err
	})
}

func entries(list *[]*idValueWire) ([]*ports.MyItmoCatalogEntry, error) {
	if list == nil {
		return []*ports.MyItmoCatalogEntry{}, nil
	}
	out := make([]*ports.MyItmoCatalogEntry, len(*list))
	for i, e := range *list {
		if e == nil {
			return nil, errNullRow
		}
		value := stringOr(e.Value)
		out[i] = &ports.MyItmoCatalogEntry{ID: longOr(e.ID), Value: &value}
	}
	return out, nil
}

// SportSemester is GET api/sport/semesters/current.
func (g *Gateway) SportSemester(ctx context.Context) (ports.MyItmoResult[ports.MyItmoSportSemester], error) {
	return call(ctx, g, opSportSemester, 0, g.get("api/sport/semesters/current", ""), func(raw json.RawMessage) (ports.MyItmoSportSemester, error) {
		var w sportSemesterWire
		if err := jsonx.Unmarshal(raw, &w); err != nil {
			return ports.MyItmoSportSemester{}, err
		}
		return ports.MyItmoSportSemester{ID: longOr(w.ID), Start: instant(w.DateStart), End: instant(w.DateEnd)}, nil
	})
}

// SportSchedule is GET api/sport/sign/schedule for the days from from to to, flattened in My ITMO's order.
func (g *Gateway) SportSchedule(ctx context.Context, from, to jsonx.LocalDate) (ports.MyItmoResult[[]*ports.MyItmoSportLesson], error) {
	query := "date_start=" + url.QueryEscape(from.String()) + "&date_end=" + url.QueryEscape(to.String())
	return call(ctx, g, opSportSchedule, 0, g.get("api/sport/sign/schedule", query), func(raw json.RawMessage) ([]*ports.MyItmoSportLesson, error) {
		var days []*sportScheduleWire
		if err := jsonx.Unmarshal(raw, &days); err != nil {
			return nil, err
		}
		out := []*ports.MyItmoSportLesson{}
		for _, day := range days {
			if day == nil {
				return nil, errNullRow
			}
			if day.Lessons == nil {
				continue
			}
			for _, l := range *day.Lessons {
				if l == nil {
					return nil, errNullRow
				}
				out = append(out, lesson(l))
			}
		}
		return out, nil
	})
}

func ptr[T any](v T) *T { return &v }

// lesson maps a lesson as SportLesson defaults it: every field but building_id reads as a value, and the epoch that
// stands for a missing date reads as no date.
func lesson(l *sportLessonWire) *ports.MyItmoSportLesson {
	out := &ports.MyItmoSportLesson{
		ID:            longOr(l.ID),
		Date:          instant(l.Date),
		DateEnd:       instant(l.DateEnd),
		SectionID:     ptr(longOr(l.SectionID)),
		SectionName:   ptr(stringOr(l.SectionName)),
		SectionLevel:  ptr(longOr(l.SectionLevel)),
		LessonLevel:   ptr(longOr(l.LessonLevel)),
		TypeID:        ptr(longOr(l.TypeID)),
		RoomID:        ptr(longOr(l.RoomID)),
		RoomName:      ptr(stringOr(l.RoomName)),
		Available:     ptr(longOr(l.Available)),
		TimeSlotID:    ptr(longOr(l.TimeSlotID)),
		TimeSlotStart: ptr(stringOr(l.TimeSlotStart)),
		TimeSlotEnd:   ptr(stringOr(l.TimeSlotEnd)),
		TeacherISU:    ptr(longOr(l.TeacherISU)),
		TeacherFio:    ptr(stringOr(l.TeacherFio)),
	}
	if l.BuildingID != nil {
		out.BuildingID = ptr(int64(*l.BuildingID))
	}
	return out
}

func instant(v *kInstant) *time.Time {
	if v == nil {
		return nil
	}
	t := time.Time(*v).UTC()
	if t.Equal(time.Unix(0, 0)) {
		return nil
	}
	return &t
}

// SportSignLimits is GET api/sport/sign/schedule/limits, the groups flattened by lesson id; a later entry wins.
func (g *Gateway) SportSignLimits(ctx context.Context) (ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit], error) {
	return call(ctx, g, opSportSignLimits, 0, g.get("api/sport/sign/schedule/limits", ""), func(raw json.RawMessage) (map[int64]ports.MyItmoSportSignLimit, error) {
		var groups orderedObject
		if err := jsonx.Unmarshal(raw, &groups); err != nil {
			return nil, err
		}
		out := map[int64]ports.MyItmoSportSignLimit{}
		for _, groupKey := range groups.keys {
			if _, ok := kotlinLong(groupKey); !ok {
				return nil, errScalar
			}
			var limits orderedObject
			if err := jsonx.Unmarshal(groups.values[groupKey], &limits); err != nil {
				return nil, err
			}
			for _, key := range limits.keys {
				id, ok := kotlinLong(key)
				if !ok {
					return nil, errScalar
				}
				var limit *signLimitWire
				if err := jsonx.Unmarshal(limits.values[key], &limit); err != nil {
					return nil, err
				}
				if limit == nil {
					return nil, errNullRow
				}
				out[id] = ports.MyItmoSportSignLimit{Limit: intOr(limit.Limit), Available: intOr(limit.Available)}
			}
		}
		return out, nil
	})
}

// Personality is GET api/personalities/persons/{isu}, within personalityTimeout.
func (g *Gateway) Personality(ctx context.Context, isu int) (ports.MyItmoResult[ports.MyItmoPersonality], error) {
	path := "api/personalities/persons/" + strconv.Itoa(isu)
	return call(ctx, g, opPersonality, personalityTimeout, g.get(path, ""), func(raw json.RawMessage) (ports.MyItmoPersonality, error) {
		var w personalityWire
		if err := jsonx.Unmarshal(raw, &w); err != nil {
			return ports.MyItmoPersonality{}, err
		}
		fio := stringOr(w.Fio)
		return ports.MyItmoPersonality{ISU: longOr(w.ISU), Fio: &fio}, nil
	})
}

var errNullRow = errors.New("credentials: null row in a My ITMO list")

func (g *Gateway) get(path, query string) fetchFunc {
	return func(ctx context.Context, access string) (json.RawMessage, error) {
		return g.api.get(ctx, access, path, query)
	}
}
