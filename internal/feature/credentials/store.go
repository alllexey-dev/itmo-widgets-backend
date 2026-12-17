package credentials

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// credentialInfo is what the Kotlin enum ServiceCredential says about each key.
type credentialInfo struct {
	kind wire.ServiceCredentialKind
	// replaceable: an admin may replace the value; the others are issued by a refresh.
	replaceable bool
	// expiresSoonWithin is how long before expires_at the credential counts as expiring soon; 0 never does.
	expiresSoonWithin time.Duration
}

// credentials is every key in the order of the Kotlin enum, the order of States.
var credentials = []wire.ServiceCredential{
	wire.ServiceCredentialMyItmoRefreshToken,
	wire.ServiceCredentialMyItmoAccessToken,
	wire.ServiceCredentialMyItmoIdToken,
	wire.ServiceCredentialIsuKeycloakIdentity,
	wire.ServiceCredentialGeminiApiKey,
}

var infos = map[wire.ServiceCredential]credentialInfo{
	wire.ServiceCredentialMyItmoRefreshToken:  {wire.ServiceCredentialKindRefreshToken, true, 24 * time.Hour},
	wire.ServiceCredentialMyItmoAccessToken:   {wire.ServiceCredentialKindAccessToken, false, 0},
	wire.ServiceCredentialMyItmoIdToken:       {wire.ServiceCredentialKindIdToken, false, 0},
	wire.ServiceCredentialIsuKeycloakIdentity: {wire.ServiceCredentialKindCookie, true, 14 * 24 * time.Hour},
	wire.ServiceCredentialGeminiApiKey:        {wire.ServiceCredentialKindApiKey, true, 0},
}

// myItmoCredentials are the three rows one My ITMO refresh writes together.
var myItmoCredentials = []wire.ServiceCredential{
	wire.ServiceCredentialMyItmoRefreshToken,
	wire.ServiceCredentialMyItmoAccessToken,
	wire.ServiceCredentialMyItmoIdToken,
}

// Kind is the kind of credential (admin shows it).
func Kind(c wire.ServiceCredential) wire.ServiceCredentialKind { return infos[c].kind }

// Replaceable reports whether an admin may replace the value of c.
func Replaceable(c wire.ServiceCredential) bool { return infos[c].replaceable }

// ExpiresSoonWithin is how long before its expiry c counts as expiring soon; false for a credential without a window.
func ExpiresSoonWithin(c wire.ServiceCredential) (time.Duration, bool) {
	w := infos[c].expiresSoonWithin
	return w, w > 0
}

const (
	// errorLength is the width of service_credentials.last_error.
	errorLength = 300
	// seedLifetime is the assumed expiry of a seeded or replaced My ITMO refresh token: the client needs one to try
	// a refresh, as the previous bootstrap did.
	seedLifetime = 30 * 24 * time.Hour
)

// errRowMissing is a schema without a row of a credential: every row is created by V8 and V10.
var errRowMissing = errors.New("credentials: a service credential row is missing")

// row is one service_credentials row. Its value never leaves the store except through Value and the My ITMO
// snapshot, and String hides it.
type row struct {
	key           wire.ServiceCredential
	value         *string
	expiresAt     *time.Time
	status        wire.ServiceCredentialStatus
	lastUsedAt    *time.Time
	lastRenewedAt *time.Time
	lastErrorAt   *time.Time
	lastError     *string
	updatedAt     time.Time
	updatedBy     *uuid.UUID
	updatedSource *wire.CredentialSource
}

func (r row) String() string { return "ServiceCredentialRow(" + string(r.key) + ", redacted)" }

// GoString keeps %#v as safe as %v.
func (r row) GoString() string { return r.String() }

// store writes value (a blank one clears the row) with its expiry and source, as ServiceCredentialEntity.store: a
// stored value leaves MISSING as UNKNOWN, the caller sets any other status.
func (r *row) store(value *string, expiresAt *time.Time, source wire.CredentialSource, by *uuid.UUID, now time.Time) {
	var stored *string
	if value != nil && strings.TrimSpace(*value) != "" {
		v := *value
		stored = &v
	}
	r.value = stored
	if stored == nil {
		r.status = wire.ServiceCredentialStatusMissing
		r.expiresAt = nil
		r.updatedSource = nil
		r.updatedBy = nil
	} else {
		if r.status == wire.ServiceCredentialStatusMissing {
			r.status = wire.ServiceCredentialStatusUnknown
		}
		r.expiresAt = expiresAt
		r.updatedSource = &source
		r.updatedBy = by
	}
	r.updatedAt = now
}

