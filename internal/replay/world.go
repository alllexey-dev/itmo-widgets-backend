package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
)

// The world around the backends, for state a scenario cannot build through the API: rows only SQL writes (a role,
// a time a job reads), canned answers of an outside system for one scenario, and waiting for a background job whose
// schedule both sides share. None of it is a compared step; what it changes is compared by the next steps and by
// the database comparison at the end.

// Exec runs the same statement on both databases. A failure on either side is a scenario failure.
func (s *S) Exec(sql string, args ...any) {
	for _, side := range Sides {
		if err := s.withDB(side, func(ctx context.Context, conn *pgx.Conn) error {
			_, err := conn.Exec(ctx, sql, args...)
			return err
		}); err != nil {
			s.failf("exec on %s: %v", side, err)
		}
	}
}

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

// Stub adds a canned answer of the fake for both sides (unless st.Side names one) until ClearStubs; the newest
// matching stub answers.
func (s *S) Stub(st fake.Stub) {
	b, err := json.Marshal(st)
	if err != nil {
		panic(err)
	}
	resp, err := s.r.client.Post(s.r.fake+"/_stand/stubs", "application/json", bytes.NewReader(b))
	if err != nil {
		s.failf("stub %s: %v", st.Path, err)
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		s.failf("stub %s: the fake answered %d", st.Path, resp.StatusCode)
	}
}

// ClearStubs removes every stub of the fake.
func (s *S) ClearStubs() {
	req, _ := http.NewRequest(http.MethodDelete, s.r.fake+"/_stand/stubs", nil)
	resp, err := s.r.client.Do(req)
	if err != nil {
		s.failf("clear stubs: %v", err)
		return
	}
	_ = resp.Body.Close()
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
