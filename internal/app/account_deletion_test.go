package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/activity"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/connections"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/links"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/moderation"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/push"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/reviews"
	reviewssync "github.com/alllexey-dev/itmo-widgets-backend/internal/feature/reviews/sync"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/schedule"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/services"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/social"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/sport/catalog"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/sport/queue"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/users"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Account deletion end to end (Kotlin AccountDeletionRunbookTest and AccountDeletionServiceTest): the operator's
// runbook docs/ops/account-deletion.sql and the service behind DELETE /api/users/me, over every feature's real
// part of the deletion, on a database filled across all features. Both must leave the same end state.

const (
	delISU      = 975001
	otherISU    = 975002
	thirdISU    = 975003
	syntheticID = 975001
	subjectID   = 975001
	period      = "2026-1"
	flowID      = 975100
	teacher     = 9750001
	settingKey  = "ACCOUNT_DELETION.test_marker"
	// publishedText and draftText are the shown and the unpublished content of the kept review.
	publishedText = "Опубликованный отзыв о преподавателе, достаточно длинный."
	draftText     = "Неопубликованная правка отзыва, она не должна остаться."
)

var (
	worldNow   = time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	registered = time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)
)

// deletionWorld is every kind of row the deleted account can have, and the same kinds for the others around it.
type deletionWorld struct {
	t   *testing.T
	d   *db.DB
	ctx context.Context

	deleted, other, third uuid.UUID
	group                 uuid.UUID

	privateLink, publishedLink, publishedLinkRevision, publishedLinkDraft uuid.UUID
	publishedLinkDraftCase                                                uuid.UUID
	flowLink, pendingLink, pendingLinkRevision, pendingLinkCase           uuid.UUID
	hiddenLink, hiddenLinkCase, otherLink, otherLinkRevision              uuid.UUID
	publishedReview, publishedReviewDraft, publishedReviewDraftCase       uuid.UUID
	pendingReview, pendingReviewRevision, pendingReviewCase               uuid.UUID
	otherReview, otherReviewRevision, externalReview                      uuid.UUID
	dismissDecision, restrictDecision                                     uuid.UUID
}

func (w *deletionWorld) exec(sql string, args ...any) {
	w.t.Helper()
	if _, err := w.d.Q(w.ctx).Exec(w.ctx, sql, args...); err != nil {
		w.t.Fatalf("%s: %v", sql, err)
	}
}

func (w *deletionWorld) insertUser(isu int, name *string, createdAt time.Time) uuid.UUID {
	w.t.Helper()
	id := uuid.New()
	// enrolled_at lets the other accounts sign in to the whole app.
	w.exec(`INSERT INTO users (id, isu, name, created_at, enrolled_at) VALUES ($1, $2, $3, $4, $4)`, id, isu, name, createdAt)
	w.exec(`INSERT INTO user_settings (user_id) VALUES ($1)`, id)
	return id
}

func newDeletionWorld(t *testing.T, d *db.DB) *deletionWorld {
	t.Helper()
	w := &deletionWorld{t: t, d: d, ctx: context.Background()}
	name := func(s string) *string { return &s }
	w.deleted = w.insertUser(delISU, name("Synthetic deleted"), registered)
	w.other = w.insertUser(otherISU, name("Synthetic other"), worldNow)
	w.third = w.insertUser(thirdISU, name("Synthetic third"), worldNow)
	for _, id := range []*uuid.UUID{&w.group, &w.privateLink, &w.publishedLink, &w.publishedLinkRevision,
		&w.publishedLinkDraft, &w.flowLink, &w.pendingLink, &w.pendingLinkRevision, &w.hiddenLink, &w.otherLink,
		&w.otherLinkRevision, &w.publishedReview, &w.publishedReviewDraft, &w.pendingReview, &w.pendingReviewRevision,
		&w.otherReview, &w.otherReviewRevision, &w.externalReview, &w.dismissDecision, &w.restrictDecision} {
		*id = uuid.New()
	}
	w.profile()
	w.sport()
	w.subjectLinks()
	w.teacherReviews()
	w.moderation()
	return w
}

func (w *deletionWorld) profile() {
	ts := worldNow
	w.exec(`INSERT INTO qualifications (code, name) VALUES ($1, 'Synthetic')`, syntheticID)
	w.exec(`INSERT INTO faculties (id, name, short_name) VALUES ($1, 'Synthetic', 'SYN')`, syntheticID)
	w.exec(`INSERT INTO study_groups (id, name, course, qualification_id, faculty_id) VALUES ($1, 'K3221', 3, $2, $2)`,
		w.group, syntheticID)
	for _, user := range []uuid.UUID{w.deleted, w.other} {
		w.exec(`INSERT INTO sheet_sync (user_id,revision,settings)
			VALUES ($1, 2, '{"100:2026-1":{"format":2}}')`, user)
		w.exec(`INSERT INTO user_study_groups (user_id, group_id) VALUES ($1, $2)`, user, w.group)
		w.exec(`INSERT INTO push_devices (id, user_id, fcm_token, device_name, last_login) VALUES ($1, $2, $3, 'Pixel', $4)`,
			uuid.New(), user, "synthetic-fcm-"+user.String(), ts)
	}
	w.exec(`INSERT INTO user_roles (user_id, role, granted_at) VALUES ($1, 'MODERATOR', $2)`, w.deleted, ts)
	w.friendship(w.deleted, w.other, true)
	w.friendship(w.third, w.deleted, false)
	w.friendship(w.other, w.third, true)
	for _, user := range []uuid.UUID{w.deleted, w.other} {
		w.exec(`INSERT INTO client_installs (id, user_id, kind, instance_id, version, custom, first_seen_at, last_seen_at)
			VALUES ($1, $2, 'ANDROID', $3, '2.3.0', false, $4, $4)`, uuid.New(), user, uuid.New(), ts)
	}
	for _, user := range []uuid.UUID{w.deleted, w.other} {
		connection := uuid.New()
		hash := strings.ReplaceAll(user.String(), "-", "")
		hash += strings.Repeat("c", 64-len(hash))
		w.exec(`INSERT INTO connections (id, user_id, client, name, scopes, token_hash, created_at, approved_at, itmo_sid,
				itmo_expires_at)
			VALUES ($1, $2, 'AGENT', 'Synthetic agent', 'sport', $3, $4, $4, 'synthetic-sid', $5)`,
			connection, user, hash, ts, worldNow.Add(24*time.Hour))
		w.exec(`INSERT INTO connection_session_deliveries (connection_id, delivery_id, version, phase, sid, sid_expires_at,
				pairing_id, expected_approved_at, itmo_grants, published_at, expires_at, sealed_blob)
			VALUES ($1, $2, 1, 'PENDING', 'synthetic-new', $3, $4, $5, ARRAY['itmo:refresh:student-personal-cabinet'],
				$5, $3, decode(repeat('00', 48), 'hex'))`, connection, uuid.New(), worldNow.Add(time.Hour), uuid.New(), ts)
		w.exec(`INSERT INTO sso_sessions (token_hash, connection_id, created_at) VALUES ($1, $2, $3)`, hash, connection, ts)
		code := "SYN23456"
		if user == w.deleted {
			code = "SYN12345"
		}
		w.exec(`INSERT INTO connection_pair_challenges (id, kind, client, code, claim_secret_hash, key_commitment, name,
				scopes, status, client_ip, created_at, expires_at, opened_by, opened_at, connection_id)
			VALUES ($1, 'RENEW', 'AGENT', $2, $3, decode(repeat('00', 32), 'hex'), 'Synthetic agent', 'sport', 'PENDING',
				'203.0.113.1', $4, $5, $6, $4, $7)`,
			uuid.New(), code, strings.Repeat("b", 64), ts, worldNow.Add(10*time.Minute), user, connection)
		w.exec(`INSERT INTO connection_users (user_id, agent_access_granted_at, last_event_seq) VALUES ($1, $2, 1)`, user, ts)
		w.exec(`INSERT INTO stats_user_active_weeks (user_id, week_start) VALUES ($1, DATE '2026-09-21')`, user)
		w.exec(`INSERT INTO connection_events (user_id, seq, dedup_key, type, payload, created_at, expires_at)
			VALUES ($1, 1, 'synthetic', 'FRIENDSHIP_EVENT_PAYLOAD', '{}'::jsonb, $2, $3)`, user, ts, worldNow.Add(time.Hour))
	}
	w.exec(`INSERT INTO services (id, path, name, icon, visibility, roles, secret_hash)
		VALUES ('synthetic', '/synthetic', 'Synthetic', 'data:image/svg+xml,', 'closed', '{member}', $1)`, strings.Repeat("d", 64))
	w.exec(`INSERT INTO service_access (service_id, isu, role, granted_by, granted_at)
		VALUES ('synthetic', $1, 'member', $2, $3), ('synthetic', $2, 'member', $1, $3)`, delISU, otherISU, ts)
	for _, l := range []struct {
		isu  int
		pair int64
	}{{delISU, 1}, {otherISU, 2}} {
		w.exec(`INSERT INTO schedule_lessons (id, user_isu, date, pair_id, subject_id, subject_name, teacher_isu, start_time,
				end_time, type, type_id, group_name, flow_id, flow_type_id, format, format_id)
			VALUES ($1, $2, DATE '2026-09-21', $3, $4, 'Физика', $5, TIME '10:00', TIME '11:30', 'Практика', 2,
				'ФИЗ ПИИКТ 3.2', $6, 2, 'Очно', 1)`,
			uuid.New(), l.isu, int64(syntheticID)*10+l.pair, subjectID, int64(teacher), flowID)
	}
	for _, user := range []uuid.UUID{w.deleted, w.other} {
		w.exec(`INSERT INTO schedule_flows (user_id, subject_id, period_key, flow_id, group_name, type_id, last_seen)
			VALUES ($1, $2, $3, $4, 'ФИЗ ПИИКТ 3.2', 2, DATE '2026-09-21')`, user, subjectID, period, flowID)
	}
	// A second flow of the deleted account labels nothing that stays.
	w.exec(`INSERT INTO schedule_flows (user_id, subject_id, period_key, flow_id, group_name, type_id, last_seen)
		VALUES ($1, $2, $3, $4, 'ФИЗ ПИИКТ 3', 1, DATE '2026-09-21')`, w.deleted, subjectID, period, flowID+1)
}

