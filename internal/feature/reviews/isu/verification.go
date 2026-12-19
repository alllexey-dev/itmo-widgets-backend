package isu

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	credential = wire.ServiceCredentialIsuKeycloakIdentity
	batch      = 20
	// UnavailableDelay is how long due checks wait without a cookie or with an expired one.
	UnavailableDelay = 6 * time.Hour
	// FailureDelay is the wait after a failed login, and the first step of the backoff of a failed request.
	FailureDelay = 30 * time.Minute
	// MaxBackoff caps the backoff of a failed request.
	MaxBackoff = 24 * time.Hour
	// KeepAlive is how long the cookie may go without a login before maintenance logs in to renew it.
	KeepAlive    = 7 * 24 * time.Hour
	maxDoublings = 6
)

// Gate tells whether this instance may act in the world (it is the active instance). It reads memory only.
type Gate interface {
	Held() bool
}

// errStopped ends a run without touching the queues: the job was stopped or the instance lost the leader lease.
var errStopped = errors.New("isu: the run was stopped")

// errExpiredCookie is a stored cookie that is known not to sign in any more: no login is tried.
var errExpiredCookie = errors.New("isu: the cookie is expired")

// sessionUnavailable is a request without a session: every due check waits for delay.
type sessionUnavailable struct{ delay time.Duration }

func (e *sessionUnavailable) Error() string { return "ISU session unavailable" }

// Verifier checks whether the teacher of a review taught its author: some ISU flow has the teacher in its schedule
// and the author among its members; a coach of the sport catalog needs no ISU request (ADR 0037). It also checks
// pending FLOW links (the author is a member of the link's flow and the flow is small), and then fetches the member
// lists FLOW-link readers wait for. It runs as the ISU job, one run at a time and outside transactions, over the
// review queue, then the link queue, then the readers' queue. Without an ISU session the queues wait and the readers'
// one is dropped; ISU never rejects a review or a link.
type Verifier struct {
	client     Client
	creds      ports.CredentialStore
	rotation   ports.CredentialRotation
	cache      *Cache
	reviews    ports.ReviewVerificationQueue
	links      ports.FlowLinkIsuQueue
	readers    *Readers
	cfg        config.ISU
	clock      clock.Clock
	gate       Gate
	log        *slog.Logger
	kick       func()
	seeded     atomic.Bool
	sessionMu  sync.Mutex
	sessionVal *Session
}

func (v *Verifier) session() *Session {
	v.sessionMu.Lock()
	defer v.sessionMu.Unlock()
	return v.sessionVal
}

func (v *Verifier) setSession(s *Session) {
	v.sessionMu.Lock()
	v.sessionVal = s
	v.sessionMu.Unlock()
}

// runStats are the counters of one run, for its log line.
type runStats struct {
	checked, verified, unverified, linksApproved, linksHeld, postponed, requests, successes int
}

// act is the check before an action in the world: an ISU login or request.
func (v *Verifier) act(ctx context.Context) error {
	if ctx.Err() != nil || (v.gate != nil && !v.gate.Held()) {
		return errStopped
	}
	return nil
}

// seed writes ISU_KEYCLOAK_IDENTITY into the empty credential row once per process (Kotlin did it at startup).
func (v *Verifier) seed(ctx context.Context) error {
	if v.seeded.Load() {
		return nil
	}
	if v.cfg.KeycloakIdentity != "" {
		seed := v.cfg.KeycloakIdentity
		if err := v.creds.InitializeFromBootstrap(ctx, credential, &seed); err != nil {
			return err
		}
	}
	v.seeded.Store(true)
	return nil
}

// Run is one pass over the due queues (the ISU job); a seeded or replaced cookie is checked by a login even when
// nothing is due. Failures are logged here; the job itself never fails.
func (v *Verifier) Run(ctx context.Context) error {
	run := &runStats{}
	err := v.seed(ctx)
	if err == nil {
		err = v.execute(ctx, run)
	}
	switch {
	case errors.Is(err, errStopped) || ctx.Err() != nil:
		v.log.Info("ISU verification stopped")
	case err != nil:
		v.log.Error("ISU verification failed", "error", err.Error())
	}
	if run.checked+run.postponed+run.requests > 0 {
		v.log.Info("ISU verification", "checked", run.checked, "verified", run.verified, "unverified", run.unverified,
			"linksApproved", run.linksApproved, "linksHeld", run.linksHeld, "postponed", run.postponed, "requests", run.requests)
	}
	return nil
}

