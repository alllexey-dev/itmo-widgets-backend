package replay

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// SeedSQL runs one statement on both databases as the stand's superuser, Kotlin's first, for state no route can make
// (the first moderator or admin: only an admin grants roles). It is no step and nothing compares it; the rows it
// writes are compared at the end like any other. A failure on either side fails the scenario.
func (s *S) SeedSQL(query string, args ...any) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, side := range Sides {
		conn, err := pgx.Connect(ctx, s.r.opt.Stand.DSN(Databases[side]))
		if err != nil {
			s.failf("seed on %s: %v", side, err)
			continue
		}
		if _, err := conn.Exec(ctx, query, args...); err != nil {
			s.failf("seed on %s: %v", side, err)
		}
		_ = conn.Close(ctx)
	}
}

// GrantRole gives the enrolled actor a role (MODERATOR or ADMIN) on both sides, as the owner does by hand in
// production.
func (a *Actor) GrantRole(role string) {
	a.s.SeedSQL(`INSERT INTO user_roles (user_id, role, granted_at)
		SELECT id, $2, now() FROM users WHERE isu = $1 ON CONFLICT DO NOTHING`, a.ISU, role)
}
