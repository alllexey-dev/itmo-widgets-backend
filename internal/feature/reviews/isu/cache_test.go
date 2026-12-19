package isu

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

var cacheNow = time.Date(2026, 9, 24, 9, 0, 0, 0, time.UTC)

const (
	cacheFlow   = int64(93724)
	cacheMember = 966201
)

func boolOf(t *testing.T, got *bool) string {
	t.Helper()
	if got == nil {
		return "nil"
	}
	if *got {
		return "true"
	}
	return "false"
}

func flowIDs(t *testing.T, d *db.DB) []int64 {
	t.Helper()
	rows, err := d.Q(context.Background()).Query(context.Background(), `SELECT potok_id FROM isu_flows ORDER BY potok_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

func count(t *testing.T, d *db.DB, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := d.Q(context.Background()).QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCacheTTLs(t *testing.T) {
	ctx := context.Background()
	c := NewCache(pgtest.New(t))
	if got, _ := c.Teachers(ctx, cacheFlow, cacheNow); got != nil {
		t.Fatal(got)
	}
	if got, _ := c.IsMember(ctx, cacheFlow, cacheMember, cacheNow); got != nil {
		t.Fatal(*got)
	}
	if err := c.SaveTeachers(ctx, cacheFlow, []int{142415, 471029}, cacheNow); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveMembers(ctx, cacheFlow, rosterOf(cacheMember, cacheMember+1), cacheNow); err != nil {
		t.Fatal(err)
	}
	month := cacheNow.Add(30 * 24 * time.Hour)
	if got, _ := c.Teachers(ctx, cacheFlow, month); !slices.Equal(got, []int{142415, 471029}) {
		t.Fatal(got)
	}
	if got, _ := c.Teachers(ctx, cacheFlow, month.Add(time.Second)); got != nil {
		t.Fatal(got)
	}
	cases := []struct {
		flow int64
		isu  int
		at   time.Time
		want string
	}{
		{cacheFlow, cacheMember, cacheNow.Add(24 * time.Hour), "true"},
		{cacheFlow, cacheMember + 2, cacheNow, "false"},
		{cacheFlow, cacheMember, cacheNow.Add(24*time.Hour + time.Second), "nil"},
		{96388, cacheMember, cacheNow, "nil"},
	}
	for _, tc := range cases {
		got, err := c.IsMember(ctx, tc.flow, tc.isu, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if boolOf(t, got) != tc.want {
			t.Fatalf("IsMember(%d, %d, %s) = %s, want %s", tc.flow, tc.isu, tc.at, boolOf(t, got), tc.want)
		}
	}
}

func TestCacheSaveReplacesOneList(t *testing.T) {
	ctx := context.Background()
	d := pgtest.New(t)
	c := NewCache(d)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.SaveTeachers(ctx, cacheFlow, []int{142415}, cacheNow))
	must(c.SaveMembers(ctx, cacheFlow, rosterOf(cacheMember), cacheNow))
	later := cacheNow.Add(time.Minute)
	must(c.SaveTeachers(ctx, cacheFlow, []int{471029}, later))
	must(c.SaveMembers(ctx, cacheFlow, nil, later))

	if got, _ := c.Teachers(ctx, cacheFlow, later); !slices.Equal(got, []int{471029}) {
		t.Fatal(got)
	}
	if got, _ := c.IsMember(ctx, cacheFlow, cacheMember, later); boolOf(t, got) != "false" {
		t.Fatal(boolOf(t, got))
	}
	if got, _ := c.Members(ctx, cacheFlow, later); got == nil || len(got) != 0 {
		t.Fatalf("an empty list is a known list: %v", got)
	}
	if n := count(t, d, `SELECT count(*) FROM isu_flow_members WHERE potok_id = $1`, cacheFlow); n != 0 {
		t.Fatal(n)
	}
	if ok, _ := c.IsFlowTeacher(ctx, 471029); !ok {
		t.Fatal("471029 teaches a cached flow")
	}
	if ok, _ := c.IsFlowTeacher(ctx, 142415); ok {
		t.Fatal("142415 was replaced")
	}
}

func TestCachePurge(t *testing.T) {
	ctx := context.Background()
	d := pgtest.New(t)
	c := NewCache(d)
	day := 24 * time.Hour
	for _, step := range []error{
		c.SaveTeachers(ctx, 1, []int{142415}, cacheNow),
		c.SaveMembers(ctx, 1, rosterOf(cacheMember), cacheNow),
		c.SaveTeachers(ctx, 2, []int{142415}, cacheNow.Add(-2*day)),
		c.SaveMembers(ctx, 2, rosterOf(cacheMember), cacheNow.Add(-2*day)),
		c.SaveTeachers(ctx, 3, []int{142415}, cacheNow.Add(-31*day)),
		c.SaveMembers(ctx, 4, rosterOf(cacheMember), cacheNow.Add(-2*time.Hour)),
		c.SaveMembers(ctx, 5, rosterOf(cacheMember), cacheNow.Add(-3*day)),
	} {
		if step != nil {
			t.Fatal(step)
		}
	}

	if err := c.Purge(ctx, cacheNow); err != nil {
		t.Fatal(err)
	}

	if got := flowIDs(t, d); !slices.Equal(got, []int64{1, 2, 4}) {
		t.Fatal(got)
	}
	if got, _ := c.Teachers(ctx, 1, cacheNow); !slices.Equal(got, []int{142415}) {
		t.Fatal(got)
	}
	if got, _ := c.IsMember(ctx, 1, cacheMember, cacheNow); boolOf(t, got) != "true" {
		t.Fatal(boolOf(t, got))
	}
	if got, _ := c.Teachers(ctx, 2, cacheNow); !slices.Equal(got, []int{142415}) {
		t.Fatal(got)
	}
	if got, _ := c.IsMember(ctx, 2, cacheMember, cacheNow); got != nil {
		t.Fatal(*got)
	}
	if n := count(t, d, `SELECT count(*) FROM isu_flow_members WHERE potok_id = 2`); n != 0 {
		t.Fatal(n)
	}
	if got, _ := c.IsMember(ctx, 4, cacheMember, cacheNow); boolOf(t, got) != "true" {
		t.Fatal(boolOf(t, got))
	}
	if n := count(t, d, `SELECT count(*) FROM isu_flow_teachers WHERE potok_id = 3`); n != 0 {
		t.Fatal(n)
	}
}
