package replay

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/jsontree"
)

func parse(t *testing.T, s string) *jsontree.Node {
	t.Helper()
	n, err := jsontree.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func compareStrings(t *testing.T, norm *Norm, k, g string) []Diff {
	t.Helper()
	kn, gn := parse(t, k), parse(t, g)
	norm.Learn(Kotlin, kn)
	norm.Learn(Go, gn)
	return CompareJSON(norm, kn, gn)
}

func classes(diffs []Diff) string {
	var out []string
	for _, d := range diffs {
		out = append(out, d.Class+"@"+d.Where)
	}
	return strings.Join(out, " ")
}

func TestCompareIsStrict(t *testing.T) {
	cases := []struct {
		name, k, g, want string
	}{
		{"equal", `{"a":1,"b":[1,2]}`, `{"a":1,"b":[1,2]}`, ""},
		{"int vs float", `{"a":1}`, `{"a":1.0}`, "body@a"},
		{"null vs absent", `{"a":null}`, `{}`, "body@a"},
		{"null vs string", `{"a":null}`, `{"a":"x"}`, "body@a"},
		{"number vs string", `{"a":1}`, `{"a":"1"}`, "body@a"},
		{"array order", `[1,2]`, `[2,1]`, "body@0 body@1"},
		{"array length", `[1]`, `[1,2]`, "body@"},
		{"key order is soft", `{"a":1,"b":2}`, `{"b":2,"a":1}`, "key-order@"},
		{"error envelope", `{"error":{"code":"a","message":"m"}}`, `{"error":{"code":"b","message":"m"}}`, "error@error.code"},
		{"error message", `{"error":{"code":"a","message":"m"}}`, `{"error":{"code":"a","message":"n"}}`, "error@error.message"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := classes(compareStrings(t, NewNorm(time.Now(), time.Minute), c.k, c.g))
			if got != c.want {
				t.Errorf("diffs %q, want %q", got, c.want)
			}
		})
	}
}

func TestUUIDsCompareByOrderOfFirstAppearance(t *testing.T) {
	norm := NewNorm(time.Now(), time.Minute)
	k := `{"id":"11111111-1111-4111-8111-111111111111","owner":"22222222-2222-4222-8222-222222222222","again":"11111111-1111-4111-8111-111111111111"}`
	g := `{"id":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","owner":"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb","again":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"}`
	if d := compareStrings(t, norm, k, g); len(d) != 0 {
		t.Errorf("same structure of ids differs: %v", d)
	}
	// Go points "again" at its second id: a real difference stays visible.
	g2 := `{"id":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","owner":"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb","again":"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"}`
	if got := classes(compareStrings(t, norm, k, g2)); got != "body@again" {
		t.Errorf("diffs %q", got)
	}
	// Embedded in a message.
	km := `{"m":"User not found with ID: 22222222-2222-4222-8222-222222222222"}`
	gm := `{"m":"User not found with ID: bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"}`
	if d := compareStrings(t, norm, km, gm); len(d) != 0 {
		t.Errorf("embedded ids: %v", d)
	}
	// Anchors win over ordinals.
	norm.Anchor(Kotlin, "11111111-1111-4111-8111-111111111111", "user 1")
	norm.Anchor(Go, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "user 1")
	if l := norm.Label(Kotlin, "11111111-1111-4111-8111-111111111111"); l != "<user 1>" {
		t.Errorf("label %s", l)
	}
	if l := norm.Label(Go, "cccccccc-cccc-4ccc-8ccc-cccccccccccc"); l != "<uuid?>" {
		t.Errorf("unseen label %s", l)
	}
}

func at2(t time.Time, frac string) string {
	return `{"at":"` + t.UTC().Format("2006-01-02T15:04:05") + frac + `Z"}`
}