func (r row) state() ports.ServiceCredentialState {
	return ports.ServiceCredentialState{
		Credential:        r.key,
		Kind:              Kind(r.key),
		Replaceable:       Replaceable(r.key),
		ExpiresSoonWithin: infos[r.key].expiresSoonWithin,
		Present:           r.value != nil,
		Status:            r.status,
		ExpiresAt:         r.expiresAt,
		LastUsedAt:        r.lastUsedAt,
		LastRenewedAt:     r.lastRenewedAt,
		LastErrorAt:       r.lastErrorAt,
		LastError:         r.lastError,
		UpdatedAt:         r.updatedAt,
		UpdatedBy:         r.updatedBy,
		UpdatedSource:     r.updatedSource,
	}
}

func (r row) equal(o row) bool {
	return r.key == o.key && eqPtr(r.value, o.value) && eqTime(r.expiresAt, o.expiresAt) && r.status == o.status &&
		eqTime(r.lastUsedAt, o.lastUsedAt) && eqTime(r.lastRenewedAt, o.lastRenewedAt) &&
		eqTime(r.lastErrorAt, o.lastErrorAt) && eqPtr(r.lastError, o.lastError) && r.updatedAt.Equal(o.updatedAt) &&
		eqPtr(r.updatedBy, o.updatedBy) && eqPtr(r.updatedSource, o.updatedSource)
}

func eqPtr[T comparable](a, b *T) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func eqTime(a, b *time.Time) bool { return a == nil && b == nil || a != nil && b != nil && a.Equal(*b) }

// tokenSnapshot is the three My ITMO rows in one read (Kotlin MyItmoTokenSnapshot); zero expiries are unknown.
type tokenSnapshot struct {
	accessToken      *string
	accessExpiresAt  time.Time
	refreshToken     *string
	refreshExpiresAt time.Time
	idToken          *string
}

func (tokenSnapshot) String() string { return "MyItmoTokenSnapshot(redacted)" }

// GoString keeps %#v as safe as %v.
func (s tokenSnapshot) GoString() string { return s.String() }

// tokenSet is one complete token bundle as ITMO.ID issues it (Kotlin TokenSet).
type tokenSet struct {
	accessToken      string
	accessExpiresAt  time.Time
	refreshToken     string
	refreshExpiresAt time.Time
	idToken          string
}

func (tokenSet) String() string { return "TokenSet(redacted)" }

// GoString keeps %#v as safe as %v.
func (s tokenSet) GoString() string { return s.String() }

// Store is the only reader and writer of service_credentials (Kotlin ServiceCredentialStore). Every call commits in
// its own short transaction, independently of the caller's; no lock outlives a call, and no value appears in a log
// or an error.
type Store struct {
	db    *db.DB
	clock clock.Clock
	audit *audit.Writer
	// listeners hears replacements after they commit; looked up at the call, so a listener built after this module
	// is still heard.
	listeners func() []ports.CredentialReplacedListener
}

// NewStore is the store on d.
func NewStore(d *db.DB, c clock.Clock, w *audit.Writer, listeners func() []ports.CredentialReplacedListener) *Store {
	return &Store{db: d, clock: c, audit: w, listeners: listeners}
}

var _ ports.CredentialStore = (*Store)(nil)

func (s *Store) now() time.Time { return s.clock.Now().UTC().Truncate(time.Microsecond) }

const rowColumns = `key, value, expires_at, status, last_used_at, last_renewed_at, last_error_at, last_error,
	updated_at, updated_by, updated_source`

