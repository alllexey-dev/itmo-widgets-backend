package replay

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// SQL runs one statement on both databases, Kotlin's first, for state no route can make: the ADMIN role is granted
// only by SQL in production too (docs/contracts/admin.md "Roles"). The statement and its arguments must be the same
// on both sides; {{name}} variables are not replaced. An error fails the scenario.
func (s *S) SQL(query string, args ...any) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, side := range Sides {
		conn, err := pgx.Connect(ctx, s.r.opt.Stand.DSN(Databases[side]))
		if err != nil {
			s.failf("sql on %s: %v", side, err)
			continue
		}
		if _, err := conn.Exec(ctx, query, args...); err != nil {
			s.failf("sql on %s: %v", side, err)
		}
		_ = conn.Close(ctx)
	}
}
