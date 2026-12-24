package audit

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	fake "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

type row struct {
	id        uuid.UUID
	actor     uuid.UUID
	action    string
	target    string
	details   *string
	createdAt time.Time
}

func rows(t *testing.T, d *db.DB) []row {
	t.Helper()
	ctx := context.Background()
	found, err := d.Q(ctx).Query(ctx, `SELECT id, actor_id, action, target, details, created_at FROM admin_audit ORDER BY created_at, target`)
	if err != nil {
		t.Fatal(err)
	}
	defer found.Close()
	var all []row
	for found.Next() {
		var r row
		if err := found.Scan(&r.id, &r.actor, &r.action, &r.target, &r.details, &r.createdAt); err != nil {
			t.Fatal(err)
		}
		all = append(all, r)
	}
	if err := found.Err(); err != nil {
		t.Fatal(err)
	}
	return all
}

// actor inserts the least a users row needs: the audit has a foreign key to it.
func actor(t *testing.T, d *db.DB, isu int) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	id := uuid.New()
	if _, err := d.Q(ctx).Exec(ctx, `INSERT INTO users (id, isu) VALUES ($1, $2)`, id, isu); err != nil {
		t.Fatalf("insert a user: %v", err)
	}
	return id
}

func str(s string) *string { return &s }

func units(s string) int { return utf8.RuneCountInString(s) }

func TestRecord(t *testing.T) {
	d := pgtest.New(t)
	c := fake.Default()
	w := New(d, c)
	admin := actor(t, d, 970100)

	err := d.InTx(context.Background(), func(ctx context.Context) error {
		if err := w.Record(ctx, admin, RoleGranted, "user:200001", str("MODERATOR")); err != nil {
			return err
		}
		c.Advance(time.Second)
		return w.Record(ctx, admin, ReviewsSyncStarted, "reviews", nil)
	})
	if err != nil {
		t.Fatal(err)
	}

	got := rows(t, d)
	if len(got) != 2 {
		t.Fatalf("rows = %d, want 2", len(got))
	}
	first, second := got[0], got[1]
	if first.actor != admin || first.action != "ROLE_GRANTED" || first.target != "user:200001" || first.details == nil || *first.details != "MODERATOR" {
		t.Fatalf("first row = %+v", first)
	}
	if want := fake.Default().Now(); !first.createdAt.Equal(want) {
		t.Fatalf("created_at = %s, want %s", first.createdAt, want)
	}
	if second.action != "REVIEWS_SYNC_STARTED" || second.target != "reviews" || second.details != nil {
		t.Fatalf("second row = %+v", second)
	}
	if !second.createdAt.Equal(fake.Default().Now().Add(time.Second)) {
		t.Fatalf("created_at = %s", second.createdAt)
	}
	if first.id == second.id || first.id == uuid.Nil || first.id.Version() != 4 {
		t.Fatalf("ids = %s, %s, want two random UUIDs", first.id, second.id)
	}
}

func TestRecordNeedsATransaction(t *testing.T) {
	d := pgtest.New(t)
	w := New(d, fake.Default())
	admin := actor(t, d, 970100)

	err := w.Record(context.Background(), admin, RoleGranted, "user:200001", nil)
	if !errors.Is(err, db.ErrNoTransaction) {
		t.Fatalf("error = %v, want db.ErrNoTransaction", err)
	}
	// NoTx hides the transaction, so the record is refused there too.
	err = d.InTx(context.Background(), func(ctx context.Context) error {
		return w.Record(db.NoTx(ctx), admin, RoleGranted, "user:200001", nil)
	})
	if !errors.Is(err, db.ErrNoTransaction) {
		t.Fatalf("error under NoTx = %v, want db.ErrNoTransaction", err)
	}
	if got := rows(t, d); len(got) != 0 {
		t.Fatalf("rows = %d, want none", len(got))
	}
}

func TestRecordRollsBackWithTheChange(t *testing.T) {
	d := pgtest.New(t)
	w := New(d, fake.Default())
	admin := actor(t, d, 970100)

	failed := errors.New("the change failed")
	err := d.InTx(context.Background(), func(ctx context.Context) error {
		if err := w.Record(ctx, admin, SportSettingsChanged, "sport", nil); err != nil {
			return err
		}
		return failed
	})
	if !errors.Is(err, failed) {
		t.Fatalf("error = %v", err)
	}
	if got := rows(t, d); len(got) != 0 {
		t.Fatalf("rows = %d, want none after a rollback", len(got))
	}
}