func scanRow(scan func(...any) error) (row, error) {
	var r row
	var key, status string
	var source *string
	if err := scan(&key, &r.value, &r.expiresAt, &status, &r.lastUsedAt, &r.lastRenewedAt, &r.lastErrorAt,
		&r.lastError, &r.updatedAt, &r.updatedBy, &source); err != nil {
		return row{}, err
	}
	r.key = wire.ServiceCredential(key)
	r.status = wire.ServiceCredentialStatus(status)
	if source != nil {
		s := wire.CredentialSource(*source)
		r.updatedSource = &s
	}
	r.expiresAt = utc(r.expiresAt)
	r.lastUsedAt = utc(r.lastUsedAt)
	r.lastRenewedAt = utc(r.lastRenewedAt)
	r.lastErrorAt = utc(r.lastErrorAt)
	r.updatedAt = r.updatedAt.UTC()
	return r, nil
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func (s *Store) rows(ctx context.Context, keys []wire.ServiceCredential, lock bool) (map[wire.ServiceCredential]row, error) {
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = string(k)
	}
	// Locks in key order, the same for every caller, so concurrent writers cannot deadlock.
	sql := `SELECT ` + rowColumns + ` FROM service_credentials WHERE key = ANY($1) ORDER BY key`
	if lock {
		sql += ` FOR UPDATE`
	}
	q := s.db.Q(ctx)
	rs, err := q.Query(ctx, sql, names)
	if err != nil {
		return nil, fmt.Errorf("credentials: read rows: %w", err)
	}
	defer rs.Close()
	out := map[wire.ServiceCredential]row{}
	for rs.Next() {
		r, err := scanRow(rs.Scan)
		if err != nil {
			return nil, fmt.Errorf("credentials: read rows: %w", err)
		}
		out[r.key] = r
	}
	if err := rs.Err(); err != nil {
		return nil, fmt.Errorf("credentials: read rows: %w", err)
	}
	return out, nil
}

// locked reads and locks the rows of keys; every row must exist.
func (s *Store) locked(ctx context.Context, keys ...wire.ServiceCredential) (map[wire.ServiceCredential]row, error) {
	rows, err := s.rows(ctx, keys, true)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		if _, ok := rows[k]; !ok {
			return nil, errRowMissing
		}
	}
	return rows, nil
}

// save writes the rows that changed since they were read; an unchanged row is not written, as Hibernate flushes
// only dirty entities.
func (s *Store) save(ctx context.Context, before map[wire.ServiceCredential]row, after ...row) error {
	for _, r := range after {
		if old, ok := before[r.key]; ok && old.equal(r) {
			continue
		}
		var source *string
		if r.updatedSource != nil {
			v := string(*r.updatedSource)
			source = &v
		}
		_, err := s.db.Q(ctx).Exec(ctx, `UPDATE service_credentials SET value = $2, expires_at = $3, status = $4,
			last_used_at = $5, last_renewed_at = $6, last_error_at = $7, last_error = $8, updated_at = $9,
			updated_by = $10, updated_source = $11 WHERE key = $1`,
			string(r.key), r.value, r.expiresAt, string(r.status), r.lastUsedAt, r.lastRenewedAt, r.lastErrorAt,
			r.lastError, r.updatedAt, r.updatedBy, source)
		if err != nil {
			return fmt.Errorf("credentials: write %s: %w", r.key, err)
		}
	}
	return nil
}

// change mutates copies of locked rows; now is the time of the write.
type change func(rows map[wire.ServiceCredential]*row, now time.Time) error

// update locks keys, applies fn and writes what changed, in one own transaction.
func (s *Store) update(ctx context.Context, keys []wire.ServiceCredential, fn change) error {
	return s.db.InNewTx(ctx, func(ctx context.Context) error { return s.updateIn(ctx, keys, fn) })
}

// updateIn is update inside the transaction of ctx.
func (s *Store) updateIn(ctx context.Context, keys []wire.ServiceCredential, fn change) error {
	before, err := s.locked(ctx, keys...)
	if err != nil {
		return err
	}
	work := make(map[wire.ServiceCredential]*row, len(before))
	for k, r := range before {
		c := r
		work[k] = &c
	}
	if err := fn(work, s.now()); err != nil {
		return err
	}
	after := make([]row, 0, len(keys))
	for _, k := range keys {
		after = append(after, *work[k])
	}
	return s.save(ctx, before, after...)
}

func seededExpiry(c wire.ServiceCredential, now time.Time) *time.Time {
	if c != wire.ServiceCredentialMyItmoRefreshToken {
		return nil
	}
	t := now.Add(seedLifetime)
	return &t
}

// InitializeFromBootstrap writes a trimmed seed only into a row without a value; a stored value always wins.
func (s *Store) InitializeFromBootstrap(ctx context.Context, credential wire.ServiceCredential, seed *string) error {
	if !Replaceable(credential) {
		return errors.New("credentials: the credential is not seeded")
	}
	if seed == nil {
		return nil
	}
	value := strings.TrimSpace(*seed)
	if value == "" {
		return nil
	}
	return s.update(ctx, []wire.ServiceCredential{credential}, func(rows map[wire.ServiceCredential]*row, now time.Time) error {
		r := rows[credential]
		if r.value != nil {
			return nil
		}
		r.store(&value, seededExpiry(credential, now), wire.CredentialSourceSeed, nil, now)
		r.status = wire.ServiceCredentialStatusUnknown
		return nil
	})
}

