package users

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Account deletion (docs/ops/account-deletion.md): `DELETE /api/users/me` deletes the caller's account the way
// docs/ops/account-deletion.sql does, in one transaction with the same locks and lock_timeout. Published links and
// reviews move to a new placeholder user whose negative ISU comes from deleted_user_isu_seq and says nothing about
// the account's ISU; everything else of the account goes; one admin_audit row records the deletion against the
// placeholder. Each feature deletes its own rows through its ports.*AccountDeletion; users holds the order.

// DefaultRecentAuth is ACCOUNT_RECENT_AUTH when Deps leaves it zero.
const DefaultRecentAuth = 10 * time.Minute

// PlaceholderName is the name of every placeholder of a deleted account.
const PlaceholderName = "Удалённый пользователь"

// AccountDeleters are the other features' parts of an account deletion, called in the transaction of the deletion
// in the order of the runbook. Every one is needed: a deletion with one missing fails before it changes anything.
type AccountDeleters struct {
	// Cases takes the moderation lock of each target type, before the user row, as the services do.
	Cases        ports.ModerationCases
	Links        ports.LinksAccountDeletion
	Reviews      ports.ReviewsAccountDeletion
	Moderation   ports.ModerationAccountDeletion
	Schedule     ports.ScheduleAccountDeletion
	Social       ports.SocialAccountDeletion
	Push         ports.PushAccountDeletion
	SportQueue   ports.SportQueueAccountDeletion
	SportCatalog ports.SportCatalogAccountDeletion
	Connections  ports.ConnectionsAccountDeletion
	Activity     ports.ActivityAccountDeletion
	Services     ports.ServicesAccountDeletion
}

func (d AccountDeleters) missing() error {
	for name, port := range map[string]any{
		"Cases": d.Cases, "Links": d.Links, "Reviews": d.Reviews, "Moderation": d.Moderation, "Schedule": d.Schedule,
		"Social": d.Social, "Push": d.Push, "SportQueue": d.SportQueue, "SportCatalog": d.SportCatalog,
		"Connections": d.Connections, "Activity": d.Activity, "Services": d.Services,
	} {
		if port == nil {
			return fmt.Errorf("users: account deletion has no %s port", name)
		}
	}
	return nil
}

// errNotPositiveISU refuses a deletion by a placeholder's or a broken ISU (Kotlin IllegalArgumentException).
var errNotPositiveISU = errors.New("users: isu must be a positive ISU number")

// deleteMe deletes the caller's account right after a fresh sign-in: the bearer's auth_time or the web connection's
// approval within RecentAuth.
func (m *Module) deleteMe(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	if err := p.RequireSignedInWithin(m.recentAuth, m.service.clock); err != nil {
		return err
	}
	isu, err := m.api.ISUOf(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	if err := m.api.DeleteAccount(r.Context(), isu); err != nil {
		return err
	}
	return httpx.OK(w, "Account deleted")
}

// DeleteAccount deletes the account of isu; an ISU without an account changes nothing. It joins the transaction of
// ctx: the caller must not have read rows of the account it relies on afterwards.
func (s *Service) DeleteAccount(ctx context.Context, isu int) error {
	if isu <= 0 {
		return errNotPositiveISU
	}
	d := s.deleters
	if err := d.missing(); err != nil {
		return err
	}
	now := s.clock.Now().UTC()
	return s.db.InTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		if _, err := q.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
			return err
		}
		if err := d.Cases.Lock(ctx, wire.ModerationTargetTypeSubjectResource); err != nil {
			return err
		}
		if err := d.Cases.Lock(ctx, wire.ModerationTargetTypeTeacherReview); err != nil {
			return err
		}
		var user uuid.UUID
		var createdAt time.Time
		err := q.QueryRow(ctx, `SELECT id, created_at FROM users WHERE isu = $1 FOR UPDATE`, isu).Scan(&user, &createdAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}

		// The placeholder keeps the account's registration time, so registration statistics stay as they were.
		var placeholder uuid.UUID
		var placeholderISU int
		if err := q.QueryRow(ctx, `INSERT INTO users (id, isu, name, picture_url, created_at)
			VALUES (gen_random_uuid(), -nextval('deleted_user_isu_seq')::integer, $1, NULL, $2)
			RETURNING id, isu`, PlaceholderName, createdAt).Scan(&placeholder, &placeholderISU); err != nil {
			return err
		}
		// Every user has a settings row; the placeholder shares nothing.
		if _, err := q.Exec(ctx, `INSERT INTO user_settings
			    (user_id, auto_sign_limit, sport_visibility, schedule_visibility, friends_visibility)
			VALUES ($1, 0, 'NOBODY', 'NOBODY', 'NOBODY')`, placeholder); err != nil {
			return err
		}

		flows, err := d.Links.DeleteAccount(ctx, user, placeholder, now)
		if err != nil {
			return fmt.Errorf("users: delete the links of an account: %w", err)
		}
		if err := d.Reviews.DeleteAccount(ctx, user, placeholder, now); err != nil {
			return fmt.Errorf("users: delete the reviews of an account: %w", err)
		}
		if err := d.Moderation.DeleteAccount(ctx, user, placeholder); err != nil {
			return fmt.Errorf("users: delete the moderation rows of an account: %w", err)
		}
		if err := s.audit.MoveUser(ctx, user, placeholder, isu, placeholderISU); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `DELETE FROM user_roles WHERE user_id = $1`, user); err != nil {
			return err
		}
		if err := d.Schedule.DeleteAccount(ctx, user, isu, placeholder, flows); err != nil {
			return fmt.Errorf("users: delete the schedule of an account: %w", err)
		}
		for _, step := range []struct {
			name string
			run  func(context.Context, uuid.UUID) error
		}{
			{"friendships", d.Social.DeleteAccount},
			{"devices", d.Push.DeleteAccount},
			{"sport queues", d.SportQueue.DeleteAccount},
			{"sport bookings", d.SportCatalog.DeleteAccount},
			{"connections", d.Connections.DeleteAccount},
			{"activity", d.Activity.DeleteAccount},
		} {
			if err := step.run(ctx, user); err != nil {
				return fmt.Errorf("users: delete the %s of an account: %w", step.name, err)
			}
		}
		if err := d.Services.DeleteAccount(ctx, isu, placeholderISU); err != nil {
			return fmt.Errorf("users: delete the service roles of an account: %w", err)
		}
		for _, sql := range []string{
			`DELETE FROM user_study_groups WHERE user_id = $1`,
			`DELETE FROM user_settings WHERE user_id = $1`,
			// app_settings, service_credentials and teacher_summaries set their editor to NULL themselves; client
			// installs, sheet sync and renewing pairing challenges cascade. Any reference nobody handled
			// fails here and rolls everything back.
			`DELETE FROM users WHERE id = $1`,
		} {
			if _, err := q.Exec(ctx, sql, user); err != nil {
				return err
			}
		}
		return s.audit.RecordAccountDeleted(ctx, placeholder, placeholderISU, now)
	})
}
