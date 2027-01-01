package catalog

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The jobs of the catalog (docs/go-rewrite/jobs-and-integrations.md): J1 refreshes the dictionaries, J2 the lessons
// and then runs the section and forecast passes of the queues, J3 reads the free places and runs the forecast and
// notification passes, J6 deletes old update logs. J2 and J3 reserve attempts on the same queues, so they share one
// group and never run at the same time; every one runs only on the leader. Each checks the lease in memory before
// every My ITMO call and before handing a pass to the queues (which check it again before each push or agent
// event), and fences the transactions whose data the passes act on.

const (
	// JobDictionaries is J1.
	JobDictionaries = "sport.dictionaries"
	// JobLessons is J2.
	JobLessons = "sport.lessons"
	// JobLimits is J3.
	JobLimits = "sport.limits"
	// JobLogRetention is J6.
	JobLogRetention = "sport.update-log-retention"
	// JobStartup runs J1 then J2 once per lease term: the Kotlin runs at startup, done when this instance becomes the
	// active one rather than when the process starts.
	JobStartup = "sport.startup"

	// jobGroup makes J2, J3 and the startup run exclusive.
	jobGroup = "sport.catalog"
	// startupPoll is how often the startup job looks for a new lease term.
	startupPoll = 10 * time.Second
	limitsPoll  = 3 * time.Second
	// scheduleDays is the window of the lesson refresh, from today in Moscow.
	scheduleDays = 21
	// maxRetentionBatches bounds one retention run.
	maxRetentionBatches = 100
)

// errLeaseLost stops a job whose instance no longer holds the leader lease.
var errLeaseLost = errors.New("sport: the leader lease is not held")

func (s *service) jobs() []sched.Job {
	return []sched.Job{
		{Name: JobDictionaries, Cron: "0 0 * * * *", Run: s.refreshDictionaries},
		{Name: JobLessons, Cron: "0 */10 * * * *", Group: jobGroup, WaitForGroup: true, Run: s.refreshLessons},
		{Name: JobLimits, Every: limitsPoll, InitialDelay: limitsPoll, Group: jobGroup, Run: s.processLimits},
		{Name: JobLogRetention, Cron: "0 15 4 * * *", Run: s.cleanupUpdateLogs},
		{Name: JobStartup, Every: startupPoll, Group: jobGroup, Run: s.startup},
	}
}

// mayAct is the in-memory check before an action in the world: the job still runs and the lease is held.
func (s *service) mayAct(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.lease != nil && !s.lease.Held() {
		return errLeaseLost
	}
	return nil
}

// fence checks, inside a transaction the passes then act on, that this instance still holds the lease row.
func (s *service) fence(ctx context.Context) error {
	if s.lease == nil {
		return nil
	}
	if err := s.lease.Fence(ctx); err != nil {
		return fmt.Errorf("%w: %w", errLeaseLost, err)
	}
	return nil
}

// stopped reports an error that ends a job without anything to record: the job was cancelled or lost the lease.
func stopped(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, errLeaseLost) || errors.Is(err, context.Canceled)
}

// startupState remembers the lease term whose startup run is done.
type startupState struct {
	mu   sync.Mutex
	done bool
	term int64
}

// startup runs J1 then J2 once in each lease term, as Kotlin did once per process start.
func (s *service) startup(ctx context.Context) error {
	var term int64
	if s.term != nil {
		var held bool
		if term, held = s.term(); !held {
			return nil
		}
	}
	s.boot.mu.Lock()
	due := !s.boot.done || s.boot.term != term
	s.boot.mu.Unlock()
	if !due {
		return nil
	}
	if err := s.refreshDictionaries(ctx); err != nil {
		return err
	}
	if err := s.refreshLessons(ctx); err != nil {
		return err
	}
	s.boot.mu.Lock()
	s.boot.done, s.boot.term = true, term
	s.boot.mu.Unlock()
	return nil
}

// upstreamFailure is a My ITMO failure as the refresh records it.
type upstreamFailure struct {
	category wire.SportUpdateErrorCategory
	cause    *ports.MyItmoFailure
}

func (e *upstreamFailure) Error() string {
	return "Sport upstream request failed: " + string(e.cause.Reason)
}

func (e *upstreamFailure) Unwrap() error { return e.cause.Cause }

func categoryOf(kind wire.MyItmoFailureKind) wire.SportUpdateErrorCategory {
	switch kind {
	case wire.MyItmoFailureKindAuth:
		return wire.SportUpdateErrorCategoryAuth
	case wire.MyItmoFailureKindHttp:
		return wire.SportUpdateErrorCategoryHttp
	case wire.MyItmoFailureKindNetwork:
		return wire.SportUpdateErrorCategoryNetwork
	default:
		return wire.SportUpdateErrorCategoryMapping
	}
}

// orFail turns a gateway answer into its value, or into an upstreamFailure.
func orFail[T any](res ports.MyItmoResult[T], err error) (T, error) {
	if err != nil {
		var zero T
		return zero, err
	}
	if res.Failure != nil {
		var zero T
		return zero, &upstreamFailure{category: categoryOf(res.Failure.Kind), cause: res.Failure}
	}
	return res.Value, nil
}