// Value is the stored value, nil when there is none.
func (s *Store) Value(ctx context.Context, credential wire.ServiceCredential) (*string, error) {
	var value *string
	err := s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		err := s.db.Q(ctx).QueryRow(ctx, `SELECT value FROM service_credentials WHERE key = $1`, string(credential)).Scan(&value)
		if errors.Is(err, pgx.ErrNoRows) {
			value = nil
			return nil
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("credentials: read %s: %w", credential, err)
	}
	return value, nil
}

// myItmoSnapshot is the three My ITMO rows in one read, so a snapshot never mixes two rotations.
func (s *Store) myItmoSnapshot(ctx context.Context) (tokenSnapshot, error) {
	var snap tokenSnapshot
	err := s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		rows, err := s.rows(ctx, myItmoCredentials, false)
		if err != nil {
			return err
		}
		if r, ok := rows[wire.ServiceCredentialMyItmoAccessToken]; ok {
			snap.accessToken = r.value
			if r.expiresAt != nil {
				snap.accessExpiresAt = *r.expiresAt
			}
		}
		if r, ok := rows[wire.ServiceCredentialMyItmoRefreshToken]; ok {
			snap.refreshToken = r.value
			if r.expiresAt != nil {
				snap.refreshExpiresAt = *r.expiresAt
			}
		}
		if r, ok := rows[wire.ServiceCredentialMyItmoIdToken]; ok {
			snap.idToken = r.value
		}
		return nil
	})
	return snap, err
}

// States is every credential in ServiceCredential order.
func (s *Store) States(ctx context.Context) ([]ports.ServiceCredentialState, error) {
	var out []ports.ServiceCredentialState
	err := s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		rows, err := s.rows(ctx, credentials, false)
		if err != nil {
			return err
		}
		out = make([]ports.ServiceCredentialState, 0, len(credentials))
		for _, c := range credentials {
			r, ok := rows[c]
			if !ok {
				return errRowMissing
			}
			out = append(out, r.state())
		}
		return nil
	})
	return out, err
}

// State is one credential.
func (s *Store) State(ctx context.Context, credential wire.ServiceCredential) (ports.ServiceCredentialState, error) {
	var out ports.ServiceCredentialState
	err := s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		rows, err := s.rows(ctx, []wire.ServiceCredential{credential}, false)
		if err != nil {
			return err
		}
		r, ok := rows[credential]
		if !ok {
			return errRowMissing
		}
		out = r.state()
		return nil
	})
	return out, err
}

// errRotatedElsewhere: the refresh row no longer holds the refresh token a refresh started from, so another process
// rotated first and the newer bundle stays.
var errRotatedElsewhere = errors.New("credentials: the My ITMO tokens were rotated by another process")

// rotateMyItmo stores one refresh: all three tokens together, marked OK, with the refresh token used and renewed.
// With from set, the bundle is written only while the refresh row still holds from (errRotatedElsewhere otherwise),
// so an older bundle never overwrites a newer one.
func (s *Store) rotateMyItmo(ctx context.Context, tokens tokenSet, from *string) error {
	return s.update(ctx, myItmoCredentials, func(rows map[wire.ServiceCredential]*row, now time.Time) error {
		refresh := rows[wire.ServiceCredentialMyItmoRefreshToken]
		if from != nil && !eqPtr(refresh.value, from) {
			return errRotatedElsewhere
		}
		access := rows[wire.ServiceCredentialMyItmoAccessToken]
		id := rows[wire.ServiceCredentialMyItmoIdToken]
		accessExpires, refreshExpires := tokens.accessExpiresAt, tokens.refreshExpiresAt
		access.store(&tokens.accessToken, &accessExpires, wire.CredentialSourceRotation, nil, now)
		id.store(&tokens.idToken, nil, wire.CredentialSourceRotation, nil, now)
		refresh.store(&tokens.refreshToken, &refreshExpires, wire.CredentialSourceRotation, nil, now)
		// Tokens straight from the issuer are valid.
		for _, r := range rows {
			r.status = wire.ServiceCredentialStatusOk
		}
		refresh.lastUsedAt = &now
		refresh.lastRenewedAt = &now
		refresh.lastError = nil
		return nil
	})
}

