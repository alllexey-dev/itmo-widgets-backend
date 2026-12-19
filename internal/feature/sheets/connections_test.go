package sheets

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	syncPath         = connectionPath + "/sync"
	entryPath        = connectionPath + "/42/2026-1"
	connectionCell   = `{"op":"cell","gid":0,"headerHash":"` + fp1 + `","column":3}`
	direct           = `{"kind":"direct","node":` + connectionCell + `}`
	sampleConnection = `{"format":2,"sheetId":"synthetic_sheet_id_42","tabGid":0,"keyColumn":1,"choice":"AUTO","formula":` + direct + `}`
)

type syncWorld struct {
	*harness
	server *apitest.Server
	other  uuid.UUID
}

func newSyncWorld(t *testing.T) *syncWorld {
	cfg := testConfig()
	cfg.Enabled = false
	w := &syncWorld{harness: newHarness(t, cfg)}
	w.m.s.locker = w
	w.server = apitest.New(t, w.m)
	w.viewer, w.other = w.server.Enroll(viewerISU), w.server.Enroll(viewerISU+1)
	w.exec(`INSERT INTO users (id,isu) VALUES ($1,$2), ($3,$4)`, w.viewer, viewerISU, w.other, viewerISU+1)
	return w
}

func (w *syncWorld) LockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	if err := db.MustTx(ctx); err != nil {
		return false, err
	}
	var got uuid.UUID
	err := w.db.Q(ctx).QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, id).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (w *syncWorld) api(method, path string, body any, status int) *apitest.Result {
	w.t.Helper()
	res := w.server.Do(w.t, method, path, body, apitest.Bearer(viewerISU))
	if res.Status != status {
		w.t.Fatalf("%s: status %d, want %d", method, res.Status, status)
	}
	return res
}

func (w *syncWorld) enable() uuid.UUID {
	w.t.Helper()
	var result wire.SheetConnections
	w.api("PUT", syncPath, `{"enabled":true}`, 200).Data(w.t, &result)
	if !result.Enabled || result.Generation == nil || *result.Generation == uuid.Nil {
		w.t.Fatal("no generation")
	}
	return *result.Generation
}

func (w *syncWorld) get() wire.SheetConnections {
	w.t.Helper()
	var result wire.SheetConnections
	w.api("GET", connectionPath, nil, 200).Data(w.t, &result)
	return result
}

func put(g uuid.UUID, at int64, config string) string {
	return fmt.Sprintf(`{"generation":"%s","updatedAt":%d,"connection":%s}`, g, at, config)
}
func del(g uuid.UUID, at int64) string {
	return fmt.Sprintf("%s?generation=%s&updatedAt=%d", entryPath, g, at)
}
func off(g uuid.UUID) string {
	return fmt.Sprintf(`{"enabled":false,"generation":"%s"}`, g)
}

func TestSheetSyncPhoneOnly(t *testing.T) {
	w := newSyncWorld(t)
	// Exercise the second guard as well: allow all connections through the fake policy.
	w.server.Connections.Policy = func(*auth.Connection, string, string) auth.Decision { return auth.Allowed }
	for _, route := range [][2]string{{"GET", connectionPath}, {"PUT", syncPath}, {"PUT", entryPath}, {"DELETE", entryPath}} {
		if res := w.server.Do(t, route[0], route[1], nil); res.Status != http.StatusUnauthorized {
			t.Fatalf("anonymous: %d", res.Status)
		}
		for _, kind := range []string{"web", "agent", "mcp"} {
			key := "iwc_" + strings.Repeat("x", 43)
			w.server.Connections.Add(key, &auth.Connection{Client: kind, UserID: w.viewer, ConnectionID: uuid.New(), Scopes: []string{"user"}})
			res := w.server.Do(t, route[0], route[1], nil, apitest.Authorization("Bearer "+key))
			if res.Status != http.StatusForbidden || res.ErrorCode(t) != "access_denied" {
				t.Fatalf("%s: %d", kind, res.Status)
			}
		}
	}
	w.server.Connections.AddSession("synthetic-client")
	if res := w.server.Do(t, "GET", connectionPath, nil, apitest.BearerSession(viewerISU, "synthetic-client")); res.Status != 403 || res.ErrorCode(t) != "client_session" {
		t.Fatalf("client session %d", res.Status)
	}
	if res := w.server.Do(t, "GET", connectionPath, nil, apitest.Bearer(888888)); res.Status != 403 || res.ErrorCode(t) != "not_enrolled" {
		t.Fatalf("unenrolled: %d", res.Status)
	}
}