func (w *deletionWorld) sport() {
	ts := worldNow
	w.exec(`INSERT INTO sport_sections (id, name) VALUES ($1, 'Synthetic section')`, syntheticID)
	w.exec(`INSERT INTO sport_time_slots (id, time_start, time_end) VALUES ($1, '10:00', '11:30')`, syntheticID)
	w.exec(`INSERT INTO sport_teachers (isu, name) VALUES ($1, 'Synthetic teacher')`, syntheticID)
	w.exec(`INSERT INTO sport_lessons (id, section_id, section_level, lesson_level, type_id, section_name, time_slot_id,
			teacher_isu, room_id, room_name, starts_at, ends_at, last_seen_at)
		VALUES ($1, $1, 1, 1, 1, 'Synthetic section', $1, $1, 1, 'Room', $2, $3, $2)`, syntheticID, ts, worldNow.Add(90*time.Minute))
	w.exec(`INSERT INTO sport_auto_sign_entries (user_id, prototype_lesson_id, target_section_id, target_section_name,
			target_section_level, target_lesson_level, target_type_id, target_time_slot_id, target_teacher_isu,
			target_teacher_name, target_room_id, target_room_name, target_starts_at, target_ends_at,
			predicted_starts_at, predicted_ends_at)
		VALUES ($1, $2, $2, 'Synthetic section', 1, 1, 1, $2, $2, 'Synthetic teacher', 1, 'Room', $3, $4, $5, $6)`,
		w.deleted, syntheticID, ts, worldNow.Add(90*time.Minute), worldNow.Add(7*24*time.Hour),
		worldNow.Add(7*24*time.Hour+90*time.Minute))
	w.exec(`WITH subscription AS (
			INSERT INTO sport_slot_subscriptions (user_id, slot_key, source_lesson_id, last_opened_ends_at, created_at)
			SELECT user_id, 'synthetic-slot', prototype_lesson_id, predicted_ends_at, created_at
			FROM sport_auto_sign_entries WHERE user_id = $1
			RETURNING id
		)
		INSERT INTO sport_slot_occurrences (subscription_id, starts_at, ends_at, state, entry_id)
		SELECT subscription.id, e.predicted_starts_at, e.predicted_ends_at, 'QUEUED', e.id
		FROM subscription, sport_auto_sign_entries e WHERE e.user_id = $1`, w.deleted)
	w.exec(`INSERT INTO sport_free_sign_entries (user_id, lesson_id, force_sign) VALUES ($1, $2, false)`, w.deleted, syntheticID)
	for _, user := range []uuid.UUID{w.deleted, w.other} {
		w.exec(`INSERT INTO sport_bookings (user_id, lesson_id) VALUES ($1, $2)`, user, syntheticID)
		// A reserved attempt of each, reported by one install: the deleted account's go, the other's stay.
		q := "AUTO"
		if user == w.deleted {
			q = "FREE"
		}
		w.exec(`WITH attempt AS (
				INSERT INTO sport_attempts (queue, entry_id, attempt, user_id, lesson_id, executor, reserved_at)
				VALUES ($1, $2, 1, $3, $2, 'PUSH', $4)
				RETURNING id
			)
			INSERT INTO sport_attempt_reports (attempt_id, install_id, platform, app_version, outcome, reason, received_at,
				started_at, finished_at, reported_at)
			SELECT id, $5, 'ANDROID', '2.4.0', 'FAILED', 'network', $4, $4, $4, $4 FROM attempt`,
			q, syntheticID, user, ts, uuid.NewMD5(uuid.Nil, []byte(user.String())))
	}
}

func (w *deletionWorld) subjectLinks() {
	w.link(w.privateLink, w.deleted, "https://example.org/private", "Личное", "PRIVATE", nil, false, 0)
	// The row holds the pending edit, others see revision 1.
	w.link(w.publishedLink, w.deleted, "https://example.org/draft", "Черновик", "ALL", nil, false, 0)
	w.linkRevision(w.publishedLinkRevision, w.publishedLink, 1, "https://example.org/published", "Опубликовано", "ALL", "APPROVED", nil)
	w.linkRevision(w.publishedLinkDraft, w.publishedLink, 2, "https://example.org/draft", "Черновик", "ALL", "PENDING", nil)
	w.publishedLinkDraftCase = w.openCase("SUBJECT_RESOURCE", w.publishedLinkDraft, "OPEN", "SUBMISSION")
	flow := int64(flowID)
	w.link(w.flowLink, w.deleted, "https://example.org/flow", "Поток", "FLOW", &flow, false, 0)
	w.linkRevision(uuid.New(), w.flowLink, 1, "https://example.org/flow", "Поток", "FLOW", "APPROVED", &flow)
	w.exec(`UPDATE subject_link_revisions SET sheet_match = '[{"flowId":7002,"level":"UNKNOWN"}]' WHERE link_id = $1`, w.flowLink)
	w.exec(`UPDATE subject_link_revisions SET flow_options = '[{"flowId":7001,"label":"Group","depth":1,"typeId":1}]'
		WHERE id = $1`, w.publishedLinkRevision)
	w.link(w.pendingLink, w.deleted, "https://example.org/pending", "На проверке", "ALL", nil, false, 0)
	w.linkRevision(w.pendingLinkRevision, w.pendingLink, 1, "https://example.org/pending", "На проверке", "ALL", "PENDING", nil)
	w.pendingLinkCase = w.openCase("SUBJECT_RESOURCE", w.pendingLinkRevision, "OPEN", "SUBMISSION")
	w.link(w.hiddenLink, w.deleted, "https://example.org/hidden", "Скрыто", "ALL", nil, true, 0)
	hiddenRevision := uuid.New()
	w.linkRevision(hiddenRevision, w.hiddenLink, 1, "https://example.org/hidden", "Скрыто", "ALL", "APPROVED", nil)
	w.hiddenLinkCase = w.openCase("SUBJECT_RESOURCE", hiddenRevision, "OPEN", "REPORTS")
	w.link(w.otherLink, w.other, "https://example.org/other", "Чужая", "ALL", nil, false, 0)
	w.linkRevision(w.otherLinkRevision, w.otherLink, 1, "https://example.org/other", "Чужая", "ALL", "APPROVED", nil)

	w.linkVote(w.publishedLink, w.other, 1)
	w.linkVote(w.publishedLink, w.third, 1)
	w.exec(`UPDATE subject_links SET score = 2 WHERE id = $1`, w.publishedLink)
	w.linkVote(w.otherLink, w.deleted, -1)
	w.linkVote(w.otherLink, w.third, 1)
	w.report("SUBJECT_RESOURCE", w.publishedLinkRevision, w.other)
	w.report("SUBJECT_RESOURCE", w.pendingLinkRevision, w.other)
	w.pin(w.other, w.publishedLink)
	w.pin(w.third, w.pendingLink)
	w.pin(w.deleted, w.otherLink)
}