// RecordRenewal: the issuing service accepted the credential and possibly rotated it.
func (s *Store) RecordRenewal(ctx context.Context, credential wire.ServiceCredential, rotatedValue *string, rotatedExpiresAt *time.Time) error {
	return s.update(ctx, []wire.ServiceCredential{credential}, func(rows map[wire.ServiceCredential]*row, now time.Time) error {
		r := rows[credential]
		if rotatedValue != nil {
			r.store(rotatedValue, utc(rotatedExpiresAt), wire.CredentialSourceRotation, nil, now)
		}
		if r.value == nil {
			return nil
		}
		r.status = wire.ServiceCredentialStatusOk
		r.lastUsedAt = &now
		r.lastRenewedAt = &now
		r.lastError = nil
		return nil
	})
}

// RecordUse marks a stored value used and OK; a row without a value is left alone.
func (s *Store) RecordUse(ctx context.Context, credential wire.ServiceCredential) error {
	return s.update(ctx, []wire.ServiceCredential{credential}, func(rows map[wire.ServiceCredential]*row, now time.Time) error {
		r := rows[credential]
		if r.value == nil {
			return nil
		}
		r.status = wire.ServiceCredentialStatusOk
		r.lastUsedAt = &now
		return nil
	})
}

// RecordFailure: summary is a short diagnostic such as `EXPIRED login`, never a value or a payload. status is
// EXPIRED or FAILED; a row without a value keeps MISSING and still records the error.
func (s *Store) RecordFailure(ctx context.Context, credential wire.ServiceCredential, status wire.ServiceCredentialStatus, summary string) error {
	if status != wire.ServiceCredentialStatusExpired && status != wire.ServiceCredentialStatusFailed {
		return errors.New("credentials: a failure status is EXPIRED or FAILED")
	}
	return s.update(ctx, []wire.ServiceCredential{credential}, func(rows map[wire.ServiceCredential]*row, now time.Time) error {
		r := rows[credential]
		if r.value != nil {
			r.status = status
		}
		r.lastErrorAt = &now
		text := take(summary, errorLength)
		r.lastError = &text
		return nil
	})
}

// RecordAuthFailure records that My ITMO rejected the technical credential while serving where: the refresh token
// becomes FAILED with `AUTH <where>`.
func (s *Store) RecordAuthFailure(ctx context.Context, where string) error {
	return s.RecordFailure(ctx, wire.ServiceCredentialMyItmoRefreshToken, wire.ServiceCredentialStatusFailed, "AUTH "+where)
}

// Replace stores an admin's value (the caller validates and authorizes) and the audit row in one own transaction;
// replacing the My ITMO refresh token clears the tokens issued for the previous one. Every replacement listener is
// called after the commit.
func (s *Store) Replace(ctx context.Context, credential wire.ServiceCredential, value string, adminID uuid.UUID) error {
	if !Replaceable(credential) {
		return errors.New("credentials: the credential is not replaceable")
	}
	affected := []wire.ServiceCredential{credential}
	if credential == wire.ServiceCredentialMyItmoRefreshToken {
		affected = myItmoCredentials
	}
	err := s.db.InNewTx(ctx, func(ctx context.Context) error {
		err := s.updateIn(ctx, affected, func(rows map[wire.ServiceCredential]*row, now time.Time) error {
			r := rows[credential]
			by := adminID
			r.store(&value, seededExpiry(credential, now), wire.CredentialSourceAdmin, &by, now)
			r.status = wire.ServiceCredentialStatusUnknown
			r.lastError = nil
			r.lastErrorAt = nil
			// Tokens issued for the previous refresh token are refreshed together with the new one.
			for _, other := range affected {
				if other != credential {
					rows[other].store(nil, nil, wire.CredentialSourceAdmin, nil, now)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		return s.audit.Record(ctx, adminID, audit.ServiceCredentialReplaced, "credential:"+string(credential), nil)
	})
	if err != nil {
		return err
	}
	if s.listeners == nil {
		return nil
	}
	plain := db.NoTx(ctx)
	for _, l := range s.listeners() {
		if l == nil {
			continue
		}
		if err := l.CredentialReplaced(plain, credential); err != nil {
			return fmt.Errorf("credentials: replacement listener: %w", err)
		}
	}
	return nil
}

// take is the prefix of s of at most n characters (code points), as PostgreSQL counts varchar(n).
func take(s string, n int) string {
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}