func TestTimestamps(t *testing.T) {
	now := time.Now().UTC()
	norm := NewNorm(now.Add(-time.Minute), 2*time.Minute)
	f := func(t time.Time, layout string) string { return `{"at":"` + t.Format(layout) + `"}` }
	ms := "2006-01-02T15:04:05.000Z07:00"
	if d := compareStrings(t, norm, f(now, ms), f(now.Add(30*time.Second), ms)); len(d) != 0 {
		t.Errorf("fresh times 30 s apart: %v", d)
	}
	if d := compareStrings(t, norm, f(now, ms), f(now.Add(10*time.Minute), ms)); len(d) != 1 {
		t.Errorf("fresh times 10 min apart: %v", d)
	}
	nanos := now.Truncate(time.Second).Add(123456789)
	if d := compareStrings(t, norm, f(nanos, "2006-01-02T15:04:05.000000000Z07:00"), f(nanos.Truncate(time.Microsecond), "2006-01-02T15:04:05.000000Z07:00")); len(d) != 1 ||
		!strings.Contains(d[0].Note, NotePrecisionNearNow+": 9 vs 6") {
		t.Errorf("precision differs: %v", d)
	}
	if d := compareStrings(t, norm, f(nanos.Truncate(time.Microsecond), "2006-01-02T15:04:05.000000Z07:00"), f(nanos, "2006-01-02T15:04:05.000000000Z07:00")); len(d) != 1 ||
		strings.Contains(d[0].Note, NotePrecisionNearNow) {
		t.Errorf("more than 6 digits on Go is not the clock difference: %v", d)
	}
	// Kotlin shorter by its value's own trailing zero (an OffsetDateTime read back from the database): precision.
	trimmed := nanos.Truncate(10 * time.Microsecond)
	if d := compareStrings(t, norm, f(trimmed, time.RFC3339Nano), f(nanos.Add(time.Millisecond).Truncate(time.Microsecond), time.RFC3339Nano)); len(d) != 1 ||
		!strings.Contains(d[0].Note, NotePrecisionNearNow+": 5 vs 6") {
		t.Errorf("trailing zero: %v", d)
	}
	// Grouped on one side (.120), trimmed on the other (5 digits), near now: grouping, not precision.
	if d := compareStrings(t, norm, at2(now, ".120"), at2(now.Add(time.Millisecond), ".12345")); len(d) != 1 ||
		!strings.Contains(d[0].Note, "grouping") {
		t.Errorf("near-now grouping: %v", d)
	}
	if d := compareStrings(t, norm, f(now, ms), f(now.In(moscow), ms)); len(d) != 1 || !strings.Contains(d[0].Note, "offset differs") {
		t.Errorf("zones differ: %v", d)
	}
	// The same instant grouped (Instant) on one side and trimmed (OffsetDateTime) on the other: hard, old or new.
	at := func(s string) string { return `{"at":"` + s + `"}` }
	for _, v := range [][2]string{{"2025-01-02T03:04:05.120Z", "2025-01-02T03:04:05.12Z"}, {"2025-01-02T03:04:05.1Z", "2025-01-02T03:04:05.100Z"}} {
		if d := compareStrings(t, norm, at(v[0]), at(v[1])); len(d) != 1 || !strings.Contains(d[0].Note, "grouping") {
			t.Errorf("grouping %v: %v", v, d)
		}
	}
	if d := compareStrings(t, norm, at("2025-01-02T03:04:05.123456789Z"), at("2025-01-02T03:04:05.123456Z")); len(d) != 1 ||
		!strings.Contains(d[0].Note, NotePrecisionNearNow) {
		t.Errorf("old value equal at microseconds: %v", d)
	}
	if d := compareStrings(t, norm, at("2025-01-02T03:04:05.123457789Z"), at("2025-01-02T03:04:05.123456Z")); len(d) != 1 ||
		strings.Contains(d[0].Note, NotePrecisionNearNow) {
		t.Errorf("old value a microsecond apart: %v", d)
	}
	if d := compareStrings(t, norm, at("2025-01-02T03:04:05Z"), at("2025-01-02T03:04Z")); len(d) != 1 || !strings.Contains(d[0].Note, "format") {
		t.Errorf("seconds dropped: %v", d)
	}

	old := now.AddDate(-1, 0, 0)
	if d := compareStrings(t, norm, f(old, ms), f(old.Add(time.Second), ms)); len(d) != 1 {
		t.Errorf("old times must be exact: %v", d)
	}
	if d := compareStrings(t, norm, f(now, ms), `{"at":null}`); len(d) != 1 {
		t.Errorf("time vs null: %v", d)
	}
}