func TestSheetSyncOwnGenerationAndErasure(t *testing.T) {
	w := newSyncWorld(t)
	if got := w.get(); got.Enabled || got.Generation != nil || len(got.Entries) != 0 {
		t.Fatal("not off by default")
	}
	w.api("PUT", entryPath, put(uuid.New(), 10, sampleConnection), 409)
	g := w.enable()
	if g != w.enable() {
		t.Fatal("a repeated enable rotated the generation")
	}
	w.api("PUT", entryPath, put(g, 10, sampleConnection), 200)
	w.api("PUT", connectionPath+"/42/2026-2", put(g, 10, sampleConnection), 200)
	w.api("DELETE", del(g, 11), nil, 200)
	var other wire.SheetConnections
	w.server.Do(t, "PUT", syncPath, `{"enabled":true}`, apitest.Bearer(viewerISU+1)).Data(t, &other)
	if other.Generation == nil || *other.Generation == g || len(other.Entries) != 0 {
		t.Fatal("owner isolation")
	}
	w.api("PUT", syncPath, off(*other.Generation), 409)
	w.api("PUT", syncPath, `{"enabled":false}`, 409)
	if got := w.get(); len(got.Entries) != 2 || string(got.Entries[0].Connection) != "null" || got.Entries[1].PeriodKey != "2026-2" {
		t.Fatal("GET lost a tombstone or a period")
	}
	w.api("PUT", syncPath, off(g), 200)
	if got := w.get(); got.Enabled || got.Generation != nil || len(got.Entries) != 0 {
		t.Fatal("opt out did not clear the state")
	}
	var count int
	if err := w.db.Q(t.Context()).QueryRow(t.Context(), `SELECT count(*) FROM sheet_connections WHERE user_id=$1`, w.viewer).Scan(&count); err != nil || count != 0 {
		t.Fatalf("remaining rows: %d, %v", count, err)
	}
	w.api("PUT", entryPath, put(g, 12, sampleConnection), 409)
	w.api("PUT", syncPath, fmt.Sprintf(`{"enabled":true,"generation":"%s"}`, g), 409)
	if next := w.enable(); next == g {
		t.Fatal("reused old generation")
	}
	w.api("PUT", entryPath, put(g, 13, sampleConnection), 409)
	w.api("DELETE", del(g, 14), nil, 409)
	w.api("PUT", syncPath, off(g), 409)
	if got := w.get(); !got.Enabled || len(got.Entries) != 0 {
		t.Fatal("stale edit reached a new generation")
	}
	if ok, err := w.m.Enabled(t.Context(), w.other); err != nil || !ok {
		t.Fatal("changed the other account")
	}
	if len(w.analyzer.ops()) != 0 {
		t.Fatal("sync contacted the analyzer")
	}
}

func TestSheetSyncReturnsWinnerIncludingDeleteTies(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	first := sampleConnection
	other := strings.Replace(first, "AUTO", "MANUAL", 1)
	for i, tc := range []struct {
		at       int64
		value    string
		wantTime int64
		want     string
	}{
		{10, "", 10, "null"}, {9, first, 10, "null"}, {10, first, 10, "null"},
		{11, first, 11, first}, {11, other, 11, first}, {10, "", 11, first},
		{12, other, 12, other}, {12, "", 12, "null"}, {12, "", 12, "null"}, {12, first, 12, "null"},
	} {
		var res *apitest.Result
		if tc.value == "" {
			res = w.api("DELETE", del(g, tc.at), nil, 200)
		} else {
			res = w.api("PUT", entryPath, put(g, tc.at, tc.value), 200)
		}
		var got wire.SheetConnectionEntry
		res.Data(t, &got)
		if got.SubjectID != 42 || got.PeriodKey != "2026-1" || got.UpdatedAt != tc.wantTime || contract.Equal([]byte(tc.want), got.Connection) != nil {
			t.Fatalf("edit %d returned the wrong winner", i)
		}
	}
}

