package replay

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The world around the backends, next to SeedSQL and Stub: reading one side's database (the effect of a job) and
// waiting for a background job whose schedule both sides share. Neither is a compared step.

// Query is the rows of a query on one side's database, each row its columns as text joined by "|"; a failure is a
// scenario failure and answers nil.
func (s *S) Query(side Side, sql string, args ...any) []string {
	var out []string
	if err := s.withDB(side, func(ctx context.Context, conn *pgx.Conn) error {
		rows, err := conn.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			vals, err := rows.Values()
			if err != nil {
				return err
			}
			parts := make([]string, len(vals))
			for i, v := range vals {
				if v == nil {
					parts[i] = "<null>"
				} else {
					parts[i] = fmt.Sprint(v)
				}
			}
			out = append(out, strings.Join(parts, "|"))
		}
		return rows.Err()
	}); err != nil {
		s.failf("query on %s: %v", side, err)
		return nil
	}
	return out
}

func (s *S) withDB(side Side, f func(ctx context.Context, conn *pgx.Conn) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, s.r.opt.Stand.DSN(Databases[side]))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	return f(ctx, conn)
}

// WaitFor polls cond every two seconds until it holds or timeout passes; not holding is a scenario failure named
// what. It is for the effect of a background job that runs on both sides on the same schedule.
func (s *S) WaitFor(what string, timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			s.failf("waited %s for %s", timeout, what)
			return false
		}
		time.Sleep(2 * time.Second)
	}
}
