package app

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

func insertUser(t *testing.T, d *db.DB, isu int) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := d.Q(context.Background()).Exec(context.Background(),
		`INSERT INTO users (id, isu, name, created_at) VALUES ($1, $2, 'Test User', now())`, id, isu)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestStorePostgres(t *testing.T) {
	d := pgtest.New(t)
	ctx := context.Background()
	actor := insertUser(t, d, 100001)
	m := New(Deps{DB: d, Fallback: testConfig})

	if row, err := m.Settings().Find(ctx, "sport.auto_sign_limit"); err != nil || row != nil {
		t.Fatalf("%+v %v", row, err)
	}
	at := time.Date(2026, 10, 4, 9, 0, 0, 123456000, time.UTC)
	if err := m.Settings().Store(ctx, "sport.auto_sign_limit", "12", actor, at); err != nil {
		t.Fatal(err)
	}
	if err := m.Settings().Store(ctx, "sport.auto_sign_limit", "14", actor, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	row, err := m.Settings().Find(ctx, "sport.auto_sign_limit")
	if err != nil || row == nil || row.Value != "14" || !row.UpdatedAt.Equal(at.Add(time.Hour)) || *row.UpdatedBy != actor {
		t.Fatalf("%+v %v", row, err)
	}

	if err := m.Versions().Store(ctx, client.AppPlatformAndroid, ports.AppVersion{Latest: "2.5", Minimum: "2.2", Note: ""}, actor, at); err != nil {
		t.Fatal(err)
	}
	view, err := m.Versions().View(ctx, client.AppPlatformAndroid)
	if err != nil || !view.Overridden || view.Latest != "2.5" || view.Minimum != "2.2" || view.Note != "" || !view.UpdatedAt.Equal(at) {
		t.Fatalf("%+v %v", view, err)
	}
	ios, err := m.Versions().Current(ctx, client.AppPlatformIOS)
	if err != nil || ios != (ports.AppVersion{Latest: "2.4", Minimum: "2.3", Note: ""}) {
		t.Fatalf("%+v %v", ios, err)
	}

	// The admin who changed a setting may be deleted; the row stays with no actor.
	if _, err := d.Q(ctx).Exec(ctx, `DELETE FROM users WHERE id = $1`, actor); err != nil {
		t.Fatal(err)
	}
	row, err = m.Settings().Find(ctx, "app.latest")
	if err != nil || row.UpdatedBy != nil {
		t.Fatalf("%+v %v", row, err)
	}
}
