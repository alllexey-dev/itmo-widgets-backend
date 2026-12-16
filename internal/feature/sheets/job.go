package sheets

import (
	"bytes"
	"context"
	"log/slog"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// JobName is the analysis job: the Kotlin SheetRuleJob tick, also started by a request (its kick).
const JobName = "sheets.rules"

// tick is the Kotlin fixed delay and initial delay of the tick.
const tick = 60 * time.Second

// Lease is the leader lease as the job sees it: Held is the in-memory check before each analyzer call, Fence fails a
// transaction once the lease is gone.
type Lease interface {
	Held() bool
	Fence(ctx context.Context) error
}

// job works through queued sheets one at a time under the work lease on sheet_rule_state. For each sheet: is it
// still shared with a flow or everybody, then fingerprint; an unchanged structure keeps the stored verdict, and only a
// changed one or none at all spends an analyze of the day budget. A sheet is tried at most once per run; the minute
// tick retries what is left. Logs carry counters and reason codes only.
type job struct {
	st       *store
	db       *db.DB
	analyzer Analyzer
	links    ports.SharedLinks
	clock    clock.Clock
	log      *slog.Logger
	holder   string
	lease    Lease
	enabled  bool
}

type run struct {
	startedAt                                                  time.Time
	ready, confirmed, insufficient, failed, deferred, analyses int
}

// Run is one tick: when some sheet waits and the work lease is free, a run over the queue.
func (j *job) Run(ctx context.Context) error {
	if !j.enabled || !j.held() {
		return nil
	}
	waiting, err := j.st.hasWork(ctx)
	if err != nil || !waiting {
		return err
	}
	claimed, err := j.st.claim(ctx, j.holder, j.clock.Now())
	if err != nil || !claimed {
		return err
	}
	j.runClaimed(ctx)
	return nil
}

func (j *job) runClaimed(ctx context.Context) {
	started := time.Now()
	r := &run{startedAt: j.clock.Now()}
	defer func() {
		// The lease goes back even when the run was stopped.
		if err := j.st.release(context.WithoutCancel(ctx), j.holder); err != nil {
			j.log.Error("Sheet rules lease release failed: " + apierr.Describe(err))
		}
		j.log.Info("Sheet rules run", "ready", r.ready, "confirmed", r.confirmed, "insufficient", r.insufficient,
			"failed", r.failed, "deferred", r.deferred, "analyses", r.analyses,
			"durationMs", time.Since(started).Milliseconds())
	}()
	for {
		more, err := j.process(ctx, r)
		if err != nil {
			j.log.Error("Sheet rules run failed: " + apierr.Describe(err))
			return
		}
		if !more {
			return
		}
	}
}

func (j *job) held() bool { return j.lease == nil || j.lease.Held() }

func (j *job) fence(ctx context.Context) error {
	if j.lease == nil {
		return nil
	}
	return j.lease.Fence(ctx)
}

// process is one sheet; false when the run stops.
func (j *job) process(ctx context.Context, r *run) (bool, error) {
	now := j.clock.Now()
	budget, err := j.st.hasBudget(ctx, now)
	if err != nil {
		return false, err
	}
	if !budget {
		return false, j.st.deferAllPending(ctx, reasonBudgetExhausted, now)
	}
	row, err := j.st.next(ctx, r.startedAt)
	if err != nil || row == nil {
		return false, err
	}
	id := row.SheetID
	if !j.held() {
		return false, nil
	}
	var renewed, marked bool
	err = j.db.InNewTx(ctx, func(ctx context.Context) error {
		if err := j.fence(ctx); err != nil {
			return err
		}
		var err error
		if renewed, err = j.st.renew(ctx, j.holder, now); err != nil || !renewed {
			return err
		}
		marked, err = j.st.markRunning(ctx, id, now)
		return err
	})
	if err != nil {
		return false, err
	}
	if !renewed {
		// Another instance took the work lease over: its run owns the queue now.
		j.log.Warn("Sheet rules work lease lost")
		return false, nil
	}
	if !marked {
		return true, nil
	}
	shared, err := j.links.IsShared(ctx, googleSheetURL(id))
	if err != nil {
		return false, j.abandon(ctx, id, err)
	}
	if !shared {
		r.failed++
		return true, j.st.recordFailed(ctx, id, reasonNotShared, j.clock.Now())
	}

	if !j.held() {
		return false, j.abandon(ctx, id, nil)
	}
	fp := j.analyzer.Call(ctx, OpFingerprint, id)
	if ctx.Err() != nil {
		return false, j.abandon(ctx, id, nil)
	}
	if fp.Failure != "" {
		return j.failed(ctx, r, id, fp.Failure, row.Fingerprint != nil)
	}
	if row.Fingerprint != nil && fp.Fingerprint == *row.Fingerprint {
		r.confirmed++
		return true, j.st.confirm(ctx, id, j.clock.Now())
	}
	if row.Fingerprint != nil {
		if err := j.st.clearVerdict(ctx, id, j.clock.Now()); err != nil {
			return false, err
		}
	}
	if !j.held() {
		return false, j.abandon(ctx, id, nil)
	}
	var took bool
	err = j.db.InNewTx(ctx, func(ctx context.Context) error {
		if err := j.fence(ctx); err != nil {
			return err
		}
		var err error
		took, err = j.st.takeBudget(ctx, j.clock.Now())
		return err
	})
	if err != nil {
		return false, j.abandon(ctx, id, err)
	}
	if !took {
		r.deferred++
		return false, j.st.deferRow(ctx, id, reasonBudgetExhausted, j.clock.Now())
	}
	r.analyses++
	if !j.held() {
		return false, j.abandon(ctx, id, nil)
	}
	result := j.analyzer.Call(ctx, OpAnalyze, id)
	if ctx.Err() != nil {
		return false, j.abandon(ctx, id, nil)
	}
	switch {
	case result.Failure == statusInsufficient:
		r.insufficient++
		return true, j.st.recordInsufficient(ctx, id, fp.Fingerprint, j.clock.Now())
	case result.Failure != "":
		return j.failed(ctx, r, id, result.Failure, false)
	}
	var b bytes.Buffer
	result.Rule.encode(&b)
	text := b.String()
	if rejection := rejectRule(result.Rule, utf16Length(text)); rejection != "" {
		j.log.Warn("Sheet analyzer rule rejected: " + rejection)
		r.failed++
		return true, j.st.recordAttempt(ctx, id, reasonInvalidRule, j.clock.Now())
	}
	r.ready++
	return true, j.st.recordReady(ctx, id, text, result.Fingerprint, j.clock.Now())
}

// failed: busy or unreachable, the sheet waits without an attempt and the run stops. A closed, missing or too large
// sheet fails for now. Anything else costs an attempt, unless it was the check of a stored verdict, which then stays.
func (j *job) failed(ctx context.Context, r *run, id, code string, hasVerdict bool) (bool, error) {
	now := j.clock.Now()
	switch code {
	case statusBusy, statusUnavailable:
		r.deferred++
		return false, j.st.deferRow(ctx, id, code, now)
	case statusClosed, statusNotFound, statusTooLarge:
		r.failed++
		return true, j.st.recordFailed(ctx, id, code, now)
	}
	r.failed++
	if hasVerdict {
		return true, j.st.restore(ctx, id, code, now)
	}
	return true, j.st.recordAttempt(ctx, id, code, now)
}

// abandon puts a sheet the run stops on back in the queue as it was, so the next run takes it again; cause is the
// error that stopped the run, if any.
func (j *job) abandon(ctx context.Context, id string, cause error) error {
	if err := j.st.unmark(context.WithoutCancel(ctx), id, j.clock.Now()); err != nil && cause == nil {
		return err
	}
	return cause
}