// A field Kotlin writes as an Instant and Go as an OffsetDateTime shows only now and then in a single value (a
// fraction ending in 0); over the run the styles of the field are reported as soon as both sides have shown theirs.
func TestFractionStylePerField(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	norm := NewNorm(now.Add(-time.Minute), 2*time.Minute)
	cmp := func(op, k, g string) []Diff {
		kn, gn := parse(t, k), parse(t, g)
		return CompareJSONOp(norm, op, kn, gn)
	}
	ts := func(ns int, frac string) string {
		return now.Add(time.Duration(ns)).Format("2006-01-02T15:04:05") + frac + "Z"
	}
	body := func(s string) string { return `{"data":[{"at":"` + s + `"}]}` }
	// Kotlin 9 digits from its clock, Go 6: accepted precision, styles undecided.
	if d := cmp("GET /x", body(ts(123456789, ".123456789")), body(ts(123456000, ".123456"))); len(d) != 1 || !strings.Contains(d[0].Note, NotePrecisionNearNow) {
		t.Fatalf("first: %v", d)
	}
	// Kotlin grouped (.120000000 can only be an Instant), Go undecided.
	if d := cmp("GET /x", body(ts(120000000, ".120")), body(ts(120000000, ".120"))); len(d) != 0 {
		t.Fatalf("same text: %v", d)
	}
	// Go trimmed (5 digits can only be an OffsetDateTime): now the field is reported, once.
	d := cmp("GET /x", body(ts(123456789, ".123456789")), body(ts(123450000, ".12345")))
	if !slices.ContainsFunc(d, func(x Diff) bool { return strings.Contains(x.Note, "grouping differs for this field") }) {
		t.Fatalf("field style: %v", d)
	}
	d = cmp("GET /x", body(ts(123456789, ".123456789")), body(ts(123450000, ".12345")))
	if slices.ContainsFunc(d, func(x Diff) bool { return strings.Contains(x.Note, "grouping differs for this field") }) {
		t.Fatalf("reported twice: %v", d)
	}
	// Another operation keeps its own record.
	if d := cmp("GET /y", body(ts(123456789, ".123456789")), body(ts(123450000, ".12345"))); slices.ContainsFunc(d, func(x Diff) bool { return strings.Contains(x.Note, "for this field") }) {
		t.Fatalf("other op: %v", d)
	}
}

func TestOpaqueValues(t *testing.T) {
	norm := NewNorm(time.Now(), time.Minute)
	tok := func(c string) string { return "iwc_" + strings.Repeat(c, 43) }
	if d := compareStrings(t, norm, `{"data":{"token":"`+tok("a")+`"}}`, `{"data":{"token":"`+tok("b")+`"}}`); len(d) != 0 {
		t.Errorf("tokens: %v", d)
	}
	if d := compareStrings(t, norm, `{"data":{"token":"`+tok("a")+`"}}`, `{"data":{"token":null}}`); len(d) != 1 {
		t.Errorf("token vs null: %v", d)
	}
	if d := compareStrings(t, norm, `{"data":{"code":"ABCD1234"}}`, `{"data":{"code":"ZZZZ9999"}}`); len(d) != 0 {
		t.Errorf("pairing codes: %v", d)
	}
	if d := compareStrings(t, norm, `{"error":{"code":"not_found"}}`, `{"error":{"code":"conflict"}}`); len(d) != 1 {
		t.Errorf("error codes are not opaque: %v", d)
	}
}

func TestOpaqueNumbers(t *testing.T) {
	AddOpaque(OpaqueRule{Name: "test latency", Path: "test.*.ms", Pattern: regexp.MustCompile(`^\d+$`)})
	norm := NewNorm(time.Now(), time.Minute)
	if d := compareStrings(t, norm, `{"test":[{"ms":14,"n":2}]}`, `{"test":[{"ms":5,"n":2}]}`); len(d) != 0 {
		t.Errorf("latencies: %v", d)
	}
	if d := compareStrings(t, norm, `{"test":[{"ms":14,"n":2}]}`, `{"test":[{"ms":null,"n":3}]}`); classes(d) != "body@test.0.ms body@test.0.n" {
		t.Errorf("a number against null, and another path, still differ: %v", d)
	}
	if d := compareStrings(t, norm, `{"test":[{"ms":14}]}`, `{"test":[{"ms":"14"}]}`); len(d) != 1 {
		t.Errorf("a number against a string still differs: %v", d)
	}
}