func TestSheetSyncRejectsIncompatibleVersionAndInvalidMetadata(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	now := testNow.Add(5 * time.Minute).UnixMilli()
	w.api("PUT", entryPath, put(g, now, sampleConnection), 200)
	w.api("PUT", entryPath, put(g, now+1, sampleConnection), 400)
	w.api("DELETE", del(g, now+1), nil, 400)
	w.api("DELETE", del(g, 0), nil, 400)
	w.api("DELETE", del(g, 1)+"&updatedAt=2", nil, 400)
	w.api("DELETE", del(g, 1)+"&userId=1", nil, 400)
	w.api("DELETE", del(g, 1), "{}", 400)
	w.api("GET", connectionPath+"?userId=1", nil, 400)
	for _, path := range []string{"/0/2026-1", "/42/0000-1", "/42/2026-3", "/42/2026-02", "/42/invalid"} {
		w.api("PUT", connectionPath+path, put(g, 1, sampleConnection), 400)
	}
	for _, body := range []string{`{}`, `{"enabled":null}`, `{"enabled":1}`, `{"enabled":true,"userId":"secret"}`, `{"enabled":false,"enabled":true}`, `{"enabled":true}{}`} {
		w.api("PUT", syncPath, body, 400)
	}
	w.exec(`UPDATE sheet_connections SET connection='{"format":3}' WHERE user_id=$1`, w.viewer)
	w.clock.Advance(time.Hour)
	w.api("PUT", entryPath, put(g, now+2, sampleConnection), 409)
	w.api("DELETE", del(g, now+3), nil, 409)
	if got := w.get(); len(got.Entries) != 1 || string(got.Entries[0].Connection) != `{"format":3}` {
		t.Fatal("unknown format was changed")
	}
}

func TestSheetSyncConcurrentWriters(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 1; i <= 24; i++ {
		wg.Go(func() {
			<-start
			res := w.server.Do(t, "PUT", entryPath, put(g, int64(i), sampleConnection), apitest.Bearer(viewerISU))
			if res.Status != 200 {
				t.Errorf("PUT: %d", res.Status)
			}
		})
	}
	wg.Go(func() {
		<-start
		if res := w.server.Do(t, "DELETE", del(g, 24), nil, apitest.Bearer(viewerISU)); res.Status != 200 {
			t.Errorf("DELETE: %d", res.Status)
		}
	})
	close(start)
	wg.Wait()
	if got := w.get(); len(got.Entries) != 1 || got.Entries[0].UpdatedAt != 24 || string(got.Entries[0].Connection) != "null" {
		t.Fatal("lost the newest delete")
	}
}

func TestSheetSyncOptOutRacingOfflineWritesCannotRestoreThem(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 12 {
		wg.Go(func() {
			<-start
			res := w.server.Do(t, "PUT", entryPath, put(g, int64(i+1), sampleConnection), apitest.Bearer(viewerISU))
			// A committed prior edit is erased; later edits must be refused.
			if res.Status != 200 && res.Status != 409 {
				t.Errorf("concurrent write: %d", res.Status)
			}
		})
	}
	close(start)
	w.api("PUT", syncPath, off(g), 200)
	wg.Wait()
	if got := w.get(); got.Enabled || len(got.Entries) != 0 {
		t.Fatal("write re-enabled syncing")
	}
	if w.enable() == g || len(w.get().Entries) != 0 {
		t.Fatal("write survived opt out")
	}
}

func TestSheetSyncRejectsUnexpectedFieldsWithoutEchoingThem(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	ok := put(g, 1, sampleConnection)
	for _, field := range []string{"userId", "owner", "isu", "name", "rowKey", "rowOccurrence", "row", "keyKind",
		"subjectName", "url", "tabName", "headerPath", "value", "officialValue", "baseline", "summary"} {
		body := put(g, 1, `{"`+field+`":"synthetic-private-data",`+sampleConnection[1:])
		if res := w.api("PUT", entryPath, body, 400); strings.Contains(string(res.Body), "synthetic-private-data") {
			t.Fatal("echoed a rejected field")
		}
	}
	for _, body := range []string{
		`{"userId":1,` + ok[1:],
		`{"generation":null,` + ok[1:],
		ok + "{}",
		strings.Replace(ok, `"column":3`, `"column":3,"\u0063olumn":4`, 1),
		strings.Replace(ok, `"kind":"direct"`, `"kind":"direct","headerPath":"secret"`, 1),
		strings.Replace(ok, `"column":3`, `"column":3,"row":1`, 1),
		strings.Replace(ok, `"updatedAt":1`, `"updatedAt":"1"`, 1),
		strings.Replace(ok, g.String(), "not-a-uuid", 1),
		strings.Replace(ok, g.String(), uuid.Nil.String(), 1),
		put(g, 1, "null"),
		ok + strings.Repeat(" ", maxConnectionBytes+1-len(ok)),
	} {
		w.api("PUT", entryPath, body, 400)
	}
	if len(w.get().Entries) != 0 {
		t.Fatal("persisted invalid configuration")
	}
	w.api("PUT", entryPath, ok+strings.Repeat(" ", maxConnectionBytes-len(ok)), 200)
}