// failureCategory classifies a failed refresh: My ITMO's failures arrive classified by the gateway, a database error
// is PERSISTENCE wherever it came from, the rest is Backend's own.
func failureCategory(err error) wire.SportUpdateErrorCategory {
	var pgErr *pgconn.PgError
	var connectErr *pgconn.ConnectError
	if errors.As(err, &pgErr) || errors.As(err, &connectErr) || errors.Is(err, pgx.ErrNoRows) ||
		errors.Is(err, pgx.ErrTxClosed) || errors.Is(err, pgx.ErrTxCommitRollback) {
		return wire.SportUpdateErrorCategoryPersistence
	}
	var up *upstreamFailure
	if errors.As(err, &up) {
		return up.category
	}
	return wire.SportUpdateErrorCategoryInternal
}

// safely logs a failed step of a job by a safe description only (Kotlin SportUpdateService.safely).
func (s *service) safely(operation string, err error) {
	if err != nil {
		s.log.Error(fmt.Sprintf("Sport %s failed: %s", operation, describe(err)))
	}
}

// describe is a safe description of a job's error: the message of a My ITMO failure (its reason and status, never a
// body), the type and SQL state of anything else.
func describe(err error) string {
	var up *upstreamFailure
	if errors.As(err, &up) {
		return up.Error()
	}
	return apierr.Describe(err)
}

const (
	credentialUnknown int32 = iota
	credentialStored
	credentialMissing
)

// configured tells whether My ITMO can be called at all. Without a stored refresh token the jobs that call it stay
// idle: Kotlin failed every run with AUTH and logged it; a single host without the credential is a normal state,
// said once when it is seen and once when a token appears.
func (s *service) configured(ctx context.Context) (bool, error) {
	ok, err := s.myItmo.Configured(ctx)
	if err != nil {
		return false, err
	}
	state := credentialMissing
	if ok {
		state = credentialStored
	}
	if prev := s.credential.Swap(state); prev != state {
		switch {
		case state == credentialMissing:
			s.log.Info("Sport catalog is idle: no My ITMO credential is stored (MY_ITMO_REFRESH_TOKEN, or replace it on the admin page)")
		case prev == credentialMissing:
			s.log.Info("Sport catalog resumes: a My ITMO credential is stored")
		}
	}
	return ok, nil
}

// refreshDictionaries is J1: the time slots, the filters, then the current semester; a failed answer applies nothing of its own.
func (s *service) refreshDictionaries(ctx context.Context) error {
	err := func() error {
		if ok, err := s.configured(ctx); err != nil || !ok {
			return err
		}
		if err := s.mayAct(ctx); err != nil {
			return err
		}
		slots, err := orFail(s.myItmo.SportTimeSlots(ctx))
		if err != nil {
			return err
		}
		if err := s.applyTimeSlots(ctx, slots); err != nil {
			return err
		}
		if err := s.mayAct(ctx); err != nil {
			return err
		}
		filters, err := orFail(s.myItmo.SportFilters(ctx))
		if err != nil {
			return err
		}
		if err := s.applyFilters(ctx, filters); err != nil {
			return err
		}
		if err := s.mayAct(ctx); err != nil {
			return err
		}
		semester, err := orFail(s.myItmo.SportSemester(ctx))
		if err != nil {
			return err
		}
		return s.applyTerm(ctx, semester)
	}()
	if err != nil && stopped(ctx, err) {
		return err
	}
	s.safely("dictionaries", err)
	return nil
}

// refreshLessons is J2: 21 days of lessons from today in Moscow, committed with their log; then the section steps
// and the forecast reconciliation with the snapshot's capacities. A failed refresh writes a FAILED log in its own
// transaction; a queue failure after the catalog commit never turns the refresh into a failure.
func (s *service) refreshLessons(ctx context.Context) error {
	started := time.Now()
	received := 0
	idle := false
	result, err := func() (updateResult, error) {
		ok, err := s.configured(ctx)
		if err != nil || !ok {
			idle = !ok
			return updateResult{}, err
		}
		if err := s.mayAct(ctx); err != nil {
			return updateResult{}, err
		}
		from := clock.Today(s.clock)
		incoming, err := orFail(s.myItmo.SportSchedule(ctx, from, from.AddDays(scheduleDays)))
		if err != nil {
			return updateResult{}, err
		}
		received = len(incoming)
		return s.applySnapshot(ctx, incoming, started)
	}()
	if err != nil {
		if stopped(ctx, err) {
			return err
		}
		s.recordRefreshFailure(ctx, err, started, received)
		return nil
	}
	if idle {
		return nil
	}
	// Sections first: an occurrence opened by this refresh is queued, then reconciled in the same pass.
	if err := s.mayAct(ctx); err != nil {
		return err
	}
	s.safely("section candidates", s.runs.ProcessSections(ctx))
	if err := s.mayAct(ctx); err != nil {
		return err
	}
	s.safely("forecast reconciliation", s.runs.ReconcileForecasts(ctx, result.capacities))
	return nil
}