func (v *Verifier) execute(ctx context.Context, run *runStats) error {
	now := v.clock.Now()
	state, err := v.creds.State(ctx, credential)
	if err != nil {
		return err
	}
	probe := state.Present && state.Status == wire.ServiceCredentialStatusUnknown
	if !probe && !v.readers.hasWanted() {
		reviews, err := v.reviews.Due(ctx, now, 1)
		if err != nil {
			return err
		}
		links, err := v.links.Due(ctx, now, 1)
		if err != nil {
			return err
		}
		if len(reviews) == 0 && len(links) == 0 {
			return nil
		}
	}
	if probe {
		v.setSession(nil)
	}
	if going, err := v.ensureSession(ctx, run); !going || err != nil {
		return err
	}
	going, err := drain(ctx, func() ([]ports.VerificationTask, error) { return v.reviews.Due(ctx, v.clock.Now(), batch) },
		func(t ports.VerificationTask) dueKey { return dueKey{t.ReviewID, t.DueAt.UnixMicro()} },
		func(t ports.VerificationTask) (bool, error) { return v.verify(ctx, t, run) })
	if !going || err != nil {
		return err
	}
	going, err = drain(ctx, func() ([]ports.FlowLinkCheck, error) { return v.links.Due(ctx, v.clock.Now(), batch) },
		func(c ports.FlowLinkCheck) dueKey { return dueKey{c.RevisionID, c.DueAt.UnixMicro()} },
		func(c ports.FlowLinkCheck) (bool, error) { return v.checkLink(ctx, c, run) })
	if !going || err != nil {
		return err
	}
	if going, err = v.refreshReaders(ctx, run); !going || err != nil {
		return err
	}
	if run.successes > 0 {
		return v.creds.RecordUse(ctx, credential)
	}
	return nil
}

type dueKey struct {
	id    uuid.UUID
	dueAt int64
}

// drain checks each due time of a task once until the queue has nothing new; false when the run must stop.
func drain[T any](ctx context.Context, due func() ([]T, error), key func(T) dueKey, check func(T) (bool, error)) (bool, error) {
	done := map[dueKey]bool{}
	for {
		if ctx.Err() != nil {
			return false, errStopped
		}
		tasks, err := due()
		if err != nil {
			return false, err
		}
		var fresh []T
		for _, t := range tasks {
			if k := key(t); !done[k] {
				done[k] = true
				fresh = append(fresh, t)
			}
		}
		if len(fresh) == 0 {
			return true, nil
		}
		for _, t := range fresh {
			going, err := check(t)
			if !going || err != nil {
				return false, err
			}
		}
	}
}

// ensureSession is false when there is no session: checks due now wait 6 hours without a cookie or with an expired
// one and 30 minutes after another login failure, without counting an attempt.
func (v *Verifier) ensureSession(ctx context.Context, run *runStats) (bool, error) {
	if v.session() != nil {
		return true, nil
	}
	delay, err := v.login(ctx, run)
	if err != nil || delay == 0 {
		return err == nil, err
	}
	now := v.clock.Now()
	n, err := v.postponeAllDue(ctx, now, now.Add(delay))
	run.postponed += n
	return false, err
}

func (v *Verifier) postponeAllDue(ctx context.Context, now, until time.Time) (int, error) {
	v.readers.dropWanted()
	reviews, err := v.reviews.PostponeAllDue(ctx, now, until)
	if err != nil {
		return 0, err
	}
	links, err := v.links.PostponeAllDue(ctx, now, until)
	return reviews + links, err
}

// login opens a session under the rotation guard of the cookie (ports.CredentialRotation); zero on success, otherwise
// how long due checks wait.
func (v *Verifier) login(ctx context.Context, run *runStats) (time.Duration, error) {
	var opened *Session
	present, err := v.rotation.Rotate(ctx, credential,
		func(ctx context.Context, value string, state ports.ServiceCredentialState) (*string, *time.Time, error) {
			if state.Status == wire.ServiceCredentialStatusExpired {
				return nil, nil, errExpiredCookie
			}
			if err := v.act(ctx); err != nil {
				return nil, nil, err
			}
			run.requests++
			s, err := v.client.Login(ctx, value)
			if err != nil {
				return nil, nil, err
			}
			opened = s
			return s.RotatedIdentity, s.RotatedExpiresAt, nil
		})
	var failure *Failure
	switch {
	case errors.Is(err, errExpiredCookie):
		return UnavailableDelay, nil
	case errors.As(err, &failure):
		if err := v.creds.RecordFailure(ctx, credential, failure.CredentialStatus(), failure.Summary()); err != nil {
			return 0, err
		}
		v.log.Warn("ISU login failed: " + failure.Summary())
		if failure.Category == Expired {
			return UnavailableDelay, nil
		}
		return FailureDelay, nil
	case err != nil:
		return 0, err
	case !present:
		return UnavailableDelay, nil
	}
	v.setSession(opened)
	return 0, nil
}

