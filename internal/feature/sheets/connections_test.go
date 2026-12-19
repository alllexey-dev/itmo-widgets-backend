package sheets

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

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

func (w *syncWorld) api(method, path string, body any, status int, with ...apitest.With) *apitest.Result {
	w.t.Helper()
	res := w.server.Do(w.t, method, path, body, append([]apitest.With{apitest.Bearer(viewerISU)}, with...)...)
	if res.Status != status {
		w.t.Fatalf("%s: status %d, want %d", method, res.Status, status)
	}
	if status == http.StatusOK {
		var got wire.SheetConnections
		res.Data(w.t, &got)
		tag := ""
		if got.Enabled && got.Generation != nil {
			tag = fmt.Sprintf(`"%s:%d"`, *got.Generation, got.Revision)
		}
		if got.Entries == nil || got.Enabled != (got.Generation != nil) || got.Revision < 0 ||
			res.Header.Get("ETag") != tag || res.Header.Get("Cache-Control") != "no-store" {
			w.t.Fatalf("%s: incomplete response or incorrect ETag", method)
		}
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

func put(config string) string {
	return `{"connection":` + config + `}`
}

func match(g uuid.UUID, revision int64) apitest.With {
	return apitest.Header("If-Match", fmt.Sprintf(`"%s:%d"`, g, revision))
}

func requireConflict(t *testing.T, res *apitest.Result, reason string) {
	t.Helper()
	if res.ErrorCode(t) != "conflict" || !strings.Contains(string(res.Body), "sheet_sync_"+reason) {
		t.Fatalf("want sheet_sync_%s conflict", reason)
	}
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
	if got := w.get(); got.Enabled || got.Generation != nil || got.Revision != 0 || len(got.Entries) != 0 {
		t.Fatal("not off by default")
	}
	requireConflict(t, w.api("PUT", entryPath, put(sampleConnection), 409, match(uuid.New(), 0)), "revision")
	g := w.enable()
	if g != w.enable() || w.get().Revision != 0 {
		t.Fatal("repeated opt-in changed an empty generation")
	}
	w.api("PUT", entryPath, put(sampleConnection), 200, match(g, 0))
	w.api("PUT", connectionPath+"/42/2026-2", put(sampleConnection), 200, match(g, 1))
	w.api("DELETE", entryPath, nil, 200, match(g, 2))
	var other wire.SheetConnections
	w.server.Do(t, "PUT", syncPath, `{"enabled":true}`, apitest.Bearer(viewerISU+1)).Data(t, &other)
	if other.Generation == nil || *other.Generation == g || len(other.Entries) != 0 {
		t.Fatal("owner isolation")
	}
	requireConflict(t, w.api("PUT", syncPath, off(*other.Generation), 409), "generation")
	w.api("PUT", syncPath, `{"enabled":false}`, 409)
	w.api("PUT", syncPath, `{"enabled":false,"generation":null}`, 409)
	if got := w.get(); len(got.Entries) != 1 || got.Revision != 3 || got.Entries[0].PeriodKey != "2026-2" || w.enable() != g {
		t.Fatal("GET lost a period or kept a deleted entry")
	}
	w.api("PUT", syncPath, off(g), 200)
	if got := w.get(); got.Enabled || got.Generation != nil || got.Revision != 0 || len(got.Entries) != 0 {
		t.Fatal("opt out did not clear the state")
	}
	var count int
	if err := w.db.Q(t.Context()).QueryRow(t.Context(), `SELECT count(*) FROM sheet_sync WHERE user_id=$1`, w.viewer).Scan(&count); err != nil || count != 0 {
		t.Fatalf("remaining rows: %d, %v", count, err)
	}
	w.api("PUT", entryPath, put(sampleConnection), 409, match(g, 3))
	w.api("PUT", syncPath, fmt.Sprintf(`{"enabled":true,"generation":"%s"}`, g), 409)
	if next := w.enable(); next == g {
		t.Fatal("reused old generation")
	}
	w.api("PUT", entryPath, put(sampleConnection), 409, match(g, 0))
	w.api("DELETE", entryPath, nil, 409, match(g, 0))
	w.api("PUT", syncPath, off(g), 409)
	if got := w.get(); !got.Enabled || got.Revision != 0 || len(got.Entries) != 0 {
		t.Fatal("stale edit reached a new generation")
	}
	if ok, err := w.m.Enabled(t.Context(), w.other); err != nil || !ok {
		t.Fatal("changed the other account")
	}
	if len(w.analyzer.ops()) != 0 {
		t.Fatal("sync contacted the analyzer")
	}
}

func TestSheetSyncConditionalEditsAlwaysReturnFullSnapshot(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	other := connectionPath + "/5/2026-2"
	cfg := strings.Replace(sampleConnection, "AUTO", "MANUAL", 1)
	var got wire.SheetConnections
	w.api("PUT", entryPath, put(sampleConnection), 200, match(g, 0))
	// The first response was lost. Retrying, even on a different key, cannot overwrite the winner.
	requireConflict(t, w.api("PUT", entryPath, put(sampleConnection), 409, match(g, 0)), "revision")
	w.api("PUT", other, put(cfg), 409, match(g, 0))
	w.api("DELETE", entryPath, nil, 409, match(g, 2))
	w.api("PUT", other, put(cfg), 200, match(g, 1)).Data(t, &got)
	if got.Revision != 2 || len(got.Entries) != 2 || got.Entries[0].SubjectID != 5 || got.Entries[1].SubjectID != 42 ||
		contract.Equal([]byte(cfg), got.Entries[0].Connection) != nil || contract.Equal([]byte(sampleConnection), got.Entries[1].Connection) != nil {
		t.Fatal("wrong full snapshot or ordering")
	}
	w.api("DELETE", entryPath, nil, 200, match(g, 2)).Data(t, &got)
	if got.Revision != 3 || len(got.Entries) != 1 || got.Entries[0].SubjectID != 5 {
		t.Fatal("DELETE lost a sibling or left a deleted entry")
	}
	requireConflict(t, w.api("DELETE", entryPath, nil, 409, match(g, 2)), "revision")
	requireConflict(t, w.api("PUT", entryPath, put(sampleConnection), 409, match(g, 2)), "revision")
	if got := w.get(); got.Revision != 3 || len(got.Entries) != 1 {
		t.Fatal("a stale write resurrected a deletion")
	}
}

func TestSheetSyncOnlyAcceptsOneExactStrongPrecondition(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	tag := fmt.Sprintf(`"%s:0"`, g)
	for _, method := range []string{"PUT", "DELETE"} {
		var body any
		if method == "PUT" {
			body = put(sampleConnection)
		}
		w.api(method, entryPath, body, 400)
		for _, bad := range []string{"", "*", "W/" + tag, tag + "," + tag, tag[1 : len(tag)-1], `"` + tag + `"`,
			`"00000000-0000-0000-0000-000000000000:0"`, `"not-a-uuid:0"`, `"AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA:0"`,
			strings.Replace(tag, ":0", ":00", 1), strings.Replace(tag, ":0", ":-1", 1), strings.Replace(tag, ":0", ":+0", 1),
			strings.Replace(tag, ":0", ":9223372036854775808", 1)} {
			w.api(method, entryPath, body, 400, apitest.Header("If-Match", bad))
		}
		w.api(method, entryPath, body, 400, match(g, 0), func(_ testing.TB, _ *apitest.Server, r *http.Request) {
			r.Header.Add("If-Match", tag)
		})
		for _, query := range []string{"?userId=1", "?updatedAt=1", "?generation=" + g.String(), "?"} {
			w.api(method, entryPath+query, body, 400, match(g, 0))
		}
	}
	w.api("DELETE", entryPath, "{}", 400, match(g, 0))
	w.api("GET", connectionPath+"?userId=1", nil, 400)
	w.api("PUT", syncPath+"?enabled=true", off(g), 400)
	for _, path := range []string{"/0/2026-1", "/42/0000-1", "/42/2026-3", "/42/2026-02", "/42/invalid"} {
		w.api("PUT", connectionPath+path, put(sampleConnection), 400, match(g, 0))
	}
	for _, body := range []string{`{}`, `{"enabled":null}`, `{"enabled":1}`, `{"enabled":true,"userId":"secret"}`, `{"enabled":false,"enabled":true}`, `{"enabled":true}{}`, `{"enabled":true,"generation":"not-a-uuid"}`} {
		w.api("PUT", syncPath, body, 400)
	}
	if got := w.get(); got.Revision != 0 || len(got.Entries) != 0 {
		t.Fatal("invalid request changed the account")
	}
}

func TestSheetSyncProtectsFutureFormatsEvenAcrossKeys(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	w.api("PUT", entryPath, put(sampleConnection), 200, match(g, 0))
	const future = `{"format":3,"future":{"untouched":true}}`
	w.exec(`UPDATE sheet_sync SET settings=jsonb_set(settings,'{5:2026-1}',$2::jsonb) WHERE user_id=$1`, w.viewer, future)
	for _, path := range []string{entryPath, connectionPath + "/5/2026-1"} {
		requireConflict(t, w.api("PUT", path, put(sampleConnection), 409, match(g, 1)), "format")
		requireConflict(t, w.api("DELETE", path, nil, 409, match(g, 1)), "format")
	}
	if got := w.get(); got.Revision != 1 || len(got.Entries) != 2 || contract.Equal([]byte(future), got.Entries[0].Connection) != nil {
		t.Fatal("future connection was rewritten")
	}
	w.api("PUT", syncPath, off(g), 200)
}

func TestSheetSyncConcurrentWriters(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	var wg sync.WaitGroup
	var successes atomic.Int32
	start := make(chan struct{})
	for i := 1; i <= 24; i++ {
		wg.Go(func() {
			<-start
			path := fmt.Sprintf("%s/%d/2026-1", connectionPath, i)
			res := w.server.Do(t, "PUT", path, put(sampleConnection), apitest.Bearer(viewerISU), match(g, 0))
			switch res.Status {
			case 200:
				successes.Add(1)
			case 409:
				requireConflict(t, res, "revision")
			default:
				t.Errorf("PUT: %d", res.Status)
			}
		})
	}
	close(start)
	wg.Wait()
	if got := w.get(); successes.Load() != 1 || len(got.Entries) != 1 || got.Revision != 1 {
		t.Fatal("the same precondition was consumed more than once")
	}
}

func TestSheetSyncOptOutRacingOfflineWritesCannotRestoreThem(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 12 {
		wg.Go(func() {
			<-start
			res := w.server.Do(t, "PUT", entryPath, put(sampleConnection), apitest.Bearer(viewerISU), match(g, 0))
			if res.Status != 200 && res.Status != 409 {
				t.Errorf("concurrent write: %d", res.Status)
			}
		})
	}
	close(start)
	w.api("PUT", syncPath, off(g), 200)
	wg.Wait()
	if got := w.get(); got.Enabled || got.Revision != 0 || len(got.Entries) != 0 {
		t.Fatal("write re-enabled syncing")
	}
	if w.enable() == g || len(w.get().Entries) != 0 {
		t.Fatal("write survived opt out")
	}
}

func TestSheetSyncRejectsUnexpectedFieldsWithoutEchoingThem(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	ok := put(sampleConnection)
	for _, field := range []string{"userId", "owner", "isu", "name", "rowKey", "rowOccurrence", "row", "keyKind",
		"subjectName", "url", "tabName", "headerPath", "value", "officialValue", "baseline", "summary"} {
		body := put(`{"` + field + `":"synthetic-private-data",` + sampleConnection[1:])
		if res := w.api("PUT", entryPath, body, 400, match(g, 0)); strings.Contains(string(res.Body), "synthetic-private-data") {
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
		`{"updatedAt":1,` + ok[1:],
		`{"revision":0,` + ok[1:],
		`{"writerId":"invalid",` + ok[1:],
		`{"connection":null,` + ok[1:],
		put("null"),
		ok + strings.Repeat(" ", maxConnectionBytes+1-len(ok)),
	} {
		w.api("PUT", entryPath, body, 400, match(g, 0))
	}
	if len(w.get().Entries) != 0 {
		t.Fatal("persisted invalid configuration")
	}
	w.api("PUT", entryPath, ok+strings.Repeat(" ", maxConnectionBytes-len(ok)), 200, match(g, 0))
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
	revision := int64(0)
	check := func(valid bool, value string) {
		t.Helper()
		want := 400
		if valid {
			want = 200
		}
		w.api("PUT", entryPath, put(value), want, match(g, revision))
		if valid {
			revision++
		}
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
	var size int
	if err := w.db.Q(t.Context()).QueryRow(t.Context(), `SELECT octet_length(jsonb_build_object('99:2026-1',$1::jsonb)::text)`, large).Scan(&size); err != nil {
		t.Fatal(err)
	}
	n := maxOwnerBytes / size
	const seed = `UPDATE sheet_sync SET settings=(SELECT jsonb_object_agg(i::text||':2026-1',$2::jsonb)
		FROM generate_series(1,$3::int) i) WHERE user_id=$1`
	w.exec(seed, w.viewer, large, n)
	requireConflict(t, w.api("PUT", connectionPath+"/129/2026-1", put(large), 409, match(g, 0)), "limit")
	if got := w.get(); len(got.Entries) != n || got.Revision != 0 {
		t.Fatal("byte cap failed to roll back")
	}
	w.exec(seed, w.viewer, sampleConnection, 128)
	requireConflict(t, w.api("PUT", connectionPath+"/129/2026-1", put(sampleConnection), 409, match(g, 0)), "limit")
	w.api("DELETE", entryPath, nil, 200, match(g, 0))
	if got := w.get(); len(got.Entries) != 127 || got.Revision != 1 {
		t.Fatal("deletion did not free a slot")
	}
	w.api("PUT", connectionPath+"/129/2026-1", put(sampleConnection), 200, match(g, 1))
	if got := w.get(); len(got.Entries) != 128 || got.Revision != 2 {
		t.Fatal("cannot reuse a freed slot")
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
	w.api("PUT", entryPath, put(sampleConnection), 200, match(g, 0))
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
	w.exec(`INSERT INTO sheet_sync(user_id,generation) VALUES ($1,$2)`, w.viewer, syncReq.Generation)
	for _, tc := range []struct {
		method, path, fixture string
		body                  []byte
		with                  []apitest.With
	}{
		{"PUT", syncPath, "setSheetSync", body, nil},
		{"PUT", entryPath, "putSheetConnection", contract.Read(t, "requests/PutSheetConnectionRequest.json"), []apitest.With{match(*syncReq.Generation, 0)}},
		{"GET", connectionPath, "sheetConnections", nil, nil},
		{"DELETE", entryPath, "deleteSheetConnection", nil, []apitest.With{match(*syncReq.Generation, 1)}},
	} {
		res := w.api(tc.method, tc.path, tc.body, 200, tc.with...)
		if err := contract.Equal(contract.Read(t, "http/sheets/"+tc.fixture+".json"), res.Body); err != nil {
			t.Errorf("%s: %v", tc.fixture, err)
		}
	}
}

func TestSheetSyncSuccessfulNoOpsConsumeTheirTagsAndOverflowNeverWraps(t *testing.T) {
	w := newSyncWorld(t)
	g := w.enable()
	w.api("DELETE", entryPath, nil, 200, match(g, 0))
	requireConflict(t, w.api("PUT", entryPath, put(sampleConnection), 409, match(g, 0)), "revision")
	w.api("PUT", entryPath, put(sampleConnection), 200, match(g, 1))
	w.api("PUT", entryPath, put(sampleConnection), 200, match(g, 2))
	if got := w.get(); got.Revision != 3 || len(got.Entries) != 1 {
		t.Fatal("an accepted write left a reusable tag")
	}
	w.exec(`UPDATE sheet_sync SET revision=9223372036854775807 WHERE user_id=$1`, w.viewer)
	requireConflict(t, w.api("DELETE", entryPath, nil, 409, match(g, 9223372036854775807)), "limit")
	if got := w.get(); got.Revision != 9223372036854775807 || len(got.Entries) != 1 {
		t.Fatal("revision wrapped or a failed delete took effect")
	}
	w.api("PUT", syncPath, off(g), 200)
}