// Build valid, near-maximum trees from repeated cells, not padding or arbitrary text.
func manyCells(total int) string {
	var groups []string
	for total > 0 {
		n := min(64, total)
		groups = append(groups, `{"op":"sum","args":[`+strings.TrimSuffix(strings.Repeat(connectionCell+",", n), ",")+`]}`)
		total -= n
	}
	return `{"op":"max","args":[` + strings.Join(groups, ",") + `]}`
}

func compute(n string) string {
	return strings.Replace(sampleConnection, direct, `{"kind":"computed","blanks":"PRESERVE","node":`+n+`}`, 1)
}

func TestSheetSyncFormulaShapesAndBounds(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	at := int64(0)
	check := func(valid bool, value string) {
		t.Helper()
		at++
		want := 400
		if valid {
			want = 200
		}
		w.api("PUT", entryPath, put(g, at, value), want)
	}
	for _, choice := range []string{"AUTO", "AUTO_CHECK", "MANUAL", "AI"} {
		check(true, strings.Replace(sampleConnection, "AUTO", choice, 1))
	}
	const number = `{"op":"number","value":-1000000}`
	for _, op := range []string{"sum", "min", "max", "subtract", "divide", "multiply"} {
		check(true, compute(`{"op":"`+op+`","args":[`+connectionCell+","+number+`]}`))
	}
	for _, invalid := range []string{"null", "{}", `{"op":"number","value":3}`, `{"op":"user","args":[` + connectionCell + `]}`,
		`{"op":"subtract","args":[` + connectionCell + `]}`,
		`{"op":"divide","args":[` + connectionCell + "," + number + "," + number + `]}`,
		`{"op":"sum","args":[]}`,
		`{"op":"sum","args":[` + strings.Repeat(number+",", 64) + connectionCell + `]}`,
		`{"op":"round","digits":7,"args":[` + connectionCell + `]}`,
		`{"op":"round","digits":0,"args":[` + connectionCell + "," + number + `]}`,
		`{"op":"sum","args":[` + connectionCell + `,{"op":"number","value":1e309}]}`,
		`{"op":"sum","args":[` + connectionCell + `,{"op":"number","value":1000001}]}`,
		`{"op":"sum","args":[` + connectionCell + `,{"op":"number","value":"1"}]}`,
		`{"op":"sum","args":[` + connectionCell + `],"digits":1}`,
	} {
		check(false, compute(invalid))
	}
	for _, replace := range [][2]string{
		{`"format":2`, `"format":3`}, {`"format":2`, `"format":"2"`},
		{"synthetic_sheet_id_42", "short"}, {"synthetic_sheet_id_42", "https://example.org/"}, {"synthetic_sheet_id_42", strings.Repeat("x", 129)},
		{"AUTO", "PRIVATE"}, {`"tabGid":0`, `"tabGid":-1`}, {`"gid":0`, `"gid":1000000000000`},
		{`"keyColumn":1`, `"keyColumn":1.1`}, {`"column":3`, `"column":18278`},
		{fp1, strings.Repeat("A", 64)}, {fp1, fp1[:63]},
		{`"op":"cell"`, `"op":"cell","value":3`}, {`"op":"cell"`, `"op":"cell","args":[]`},
		{`"kind":"direct"`, `"kind":"computed"`}, {`"kind":"direct"`, `"kind":"direct","blanks":"PRESERVE"`},
		{`"tabGid":0`, `"tabGid":0,"linkId":"not-uuid"`},
	} {
		check(false, strings.Replace(sampleConnection, replace[0], replace[1], 1))
	}
	check(true, strings.NewReplacer(`"tabGid":0`, `"tabGid":999999999999`, `"column":3`, `"column":18277`).Replace(sampleConnection))
	rounded := connectionCell
	for i := 1; i <= 12; i++ {
		rounded = `{"op":"round","digits":6,"args":[` + rounded + `]}`
		if i >= 11 {
			check(i == 11, compute(rounded))
		}
	}
	var cells []string
	for i := range 51 {
		cells = append(cells, strings.Replace(connectionCell, `"gid":0`, fmt.Sprintf(`"gid":%d`, i), 1))
		if i >= 49 {
			check(i == 49, compute(`{"op":"min","args":[`+strings.Join(cells, ",")+`]}`))
		}
	}
	maxTree := compute(manyCells(251)) // one max, four sums and 251 cells
	check(true, maxTree)
	check(false, compute(manyCells(252)))
	check(false, `{"official":`+direct+`,`+maxTree[1:])
	check(true, `{"official":`+direct+`,`+compute(manyCells(250))[1:])
}