// verify checks one review; false when the run must stop.
func (v *Verifier) verify(ctx context.Context, task ports.VerificationTask, run *runStats) (bool, error) {
	return v.attempt(ctx, run, "a review", task.Attempts,
		func(until time.Time) (bool, error) { return v.reviews.Postpone(ctx, task, until, true) },
		func(now time.Time) error {
			coach, err := v.reviews.IsSportTeacher(ctx, task)
			if err != nil {
				return err
			}
			if coach {
				marked, err := v.reviews.MarkSportTeacher(ctx, task, now)
				if marked {
					run.verified++
				}
				return err
			}
			today := clock.Today(fixed(now))
			flows, err := v.reviews.Candidates(ctx, task)
			if err != nil {
				return err
			}
			for _, flow := range flows {
				teachers, err := v.cache.Teachers(ctx, flow, now)
				if err != nil {
					return err
				}
				if teachers == nil {
					if teachers, err = request(ctx, v, run, func(s *Session) ([]int, error) { return v.client.Teachers(ctx, s, flow) }); err != nil {
						return err
					}
					if err := v.cache.SaveTeachers(ctx, flow, teachers, now); err != nil {
						return err
					}
				}
				if !slices.Contains(teachers, task.TeacherISU) {
					continue
				}
				member, err := v.cache.IsMember(ctx, flow, task.AuthorISU, now)
				if err != nil {
					return err
				}
				if member == nil {
					members, err := request(ctx, v, run, func(s *Session) ([]ports.FlowMember, error) { return v.client.Members(ctx, s, flow, today) })
					if err != nil {
						return err
					}
					if err := v.cache.SaveMembers(ctx, flow, members, now); err != nil {
						return err
					}
					listed := slices.ContainsFunc(members, func(m ports.FlowMember) bool { return m.ISU == task.AuthorISU })
					member = &listed
				}
				if *member {
					marked, err := v.reviews.MarkVerified(ctx, task, flow, now)
					if marked {
						run.verified++
					}
					return err
				}
			}
			marked, err := v.reviews.MarkUnverified(ctx, task, now)
			if marked {
				run.unverified++
			}
			return err
		})
}

// checkLink approves the link when ISU lists its author among at most FlowLinkMaxMembers members of its flow;
// otherwise, an unknown flow (no members) included, the link waits for a moderator. False when the run must stop.
func (v *Verifier) checkLink(ctx context.Context, task ports.FlowLinkCheck, run *runStats) (bool, error) {
	return v.attempt(ctx, run, "a flow link", task.Attempts,
		func(until time.Time) (bool, error) { return v.links.Postpone(ctx, task, until) },
		func(now time.Time) error {
			members, err := v.members(ctx, run, task.FlowID, now)
			if err != nil {
				return err
			}
			if slices.Contains(members, task.AuthorISU) && len(members) <= v.cfg.FlowLinkMaxMembers {
				approved, err := v.links.Approve(ctx, task, len(members))
				if approved {
					run.linksApproved++
				}
				return err
			}
			held, err := v.links.LeaveToModerators(ctx, task)
			if held {
				run.linksHeld++
			}
			return err
		})
}

// refreshReaders fetches the queued member lists, each once, and hands each to a read waiting for it; a failed one
// waits for the next read. False when the run must stop.
func (v *Verifier) refreshReaders(ctx context.Context, run *runStats) (bool, error) {
	for {
		flows := v.readers.take(readerFetchSize)
		if len(flows) == 0 {
			return true, nil
		}
		for i, flow := range flows {
			var fetched []int
			ok := false
			going, err := v.attempt(ctx, run, "flow members", 0,
				func(time.Time) (bool, error) { return false, nil },
				func(now time.Time) error {
					members, err := v.members(ctx, run, flow, now)
					fetched, ok = members, err == nil
					return err
				})
			v.readers.fetched(flow, fetched, ok)
			if !going || err != nil {
				for _, rest := range flows[i+1:] {
					v.readers.fetched(rest, nil, false)
				}
				return false, err
			}
		}
	}
}

func (v *Verifier) members(ctx context.Context, run *runStats, flow int64, now time.Time) ([]int, error) {
	members, err := v.cache.Members(ctx, flow, now)
	if err != nil || members != nil {
		return members, err
	}
	today := clock.Today(fixed(now))
	roster, err := request(ctx, v, run, func(s *Session) ([]ports.FlowMember, error) { return v.client.Members(ctx, s, flow, today) })
	if err != nil {
		return nil, err
	}
	return memberIDs(roster), v.cache.SaveMembers(ctx, flow, roster, now)
}

