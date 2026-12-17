// Package db is the PostgreSQL access of Backend: one pgx pool and the transaction helpers that replace Spring's
// @Transactional (docs/go-rewrite/features.md, "Transactions"). The transaction travels in the context, so a store
// never knows whether it runs inside one: it asks Q(ctx) and gets the transaction or the pool.
//
//	InTx        join the transaction of ctx or begin one      (REQUIRED)
//	InReadTx    the same, read only                           (readOnly = true)
//	InNewTx     always a separate transaction and connection  (REQUIRES_NEW)
//	NoTx        run on the pool even inside a transaction     (NOT_SUPPORTED)
//	MustTx      fail unless ctx carries a transaction         (MANDATORY)
//	AfterCommit run a function once the transaction commits   (TransactionSynchronization.afterCommit)
//
// Rules kept from the Kotlin code: transactions are short, none stays open across an upstream HTTP call (the
// outbound client refuses a ctx that carries one), and every transaction runs at READ COMMITTED.
package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Querier is what a store runs SQL on: the current transaction or the pool.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}

// DB is the pool with the transaction helpers.
type DB struct {
	pool *pgxpool.Pool
}

// Open connects a pool to url (a postgres:// URL). Timestamps are read and written in UTC.
func Open(ctx context.Context, url string, maxConns int32) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// The URL carries the password: never wrap the parse error, which may quote it.
		return nil, errors.New("db: the connection URL could not be parsed")
	}
	if maxConns > 0 {
		cfg.MaxConns = maxConns
	}
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	cfg.ConnConfig.RuntimeParams["application_name"] = "itmo-widgets-backend"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("db: open pool: %w", err)
	}
	return &DB{pool: pool}, nil
}

// Close closes the pool.
func (d *DB) Close() { d.pool.Close() }

// Pool is the underlying pool, for code that needs a dedicated connection (the migration runner).
func (d *DB) Pool() *pgxpool.Pool { return d.pool }

type txKey struct{}

type txState struct {
	tx          pgx.Tx
	readOnly    bool
	afterCommit []func()
}

func current(ctx context.Context) *txState {
	s, _ := ctx.Value(txKey{}).(*txState)
	return s
}

// Active reports whether ctx carries an open transaction.
func Active(ctx context.Context) bool { return current(ctx) != nil }

// Q is where SQL runs for ctx: its transaction, or the pool when there is none.
func (d *DB) Q(ctx context.Context) Querier {
	if s := current(ctx); s != nil {
		return s.tx
	}
	return d.pool
}

// InTx runs fn in the transaction of ctx, or in a new one that commits when fn returns nil and rolls back when it
// returns an error or panics.
func (d *DB) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if current(ctx) != nil {
		return fn(ctx)
	}
	return d.begin(ctx, pgx.TxOptions{}, fn)
}

// InReadTx is InTx with a read-only transaction when it begins one. Inside a read-write transaction it joins it.
func (d *DB) InReadTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if current(ctx) != nil {
		return fn(ctx)
	}
	return d.begin(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly}, fn)
}

// InNewTx runs fn in its own transaction on its own connection, whatever ctx carries. The outer transaction, if
// any, keeps its connection meanwhile, so the pool must be larger than the deepest nesting.
func (d *DB) InNewTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return d.begin(NoTx(ctx), pgx.TxOptions{}, fn)
}

// InNewReadTx is InNewTx with a read-only transaction.
func (d *DB) InNewReadTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return d.begin(NoTx(ctx), pgx.TxOptions{AccessMode: pgx.ReadOnly}, fn)
}

// NoTx is ctx without its transaction: SQL run with the result goes to the pool and commits at once.
func NoTx(ctx context.Context) context.Context {
	if current(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, txKey{}, (*txState)(nil))
}

// ErrNoTransaction is returned by MustTx outside a transaction: a programming error, answered as 500.
var ErrNoTransaction = errors.New("db: a transaction is required")

// MustTx fails unless ctx carries a transaction.
func MustTx(ctx context.Context) error {
	if current(ctx) == nil {
		return ErrNoTransaction
	}
	return nil
}

// AfterCommit runs fn once the transaction of ctx has committed, and never if it rolls back. Without a
// transaction fn runs at once.
func AfterCommit(ctx context.Context, fn func()) {
	if s := current(ctx); s != nil {
		s.afterCommit = append(s.afterCommit, fn)
		return
	}
	fn()
}

func (d *DB) begin(ctx context.Context, opts pgx.TxOptions, fn func(ctx context.Context) error) (err error) {
	tx, err := d.pool.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("db: begin: %w", err)
	}
	state := &txState{tx: tx, readOnly: opts.AccessMode == pgx.ReadOnly}
	committed := false
	defer func() {
		if !committed {
			// The request context may be cancelled already; the rollback must still reach the server.
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	if err = fn(context.WithValue(ctx, txKey{}, state)); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("db: commit: %w", err)
	}
	committed = true
	for _, hook := range state.afterCommit {
		hook()
	}
	return nil
}

// Ping checks that the database answers.
func (d *DB) Ping(ctx context.Context) error { return d.pool.Ping(ctx) }

// InRecovery reports whether the local database is a replica: Backend is active only next to a primary.
func (d *DB) InRecovery(ctx context.Context) (bool, error) {
	var recovering bool
	err := d.pool.QueryRow(ctx, "SELECT pg_is_in_recovery()").Scan(&recovering)
	return recovering, err
}