func (w *deletionWorld) teacherReviews() {
	ts := worldNow
	w.review(w.publishedReview, w.deleted, teacher, draftText, false, "PENDING", 1)
	w.reviewRevision(uuid.New(), w.publishedReview, 1, publishedText, "APPROVED")
	w.reviewRevision(w.publishedReviewDraft, w.publishedReview, 2, draftText, "PENDING")
	w.publishedReviewDraftCase = w.openCase("TEACHER_REVIEW", w.publishedReviewDraft, "OPEN", "SUBMISSION")
	w.exec(`INSERT INTO teacher_review_flows (review_id, flow_id) VALUES ($1, $2)`, w.publishedReview, flowID)
	w.exec(`INSERT INTO teacher_review_votes (review_id, user_id, value, created_at) VALUES ($1, $2, 1, $3)`,
		w.publishedReview, w.other, ts)
	w.review(w.pendingReview, w.deleted, teacher+1, publishedText, true, "PENDING", 0)
	w.reviewRevision(w.pendingReviewRevision, w.pendingReview, 1, publishedText, "PENDING")
	w.pendingReviewCase = w.openCase("TEACHER_REVIEW", w.pendingReviewRevision, "OPEN", "SUBMISSION")
	w.report("TEACHER_REVIEW", w.pendingReviewRevision, w.other)
	w.review(w.otherReview, w.other, teacher+2, publishedText, false, "VERIFIED", 1)
	w.reviewRevision(w.otherReviewRevision, w.otherReview, 1, publishedText, "APPROVED")
	w.exec(`INSERT INTO teacher_review_votes (review_id, user_id, value, created_at) VALUES ($1, $2, 1, $3)`,
		w.otherReview, w.deleted, ts)
	w.report("TEACHER_REVIEW", w.otherReviewRevision, w.deleted)

	w.exec(`INSERT INTO external_teacher_reviews (id, provider, external_id, teacher_isu, teacher_name, date_raw, text,
			first_seen_at, last_seen_at, score)
		VALUES ($1, 'REVIEWS_WORK_GD', $2, $3, 'Synthetic teacher', '2025', $4, $5, $5, 0)`,
		w.externalReview, syntheticID, teacher+2, publishedText, ts)
	w.exec(`INSERT INTO external_teacher_review_votes (review_id, user_id, value, created_at) VALUES ($1, $2, -1, $3)`,
		w.externalReview, w.deleted, ts)
	w.exec(`INSERT INTO external_teacher_review_votes (review_id, user_id, value, created_at) VALUES ($1, $2, 1, $3)`,
		w.externalReview, w.other, ts)
}

func (w *deletionWorld) moderation() {
	ts := worldNow
	reviewCase := w.openCase("TEACHER_REVIEW", w.otherReviewRevision, "RESOLVED", "REPORTS")
	w.exec(`INSERT INTO moderation_decisions (id, case_id, moderator_id, action, created_at) VALUES ($1, $2, $3, 'DISMISS', $4)`,
		w.dismissDecision, reviewCase, w.deleted, ts)
	w.exec(`INSERT INTO moderation_decision_reverts (decision_id, reverted_by, reverted_at) VALUES ($1, $2, $3)`,
		w.dismissDecision, w.deleted, ts)
	linkCase := w.openCase("SUBJECT_RESOURCE", w.otherLinkRevision, "RESOLVED", "REPORTS")
	w.exec(`INSERT INTO moderation_decisions (id, case_id, moderator_id, action, restriction_capability, restriction_days,
			created_at)
		VALUES ($1, $2, $3, 'RESTRICT_USER', 'VOTE', 7, $4)`, w.restrictDecision, linkCase, w.other, ts)
	// A notice the deleted account was told of goes; one of another author stays.
	for _, n := range []struct{ decision, recipient uuid.UUID }{{w.restrictDecision, w.deleted}, {w.dismissDecision, w.other}} {
		w.exec(`INSERT INTO moderation_notices (decision_id, recipient_id, target_type, target_id, outcome, decided_at, due_at)
			VALUES ($1, $2, 'SUBJECT_RESOURCE', $3, 'HIDDEN', $4, $4)`, n.decision, n.recipient, w.otherLinkRevision, ts)
	}
	w.exec(`INSERT INTO user_restrictions (id, user_id, capability, decision_id, reason, starts_at)
		VALUES ($1, $2, 'VOTE', $3, 'Synthetic', $4)`, uuid.New(), w.deleted, w.restrictDecision, ts)
	w.exec(`INSERT INTO user_restrictions (id, user_id, capability, decision_id, reason, starts_at, revoked_at, revoked_by)
		VALUES ($1, $2, 'REPORT', $3, 'Synthetic', $4, $5, $6)`,
		uuid.New(), w.other, w.restrictDecision, ts, worldNow.Add(time.Minute), w.deleted)
	w.exec(`INSERT INTO moderation_settings (key, value, updated_at, updated_by) VALUES ($1, '1', $2, $3)`,
		settingKey, ts, w.deleted)
	w.exec(`INSERT INTO admin_audit (id, actor_id, action, target, details, created_at)
		VALUES ($1, $2, 'ROLE_GRANTED', $3, 'role MODERATOR', $4)`, uuid.New(), w.deleted, fmt.Sprintf("user:%d", otherISU), ts)
	w.exec(`INSERT INTO admin_audit (id, actor_id, action, target, details, created_at)
		VALUES ($1, $2, 'ROLE_REVOKED', $3, 'role MODERATOR', $4)`, uuid.New(), w.other, fmt.Sprintf("user:%d", delISU), ts)
}