func memberIDs(members []ports.FlowMember) []int {
	out := make([]int, len(members))
	for i, m := range members {
		out[i] = m.ISU
	}
	return out
}

// attempt runs one check. Without a session every due task waits; a failed request moves only this task with an
// attempt by the backoff. False when the run must stop; an error only when it must stop because of one.
func (v *Verifier) attempt(ctx context.Context, run *runStats, what string, attempts int,
	postpone func(until time.Time) (bool, error), check func(now time.Time) error,
) (bool, error) {
	now := v.clock.Now()
	run.checked++
	err := check(now)
	if err == nil {
		return true, nil
	}
	var unavailable *sessionUnavailable
	var failure *Failure
	switch {
	case errors.Is(err, errStopped) || ctx.Err() != nil:
		return false, errStopped
	case errors.As(err, &unavailable):
		n, err := v.postponeAllDue(ctx, now, now.Add(unavailable.delay))
		run.postponed += n
		return false, err
	case errors.As(err, &failure):
		if err := v.creds.RecordFailure(ctx, credential, wire.ServiceCredentialStatusFailed, failure.Summary()); err != nil {
			return false, err
		}
		v.log.Warn("ISU request failed: " + failure.Summary())
		moved, err := postpone(now.Add(backoff(attempts)))
		if moved {
			run.postponed++
		}
		if err != nil {
			return false, err
		}
		return failure.Category == Mapping, nil
	default:
		v.log.Error("ISU verification of "+what+" failed", "error", err.Error())
		if moved, err := postpone(now.Add(backoff(attempts))); err == nil && moved {
			run.postponed++
		}
		return false, nil
	}
}

// request runs one ISU request; a lost session gets one new login and one retry, a second loss is a failure of the
// request.
func request[T any](ctx context.Context, v *Verifier, run *runStats, call func(*Session) (T, error)) (T, error) {
	var zero T
	s, err := v.activeSession(ctx, run)
	if err != nil {
		return zero, err
	}
	run.requests++
	result, err := call(s)
	var failure *Failure
	if errors.As(err, &failure) && failure.Category == SessionLost {
		v.setSession(nil)
		if s, err = v.activeSession(ctx, run); err != nil {
			return zero, err
		}
		run.requests++
		result, err = call(s)
	}
	if err != nil {
		return zero, err
	}
	run.successes++
	return result, nil
}

func (v *Verifier) activeSession(ctx context.Context, run *runStats) (*Session, error) {
	if err := v.act(ctx); err != nil {
		return nil, err
	}
	if s := v.session(); s != nil {
		return s, nil
	}
	delay, err := v.login(ctx, run)
	if err != nil {
		return nil, err
	}
	if delay != 0 {
		return nil, &sessionUnavailable{delay: delay}
	}
	return v.session(), nil
}

// Maintain is the nightly maintenance (J19): stale lists are purged, and the cookie is renewed by a login when it has
// not been for a week, so it never expires unused.
func (v *Verifier) Maintain(ctx context.Context) error {
	if err := v.maintain(ctx); err != nil && !errors.Is(err, errStopped) && ctx.Err() == nil {
		v.log.Error("ISU maintenance failed", "error", err.Error())
	}
	return nil
}

func (v *Verifier) maintain(ctx context.Context) error {
	if err := v.seed(ctx); err != nil {
		return err
	}
	now := v.clock.Now()
	if err := v.cache.Purge(ctx, now); err != nil {
		return err
	}
	state, err := v.creds.State(ctx, credential)
	if err != nil {
		return err
	}
	if !state.Present || state.Status == wire.ServiceCredentialStatusExpired {
		return nil
	}
	if state.LastRenewedAt != nil && state.LastRenewedAt.After(now.Add(-KeepAlive)) {
		return nil
	}
	v.setSession(nil)
	_, err = v.login(ctx, &runStats{})
	return err
}

// CredentialReplaced implements ports.CredentialReplacedListener: a new cookie drops the session and queues every
// pending review and waiting link check now.
func (v *Verifier) CredentialReplaced(ctx context.Context, replaced wire.ServiceCredential) error {
	if replaced != credential {
		return nil
	}
	v.setSession(nil)
	now := v.clock.Now()
	if _, err := v.reviews.RescheduleAllPending(ctx, now); err != nil {
		return err
	}
	if _, err := v.links.RescheduleAllPending(ctx, now); err != nil {
		return err
	}
	v.kick()
	return nil
}

func backoff(attempts int) time.Duration {
	return min(MaxBackoff, FailureDelay*time.Duration(int64(1)<<min(attempts, maxDoublings)))
}

// fixed is a clock stopped at t, for the day of the run's instant.
type fixed time.Time

func (f fixed) Now() time.Time { return time.Time(f) }
