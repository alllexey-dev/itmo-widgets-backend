package queue

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// rejectAgentAttempt is not a lesson-wide cancel. A late refusal cannot cancel
// another entry for the same lesson, a later attempt or a confirmed booking.
func (s *service) rejectAgentAttempt(ctx context.Context, agent *auth.Connection, req wire.SportRejectedAttemptRequest) error {
	key, ok := parseAttemptKey(req.Attempt)
	if !ok || req.LessonID <= 0 {
		return apierr.InvalidRequestDataf("Expected a sport attempt key and positive lessonId")
	}
	if s.agentReports == nil {
		return apierr.Denied()
	}
	owner := agent.UserID
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, owner); err != nil {
			return err
		}
		var reserved time.Time
		err := s.db.Q(ctx).QueryRow(ctx, `SELECT reserved_at FROM sport_attempts
			WHERE queue=$1 AND entry_id=$2 AND attempt=$3 AND user_id=$4 AND lesson_id=$5 AND executor='AGENT'
			FOR UPDATE`, string(key.Kind), key.EntryID, key.Attempt, owner, req.LessonID).Scan(&reserved)
		if errors.Is(err, pgx.ErrNoRows) {
			return apierr.NotFoundf("Attempt not found")
		}
		if err != nil {
			return err
		}
		typ := wire.SportFreeSignLessonsPayloadType
		if key.Kind == kindAuto {
			typ = wire.SportAutoSignLessonsPayloadType
		}
		allowed, err := s.agentReports.CanReportSport(ctx, owner, agent.ConnectionID, agent.ApprovedAt, reserved, req.Attempt, typ)
		if err != nil {
			return err
		}
		if !allowed {
			return apierr.Denied()
		}
		return s.rejectCurrent(ctx, owner, key, req.LessonID, reserved)
	})
}

// The current reservation is checked under the same owner lock as a new
// reservation, cancellation and booking sync. Obsolete deliveries are no-ops.
func (s *service) rejectCurrent(ctx context.Context, owner uuid.UUID, key attemptKey, lessonID int64, reserved time.Time) error {
	now := s.now()
	if now.Before(reserved) || !now.Before(reserved.Add(debounce)) {
		return nil
	}
	lesson, err := s.lessons.FindLesson(ctx, lessonID)
	if err != nil || lesson == nil || !lesson.End.After(now) {
		return err
	}

	var state *entryState
	var save func() error
	if key.Kind == kindAuto {
		e, err := s.st.findAuto(ctx, key.EntryID)
		if err != nil || e == nil || e.UserID != owner || e.RealLessonID == nil || *e.RealLessonID != lessonID ||
			!e.Pred.matches(*lesson) || !e.Pred.PredictedEnd.After(now) {
			return err
		}
		state = &e.entryState
		save = func() error { return s.st.updateAuto(ctx, e) }
	} else {
		e, err := s.st.findFree(ctx, key.EntryID)
		if err != nil || e == nil || e.UserID != owner || e.LessonID != lessonID || !freeDeadline(e.ForceSign, *lesson).After(now) {
			return err
		}
		state = &e.entryState
		save = func() error { return s.st.updateFree(ctx, e) }
	}
	if state.Cancelled || state.LastNotifiedAt == nil || !state.LastNotifiedAt.Equal(reserved) ||
		!isReservedAttempt(state.Status, state.Attempts, state.MaxAttempts, &intent{Attempt: key.Attempt}) {
		return nil
	}
	booked, err := s.lessons.IsBooked(ctx, owner, lessonID)
	if err != nil || booked {
		return err
	}
	cancelEntry(state, now)
	if err := save(); err != nil {
		return err
	}
	dto := lessonDTO(*lesson)
	db.AfterCommit(ctx, func() {
		s.notifyAgentRejected(db.NoTx(context.WithoutCancel(ctx)), owner, dto)
	})
	return nil
}

func (s *service) notifyAgentRejected(ctx context.Context, owner uuid.UUID, lesson wire.SportLessonDto) {
	payload := wire.SportAgentRejectedPayload{SportLessons: []wire.SportLessonDto{lesson}}
	alert := wire.PushAlert{
		TitleLocKey:       wire.PushLocKeysSportFailure,
		LocKey:            wire.PushLocKeysSportLesson,
		LocArgs:           []string{lesson.SectionName, startText(lesson.Start.Time)},
		CollapseID:        "sport-rejected-" + strconv.FormatInt(lesson.ID, 10),
		ThreadID:          "sport",
		InterruptionLevel: wire.PushAlertInterruptionLevelActive,
	}
	if err := s.push.SendTyped(ctx, owner, payload.FcmType(), payload, lesson.End.Time, alert); err != nil {
		s.log.Warn("Agent rejection notification failed", "cause", apierr.Describe(err))
	}
}
