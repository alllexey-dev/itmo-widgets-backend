package summary

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// AuditTarget is the target of the AI_SUMMARIES_RUN_STARTED audit row.
const AuditTarget = "ai-summaries"

// The messages of a refused manual start.
const (
	msgDisabled = "AI summaries are disabled"
	msgRunning  = "AI summaries are already running"
)

// inputSource is the summary input (Inputs; a fake in tests).
type inputSource interface {
	All(ctx context.Context) (map[int]Input, error)
	ForTeacher(ctx context.Context, isu int) (*Input, error)
}

// Gate is the in-memory check of the leader lease; Fence is its check inside the transaction that records the
// decision to call the provider (leader.Lease).
type Gate interface {
	Held() bool
	Fence(ctx context.Context) error
}

// Service builds AI summaries nightly and on an admin's request. A run plans the input of every teacher, then asks
// the provider for teachers whose input changed, most reviewed first, within the day budget. A run holds the work
// lease; before every paid call it checks the leader lease and records the attempt in a transaction fenced by both,
// so a run that lost either never pays twice. Logs carry counters and rejection codes only: never review texts,
// prompts, model answers or the key.
type Service struct {
	db          *db.DB
	store       *Store
	inputs      inputSource
	summarizer  Summarizer
	provider    string
	key         wire.ServiceCredential // of the provider; "" for none
	credentials ports.CredentialStore
	audit       *audit.Writer
	clock       clock.Clock
	log         *slog.Logger
	gate        Gate
	holder      string
	model       string
	budget      int
	delay       time.Duration
	seed        string
	// enabled is AI_SUMMARY_ENABLED; unavailable says why an enabled module cannot run on this node ("" when it can).
	enabled     bool
	unavailable string
	trigger     func() (bool, error)
	pause       func(ctx context.Context, d time.Duration) error
	seedOnce    sync.Once
}

var _ ports.SummariesAdmin = (*Service)(nil)

// active reports whether runs may start; it logs nothing.
func (s *Service) active() bool { return s.enabled && s.unavailable == "" }

// Run is the scheduled run (J17) and the run a start triggers. It does nothing while the summaries are off or
// unavailable. A lease this instance already holds is the one a start claimed; otherwise it claims its own.
func (s *Service) Run(ctx context.Context) error {
	ctx = db.NoTx(ctx)
	s.seedKey(ctx)
	if !s.active() {
		return nil
	}
	now := s.clock.Now()
	held, err := s.store.Renew(ctx, s.holder, now)
	if err != nil {
		s.log.Error("AI summaries schedule failed", "error", apierr.Describe(err))
		return nil
	}
	if !held {
		var claimed bool
		err := s.db.InNewTx(ctx, func(ctx context.Context) error {
			var err error
			claimed, err = s.store.Claim(ctx, s.holder, wire.SummaryRunTriggerSchedule, now)
			return err
		})
		if err != nil {
			s.log.Error("AI summaries schedule failed", "error", apierr.Describe(err))
			return nil
		}
		if !claimed {
			s.log.Info("AI summaries skipped: already running")
			return nil
		}
	}
	s.runClaimed(ctx)
	return nil
}

// StartManual is «Пересчитать всё»: the admin's claim (audited in the same transaction) gives failed teachers fresh
// attempts and starts a run in the background.
func (s *Service) StartManual(ctx context.Context, adminID uuid.UUID) error {
	if !s.active() {
		return apierr.BusinessRulef(msgDisabled)
	}
	now := s.clock.Now()
	var claimed bool
	err := s.db.InNewTx(ctx, func(ctx context.Context) error {
		var err error
		if claimed, err = s.store.Claim(ctx, s.holder, wire.SummaryRunTriggerAdmin, now); err != nil || !claimed {
			return err
		}
		// The audit row is written only by the admin who actually started the run.
		if err := s.audit.Record(ctx, adminID, audit.AISummariesRunStarted, AuditTarget, nil); err != nil {
			return err
		}
		return s.store.resetFailedAttempts(ctx, now)
	})
	if err != nil {
		return err
	}
	if !claimed {
		return apierr.BusinessRulef(msgRunning)
	}
	if !s.start(ctx) {
		return apierr.BusinessRulef(msgRunning)
	}
	return nil
}

// RequestTeacher is called after an admin's request for the teacher committed; a running run picks it up first.
func (s *Service) RequestTeacher(ctx context.Context, teacherISU int) error {
	if !s.active() {
		return nil
	}
	var claimed bool
	err := s.db.InNewTx(ctx, func(ctx context.Context) error {
		var err error
		claimed, err = s.store.Claim(ctx, s.holder, wire.SummaryRunTriggerAdmin, s.clock.Now())
		return err
	})
	if err != nil {
		return err
	}
	if !claimed {
		s.log.Info("AI summary requested during a run", "teacher", teacherISU)
		return nil
	}
	// A dropped start means a run of this instance is going; it picks the teacher up.
	s.start(ctx)
	return nil
}

