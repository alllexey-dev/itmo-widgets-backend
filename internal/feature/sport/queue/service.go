package queue

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// Metrics of the attempts (docs/contracts/server-statistics.md): reserved attempts by queue and executor, stored
// reports by queue and outcome, first reports of an attempt by queue, and reports that name both priorities by the
// one sent with and the one arrived with.
var (
	metricAttempt         = metrics.MustDailyMetric("sport_attempt")
	metricReport          = metrics.MustDailyMetric("sport_attempt_report")
	metricFirstReport     = metrics.MustDailyMetric("sport_attempt_reported")
	metricAttemptPriority = metrics.MustDailyMetric("sport_attempt_priority")
)

// service is the queue: every Kotlin service of the automation half in one value, split into files by subject.
type service struct {
	db       *db.DB
	st       *store
	clock    clock.Clock
	log      *slog.Logger
	lease    Lease
	order    QueueOrder
	capShare float64

	retentionBatch int
	attemptDays    int

	lessons      ports.SportLessons
	users        ports.UserReader
	locker       ports.UserLocker
	settings     ports.AppSettingStore
	devices      ports.Deliverability
	agents       ports.AgentReachability
	agentReports ports.AgentSportReports
	push         ports.PushSender
	events       ports.AgentEvents

	reserved, reports, firstReports, priorities *metrics.DailyCounter
}

// errLeaseLost ends a job pass whose instance stopped being the leader (or whose job was stopped) before its next
// action in the world.
var errLeaseLost = errors.New("sport queue: the job lease is not held")

// mayAct is the check before every action in the world of a job pass (a reservation, a push, an agent event): the
// job is still running and this instance still holds the leader lease in memory (README, multi-node requirement 1).
func (s *service) mayAct(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.lease != nil && !s.lease.Held() {
		return errLeaseLost
	}
	return nil
}

// fence checks, inside the transaction that records a reservation, that this instance still holds the lease row, so a
// leader that lost the lease without noticing cannot reserve.
func (s *service) fence(ctx context.Context) error {
	if s.lease == nil {
		return nil
	}
	return s.lease.Fence(ctx)
}

func (s *service) now() time.Time { return s.clock.Now() }

// lockOwner takes the owner's row lock first, as every queue mutation does.
func (s *service) lockOwner(ctx context.Context, userID uuid.UUID) error {
	ok, err := s.locker.LockByID(ctx, userID)
	if err != nil {
		return err
	}
	if !ok {
		return apierr.NotFoundf("User not found")
	}
	return nil
}

// requireUser is the Kotlin userService.findUserById: 404 when the user is gone.
func (s *service) requireUser(ctx context.Context, userID uuid.UUID) error {
	_, err := s.users.User(ctx, userID)
	return err
}

func (s *service) warn(msg string, err error, attrs ...any) {
	s.log.Warn(msg, append(attrs, "cause", apierr.Describe(err))...)
}

// javaOffsetDateTime is OffsetDateTime.toString of t in UTC, as Kotlin wrote it into the limit message: seconds and
// the fraction only when not zero, the fraction in 3, 6 or 9 digits, Z for UTC.
func javaOffsetDateTime(t time.Time) string {
	t = t.UTC()
	var b strings.Builder
	b.WriteString(t.Format("2006-01-02T15:04"))
	nanos := t.Nanosecond()
	if t.Second() != 0 || nanos != 0 {
		b.WriteString(t.Format(":05"))
	}
	if nanos != 0 {
		digits := strconv.Itoa(1_000_000_000 + nanos)[1:]
		switch {
		case nanos%1_000_000 == 0:
			digits = digits[:3]
		case nanos%1_000 == 0:
			digits = digits[:6]
		}
		b.WriteString("." + digits)
	}
	b.WriteString("Z")
	return b.String()
}
