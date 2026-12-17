// Package leader is the leader lease: the one row job_leader(id, holder, fencing_token, expires_at) that says which
// process does the background work (docs/go-rewrite/multi-node.md, "Leader lease").
//
// An instance is active only while its local database is a primary and it holds the lease:
//   - it takes the row only when the row has expired, and the fencing token grows by one with every new holder;
//   - it renews every 10 s for 30 s, matching its own holder and token; zero rows means the lease is gone;
//   - without a successful renewal for 20 s it demotes itself, 10 s before anyone else can take the row;
//   - on shutdown it stops its jobs first and then releases the row, so the next instance starts within seconds.
//
// All times in the row are the database clock; the self-demotion uses the local monotonic clock, so neither depends
// on the wall clocks of two hosts agreeing.
//
// Held is the cheap in-memory check before an action in the world. Fence is the check inside a transaction: the
// write that starts a side effect calls it, so an instance that lost the lease without noticing cannot act. On a
// single host the only process always holds the lease; the cost is one small UPDATE every 10 s.
package leader

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
)

// Options are the lease timings. The zero value of a field means its default.
type Options struct {
	Term        time.Duration // how long a renewal lasts: 30 s
	RenewEvery  time.Duration // 10 s
	DemoteAfter time.Duration // self-demotion without a renewal: 20 s
	CheckEvery  time.Duration // how often a standby looks at the row: 3 s
	RetryEvery  time.Duration // how soon a failed renewal is repeated: 2 s
	QueryLimit  time.Duration // the deadline of one lease statement: 5 s
}

func (o Options) withDefaults() Options {
	def := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&o.Term, 30*time.Second)
	def(&o.RenewEvery, 10*time.Second)
	def(&o.DemoteAfter, 20*time.Second)
	def(&o.CheckEvery, 3*time.Second)
	def(&o.RetryEvery, 2*time.Second)
	def(&o.QueryLimit, 5*time.Second)
	return o
}

// ErrNotLeader is returned by Fence when this instance does not hold the lease.
var ErrNotLeader = errors.New("leader: this instance does not hold the lease")

// ErrNoTable is returned by Step when job_leader does not exist yet: the schema is older than V44. The instance
// that finds it migrates first (the migration runner has its own lock) and then takes the lease.
var ErrNoTable = errors.New("leader: the job_leader table does not exist")

// State is a snapshot for /api/health, logs and the admin view.
type State struct {
	Node       string
	Holder     string // this instance: "<node>/<random>"
	Held       bool
	Token      int64 // the fencing token of this instance's term; 0 when it never held the lease
	InRecovery bool  // the local database was a replica at the last look
	Since      time.Time
}

// Lease is this instance's side of the leader lease.
type Lease struct {
	db     *db.DB
	node   string
	holder string
	opt    Options
	log    *slog.Logger

	mu         sync.Mutex
	held       bool
	token      int64
	renewedAt  time.Time // local time of the last successful take or renewal
	inRecovery bool
	since      time.Time
	onAcquire  []func()
	onLose     []func()
}

// New is a lease for the instance of node. The holder id is the node name with a random suffix, so two processes
// of one node (an old and a new container during a deploy) are different holders.
func New(d *db.DB, node string, opt Options, log *slog.Logger) *Lease {
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	if len(node) > 100 {
		node = node[:100]
	}
	if log == nil {
		log = slog.Default()
	}
	return &Lease{db: d, node: node, holder: node + "/" + hex.EncodeToString(suffix), opt: opt.withDefaults(), log: log, since: time.Now()}
}

// OnAcquire registers fn to run when this instance takes the lease; OnLose when it loses or releases it. Both run
// on the goroutine that noticed the change and must not block for long. Register before Run.
func (l *Lease) OnAcquire(fn func()) { l.onAcquire = append(l.onAcquire, fn) }

// OnLose registers fn to run when this instance stops being the leader.
func (l *Lease) OnLose(fn func()) { l.onLose = append(l.onLose, fn) }

// Holder is this instance's holder id.
func (l *Lease) Holder() string { return l.holder }

// Held reports whether this instance is the leader right now: it took or renewed the lease less than DemoteAfter
// ago. It reads memory only.
func (l *Lease) Held() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.heldLocked(time.Now())
}

func (l *Lease) heldLocked(now time.Time) bool {
	return l.held && now.Sub(l.renewedAt) < l.opt.DemoteAfter
}

// Token is the fencing token of the current term, and whether the lease is held.
func (l *Lease) Token() (int64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.token, l.heldLocked(time.Now())
}

// State is a snapshot of the lease.
func (l *Lease) State() State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return State{Node: l.node, Holder: l.holder, Held: l.heldLocked(time.Now()), Token: l.token, InRecovery: l.inRecovery, Since: l.since}
}

// Fence fails with ErrNotLeader unless the row still names this instance and its token. It must run inside the
// transaction that records the decision to act (db.MustTx): it locks the row FOR SHARE until that transaction ends,
// so nobody takes the lease in between. Keep such transactions short: a renewal waits for them.
func (l *Lease) Fence(ctx context.Context) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	token, held := l.Token()
	if !held {
		return ErrNotLeader
	}
	var one int
	err := l.db.Q(ctx).QueryRow(ctx, `SELECT 1 FROM job_leader
		WHERE id = 1 AND holder = $1 AND fencing_token = $2 AND expires_at > now() FOR SHARE`, l.holder, token).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotLeader
	}
	if err != nil {
		return fmt.Errorf("leader: fence: %w", err)
	}
	return nil
}