func TestRecordCutsTargetAndDetails(t *testing.T) {
	d := pgtest.New(t)
	w := New(d, fake.Default())
	admin := actor(t, d, 970100)

	tests := []struct {
		name        string
		target      string
		details     *string
		wantTarget  string
		wantDetails *string
	}{
		{name: "at the widths", target: strings.Repeat("t", 200), details: str(strings.Repeat("d", 1000)), wantTarget: strings.Repeat("t", 200), wantDetails: str(strings.Repeat("d", 1000))},
		{name: "over the widths", target: strings.Repeat("t", 201), details: str(strings.Repeat("d", 1001)), wantTarget: strings.Repeat("t", 200), wantDetails: str(strings.Repeat("d", 1000))},
		// Characters, not bytes: Cyrillic is two bytes a character.
		{name: "cyrillic", target: strings.Repeat("ц", 250), details: str(strings.Repeat("я", 1200)), wantTarget: strings.Repeat("ц", 200), wantDetails: str(strings.Repeat("я", 1000))},
		// Code points, as PostgreSQL varchar(n) counts: an emoji is one character.
		{name: "outside the BMP", target: strings.Repeat("\U0001F600", 250), details: str(strings.Repeat("\U0001F600", 1200)), wantTarget: strings.Repeat("\U0001F600", 200), wantDetails: str(strings.Repeat("\U0001F600", 1000))},
		{name: "an emoji as the last character", target: strings.Repeat("t", 199) + "\U0001F600", details: str(strings.Repeat("d", 999) + "\U0001F600tail"), wantTarget: strings.Repeat("t", 199) + "\U0001F600", wantDetails: str(strings.Repeat("d", 999) + "\U0001F600")},
		{name: "empty", target: "", details: str(""), wantTarget: "", wantDetails: str("")},
		{name: "no details", target: "app", details: nil, wantTarget: "app", wantDetails: nil},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if _, err := d.Q(ctx).Exec(ctx, `DELETE FROM admin_audit`); err != nil {
				t.Fatal(err)
			}
			err := d.InTx(ctx, func(ctx context.Context) error {
				return w.Record(ctx, admin, Actions[i%len(Actions)], tt.target, tt.details)
			})
			if err != nil {
				t.Fatal(err)
			}
			got := rows(t, d)
			if len(got) != 1 {
				t.Fatalf("rows = %d", len(got))
			}
			if got[0].target != tt.wantTarget {
				t.Fatalf("target = %d units, want %d", units(got[0].target), units(tt.wantTarget))
			}
			switch {
			case tt.wantDetails == nil && got[0].details != nil:
				t.Fatalf("details = %q, want NULL", *got[0].details)
			case tt.wantDetails != nil && (got[0].details == nil || *got[0].details != *tt.wantDetails):
				t.Fatalf("details = %v, want %d units", got[0].details, units(*tt.wantDetails))
			}
		})
	}
}

func TestRecordRefusesAnUnknownActionAndActor(t *testing.T) {
	d := pgtest.New(t)
	w := New(d, fake.Default())
	admin := actor(t, d, 970100)

	err := d.InTx(context.Background(), func(ctx context.Context) error {
		return w.Record(ctx, admin, Action("ROLE_DELETED"), "user:1", nil)
	})
	if err == nil || !strings.Contains(err.Error(), "unknown action") {
		t.Fatalf("error = %v, want an unknown action", err)
	}
	// The actor must be a user: the foreign key refuses anyone else.
	err = d.InTx(context.Background(), func(ctx context.Context) error {
		return w.Record(ctx, uuid.New(), RoleGranted, "user:1", nil)
	})
	if err == nil {
		t.Fatal("an actor without a users row was accepted")
	}
	if got := rows(t, d); len(got) != 0 {
		t.Fatalf("rows = %d, want none", len(got))
	}
}

func TestActions(t *testing.T) {
	// The Kotlin enum AdminAuditAction, in its order.
	want := []string{
		"ROLE_GRANTED", "ROLE_REVOKED", "MODERATION_SETTINGS_CHANGED", "APP_VERSION_CHANGED", "SPORT_SETTINGS_CHANGED",
		"REVIEWS_SYNC_STARTED", "SERVICE_CREDENTIAL_REPLACED", "AI_SUMMARIES_RUN_STARTED", "AI_SUMMARY_HIDDEN",
		"AI_SUMMARY_SHOWN", "AI_SUMMARY_REGENERATION_REQUESTED", "AGENT_ACCESS_GRANTED", "AGENT_ACCESS_REVOKED",
		"CONNECTION_CLIENT_CHANGED",
		// Added after the port.
		"SERVICE_CHANGED", "SERVICE_SECRET_REPLACED", "SERVICE_ACCESS_GRANTED", "SERVICE_ACCESS_REVOKED",
		"RECAP_MODE_CHANGED",
	}
	got := Action("").EnumValues()
	if len(got) != 19 || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("actions = %v, want %v", got, want)
	}
	for _, action := range Actions {
		if !action.Valid() {
			t.Errorf("%s is not valid", action)
		}
		if len(action) > 40 {
			t.Errorf("%s does not fit admin_audit.action", action)
		}
	}
	for _, action := range []Action{"", "role_granted", "ROLE_DELETED"} {
		if action.Valid() {
			t.Errorf("%q is valid", action)
		}
	}
}

func TestTake(t *testing.T) {
	tests := []struct {
		in   string
		n    int
		want string
	}{
		{"", 3, ""},
		{"abc", 3, "abc"},
		{"abcd", 3, "abc"},
		{"abc", 0, ""},
		{"ёжик", 2, "ёж"},
		{"a\U0001F600b", 1, "a"},
		{"a\U0001F600b", 2, "a\U0001F600"},
		{"a\U0001F600b", 3, "a\U0001F600b"},
		{"\U0001F600", 1, "\U0001F600"},
		{"\U0001F600", 0, ""},
		{"a\xffb", 2, "a\xff"},
	}
	for _, tt := range tests {
		if got := take(tt.in, tt.n); got != tt.want {
			t.Errorf("take(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.want)
		}
		if got := units(take(tt.in, tt.n)); got > tt.n {
			t.Errorf("take(%q, %d) is %d characters long", tt.in, tt.n, got)
		}
	}
}
