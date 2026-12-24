package users

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRecapFigures(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	st := f.m.Statistics()
	at := func(day int) time.Time { return time.Date(2026, 9, day, 8, 0, 0, 0, time.UTC) }
	third := f.insert(t, 975003, userOpts{createdAt: at(3)})
	first := f.insert(t, 975001, userOpts{createdAt: at(1)})
	second := f.insert(t, 975002, userOpts{createdAt: at(2)})
	loner := f.insert(t, 975004, userOpts{createdAt: at(4)})
	// A deleted account's placeholder is no account and shifts no number.
	placeholder := f.insert(t, -1, userOpts{createdAt: at(1)})

	for id, want := range map[uuid.UUID]int64{first: 1, second: 2, third: 3, loner: 4} {
		if got, err := st.AccountNumber(ctx, id); err != nil || got != want {
			t.Errorf("number %d, %v; want %d", got, err, want)
		}
	}

	f.exec(t, `INSERT INTO qualifications (code, name) VALUES (975001, 'Synthetic')`)
	f.exec(t, `INSERT INTO faculties (id, name, short_name) VALUES (975001, 'Synthetic', 'SYN'), (975002, 'Other', 'OTH')`)
	group := func(name string, course, faculty int, members ...uuid.UUID) {
		id := uuid.New()
		f.exec(t, `INSERT INTO study_groups (id, name, course, qualification_id, faculty_id) VALUES ($1, $2, $3, 975001, $4)`,
			id, name, course, faculty)
		for _, m := range members {
			f.exec(t, `INSERT INTO user_study_groups (user_id, group_id) VALUES ($1, $2)`, m, id)
		}
	}
	// Second left the faculty of the first two: only the group of the highest course counts.
	group("K3121", 1, 975001, first, second, placeholder)
	group("K3221", 2, 975001, first, third)
	group("M3221", 2, 975002, second)
	for id, want := range map[uuid.UUID]int64{first: 2, third: 2, second: 1} {
		if got, err := st.FacultyAccounts(ctx, id); err != nil || got == nil || *got != want {
			t.Errorf("faculty %v, %v; want %d", got, err, want)
		}
	}
	if got, err := st.FacultyAccounts(ctx, loner); err != nil || got != nil {
		t.Errorf("without a group: %v, %v", got, err)
	}
}