// Run keeps the lease until ctx is done: a standby looks at the row every CheckEvery, the leader renews every
// RenewEvery. It does not release the lease when it returns: the caller stops its jobs first and then calls Release.
func (l *Lease) Run(ctx context.Context) {
	tick := min(l.opt.RetryEvery, l.opt.CheckEvery, time.Second)
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	next := time.Now()
	for {
		now := time.Now()
		if !now.Before(next) {
			wasHeld := l.Held()
			err := l.Step(ctx)
			switch {
			case err != nil && wasHeld:
				next = time.Now().Add(l.opt.RetryEvery)
			case l.Held():
				next = time.Now().Add(l.opt.RenewEvery)
			default:
				next = time.Now().Add(l.opt.CheckEvery)
			}
			if err != nil && ctx.Err() == nil && !errors.Is(err, ErrNoTable) {
				l.log.Warn("leader lease step failed", "node", l.node, "error", err.Error())
			}
		}
		l.demoteIfOverdue()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Step does one round: renews the lease when it is held, tries to take it otherwise. A replica never takes it and
// gives it up at once.
func (l *Lease) Step(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(db.NoTx(ctx), l.opt.QueryLimit)
	defer cancel()
	recovering, err := l.db.InRecovery(ctx)
	if err != nil {
		l.demoteIfOverdue()
		return fmt.Errorf("leader: look at the database role: %w", err)
	}
	l.mu.Lock()
	l.inRecovery = recovering
	held, token := l.held, l.token
	l.mu.Unlock()
	if recovering {
		if held {
			l.lose("the local database became a replica")
		}
		return nil
	}
	if held {
		return l.renew(ctx, token)
	}
	return l.take(ctx)
}

func (l *Lease) take(ctx context.Context) error {
	started := time.Now()
	var token int64
	err := l.db.Pool().QueryRow(ctx, `UPDATE job_leader
		SET holder = $1, fencing_token = fencing_token + 1, expires_at = now() + make_interval(secs => $2)
		WHERE id = 1 AND expires_at < now() RETURNING fencing_token`, l.holder, l.opt.Term.Seconds()).Scan(&token)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // somebody else holds it
	}
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "42P01" {
			return ErrNoTable
		}
		return fmt.Errorf("leader: take: %w", err)
	}
	l.mu.Lock()
	l.held, l.token, l.renewedAt, l.since = true, token, started, time.Now()
	hooks := l.onAcquire
	l.mu.Unlock()
	l.log.Info("leader lease taken", "node", l.node, "holder", l.holder, "fencingToken", token)
	for _, fn := range hooks {
		fn()
	}
	return nil
}

func (l *Lease) renew(ctx context.Context, token int64) error {
	started := time.Now()
	tag, err := l.db.Pool().Exec(ctx, `UPDATE job_leader SET expires_at = now() + make_interval(secs => $3)
		WHERE id = 1 AND holder = $1 AND fencing_token = $2`, l.holder, token, l.opt.Term.Seconds())
	if err != nil {
		l.demoteIfOverdue()
		return fmt.Errorf("leader: renew: %w", err)
	}
	if tag.RowsAffected() == 0 {
		l.lose("the row names another holder")
		return nil
	}
	l.mu.Lock()
	// Measured from before the statement: the row cannot expire earlier than Term after that moment.
	if l.held && l.token == token {
		l.renewedAt = started
	}
	l.mu.Unlock()
	return nil
}

func (l *Lease) demoteIfOverdue() {
	l.mu.Lock()
	overdue := l.held && !l.heldLocked(time.Now())
	l.mu.Unlock()
	if overdue {
		l.lose("no renewal within the demotion time")
	}
}

// reasonReleased is the lease given up on shutdown: not a loss, so it is logged at info.
const reasonReleased = "released"

func (l *Lease) lose(reason string) {
	l.mu.Lock()
	if !l.held {
		l.mu.Unlock()
		return
	}
	l.held = false
	l.since = time.Now()
	token := l.token
	hooks := l.onLose
	l.mu.Unlock()
	if reason == reasonReleased {
		l.log.Info("leader lease released", "node", l.node, "holder", l.holder, "fencingToken", token)
	} else {
		l.log.Warn("leader lease lost", "node", l.node, "holder", l.holder, "fencingToken", token, "reason", reason)
	}
	for _, fn := range hooks {
		fn()
	}
}

// Release gives the lease up so that the next instance takes it at once. Call it after the jobs have stopped. It
// is a no-op for an instance that does not hold the lease.
func (l *Lease) Release(ctx context.Context) error {
	l.mu.Lock()
	held, token := l.held, l.token
	l.mu.Unlock()
	if !held {
		return nil
	}
	l.lose(reasonReleased)
	ctx, cancel := context.WithTimeout(db.NoTx(context.WithoutCancel(ctx)), l.opt.QueryLimit)
	defer cancel()
	if _, err := l.db.Pool().Exec(ctx, `UPDATE job_leader SET expires_at = now()
		WHERE id = 1 AND holder = $1 AND fencing_token = $2`, l.holder, token); err != nil {
		return fmt.Errorf("leader: release: %w", err)
	}
	return nil
}
