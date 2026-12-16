package links

import (
	"context"
	"fmt"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// isuQueue is the ISU check queue of pending FLOW revisions; the ISU verification job runs it. Every call commits on
// its own. ISU only ever approves: every other outcome leaves the revision to moderators.
type isuQueue struct {
	s *service
	// fence, when set, proves the leader lease in the tx that records an ISU approval.
	fence func(ctx context.Context) error
}

var _ ports.FlowLinkIsuQueue = isuQueue{}

func (q isuQueue) Due(ctx context.Context, now time.Time, limit int) ([]ports.FlowLinkCheck, error) {
	var out []ports.FlowLinkCheck
	err := q.s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		due, owners, err := q.s.st.isuDue(ctx, now, limit)
		if err != nil {
			return err
		}
		for _, r := range due {
			if r.FlowID == nil || r.IsuCheckDueAt == nil {
				return fmt.Errorf("revision %s is due for an ISU check without a flow", r.ID)
			}
			owner, err := q.s.user(ctx, owners[r.ID])
			if err != nil {
				return err
			}
			out = append(out, ports.FlowLinkCheck{RevisionID: r.ID, AuthorISU: owner.ISU, FlowID: *r.FlowID,
				DueAt: *r.IsuCheckDueAt, Attempts: r.IsuCheckAttempts})
		}
		return nil
	})
	return out, err
}

// Approve publishes the revision with a POLICY decision when its check is still the one started and its SUBMISSION
// case is still open; a moderator's decision, a newer revision or a hidden link wins over ISU.
func (q isuQueue) Approve(ctx context.Context, check ports.FlowLinkCheck, flowSize int) (bool, error) {
	var approved bool
	err := q.s.db.InNewTx(ctx, func(ctx context.Context) error {
		if q.fence != nil {
			if err := q.fence(ctx); err != nil {
				return err
			}
		}
		if err := q.s.cases.Lock(ctx, targetType); err != nil {
			return err
		}
		r, err := q.s.st.findRevision(ctx, check.RevisionID)
		if err != nil || r == nil {
			return err
		}
		if r.Status != wire.LinkRevisionStatusPending || r.IsuCheckDueAt == nil || !r.IsuCheckDueAt.Equal(check.DueAt) {
			return nil
		}
		if _, err := q.s.st.clearIsuCheck(ctx, r.ID, *r.IsuCheckDueAt); err != nil {
			return err
		}
		approved, err = q.s.cases.ApproveOpenByPolicy(ctx, targetType, r.ID,
			fmt.Sprintf("ISU check: the author is in flow %d of %d members", check.FlowID, flowSize))
		return err
	})
	return approved, err
}

// LeaveToModerators ends the check without a decision: the revision waits for a moderator.
func (q isuQueue) LeaveToModerators(ctx context.Context, check ports.FlowLinkCheck) (bool, error) {
	return q.postpone(ctx, check, nil, 0)
}

func (q isuQueue) Postpone(ctx context.Context, check ports.FlowLinkCheck, until time.Time) (bool, error) {
	return q.postpone(ctx, check, &until, 1)
}

func (q isuQueue) postpone(ctx context.Context, check ports.FlowLinkCheck, until *time.Time, attempts int) (bool, error) {
	var ok bool
	err := q.s.db.InNewTx(ctx, func(ctx context.Context) error {
		var err error
		ok, err = q.s.st.postponeIsuCheck(ctx, check.RevisionID, check.DueAt, until, attempts)
		return err
	})
	return ok, err
}

func (q isuQueue) PostponeAllDue(ctx context.Context, now, until time.Time) (int, error) {
	var n int
	err := q.s.db.InNewTx(ctx, func(ctx context.Context) error {
		var err error
		n, err = q.s.st.postponeAllIsuDue(ctx, now, until)
		return err
	})
	return n, err
}

func (q isuQueue) RescheduleAllPending(ctx context.Context, now time.Time) (int, error) {
	var n int
	err := q.s.db.InNewTx(ctx, func(ctx context.Context) error {
		var err error
		n, err = q.s.st.rescheduleAllIsuPending(ctx, now)
		return err
	})
	return n, err
}
