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
	w.m.s.agents = w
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

// Stand in for the connections port, using the same view to exercise the V46 cleanup triggers.
func (w *syncWorld) LockSheetAgent(ctx context.Context, owner uuid.UUID) (bool, error) {
	if err := db.MustTx(ctx); err != nil {
		return false, err
	}
	var found bool
	err := w.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT FROM sheet_sync_agents WHERE user_id=$1 FOR SHARE)`, owner).Scan(&found)
	return found, err
}

func (w *syncWorld) addAgent(owner uuid.UUID) uuid.UUID {
	w.t.Helper()
	id := uuid.New()
	w.exec(`INSERT INTO connections(id,user_id,client,client_id,name,scopes,token_hash,created_at,approved_at)
		VALUES ($1,$2,'AGENT','itmo-widgets-agent','Synthetic','sport',$3,now(),now())`,
		id, owner, strings.Repeat(strings.ReplaceAll(id.String(), "-", ""), 2))
	return id
}

func (w *syncWorld) startWithAgent() uuid.UUID {
	w.t.Helper()
	w.addAgent(w.viewer)
	result := w.get()
	if !result.Enabled || result.Generation == nil || *result.Generation == uuid.Nil || result.Revision != 0 {
		w.t.Fatal("no initial generation")
	}
	return *result.Generation
}

func (w *syncWorld) disconnect(id uuid.UUID) {
	w.t.Helper()
	w.exec("UPDATE connections SET revoked_at=now() WHERE id=$1", id)
}

func (w *syncWorld) rows(owner uuid.UUID) int {
	w.t.Helper()
	var count int
	if err := w.db.Pool().QueryRow(context.Background(), "SELECT count(*) FROM sheet_sync WHERE user_id=$1", owner).Scan(&count); err != nil {
		w.t.Fatal(err)
	}
	return count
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

func TestSheetSyncPhoneOnly(t *testing.T) {
	w := newSyncWorld(t)
	// Exercise the second guard as well: allow all connections through the fake policy.
	w.server.Connections.Policy = func(*auth.Connection, string, string) auth.Decision { return auth.Allowed }
	for _, route := range [][2]string{{"GET", connectionPath}, {"PUT", entryPath}, {"DELETE", entryPath}} {
		if res := w.server.Do(t, route[0], route[1], nil); res.Status != http.StatusUnauthorized {
			t.Fatalf("anonymous: %d", res.Status)
		}
		for _, kind := range []string{"web", "agent", "mcp"} {
			key := "iwc_" + strings.Repeat("x", 43)
			w.server.Connections.Add(key, &auth.Connection{Client: kind, UserID: w.viewer, ConnectionID: uuid.New(), Scopes: []string{"user"}})
			with := apitest.Authorization("Bearer " + key)
			if kind == "web" {
				with = apitest.Browser(key)
			}
			res := w.server.Do(t, route[0], route[1], nil, with)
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
		t.Fatal("enabled without an agent")
	}
	w.api("PUT", connectionPath+"/sync", `{"enabled":true}`, 404)
	requireConflict(t, w.api("PUT", entryPath, put(sampleConnection), 409, match(uuid.New(), 0)), "revision")
	if w.rows(w.viewer) != 0 {
		t.Fatal("settings without a connection")
	}
	first := w.addAgent(w.viewer)
	g := *w.get().Generation
	second := w.addAgent(w.viewer)
	w.api("PUT", entryPath, put(sampleConnection), 200, match(g, 0))
	w.api("PUT", connectionPath+"/42/2026-2", put(sampleConnection), 200, match(g, 1))
	w.api("DELETE", entryPath, nil, 200, match(g, 2))
	w.addAgent(w.other)
	var other wire.SheetConnections
	w.server.Do(t, "GET", connectionPath, nil, apitest.Bearer(viewerISU+1)).Data(t, &other)
	if other.Generation == nil || *other.Generation == g || len(other.Entries) != 0 {
		t.Fatal("owner isolation")
	}
	w.disconnect(first)
	if got := w.get(); len(got.Entries) != 1 || got.Revision != 3 || got.Entries[0].PeriodKey != "2026-2" || *got.Generation != g {
		t.Fatal("losing one of two agents changed the snapshot")
	}
	w.disconnect(second)
	if w.rows(w.viewer) != 0 || w.rows(w.other) != 1 {
		t.Fatal("last revoke did not erase exactly its owner's settings")
	}
	if got := w.get(); got.Enabled || got.Generation != nil || got.Revision != 0 || len(got.Entries) != 0 {
		t.Fatal("still enabled after disconnect")
	}
	w.api("PUT", entryPath, put(sampleConnection), 409, match(g, 3))
	w.addAgent(w.viewer)
	w.api("PUT", entryPath, put(sampleConnection), 409, match(g, 3))
	w.api("DELETE", entryPath, nil, 409, match(g, 3))
	if w.rows(w.viewer) != 0 {
		t.Fatal("an old operation created a new generation")
	}
	if got := w.get(); got.Generation == nil || *got.Generation == g || got.Revision != 0 || len(got.Entries) != 0 {
		t.Fatal("reconnection restored stale settings")
	}
	w.api("PUT", entryPath, put(sampleConnection), 409, match(g, 0))
	if len(w.analyzer.ops()) != 0 {
		t.Fatal("sync contacted the analyzer")
	}
}

func TestSheetSyncConditionalEditsAlwaysReturnFullSnapshot(t *testing.T) {
	w := newSyncWorld(t)
	g := w.startWithAgent()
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
	g := w.startWithAgent()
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
	for _, path := range []string{"/0/2026-1", "/42/0000-1", "/42/2026-3", "/42/2026-02", "/42/invalid"} {
		w.api("PUT", connectionPath+path, put(sampleConnection), 400, match(g, 0))
	}
	if got := w.get(); got.Revision != 0 || len(got.Entries) != 0 {
		t.Fatal("invalid request changed the account")
	}
}

func TestSheetSyncProtectsFutureFormatsEvenAcrossKeys(t *testing.T) {
	w := newSyncWorld(t)
	id := w.addAgent(w.viewer)
	g := *w.get().Generation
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
	w.disconnect(id)
	if w.rows(w.viewer) != 0 {
		t.Fatal("future settings survived disconnect")
	}
}

func TestSheetSyncConcurrentWriters(t *testing.T) {
	w := newSyncWorld(t)
	g := w.startWithAgent()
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

func TestSheetSyncDisconnectRacingOfflineWritesCannotRestoreThem(t *testing.T) {
	w := newSyncWorld(t)
	id := w.addAgent(w.viewer)
	g := *w.get().Generation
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
	w.disconnect(id)
	wg.Wait()
	if got := w.get(); got.Enabled || got.Revision != 0 || len(got.Entries) != 0 {
		t.Fatal("write re-enabled syncing")
	}
	if w.startWithAgent() == g || len(w.get().Entries) != 0 {
		t.Fatal("write survived disconnect")
	}
}

func TestSheetSyncRejectsUnexpectedFieldsWithoutEchoingThem(t *testing.T) {
	w := newSyncWorld(t)
	g := w.startWithAgent()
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

func TestSheetSyncColumnsMatchThePhoneAcrossBothTotals(t *testing.T) {
	differentHeader := strings.Replace(connectionCell, fp1, fp2, 1)
	otherColumn := strings.Replace(connectionCell, `"column":3`, `"column":4`, 1)
	byKey := strings.Replace(connectionCell, `"column":3`, `"column":1`, 1)
	sum := func(cell string) string {
		return compute(`{"op":"sum","args":[` + connectionCell + "," + cell + `]}`)
	}
	withOfficial := func(cell string) string {
		return `{"official":` + strings.Replace(direct, connectionCell, cell, 1) + "," + sampleConnection[1:]
	}
	for _, tc := range []struct {
		name string
		body string
		code int
	}{
		{"owner column", strings.Replace(sampleConnection, connectionCell, byKey, 1), 400},
		{"owner column in official", withOfficial(byKey), 400},
		{"different headers for one column", sum(differentHeader), 400},
		{"same header for different columns", sum(otherColumn), 400},
		{"official disagrees about header", withOfficial(differentHeader), 400},
		{"official disagrees about column", withOfficial(otherColumn), 400},
		{"same input twice", sum(connectionCell), 200},
		{"totals share a cell", withOfficial(connectionCell), 200},
		{"key index on another tab", sum(strings.Replace(byKey, `"gid":0`, `"gid":2`, 1)), 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newSyncWorld(t)
			g := w.startWithAgent()
			w.api("PUT", entryPath, put(tc.body), tc.code, match(g, 0))
			if tc.code == 400 && w.get().Revision != 0 {
				t.Fatal("invalid formula spent the account revision")
			}
		})
	}
}

func TestSheetSyncFormulaShapesAndBounds(t *testing.T) {
	w := newSyncWorld(t)
	g := w.startWithAgent()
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
	g := w.startWithAgent()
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

func TestSheetSyncGolden(t *testing.T) {
	w := newSyncWorld(t)
	w.addAgent(w.viewer)
	g := uuid.MustParse("00000000-0000-4000-8000-000000000791")
	w.exec(`INSERT INTO sheet_sync(user_id,generation) VALUES ($1,$2)`, w.viewer, g)
	for _, tc := range []struct {
		method, path, fixture string
		body                  []byte
		with                  []apitest.With
	}{
		{"PUT", entryPath, "putSheetConnection", contract.Read(t, "requests/PutSheetConnectionRequest.json"), []apitest.With{match(g, 0)}},
		{"GET", connectionPath, "sheetConnections", nil, nil},
		{"DELETE", entryPath, "deleteSheetConnection", nil, []apitest.With{match(g, 1)}},
	} {
		res := w.api(tc.method, tc.path, tc.body, 200, tc.with...)
		if err := contract.Equal(contract.Read(t, "http/sheets/"+tc.fixture+".json"), res.Body); err != nil {
			t.Errorf("%s: %v", tc.fixture, err)
		}
	}
}

func TestSheetSyncSuccessfulNoOpsConsumeTheirTagsAndOverflowNeverWraps(t *testing.T) {
	w := newSyncWorld(t)
	g := w.startWithAgent()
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
}

func TestSheetSyncTwoRevocationsAndStaleEdit(t *testing.T) {
	w := newSyncWorld(t)
	for range 12 {
		a, b := w.addAgent(w.viewer), w.addAgent(w.viewer)
		g := *w.get().Generation
		w.api("PUT", entryPath, put(sampleConnection), 200, match(g, 0))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, id := range []uuid.UUID{a, b} {
			wg.Go(func() {
				<-start
				if _, err := w.db.Pool().Exec(t.Context(), "UPDATE connections SET revoked_at=now() WHERE id=$1", id); err != nil {
					t.Error(err)
				}
			})
		}
		close(start)
		w.api("PUT", entryPath, put(sampleConnection), 409, match(g, 0))
		wg.Wait()
		if w.rows(w.viewer) != 0 {
			t.Fatal("concurrent revocations each counted the other agent")
		}
	}
}

func TestSheetSyncClaimAndFinalDeparture(t *testing.T) {
	w := newSyncWorld(t)
	for range 8 {
		old, next := w.addAgent(w.viewer), w.addAgent(w.viewer)
		w.exec("UPDATE connections SET token_hash=NULL WHERE id=$1", next)
		g := *w.get().Generation
		w.api("PUT", entryPath, put(sampleConnection), 200, match(g, 0))
		var wg sync.WaitGroup
		start := make(chan struct{})
		for _, step := range []struct {
			sql string
			id  uuid.UUID
		}{
			{"UPDATE connections SET revoked_at=now() WHERE id=$1", old},
			{"UPDATE connections SET token_hash=repeat('a',64) WHERE id=$1", next},
		} {
			wg.Go(func() {
				<-start
				if _, err := w.db.Pool().Exec(t.Context(), step.sql, step.id); err != nil {
					t.Error(err)
				}
			})
		}
		close(start)
		w.api("DELETE", entryPath, nil, 409, match(g, 0))
		wg.Wait()
		got := w.get()
		if !got.Enabled || got.Generation == nil {
			t.Fatal("newly claimed agent lost eligibility")
		}
		if *got.Generation == g {
			if got.Revision != 1 || len(got.Entries) != 1 {
				t.Fatal("an uninterrupted generation lost state")
			}
		} else if got.Revision != 0 || len(got.Entries) != 0 {
			t.Fatal("reconnection inherited stale settings")
		}
		w.exec("DELETE FROM connections WHERE id=$1", next)
		if w.rows(w.viewer) != 0 {
			t.Fatal("deleting the last agent left a snapshot")
		}
	}
}

func TestSheetSyncCleanupNeedsNoRegistryUpdatePrivilege(t *testing.T) {
	w := newSyncWorld(t)
	id := w.addAgent(w.viewer)
	w.get()
	ctx := t.Context()
	tx, err := w.db.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(ctx, `CREATE ROLE test_sheet_departure NOLOGIN NOSUPERUSER;
		GRANT USAGE ON SCHEMA public TO test_sheet_departure;
		GRANT SELECT, UPDATE(revoked_at) ON connections TO test_sheet_departure;
		GRANT SELECT ON sheet_sync_agents TO test_sheet_departure;
		GRANT SELECT, UPDATE, DELETE ON sheet_sync TO test_sheet_departure;
		SET LOCAL ROLE test_sheet_departure`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "UPDATE connections SET revoked_at=now() WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	var cleared bool
	err = tx.QueryRow(ctx, `SELECT NOT has_table_privilege(current_user,'connection_clients','UPDATE')
		AND NOT EXISTS (SELECT FROM sheet_sync WHERE user_id=$1)`, w.viewer).Scan(&cleared)
	if err != nil || !cleared {
		t.Fatal("privilege boundary or cleanup failed", err)
	}
}