func (w *deletionWorld) friendship(requester, addressee uuid.UUID, accepted bool) {
	status, responded := "PENDING", (*time.Time)(nil)
	if accepted {
		status, responded = "ACCEPTED", &worldNow
	}
	w.exec(`INSERT INTO friendships (id, requester_id, addressee_id, status, created_at, responded_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		uuid.New(), requester, addressee, status, worldNow, responded)
}

func (w *deletionWorld) link(id, owner uuid.UUID, url, title, visibility string, flow *int64, hidden bool, score int) {
	var hiddenAt *time.Time
	if hidden {
		hiddenAt = &worldNow
	}
	w.exec(`INSERT INTO subject_links (id, owner_id, subject_id, subject_name, period_key, category, url, normalized_url,
			title, visibility, flow_id, score, hidden_at, created_at, updated_at)
		VALUES ($1, $2, $3, 'Физика', $4, 'MATERIALS', $5, $5, $6, $7, $8, $9, $10, $11, $11)`,
		id, owner, subjectID, period, url, title, visibility, flow, score, hiddenAt, worldNow)
}

func (w *deletionWorld) linkRevision(id, link uuid.UUID, number int, url, title, visibility, status string, flow *int64) {
	var decided *time.Time
	if status != "PENDING" {
		decided = &worldNow
	}
	w.exec(`INSERT INTO subject_link_revisions (id, link_id, number, category, url, normalized_url, title, visibility,
			flow_id, status, submitted_at, decided_at)
		VALUES ($1, $2, $3, 'MATERIALS', $4, $4, $5, $6, $7, $8, $9, $10)`,
		id, link, number, url, title, visibility, flow, status, worldNow, decided)
}

func (w *deletionWorld) linkVote(link, user uuid.UUID, value int) {
	w.exec(`INSERT INTO subject_link_votes (link_id, user_id, value, created_at) VALUES ($1, $2, $3, $4)`, link, user, value, worldNow)
}

func (w *deletionWorld) pin(user, link uuid.UUID) {
	w.exec(`INSERT INTO subject_link_pins (user_id, subject_id, period_key, link_id) VALUES ($1, $2, $3, $4)`,
		user, subjectID, period, link)
}

func (w *deletionWorld) review(id, author uuid.UUID, teacherISU int, text string, anonymous bool, verification string, score int) {
	var verifiedFlow *int64
	var due *time.Time
	if verification == "VERIFIED" {
		f := int64(flowID)
		verifiedFlow = &f
	}
	if verification == "PENDING" {
		due = &worldNow
	}
	w.exec(`INSERT INTO teacher_reviews (id, author_id, teacher_isu, subject_title, text, anonymous, score, verification,
			verified_flow_id, verification_due_at, created_at, updated_at)
		VALUES ($1, $2, $3, 'Физика', $4, $5, $6, $7, $8, $9, $10, $10)`,
		id, author, teacherISU, text, anonymous, score, verification, verifiedFlow, due, worldNow)
}

func (w *deletionWorld) reviewRevision(id, review uuid.UUID, number int, text, status string) {
	var decided *time.Time
	if status != "PENDING" {
		decided = &worldNow
	}
	w.exec(`INSERT INTO teacher_review_revisions (id, review_id, number, subject_title, text, status, submitted_at, decided_at)
		VALUES ($1, $2, $3, 'Физика', $4, $5, $6, $7)`, id, review, number, text, status, worldNow, decided)
}

func (w *deletionWorld) openCase(targetType string, target uuid.UUID, status, reason string) uuid.UUID {
	id := uuid.New()
	var resolved *time.Time
	if status != "OPEN" {
		resolved = &worldNow
	}
	w.exec(`INSERT INTO moderation_cases (id, target_type, target_id, status, reason, opened_at, resolved_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, targetType, target, status, reason, worldNow, resolved)
	return id
}

func (w *deletionWorld) report(targetType string, target, reporter uuid.UUID) {
	w.exec(`INSERT INTO moderation_reports (id, target_type, target_id, reporter_id, reason, created_at)
		VALUES ($1, $2, $3, $4, 'OTHER', $5)`, uuid.New(), targetType, target, reporter, worldNow)
}

// placeholders are the placeholders of deleted accounts, oldest first.
func (w *deletionWorld) placeholders() []uuid.UUID {
	w.t.Helper()
	rows, err := w.d.Q(w.ctx).Query(w.ctx, `SELECT id FROM users WHERE isu < 0 ORDER BY isu DESC`)
	if err != nil {
		w.t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		w.t.Fatal(err)
	}
	return ids
}

func (w *deletionWorld) placeholder() uuid.UUID {
	w.t.Helper()
	ids := w.placeholders()
	if len(ids) != 1 {
		w.t.Fatalf("placeholders: %v", ids)
	}
	return ids[0]
}

func (w *deletionWorld) placeholderISU() int {
	return w.int(`SELECT isu FROM users WHERE id = $1`, w.placeholder())
}

func (w *deletionWorld) int(sql string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.d.Q(w.ctx).QueryRow(w.ctx, sql, args...).Scan(&n); err != nil {
		w.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (w *deletionWorld) str(sql string, args ...any) string {
	w.t.Helper()
	var s string
	if err := w.d.Q(w.ctx).QueryRow(w.ctx, sql, args...).Scan(&s); err != nil {
		w.t.Fatalf("%s: %v", sql, err)
	}
	return s
}

func (w *deletionWorld) uuid(sql string, args ...any) uuid.UUID {
	w.t.Helper()
	var id uuid.UUID
	if err := w.d.Q(w.ctx).QueryRow(w.ctx, sql, args...).Scan(&id); err != nil {
		w.t.Fatalf("%s: %v", sql, err)
	}
	return id
}

// rows are the rows of sql as JSON objects, in the order of the query.
func (w *deletionWorld) rows(sql string) []string {
	w.t.Helper()
	rows, err := w.d.Q(w.ctx).Query(w.ctx, `SELECT to_jsonb(x)::text FROM (`+sql+`) x`)
	if err != nil {
		w.t.Fatalf("%s: %v", sql, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

// runbookReport is what docs/ops/account-deletion.sql prints: one "table | action | affected" line per step.
type runbookReport []string

func (r runbookReport) contains(s string) bool {
	return slices.ContainsFunc(r, func(line string) bool { return strings.Contains(line, s) })
}

// runRunbook runs docs/ops/account-deletion.sql for isu on one connection of d, as psql -v isu=<isu> runs it: psql
// substitutes :'isu' with the quoted value and \set ON_ERROR_STOP stops at the first error, which the simple query
// protocol does by itself. The test image has no psql of its own.
func runRunbook(t *testing.T, d *db.DB, isu int) (runbookReport, error) {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "docs", "ops", "account-deletion.sql"))
	if err != nil {
		t.Fatal(err)
	}
	var script []string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, `\set`) {
			continue
		}
		script = append(script, line)
	}
	sql := strings.ReplaceAll(strings.Join(script, "\n"), ":'isu'", "'"+strings.ReplaceAll(fmt.Sprint(isu), "'", "''")+"'")
	ctx := context.Background()
	conn, err := d.Pool().Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	results, err := conn.Conn().PgConn().Exec(ctx, sql).ReadAll()
	if err != nil {
		// The failed statement leaves the script's transaction open and aborted.
		if _, rerr := conn.Exec(ctx, "ROLLBACK"); rerr != nil {
			t.Fatal(rerr)
		}
		return nil, err
	}
	var report runbookReport
	for _, r := range results {
		for _, row := range r.Rows {
			cells := make([]string, len(row))
			for i, c := range row {
				cells[i] = string(c)
			}
			report = append(report, strings.Join(cells, " | "))
		}
	}
	return report, nil
}

// deletionService is the service of DELETE /api/users/me over the real part of every feature, on d, at the clock's
// time. Every feature is built the way internal/app builds it, with only what its part of the deletion needs.
func deletionService(t *testing.T, d *db.DB, c *clock.Fake) *users.Service {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	cfg := testConfig(t, noDatabase, "n-deletion")
	counters := metrics.NewDailyCounters(c)
	mod := moderation.New(moderation.Deps{DB: d, Clock: c, Log: log})
	copies := reviewssync.New(reviewssync.Deps{DB: d, Clock: c, Log: log, Config: cfg.ReviewsSync}).Copies()
	linksModule := links.New(links.Deps{DB: d, Clock: c, Log: log, Cases: mod.Cases(), Reports: mod.Reports()})
	reviewsModule := reviews.New(reviews.Deps{DB: d, Clock: c, Log: log, Cases: mod.Cases(), Reports: mod.Reports(),
		Copies: copies})
	return users.New(users.Deps{DB: d, Clock: c, Log: log, Deletion: users.AccountDeleters{
		Cases:        mod.Cases(),
		Links:        linksModule.AccountDeletion(),
		Reviews:      reviewsModule.AccountDeletion(),
		Moderation:   mod.AccountDeletion(),
		Schedule:     schedule.New(schedule.Deps{DB: d, Clock: c}).AccountDeletion(),
		Social:       social.New(social.Deps{DB: d, Clock: c, Counters: counters}).AccountDeletion(),
		Push:         push.New(push.Deps{DB: d, Clock: c, Counters: counters, Log: log}).AccountDeletion(),
		SportQueue:   queue.New(queue.Deps{DB: d, Clock: c, Log: log, Counters: counters}).AccountDeletion(),
		SportCatalog: catalog.New(catalog.Deps{DB: d, Clock: c, Log: log}).AccountDeletion(),
		Connections:  connections.New(connections.Deps{DB: d, Clock: c, Log: log, Config: cfg.Connections}).AccountDeletion(),
		Activity:     activity.New(activity.Deps{DB: d, Clock: c, Log: log}).AccountDeletion(),
		Services:     services.New(services.Deps{DB: d, Clock: c, Log: log}).AccountDeletion(),
	}}).Service()
}

// deletionFixture is a filled database with both ways to delete the account.
type deletionFixture struct {
	*deletionWorld
	// url is the database's, for an App on it.
	url     string
	service *users.Service
	// deletedAt is the service's deletion time; every timestamp of the world is earlier.
	deletedAt time.Time
}

func setupDeletion(t *testing.T) *deletionFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	url := pgtest.URL(t)
	d, err := db.Open(ctx, url, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	deletedAt := time.Now().UTC().Truncate(time.Microsecond)
	return &deletionFixture{deletionWorld: newDeletionWorld(t, d), url: url,
		service: deletionService(t, d, clock.At(deletedAt)), deletedAt: deletedAt}
}

// deleters are the two ways to delete an account: the runbook and the service.
var deleters = []struct {
	name string
	run  func(f *deletionFixture, isu int) error
}{
	{"runbook", func(f *deletionFixture, isu int) error {
		report, err := runRunbook(f.t, f.d, isu)
		if err == nil && !report.contains("placeholder created") && !report.contains("not found, nothing changed") {
			return fmt.Errorf("the report has no users line: %v", report)
		}
		return err
	}},
	{"service", func(f *deletionFixture, isu int) error { return f.service.DeleteAccount(f.ctx, isu) }},
}

// Foreign keys to users as of V48; a new one needs a matching step in docs/ops/account-deletion.sql and in the
// account deletion of the feature that owns the table.
var handledReferences = []string{
	"user_settings.user_id", "user_study_groups.user_id", "push_devices.user_id", "sport_slot_subscriptions.user_id",
	"sport_auto_sign_entries.user_id", "sport_free_sign_entries.user_id", "sport_bookings.user_id",
	"friendships.requester_id", "friendships.addressee_id", "user_roles.user_id", "moderation_decisions.moderator_id",
	"moderation_decision_reverts.reverted_by", "user_restrictions.user_id", "user_restrictions.revoked_by",
	"moderation_settings.updated_by", "moderation_reports.reporter_id", "subject_links.owner_id",
	"subject_link_votes.user_id", "subject_link_pins.user_id", "schedule_flows.user_id", "connections.user_id",
	"app_settings.updated_by", "admin_audit.actor_id", "service_credentials.updated_by", "teacher_reviews.author_id",
	"teacher_review_votes.user_id", "external_teacher_review_votes.user_id", "teacher_summaries.hidden_by",
	"connection_users.user_id", "connection_events.user_id", "connection_pair_challenges.opened_by",
	"client_installs.user_id", "stats_user_active_weeks.user_id", "moderation_notices.recipient_id",
	"sport_attempts.user_id", "sheet_sync.user_id",
}

func TestAccountDeletionHandlesEveryReferenceToUsers(t *testing.T) {
	f := setupDeletion(t)
	got := f.rows(`SELECT c.conrelid::regclass::text || '.' || a.attname AS ref
		FROM pg_constraint c JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = ANY (c.conkey)
		WHERE c.contype = 'f' AND c.confrelid = 'users'::regclass`)
	var refs []string
	for _, row := range got {
		var r struct{ Ref string }
		if err := json.Unmarshal([]byte(row), &r); err != nil {
			t.Fatal(err)
		}
		refs = append(refs, r.Ref)
	}
	sort.Strings(refs)
	want := slices.Clone(handledReferences)
	sort.Strings(want)
	if !slices.Equal(refs, want) {
		t.Errorf("references to users\n%v\nwant\n%v", refs, want)
	}
}

func TestAccountDeletionRemovesTheAccount(t *testing.T) {
	for _, del := range deleters {
		t.Run(del.name, func(t *testing.T) {
			f := setupDeletion(t)
			if err := del.run(f, delISU); err != nil {
				t.Fatal(err)
			}

			if n := f.int(`SELECT count(*) FROM users WHERE isu = $1`, delISU); n != 0 {
				t.Error("the account is still there")
			}
			placeholder := f.placeholder()
			if got := f.str(`SELECT name || ' ' || (picture_url IS NULL) || ' ' || (created_at = $2)
				FROM users WHERE id = $1`, placeholder, registered); got != users.PlaceholderName+" true true" {
				t.Errorf("placeholder %q", got)
			}
			if got := f.str(`SELECT auto_sign_limit || ' ' || sport_visibility || ' ' || schedule_visibility || ' ' ||
				friends_visibility FROM user_settings WHERE user_id = $1`, placeholder); got != "0 NOBODY NOBODY NOBODY" {
				t.Errorf("placeholder settings %q", got)
			}
			for _, q := range []string{
				`SELECT count(*) FROM user_settings WHERE user_id = $1`,
				`SELECT count(*) FROM sheet_sync WHERE user_id = $1`,
				`SELECT count(*) FROM user_study_groups WHERE user_id = $1`,
				`SELECT count(*) FROM user_roles WHERE user_id = $1`,
				`SELECT count(*) FROM push_devices WHERE user_id = $1`,
				`SELECT count(*) FROM friendships WHERE requester_id = $1 OR addressee_id = $1`,
				`SELECT count(*) FROM sport_attempts WHERE user_id = $1`,
				`SELECT count(*) FROM sport_attempt_reports r JOIN sport_attempts a ON a.id = r.attempt_id WHERE a.user_id = $1`,
				`SELECT count(*) FROM sport_slot_subscriptions WHERE user_id = $1`,
				`SELECT count(*) FROM sport_auto_sign_entries WHERE user_id = $1`,
				`SELECT count(*) FROM sport_free_sign_entries WHERE user_id = $1`,
				`SELECT count(*) FROM sport_bookings WHERE user_id = $1`,
				`SELECT count(*) FROM subject_link_pins WHERE user_id = $1`,
				`SELECT count(*) FROM schedule_flows WHERE user_id = $1`,
				`SELECT count(*) FROM connections WHERE user_id = $1`,
				`SELECT count(*) FROM connection_pair_challenges WHERE opened_by = $1`,
				`SELECT count(*) FROM user_restrictions WHERE user_id = $1`,
				`SELECT count(*) FROM connection_users WHERE user_id = $1`,
				`SELECT count(*) FROM connection_events WHERE user_id = $1`,
				`SELECT count(*) FROM client_installs WHERE user_id = $1`,
				`SELECT count(*) FROM stats_user_active_weeks WHERE user_id = $1`,
				`SELECT count(*) FROM moderation_notices WHERE recipient_id = $1`,
			} {
				if n := f.int(q, f.deleted); n != 0 {
					t.Errorf("%s: %d", q, n)
				}
			}
			if f.int(`SELECT count(*) FROM connection_session_deliveries`) != 1 ||
				f.int(`SELECT count(*) FROM connection_session_deliveries d JOIN connections c
					ON c.id = d.connection_id WHERE c.user_id = $1 AND d.sealed_blob IS NOT NULL`, f.other) != 1 {
				t.Error("account deletion did not preserve exactly the other owner's pending delivery")
			}
			if n := f.int(`SELECT count(*) FROM schedule_lessons WHERE user_isu = $1`, delISU); n != 0 {
				t.Errorf("lessons: %d", n)
			}
			// The account's role is gone; the one it granted stays and names the placeholder.
			if got := f.str(`SELECT string_agg(a.isu || ' ' || (u.id = $1), ',') FROM service_access a
				LEFT JOIN users u ON u.isu = a.granted_by`, placeholder); got != fmt.Sprint(otherISU, " true") {
				t.Errorf("service roles %q", got)
			}
			if n := f.int(`SELECT count(*) FROM sso_sessions`); n != 1 {
				t.Errorf("%d iw_sso tokens, want the other owner's", n)
			}
			for _, table := range []string{"sheet_sync", "user_study_groups", "user_roles", "push_devices", "sport_bookings", "connections",
				"user_restrictions"} {
				if n := f.int(`SELECT count(*) FROM `+table+` WHERE user_id = $1`, placeholder); n != 0 {
					t.Errorf("placeholder's %s: %d", table, n)
				}
			}
			if n := f.int(`SELECT count(*) FROM friendships WHERE requester_id = $1 OR addressee_id = $1`, placeholder); n != 0 {
				t.Errorf("placeholder's friendships: %d", n)
			}
			// Only the flow that labels the kept FLOW link moves to the placeholder.
			if got := f.rows(`SELECT flow_id FROM schedule_flows WHERE user_id = '` + placeholder.String() + `'`); !slices.Equal(got,
				[]string{fmt.Sprintf(`{"flow_id": %d}`, flowID)}) {
				t.Errorf("placeholder's flows %v", got)
			}
		})
	}
}

func TestAccountDeletionKeepsPublishedContent(t *testing.T) {
	for _, del := range deleters {
		t.Run(del.name, func(t *testing.T) {
			f := setupDeletion(t)
			if err := del.run(f, delISU); err != nil {
				t.Fatal(err)
			}
			placeholder := f.placeholder()

			// The rows carry the shown content, not the unpublished drafts.
			if got := f.str(`SELECT owner_id || ' ' || url || ' ' || title || ' ' || (updated_at > created_at)
				FROM subject_links WHERE id = $1`, f.publishedLink); got != placeholder.String()+" https://example.org/published Опубликовано true" {
				t.Errorf("published link %q", got)
			}
			if got := f.str(`SELECT owner_id || ' ' || visibility || ' ' || flow_id FROM subject_links WHERE id = $1`,
				f.flowLink); got != fmt.Sprintf("%s FLOW %d", placeholder, flowID) {
				t.Errorf("flow link %q", got)
			}
			if got := f.str(`SELECT author_id || ' ' || anonymous || ' ' || text || ' ' || verification || ' ' ||
				(verification_due_at IS NULL) || ' ' || (updated_at > created_at) || ' ' || score
				FROM teacher_reviews WHERE id = $1`, f.publishedReview); got != placeholder.String()+" true "+publishedText+" UNVERIFIED true true 1" {
				t.Errorf("published review %q", got)
			}
			if n := f.int(`SELECT count(*) FROM teacher_review_flows WHERE review_id = $1`, f.publishedReview); n != 0 {
				t.Errorf("flows of the kept review: %d", n)
			}
			if n := f.int(`SELECT count(*) FROM subject_link_pins WHERE link_id = $1`, f.publishedLink); n != 1 {
				t.Errorf("others' pins of the kept link: %d", n)
			}
			if got := f.int(`SELECT score FROM subject_links WHERE id = $1`, f.publishedLink); got != 2 {
				t.Errorf("score of the kept link %d", got)
			}
			if n := f.int(`SELECT count(*) FROM moderation_reports WHERE target_id = $1`, f.publishedLinkRevision); n != 1 {
				t.Errorf("reports on the kept link: %d", n)
			}
			if n := f.int(`SELECT count(*) FROM subject_link_revisions WHERE link_id = ANY ($1) AND (flow_options IS NOT NULL OR sheet_match IS NOT NULL)`,
				[]uuid.UUID{f.publishedLink, f.flowLink}); n != 0 {
				t.Errorf("flow options or sheet match of kept links: %d", n)
			}
		})
	}
}

func TestAccountDeletionWithdrawsDraftsAndDeletesUnpublishedContent(t *testing.T) {
	for _, del := range deleters {
		t.Run(del.name, func(t *testing.T) {
			f := setupDeletion(t)
			if err := del.run(f, delISU); err != nil {
				t.Fatal(err)
			}

			if got := f.str(`SELECT status FROM subject_link_revisions WHERE id = $1`, f.publishedLinkDraft); got != "WITHDRAWN" {
				t.Errorf("link draft %s", got)
			}
			if got := f.str(`SELECT status FROM teacher_review_revisions WHERE id = $1`, f.publishedReviewDraft); got != "WITHDRAWN" {
				t.Errorf("review draft %s", got)
			}
			for _, link := range []uuid.UUID{f.privateLink, f.pendingLink, f.hiddenLink} {
				if n := f.int(`SELECT count(*) FROM subject_links WHERE id = $1`, link) +
					f.int(`SELECT count(*) FROM subject_link_revisions WHERE link_id = $1`, link); n != 0 {
					t.Errorf("link %s: %d rows", link, n)
				}
			}
			if n := f.int(`SELECT count(*) FROM teacher_reviews WHERE id = $1`, f.pendingReview) +
				f.int(`SELECT count(*) FROM teacher_review_revisions WHERE review_id = $1`, f.pendingReview); n != 0 {
				t.Errorf("pending review: %d rows", n)
			}
			// Cases outlive their targets as withdrawn history; reports on removed revisions go.
			for _, c := range []uuid.UUID{f.publishedLinkDraftCase, f.pendingLinkCase, f.hiddenLinkCase,
				f.publishedReviewDraftCase, f.pendingReviewCase} {
				if got := f.str(`SELECT status || ' ' || (resolved_at IS NOT NULL) FROM moderation_cases WHERE id = $1`, c); got != "WITHDRAWN true" {
					t.Errorf("case %s: %s", c, got)
				}
			}
			if n := f.int(`SELECT count(*) FROM moderation_reports WHERE target_id IN ($1, $2)`, f.pendingLinkRevision,
				f.pendingReviewRevision); n != 0 {
				t.Errorf("reports on removed revisions: %d", n)
			}
			if n := f.int(`SELECT count(*) FROM subject_link_pins WHERE link_id = $1`, f.pendingLink); n != 0 {
				t.Errorf("pins of a removed link: %d", n)
			}
		})
	}
}

func TestAccountDeletionRecalculatesScores(t *testing.T) {
	for _, del := range deleters {
		t.Run(del.name, func(t *testing.T) {
			f := setupDeletion(t)
			if err := del.run(f, delISU); err != nil {
				t.Fatal(err)
			}

			for _, c := range []struct {
				sql  string
				arg  uuid.UUID
				want int
			}{
				{`SELECT score FROM subject_links WHERE id = $1`, f.otherLink, 1},
				{`SELECT count(*) FROM subject_link_votes WHERE link_id = $1 AND value = -1`, f.otherLink, 0},
				{`SELECT score FROM teacher_reviews WHERE id = $1`, f.otherReview, 0},
				{`SELECT count(*) FROM teacher_review_votes WHERE review_id = $1`, f.otherReview, 0},
				{`SELECT score FROM external_teacher_reviews WHERE id = $1`, f.externalReview, 1},
				{`SELECT count(*) FROM external_teacher_review_votes WHERE review_id = $1`, f.externalReview, 1},
			} {
				if got := f.int(c.sql, c.arg); got != c.want {
					t.Errorf("%s: %d, want %d", c.sql, got, c.want)
				}
			}
		})
	}
}

func TestAccountDeletionKeepsTheHistoryUnderThePlaceholder(t *testing.T) {
	for _, del := range deleters {
		t.Run(del.name, func(t *testing.T) {
			f := setupDeletion(t)
			if err := del.run(f, delISU); err != nil {
				t.Fatal(err)
			}
			placeholder := f.placeholder()

			for _, q := range []string{
				`SELECT reporter_id FROM moderation_reports WHERE target_id = '` + f.otherReviewRevision.String() + `'`,
				`SELECT moderator_id FROM moderation_decisions WHERE id = '` + f.dismissDecision.String() + `'`,
				`SELECT reverted_by FROM moderation_decision_reverts WHERE decision_id = '` + f.dismissDecision.String() + `'`,
				`SELECT revoked_by FROM user_restrictions WHERE user_id = '` + f.other.String() + `'`,
				`SELECT updated_by FROM moderation_settings WHERE key = '` + settingKey + `'`,
			} {
				if got := f.uuid(q); got != placeholder {
					t.Errorf("%s: %s", q, got)
				}
			}
			if got := f.str(`SELECT string_agg(target, ',') FROM admin_audit WHERE actor_id = $1 AND action <> 'ACCOUNT_DELETED'`,
				placeholder); got != fmt.Sprintf("user:%d", otherISU) {
				t.Errorf("the placeholder's audit entries %q", got)
			}
			if got := f.str(`SELECT string_agg(target, ',') FROM admin_audit WHERE actor_id = $1`, f.other); got != fmt.Sprintf("user:%d", f.placeholderISU()) {
				t.Errorf("the audit target of the account %q", got)
			}
			if n := f.int(`SELECT count(*) FROM moderation_decisions WHERE id = $1`, f.restrictDecision); n != 1 {
				t.Errorf("the other moderator's decision: %d", n)
			}
		})
	}
}

func TestAccountDeletionPlaceholderSaysNothingAboutTheAccount(t *testing.T) {
	for _, del := range deleters {
		t.Run(del.name, func(t *testing.T) {
			f := setupDeletion(t)
			if err := del.run(f, delISU); err != nil {
				t.Fatal(err)
			}

			isu := f.placeholderISU()
			if isu >= 0 || isu == -delISU {
				t.Errorf("placeholder ISU %d", isu)
			}
			if n := f.int(`SELECT count(*) FROM users WHERE isu IN ($1, $2)`, delISU, -delISU); n != 0 {
				t.Errorf("users with the account's ISU: %d", n)
			}
			if n := f.int(`SELECT count(*) FROM admin_audit WHERE target LIKE $1`, fmt.Sprintf("%%%d%%", delISU)); n != 0 {
				t.Errorf("audit rows naming the account's ISU: %d", n)
			}
			// The placeholder is a nameable author without any audience.
			c := clock.At(f.deletedAt)
			s := users.New(users.Deps{DB: f.d, Clock: c}).Service()
			viewer, err := s.User(f.ctx, f.other)
			if err != nil {
				t.Fatal(err)
			}
			owner, err := s.User(f.ctx, f.placeholder())
			if err != nil {
				t.Fatal(err)
			}
			data, err := s.UserDataFor(f.ctx, viewer, owner)
			if err != nil {
				t.Fatal(err)
			}
			if data.ISU != isu || data.Name != users.PlaceholderName || data.PictureURL != nil ||
				len(data.Groups) != 0 || data.Capabilities != (wire.UserCapabilities{}) {
				t.Errorf("placeholder data %+v", data)
			}
		})
	}
}

// othersState are the rows of the other two accounts, without the scores the deleted account's votes counted in and
// the rows the deletion changes on purpose: a pin and reports on removed content and the audit target naming the
// account.
func (f *deletionFixture) othersState() []string {
	ids := fmt.Sprintf("'%s', '%s'", f.other, f.third)
	var out []string
	for _, q := range []string{
		"SELECT * FROM users WHERE id IN (" + ids + ") ORDER BY isu",
		"SELECT * FROM user_settings WHERE user_id IN (" + ids + ") ORDER BY user_id",
		"SELECT * FROM sheet_sync WHERE user_id IN (" + ids + ") ORDER BY user_id",
		"SELECT * FROM user_study_groups WHERE user_id IN (" + ids + ") ORDER BY user_id",
		"SELECT * FROM push_devices WHERE user_id IN (" + ids + ") ORDER BY id",
		"SELECT * FROM friendships WHERE requester_id IN (" + ids + ") AND addressee_id IN (" + ids + ") ORDER BY id",
		"SELECT * FROM sport_bookings WHERE user_id IN (" + ids + ") ORDER BY id",
		fmt.Sprintf("SELECT * FROM schedule_lessons WHERE user_isu IN (%d, %d) ORDER BY id", otherISU, thirdISU),
		"SELECT * FROM schedule_flows WHERE user_id IN (" + ids + ") ORDER BY user_id, flow_id",
		"SELECT id, owner_id, url, title, visibility, hidden_at FROM subject_links WHERE owner_id IN (" + ids + ") ORDER BY id",
		"SELECT * FROM subject_link_revisions WHERE link_id IN (SELECT id FROM subject_links WHERE owner_id IN (" + ids + ")) ORDER BY id",
		"SELECT * FROM subject_link_votes WHERE user_id IN (" + ids + ") ORDER BY link_id, user_id",
		"SELECT * FROM subject_link_pins WHERE user_id IN (" + ids + ") AND link_id <> '" + f.pendingLink.String() + "' ORDER BY user_id",
		"SELECT id, author_id, text, anonymous, verification FROM teacher_reviews WHERE author_id IN (" + ids + ") ORDER BY id",
		"SELECT * FROM teacher_review_votes WHERE user_id IN (" + ids + ") ORDER BY review_id, user_id",
		"SELECT * FROM external_teacher_review_votes WHERE user_id IN (" + ids + ") ORDER BY review_id, user_id",
		"SELECT * FROM moderation_reports WHERE reporter_id IN (" + ids + ") AND target_id NOT IN ('" + f.pendingLinkRevision.String() +
			"', '" + f.pendingReviewRevision.String() + "') ORDER BY id",
		"SELECT * FROM moderation_decisions WHERE moderator_id IN (" + ids + ") ORDER BY id",
		"SELECT id, user_id, capability, decision_id FROM user_restrictions WHERE user_id IN (" + ids + ") ORDER BY id",
		fmt.Sprintf("SELECT * FROM admin_audit WHERE actor_id IN (%s) AND target <> 'user:%d' AND target NOT LIKE 'user:-%%' ORDER BY id",
			ids, delISU),
	} {
		out = append(out, strings.Join(f.rows(q), "\n"))
	}
	return out
}

func TestAccountDeletionKeepsOtherAccounts(t *testing.T) {
	for _, del := range deleters {
		t.Run(del.name, func(t *testing.T) {
			f := setupDeletion(t)
			before := f.othersState()

			if err := del.run(f, delISU); err != nil {
				t.Fatal(err)
			}

			after := f.othersState()
			for i := range before {
				if before[i] != after[i] {
					t.Errorf("changed:\n%s\n->\n%s", before[i], after[i])
				}
			}
		})
	}
}

// everything is every table, row for row, sorted.
func (f *deletionFixture) everything() map[string][]string {
	f.t.Helper()
	tables := f.rows(`SELECT tablename AS t FROM pg_tables WHERE schemaname = 'public' ORDER BY 1`)
	out := map[string][]string{}
	for _, row := range tables {
		var r struct{ T string }
		if err := json.Unmarshal([]byte(row), &r); err != nil {
			f.t.Fatal(err)
		}
		rows := f.rows(`SELECT * FROM ` + r.T)
		sort.Strings(rows)
		out[r.T] = rows
	}
	return out
}

func TestAccountDeletionSecondRunChangesNothing(t *testing.T) {
	for _, del := range deleters {
		t.Run(del.name, func(t *testing.T) {
			f := setupDeletion(t)
			if err := del.run(f, delISU); err != nil {
				t.Fatal(err)
			}
			before := f.everything()

			if del.name == "runbook" {
				report, err := runRunbook(t, f.d, delISU)
				if err != nil {
					t.Fatal(err)
				}
				if !report.contains("not found, nothing changed") {
					t.Errorf("report %v", report)
				}
			} else if err := del.run(f, delISU); err != nil {
				t.Fatal(err)
			}

			assertSameTables(t, before, f.everything())
		})
	}
}

func TestAccountDeletionOfARecreatedAccount(t *testing.T) {
	for _, del := range deleters {
		t.Run(del.name, func(t *testing.T) {
			f := setupDeletion(t)
			if err := del.run(f, delISU); err != nil {
				t.Fatal(err)
			}
			first := f.placeholder()
			recreated := f.insertUser(delISU, nil, worldNow)

			if err := del.run(f, delISU); err != nil {
				t.Fatal(err)
			}

			if n := f.int(`SELECT count(*) FROM users WHERE id = $1 OR isu = $2`, recreated, delISU); n != 0 {
				t.Error("the recreated account is still there")
			}
			if all := f.placeholders(); len(all) != 2 || !slices.Contains(all, first) {
				t.Errorf("placeholders %v", all)
			}
		})
	}
}

func TestAccountDeletionRefusesANonPositiveISU(t *testing.T) {
	for _, del := range deleters {
		t.Run(del.name, func(t *testing.T) {
			f := setupDeletion(t)
			before := f.everything()

			err := del.run(f, -delISU)

			if err == nil || !strings.Contains(err.Error(), "isu must be a positive ISU number") {
				t.Errorf("error %v", err)
			}
			if del.name == "runbook" {
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) {
					t.Errorf("not a database error: %v", err)
				}
			}
			assertSameTables(t, before, f.everything())
		})
	}
}

func assertSameTables(t *testing.T, want, got map[string][]string) {
	t.Helper()
	if !slices.Equal(slices.Sorted(maps.Keys(want)), slices.Sorted(maps.Keys(got))) {
		t.Fatalf("tables %v, want %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
	for _, table := range slices.Sorted(maps.Keys(want)) {
		if !slices.Equal(want[table], got[table]) {
			t.Errorf("%s:\n%s\nwant\n%s", table, strings.Join(got[table], "\n"), strings.Join(want[table], "\n"))
		}
	}
}

// snapshot is every table with what differs between two deletions by design normalized: the placeholder's random
// id and its ISU from the sequence (each run takes the next number), the deletion time, and the service's own audit
// row (the runbook reports into a temporary table instead).
func (f *deletionFixture) snapshot() map[string][]string {
	f.t.Helper()
	placeholder := f.placeholder().String()
	placeholderISU := float64(f.placeholderISU())
	normalize := func(v any) any {
		switch x := v.(type) {
		case string:
			if x == placeholder {
				return "<placeholder>"
			}
			if x == fmt.Sprintf("user:%d", int(placeholderISU)) {
				return "user:<placeholder isu>"
			}
			if at, err := time.Parse("2006-01-02T15:04:05.999999Z07:00", x); err == nil && !at.Before(f.deletedAt) {
				return "<deletion time>"
			}
		case float64:
			if x == placeholderISU {
				return "<placeholder isu>"
			}
		}
		return v
	}
	out := map[string][]string{}
	for table, rows := range f.everything() {
		var normalized []string
		for _, row := range rows {
			var m map[string]any
			if err := json.Unmarshal([]byte(row), &m); err != nil {
				f.t.Fatal(err)
			}
			if table == "admin_audit" && m["action"] == "ACCOUNT_DELETED" {
				continue
			}
			for k, v := range m {
				m[k] = normalize(v)
			}
			raw, err := json.Marshal(m)
			if err != nil {
				f.t.Fatal(err)
			}
			normalized = append(normalized, string(raw))
		}
		sort.Strings(normalized)
		out[table] = normalized
	}
	return out
}

// errRollback ends the service's transaction after the snapshot, so the runbook sees the untouched world.
var errRollback = errors.New("roll back")

// The service leaves every table as the runbook does: the service runs in a transaction that is rolled back after a
// snapshot, then the runbook runs on the same untouched world (Kotlin AccountDeletionServiceTest).
func TestAccountDeletionServiceLeavesWhatTheRunbookLeaves(t *testing.T) {
	f := setupDeletion(t)
	var byService map[string][]string
	err := f.d.InTx(f.ctx, func(ctx context.Context) error {
		if err := f.service.DeleteAccount(ctx, delISU); err != nil {
			return err
		}
		inTx := *f
		world := *f.deletionWorld
		world.ctx = ctx
		inTx.deletionWorld = &world
		byService = inTx.snapshot()
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
	if n := f.int(`SELECT count(*) FROM users WHERE isu < 0`); n != 0 {
		t.Fatal("the service's deletion was not rolled back")
	}

	if _, err := runRunbook(t, f.d, delISU); err != nil {
		t.Fatal(err)
	}

	assertSameTables(t, f.snapshot(), byService)
}

// The service records the deletion against the placeholder, at its clock's time.
func TestAccountDeletionServiceRecordsTheDeletion(t *testing.T) {
	f := setupDeletion(t)
	if err := f.service.DeleteAccount(f.ctx, delISU); err != nil {
		t.Fatal(err)
	}

	got := f.rows(`SELECT actor_id, target, created_at = '` + f.deletedAt.Format(time.RFC3339Nano) + `'::timestamptz AS at,
		details FROM admin_audit WHERE action = 'ACCOUNT_DELETED'`)
	want := fmt.Sprintf(`{"at": true, "target": "user:%d", "details": null, "actor_id": "%s"}`, f.placeholderISU(), f.placeholder())
	if len(got) != 1 || got[0] != want {
		t.Errorf("audit %v, want %s", got, want)
	}
}

// Published links and reviews stay visible to others under the placeholder, through the whole app: the kept link
// names the placeholder as its author and keeps its flow label, the kept review has no author.
func TestAccountDeletionShowsKeptContentToOthers(t *testing.T) {
	for _, del := range deleters {
		t.Run(del.name, func(t *testing.T) {
			f := setupDeletion(t)
			if err := del.run(f, delISU); err != nil {
				t.Fatal(err)
			}
			// The other account is an ISU member of the flow, checked just now: the app runs on the real clock.
			f.exec(`INSERT INTO isu_flows (potok_id, members_checked_at) VALUES ($1, $2)`, flowID, time.Now())
			f.exec(`INSERT INTO isu_flow_members (potok_id, isu) VALUES ($1, $2)`, flowID, otherISU)
			w := newWorld(t)
			cfg := testConfig(t, f.url, "n-deletion")
			opt := w.options(cfg, Options{})
			opt.Ports.Users = nil
			h := build(t, cfg, opt).Handler()
			get := func(path string, out any) {
				t.Helper()
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.Header.Set("Authorization", w.realm.Bearer(t, otherISU, "phone"))
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
				}
				var env struct{ Data json.RawMessage }
				if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(env.Data, out); err != nil {
					t.Fatalf("%s: %v", rec.Body, err)
				}
			}
			placeholder := wire.UserData{ISU: f.placeholderISU(), Name: users.PlaceholderName, Groups: []wire.GroupData{}}

			var links wire.SubjectLinksResponse
			get(fmt.Sprintf("/api/subjects/%d/links?period=%s", subjectID, period), &links)
			shown := map[uuid.UUID]wire.SubjectLink{}
			for _, l := range append(slices.Clone(links.Mine), links.Shared...) {
				shown[l.ID] = l
			}
			if len(shown) != 3 {
				t.Errorf("shown links %v", slices.Collect(maps.Keys(shown)))
			}
			for _, id := range []uuid.UUID{f.publishedLink, f.flowLink, f.otherLink} {
				if _, ok := shown[id]; !ok {
					t.Errorf("link %s is not shown", id)
				}
			}
			published := shown[f.publishedLink]
			if published.URL != "https://example.org/published" || published.Title == nil || *published.Title != "Опубликовано" ||
				published.Score != 2 || !published.ReportedByMe || published.Author == nil || !sameUserData(*published.Author, placeholder) {
				t.Errorf("published link %+v", published)
			}
			flow := shown[f.flowLink]
			if flow.AudienceLabel == nil || *flow.AudienceLabel != "ФИЗ ПИИКТ 3.2" || flow.Author == nil ||
				!sameUserData(*flow.Author, placeholder) {
				t.Errorf("flow link %+v", flow)
			}

			var reviews wire.TeacherReviewsResponse
			get(fmt.Sprintf("/api/teachers/%d/reviews", teacher), &reviews)
			var own []wire.TeacherReview
			for _, r := range reviews.Reviews {
				if r.Kind == wire.TeacherReviewKindCommunity {
					own = append(own, r)
				}
			}
			if len(own) != 1 || own[0].ID != f.publishedReview || own[0].Author != nil || own[0].Text != publishedText ||
				own[0].Score != 1 || own[0].Verified {
				t.Errorf("reviews %+v", reviews.Reviews)
			}
		})
	}
}

// sameUserData compares what a placeholder author shows: no audience, no picture, no groups.
func sameUserData(got, want wire.UserData) bool {
	return got.ISU == want.ISU && got.Name == want.Name && got.PictureURL == nil && len(got.Groups) == 0 &&
		got.Capabilities == (wire.UserCapabilities{})
}