func TestHeaders(t *testing.T) {
	norm := NewNorm(time.Now().Add(-time.Minute), 2*time.Minute)
	exp := func(d time.Duration) string { return time.Now().Add(d).UTC().Format(http.TimeFormat) }
	k := http.Header{
		"Content-Type": {"application/json"}, "X-Frame-Options": {"DENY"}, "Date": {"x"},
		"Set-Cookie": {"iw_client=iwc_" + strings.Repeat("a", 43) + "; Path=/api; Max-Age=34560000; Expires=" + exp(0) + "; Secure; HttpOnly; SameSite=Strict"},
	}
	g := http.Header{
		"Content-Type": {"application/json"}, "X-Frame-Options": {"DENY"}, "Date": {"y"}, "X-Node": {"n"},
		"Set-Cookie": {"iw_client=iwc_" + strings.Repeat("b", 43) + "; Path=/api; Max-Age=34560000; Expires=" + exp(time.Second) + "; Secure; HttpOnly; SameSite=Strict"},
	}
	if d := CompareHeaders(norm, k, g); len(d) != 0 {
		t.Errorf("equal headers: %v", d)
	}
	g.Set("Content-Type", "application/json;charset=UTF-8")
	g.Del("X-Frame-Options")
	g.Set("Set-Cookie", "iw_client=x; Path=/; Secure; HttpOnly; SameSite=Strict")
	got := classes(CompareHeaders(norm, k, g))
	for _, want := range []string{"header@Content-Type", "header@X-Frame-Options", "header@Set-Cookie iw_client value",
		"header@Set-Cookie iw_client path", "header@Set-Cookie iw_client max-age", "header@Set-Cookie iw_client expires"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
}

func TestSubstitute(t *testing.T) {
	var missing []string
	got := substitute(map[string]string{"id": "42", "a.b": "x"}, "/api/{{id}}/{{a.b}}/{{nope}}", func(n string) { missing = append(missing, n) })
	if got != "/api/42/x/{{nope}}" || len(missing) != 1 || missing[0] != "nope" {
		t.Errorf("got %s, missing %v", got, missing)
	}
}

func TestCoverageMatchesTheMostLiteralTemplate(t *testing.T) {
	doc := `{"paths":{
		"/api/users/{isu}":{"get":{"parameters":[{"name":"isu","in":"path","schema":{"type":"integer","format":"int32"}}]}},
		"/api/users/me/data":{"get":{}},
		"/api/users/{isu}/friends":{"get":{}},
		"/api/links/{id}":{"put":{"requestBody":{}},"delete":{}}}}`
	c, err := ParseCoverage([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"GET /api/users/me/data":   "GET /api/users/me/data",
		"GET /api/users/5":         "GET /api/users/{isu}",
		"GET /api/users/5/friends": "GET /api/users/{isu}/friends",
		"PUT /api/links/x":         "PUT /api/links/{id}",
		"POST /api/links/x":        "POST /api/links/x",
		"GET /api/users/":          "GET /api/users/",
	}
	for req, want := range cases {
		m, p, _ := strings.Cut(req, " ")
		if got := c.Match(m, p); got != want {
			t.Errorf("%s -> %s, want %s", req, got, want)
		}
	}
	s := c.Summary()
	if s.Operations != 5 || s.Covered != 4 || len(s.Untouched) != 1 || s.Untouched[0] != "DELETE /api/links/{id}" {
		t.Errorf("summary %+v", s)
	}
	for _, info := range c.Infos() {
		if info.Template == "/api/users/{isu}" && info.PathParams["isu"] != [2]string{"integer", "int32"} {
			t.Errorf("params %v", info.PathParams)
		}
		if info.Template == "/api/links/{id}" && info.Method == "PUT" && !info.HasBody {
			t.Error("PUT /api/links/{id} has a body")
		}
	}
}

func TestKnownDifferencesMatch(t *testing.T) {
	k := Known{ID: "probe", Class: ClassStatus, Op: "GET /api/health", Kotlin: "401", Reason: "r"}
	if !k.matches("app/version", "", "GET /api/health", &Diff{Class: ClassStatus, Kotlin: "401", Go: "200"}) {
		t.Error("should match")
	}
	if k.matches("app/version", "", "GET /api/ready", &Diff{Class: ClassStatus, Kotlin: "401", Go: "200"}) {
		t.Error("other op matched")
	}
	if !glob("Set-Cookie *", "Set-Cookie iw_client path") || glob("a*", "ba") {
		t.Error("glob")
	}
}

func TestPathMatch(t *testing.T) {
	if !pathMatch("data.*.id", "data.x.id") || pathMatch("data.*.id", "data.x.y.id") || !pathMatch("**.token", "data.a.token") {
		t.Error("pathMatch")
	}
}

func TestPercentile(t *testing.T) {
	v := []float64{5, 1, 4, 2, 3}
	if pct(v, 50) != 3 || pct(v, 99) != 5 || pct(v, 1) != 1 {
		t.Errorf("pct: %v %v %v", pct(v, 50), pct(v, 99), pct(v, 1))
	}
}

func TestOutboundDuringRequest(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	s := SideRecord{start: t0, end: t0.Add(100 * time.Millisecond)}
	for _, c := range []struct {
		at   time.Duration
		want bool
	}{{50 * time.Millisecond, true}, {-10 * time.Millisecond, true}, {-time.Second, false}, {time.Second, false}} {
		if got := s.during(t0.Add(c.at)); got != c.want {
			t.Errorf("during(%v) = %v, want %v", c.at, got, c.want)
		}
	}
	if (SideRecord{}).during(t0) {
		t.Error("a side that sent nothing has no calls")
	}
}

func TestFoldLatency(t *testing.T) {
	row := func(s string) *jsontree.Node {
		n, err := jsontree.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	got := foldLatency([]*jsontree.Node{
		row(`{"day":"2026-12-17","dim1":"users","dim2":"10","value":3,"metric":"http_ms"}`),
		row(`{"day":"2026-12-17","dim1":"users","dim2":"25","value":2,"metric":"http_ms"}`),
		row(`{"day":"2026-12-17","dim1":"users","dim2":"2xx","value":5,"metric":"http"}`),
	})
	var texts []string
	for _, n := range got {
		texts = append(texts, n.String())
	}
	want := []string{
		`{"day":"2026-12-17","dim1":"users","dim2":"2xx","value":5,"metric":"http"}`,
		`{"day":"2026-12-17","dim1":"users","dim2":"any latency","value":5,"metric":"http_ms"}`,
	}
	if strings.Join(texts, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(texts, "\n"), strings.Join(want, "\n"))
	}
}

func TestSubtractDriverLoad(t *testing.T) {
	row := func(s string) *jsontree.Node {
		n, err := jsontree.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	var load driverLoad
	at := time.Date(2026, 12, 17, 22, 30, 0, 0, time.UTC) // already the 18th in Moscow
	cov, err := ParseCoverage([]byte(`{"paths":{"/api/admin/reviews/sync":{"get":{}},"/api/users/me":{"get":{}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		load.add(Kotlin, cov, "GET", "/api/admin/reviews/sync?x=1", 200, at)
	}
	load.add(Kotlin, cov, "GET", "/api/users/me", 401, at)
	got, notes := subtractDriverLoad([]*jsontree.Node{
		row(`{"day":"2026-12-18","dim1":"admin","dim2":"2xx","value":5,"metric":"http"}`),
		row(`{"day":"2026-12-18","dim1":"admin","dim2":"any latency","value":3,"metric":"http_ms"}`),
		row(`{"day":"2026-12-18","dim1":"users","dim2":"2xx","value":7,"metric":"http"}`),
	}, load[Kotlin])
	var texts []string
	for _, n := range got {
		texts = append(texts, n.String())
	}
	want := []string{
		`{"day":"2026-12-18","dim1":"admin","dim2":"2xx","value":2,"metric":"http"}`,
		`{"day":"2026-12-18","dim1":"users","dim2":"2xx","value":7,"metric":"http"}`,
	}
	if strings.Join(texts, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(texts, "\n"), strings.Join(want, "\n"))
	}
	wantNotes := []string{
		"2026-12-18 http users 4xx: 1 requests of the driver not counted",
		"2026-12-18 http_ms users any latency: 1 requests of the driver not counted",
	}
	if strings.Join(notes, "\n") != strings.Join(wantNotes, "\n") {
		t.Errorf("notes\n%s\nwant\n%s", strings.Join(notes, "\n"), strings.Join(wantNotes, "\n"))
	}
}