func (s *service) recordRefreshFailure(ctx context.Context, err error, started time.Time, received int) {
	category := failureCategory(err)
	s.log.Error(fmt.Sprintf("Sport catalog failed category=%s: %s", category, describe(err)))
	if logErr := s.recordFailure(ctx, elapsedMillis(started), received, category); logErr != nil {
		s.log.Error(fmt.Sprintf("Sport failure log unavailable category=%s: %s", category, apierr.Describe(logErr)))
	}
	s.recordAuthFailure(ctx, category)
}

func (s *service) recordAuthFailure(ctx context.Context, category wire.SportUpdateErrorCategory) {
	if category == wire.SportUpdateErrorCategoryAuth {
		if credErr := s.authFailures.RecordAuthFailure(ctx, "sport"); credErr != nil {
			s.log.Error("Sport credential status unavailable: " + apierr.Describe(credErr))
		}
	}
}

// limitsState is local to the leader and used only by J3, which never overlaps itself. A new process
// can poll and reconcile immediately: committed attempt budgets live in PostgreSQL.
type limitsState struct {
	backoff     time.Duration
	retryAt     time.Time
	reconcileAt time.Time
}

// processLimits is J3. A failed upstream read delays the next read, never a successful one whose
// downstream work failed. The scheduler counts the normal delay from the end of the job.
func (s *service) processLimits(ctx context.Context) error {
	if s.clock.Now().Before(s.limits.retryAt) {
		return nil
	}
	err := s.pollLimits(ctx)
	if stopped(ctx, err) {
		return err
	}
	s.safely("limits", err)
	return nil
}

func (s *service) pollLimits(ctx context.Context) error {
	if ok, err := s.configured(ctx); err != nil || !ok {
		return err
	}
	if err := s.mayAct(ctx); err != nil {
		return err
	}
	limits, err := orFail(s.myItmo.SportSignLimits(ctx))
	if err != nil {
		if stopped(ctx, err) {
			return err
		}
		s.limits.backoff = min(time.Minute, max(limitsPoll, 2*s.limits.backoff))
		s.limits.retryAt = s.clock.Now().Add(s.limits.backoff)
		s.recordAuthFailure(ctx, failureCategory(err))
		return err
	}
	s.limits.backoff = 0
	s.limits.retryAt = time.Time{}
	if err := s.recordPlaces(ctx, limits); err != nil {
		if stopped(ctx, err) {
			return err
		}
		s.safely("places limits", err)
	}

	// Visit bound entries before binding fresh forecasts. Even an immediate FULL reply to
	// a fresh push must wait for another read of the limits, not reuse this same snapshot.
	if err := s.mayAct(ctx); err != nil {
		return err
	}
	if err := s.runs.NotifyAutoQueue(ctx, limits); err != nil {
		return err
	}
	if now := s.clock.Now(); !now.Before(s.limits.reconcileAt) {
		if err := s.mayAct(ctx); err != nil {
			return err
		}
		s.limits.reconcileAt = now.Add(time.Minute)
		available := make(map[int64]int64, len(limits))
		for id, l := range limits {
			available[id] = int64(l.Available)
		}
		if err := s.runs.ReconcileForecasts(ctx, available); err != nil {
			return err
		}
	}
	if err := s.mayAct(ctx); err != nil {
		return err
	}
	return s.runs.NotifyFreeQueue(ctx, limits)
}

// recordPlaces stores the places limits in a fenced transaction of its own.
func (s *service) recordPlaces(ctx context.Context, limits map[int64]ports.MyItmoSportSignLimit) error {
	totals := make(map[int64]int, len(limits))
	for id, l := range limits {
		totals[id] = l.Limit
	}
	return s.db.InNewTx(ctx, func(ctx context.Context) error {
		if err := s.fence(ctx); err != nil {
			return err
		}
		return s.st.recordPlacesLimits(ctx, totals)
	})
}

// cleanupUpdateLogs is J6.
func (s *service) cleanupUpdateLogs(ctx context.Context) error {
	if _, err := s.deleteOldLogs(ctx); err != nil {
		if ctx.Err() != nil {
			return err
		}
		s.log.Error("Sport update log retention failed: " + apierr.Describe(err))
	}
	return nil
}

// deleteOldLogs deletes the update logs older than the retention in batches that commit one by one, at most 100 per
// run; the rest goes on the next day. It answers the logs deleted, committed batches included when it fails.
func (s *service) deleteOldLogs(ctx context.Context) (int64, error) {
	cutoff := s.clock.Now().Add(-time.Duration(s.logDays) * 24 * time.Hour)
	var total int64
	for range maxRetentionBatches {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		var deleted int
		err := s.db.InNewTx(ctx, func(ctx context.Context) error {
			var err error
			deleted, err = s.st.deleteLogsBefore(ctx, cutoff, s.batch)
			return err
		})
		if err != nil {
			return total, err
		}
		total += int64(deleted)
		if deleted < s.batch {
			break
		}
	}
	return total, nil
}