// seedKey writes GEMINI_API_KEY from the configuration into an empty credential row, once per process (Kotlin did it
// at startup); a stored value always wins.
func (s *Service) seedKey(ctx context.Context) {
	s.seedOnce.Do(func() {
		if s.seed == "" || s.key != geminiKey {
			return
		}
		seed := s.seed
		if err := s.credentials.InitializeFromBootstrap(ctx, s.key, &seed); err != nil {
			s.log.Error("AI summaries key seed failed", "error", apierr.Describe(err))
		}
	})
}

// start runs the claimed lease through the job; a dropped trigger releases it.
func (s *Service) start(ctx context.Context) bool {
	if s.trigger == nil {
		_ = s.Run(db.NoTx(ctx))
		return true
	}
	started, err := s.trigger()
	if err == nil && started {
		return true
	}
	if err := s.store.Release(context.WithoutCancel(ctx), s.holder); err != nil {
		s.log.Error("AI summaries lease release failed", "error", apierr.Describe(err))
	}
	return false
}

// Provider is who answers and the credential it needs.
func (s *Service) Provider() ports.SummaryProvider {
	return ports.SummaryProvider{Name: s.provider, Model: s.model, Key: s.key}
}

// State is the run state row.
func (s *Service) State(ctx context.Context) (ports.SummaryRunState, error) {
	return s.store.State(ctx)
}

func (s *Service) CountByStatus(ctx context.Context) ([]ports.LabelCount, error) {
	return s.store.countByStatus(ctx)
}

func (s *Service) Page(ctx context.Context, status *string, page, size int) ([]ports.TeacherSummaryRow, int64, error) {
	rows, total, err := s.store.page(ctx, status, page, size)
	if err != nil {
		return nil, 0, err
	}
	views := &Views{store: s.store, log: s.log}
	out := make([]ports.TeacherSummaryRow, len(rows))
	for i, r := range rows {
		out[i] = r.TeacherSummaryRow
		out[i].Content = views.content(r)
	}
	return out, total, nil
}

func (s *Service) Find(ctx context.Context, teacherISU int) (*ports.TeacherSummaryRow, error) {
	r, err := s.store.find(ctx, teacherISU)
	if err != nil || r == nil {
		return nil, err
	}
	out := r.TeacherSummaryRow
	out.Content = (&Views{store: s.store, log: s.log}).content(*r)
	return &out, nil
}

func (s *Service) Request(ctx context.Context, teacherISU int, now time.Time) (int, error) {
	return s.store.request(ctx, teacherISU, now)
}

func (s *Service) SetHidden(ctx context.Context, teacherISU int, hiddenAt *time.Time, hiddenBy *uuid.UUID, now time.Time) (int, error) {
	return s.store.setHidden(ctx, teacherISU, hiddenAt, hiddenBy, now)
}

// run is the bookkeeping of one run.
type run struct {
	startedAt time.Time
	outcome   wire.SummaryRunOutcome
	errorLine *string
	generated int
	failed    int
	requests  int
	keyUsed   bool
}

// errStopped ends a run whose leases are gone or whose context is done: it records nothing.
var errStopped = errors.New("summary: run stopped")

func (s *Service) runClaimed(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	renewed := make(chan struct{})
	go s.renew(ctx, cancel, renewed)
	defer func() {
		cancel()
		<-renewed
		release, done := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		defer done()
		if err := s.store.Release(release, s.holder); err != nil {
			s.log.Error("AI summaries lease release failed", "error", apierr.Describe(err))
		}
	}()
	started := time.Now()
	r := &run{startedAt: s.clock.Now(), outcome: wire.SummaryRunOutcomeFailed}
	trigger := "?"
	if st, err := s.store.State(ctx); err == nil && st.LastTrigger != nil {
		trigger = string(*st.LastTrigger)
	}
	err := s.execute(ctx, r)
	switch {
	case err == nil:
	case errors.Is(err, errStopped) || errors.Is(err, errLeaseLost) || ctx.Err() != nil:
		s.log.Warn("AI summaries stopped: the lease is lost or the instance stops", "requests", r.requests)
		return
	default:
		r.outcome = wire.SummaryRunOutcomeFailed
		category := "INTERNAL"
		var p *persistenceError
		if errors.As(err, &p) {
			category = "PERSISTENCE"
		}
		r.errorLine = &category
		s.log.Error("AI summaries run failed", "error", apierr.Describe(err))
	}
	err = s.store.fenced(ctx, s.holder, s.clock.Now(), func(ctx context.Context) error {
		return s.store.finish(ctx, r.outcome, r.errorLine, r.generated, r.failed, r.requests, s.clock.Now())
	})
	if err != nil {
		s.log.Error("AI summaries result record unavailable", "error", apierr.Describe(err))
		return
	}
	budgetUsed := 0
	if st, err := s.store.State(ctx); err == nil {
		budgetUsed = st.BudgetUsed
	}
	s.log.Info("AI summaries "+string(r.outcome), "trigger", trigger, "generated", r.generated, "failed", r.failed,
		"requests", r.requests, "budgetUsed", budgetUsed, "budget", s.budget, "durationMs", time.Since(started).Milliseconds())
}

