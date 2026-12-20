package links

import (
	"context"
	"errors"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	matchJob      = "links.match"
	matchesPerRun = 32
)

// runMatches is single-flight on the leader. A kick starts it after a submission; the tick covers
// missed kicks and restarts. Leave the marker in place during the read, without an open transaction.
// Never reuse a preview: the workbook may have changed before the author submitted it.
func (s *service) runMatches(ctx context.Context) error {
	for range matchesPerRun {
		t, err := s.st.nextMatch(ctx)
		if err != nil || t == nil {
			return err
		}
		allowed, err := s.mayMatch(ctx, *t)
		if err != nil {
			return err
		}
		var matches []wire.LinkMatchOption
		if allowed {
			matches, err = s.matchAudiences(ctx, *t)
			if errors.Is(err, errMatchBusy) {
				return nil // Let the next tick try again instead of spinning or spending a check.
			}
			if err != nil && apierr.From(err).Code != apierr.NotFound {
				return err
			}
		}
		if err := s.recordMatch(ctx, *t, matches); err != nil {
			return err
		}
	}
	return nil
}

// A restriction or a lost flow ends this check without automatic approval. A database error
// leaves the check queued instead.
func (s *service) mayMatch(ctx context.Context, t matchTask) (bool, error) {
	err := s.requireSubmission(ctx, t.OwnerID, t.SubjectID, t.PeriodKey, t.FlowID)
	if err == nil {
		return true, nil
	}
	switch apierr.From(err).Code {
	case apierr.Restricted, apierr.InvalidRequestData:
		return false, nil
	}
	return false, err
}

// recordMatch updates only this still-current submission. Storing the aggregates and queuing
// an eligible FLOW for the independent ISU check are a single fenced transaction.
func (s *service) recordMatch(ctx context.Context, t matchTask, matches []wire.LinkMatchOption) error {
	return s.db.InNewTx(ctx, func(ctx context.Context) error {
		if err := s.lockVerification(ctx); err != nil {
			return err
		}
		if ok, err := s.locker.LockByID(ctx, t.OwnerID); err != nil || !ok {
			return err
		}
		if len(matches) > 0 {
			if allowed, err := s.mayMatch(ctx, t); err != nil {
				return err
			} else if !allowed {
				matches = nil
			}
		}
		if len(matches) == 0 {
			matches = unknownMatch(nil, "UNAVAILABLE")
		}
		verdict, err := jsonx.Marshal(matches)
		if err != nil {
			return err
		}
		var due *time.Time
		if t.Status == wire.LinkRevisionStatusPending && matchesFlow(matches, t.FlowID) {
			now := s.clock.Now()
			due = &now
		}
		ok, err := s.st.finishMatch(ctx, t, verdict, due)
		if err == nil && ok && due != nil {
			s.kickISUAfterCommit(ctx)
		}
		return err
	})
}