func TestSheetSyncAccountLimitsRollBackAndAllowDeletion(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	large := compute(manyCells(251))
	n := maxOwnerBytes / len(large)
	w.exec(`INSERT INTO sheet_connections(user_id,subject_id,period_key,updated_at,connection)
		SELECT $1,i,'2026-1',1,$2::json FROM generate_series(1,$3::int) i`, w.viewer, large, n)
	w.api("PUT", connectionPath+"/129/2026-1", put(g, 2, large), 409)
	if len(w.get().Entries) != n {
		t.Fatal("byte cap failed to roll back")
	}
	w.exec(`INSERT INTO sheet_connections(user_id,subject_id,period_key,updated_at)
		SELECT $1,i,'2026-1',1 FROM generate_series($2::int,128) i`, w.viewer, n+1)
	w.api("PUT", connectionPath+"/129/2026-1", put(g, 3, sampleConnection), 409)
	w.api("DELETE", strings.Replace(del(g, 3), "/42/", "/129/", 1), nil, 409)
	w.api("DELETE", strings.Replace(del(g, 3), "/42/", "/1/", 1), nil, 200)
	if got := w.get(); len(got.Entries) != 128 || string(got.Entries[0].Connection) != "null" {
		t.Fatal("cannot delete at the cap")
	}
}

type testRevoker struct {
	owner uuid.UUID
	err   error
}

func (r *testRevoker) RevokeSheetWatch(ctx context.Context, owner uuid.UUID) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	r.owner = owner
	return r.err
}

func TestSheetSyncOptOutAndGrantRevocationAreAtomic(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	w.api("PUT", entryPath, put(g, 1, sampleConnection), 200)
	revoker := &testRevoker{err: errors.New("synthetic revocation failure")}
	w.m.s.revoker = revoker
	w.api("PUT", syncPath, off(g), 500)
	if revoker.owner != w.viewer || len(w.get().Entries) != 1 {
		t.Fatal("revocation failure was not atomic")
	}
	revoker.err = nil
	w.api("PUT", syncPath, off(g), 200)
	if enabled, err := w.m.Enabled(t.Context(), w.viewer); err != nil || enabled {
		t.Fatal("revocation did not turn off sync")
	}
}

func TestSheetSyncGolden(t *testing.T) {
	w := newSyncWorld(t)
	body := contract.Read(t, "requests/SheetSyncRequest.json")
	syncReq := contract.Request[wire.SheetSyncRequest](t, "requests/SheetSyncRequest.json")
	w.exec(`INSERT INTO sheet_connection_sync(user_id,generation) VALUES ($1,$2)`, w.viewer, syncReq.Generation)
	for _, tc := range []struct {
		method, path, fixture string
		body                  []byte
	}{
		{"PUT", syncPath, "setSheetSync", body},
		{"PUT", entryPath, "putSheetConnection", contract.Read(t, "requests/PutSheetConnectionRequest.json")},
		{"GET", connectionPath, "sheetConnections", nil},
		{"DELETE", del(*syncReq.Generation, 1700000000001), "deleteSheetConnection", nil},
	} {
		res := w.api(tc.method, tc.path, tc.body, 200)
		if err := contract.Equal(contract.Read(t, "http/sheets/"+tc.fixture+".json"), res.Body); err != nil {
			t.Errorf("%s: %v", tc.fixture, err)
		}
	}
}