func (s *Service) execute(ctx context.Context, r *run) error {
	inputs, err := s.inputs.All(ctx)
	if err != nil {
		return err
	}
	if err := s.store.fenced(ctx, s.holder, s.clock.Now(), func(ctx context.Context) error {
		return s.store.plan(ctx, inputs, r.startedAt)
	}); err != nil {
		return err
	}
	if s.key == "" {
		return s.generate(ctx, "", r)
	}
	key, err := s.credentials.Value(ctx, s.key)
	if err != nil {
		return err
	}
	if key == nil {
		r.outcome = wire.SummaryRunOutcomeNoKey
		return nil
	}
	return s.generate(ctx, *key, r)
}

// generate sets the outcome; a provider failure stops the run without counting an attempt for the teacher.
func (s *Service) generate(ctx context.Context, key string, r *run) error {
	for {
		row, err := s.store.next(ctx, r.startedAt)
		if err != nil {
			return err
		}
		if row == nil {
			break
		}
		input, err := s.inputs.ForTeacher(ctx, row.isu)
		if err != nil {
			return err
		}
		if input == nil || input.Hash != row.inputHash || input.Count() != row.inputCount {
			if err := s.store.fenced(ctx, s.holder, s.clock.Now(), func(ctx context.Context) error {
				return s.store.planTeacher(ctx, row.isu, input, s.clock.Now())
			}); err != nil {
				return err
			}
			continue
		}
		var budget bool
		if err := s.store.fenced(ctx, s.holder, s.clock.Now(), func(ctx context.Context) error {
			budget, err = s.store.takeBudget(ctx, s.clock.Now())
			return err
		}); err != nil {
			return err
		}
		if !budget {
			r.outcome = wire.SummaryRunOutcomeBudgetExhausted
			return nil
		}
		if r.requests > 0 {
			if err := s.pause(ctx, s.delay); err != nil {
				return errStopped
			}
		}
		// The decision to pay: recorded only while both leases are held, checked again right before the call.
		if s.gate != nil && !s.gate.Held() {
			return errStopped
		}
		if err := s.store.fenced(ctx, s.holder, s.clock.Now(), func(ctx context.Context) error {
			if s.gate != nil {
				if err := s.gate.Fence(ctx); err != nil {
					return errStopped
				}
			}
			return s.store.markAttempt(ctx, row.isu, s.clock.Now())
		}); err != nil {
			return err
		}
		r.requests++
		resp, err := s.summarizer.Generate(ctx, key, buildRequest(*input))
		if err != nil {
			var failure *Failure
			if !errors.As(err, &failure) {
				return err
			}
			if ctx.Err() != nil {
				return errStopped
			}
			return s.stop(ctx, failure, r)
		}
		verdict := validate(resp, input.Count(), input.Coach)
		if verdict.Valid {
			var recorded bool
			if err := s.store.fenced(ctx, s.holder, s.clock.Now(), func(ctx context.Context) error {
				recorded, err = s.store.recordSuccess(ctx, row.isu, verdict, *input, cmp.Or(resp.Model, s.model), s.clock.Now())
				return err
			}); err != nil {
				return err
			}
			if recorded {
				r.generated++
			}
			if !r.keyUsed && s.key != "" {
				if err := s.credentials.RecordUse(ctx, s.key); err != nil {
					return err
				}
				r.keyUsed = true
			}
			continue
		}
		if err := s.store.fenced(ctx, s.holder, s.clock.Now(), func(ctx context.Context) error {
			return s.store.recordRejected(ctx, row.isu, verdict.Rejected, s.clock.Now())
		}); err != nil {
			return err
		}
		r.failed++
		s.log.Warn("AI summary rejected", "teacher", row.isu, "code", verdict.Rejected)
	}
	r.outcome = wire.SummaryRunOutcomeCompleted
	return nil
}

func (s *Service) stop(ctx context.Context, failure *Failure, r *run) error {
	switch failure.Category {
	case FailRateLimited:
		r.outcome = wire.SummaryRunOutcomeRateLimited
	case FailAuth:
		r.outcome = wire.SummaryRunOutcomeAuthFailed
	default:
		r.outcome = wire.SummaryRunOutcomeFailed
	}
	line := failure.Summary()
	r.errorLine = &line
	if failure.Category == FailAuth && s.key != "" {
		if err := s.credentials.RecordFailure(ctx, s.key, wire.ServiceCredentialStatusFailed, line); err != nil {
			return err
		}
	}
	s.log.Warn("AI summaries provider failed", "provider", s.provider, "outcome", string(r.outcome), "reason", line)
	return nil
}

// renew extends the work lease every LeaseRenewal and cancels the run once it is lost.
func (s *Service) renew(ctx context.Context, cancel context.CancelFunc, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(LeaseRenewal)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			held, err := s.store.Renew(ctx, s.holder, s.clock.Now())
			if err != nil {
				if ctx.Err() == nil {
					s.log.Warn("AI summaries lease renewal failed", "error", apierr.Describe(err))
				}
				continue
			}
			if !held {
				s.log.Warn("AI summaries lease lost")
				cancel()
				return
			}
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
