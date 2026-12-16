package sheets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var testNow = time.Date(2026, 9, 24, 9, 0, 0, 0, time.UTC)

const (
	testSheet = "1SyntheticSheet_-id"
	fp1       = "1111111111111111111111111111111111111111111111111111111111111111"
	fp2       = "2222222222222222222222222222222222222222222222222222222222222222"
)

func testConfig() config.SheetRules {
	return config.SheetRules{Enabled: true, SocketPath: "/tmp/unused.sock", Model: "claude-sonnet-5-5", DailyBudget: 3,
		UserRequestsPerHour: 5, StaleAfter: 24 * time.Hour, MaxAttempts: 3, FingerprintTimeout: 120 * time.Second,
		AnalyzeTimeout: 480 * time.Second}
}

// sampleRule is the rule of the contract sample, as the analyzer would send it.
func sampleRule(t testing.TB) *node {
	t.Helper()
	var body struct {
		Data struct {
			Rule json.RawMessage `json:"rule"`
		} `json:"data"`
	}
	if err := json.Unmarshal(contract.Read(t, "http/sheets/sheetRule.json"), &body); err != nil {
		t.Fatal(err)
	}
	n, err := parseStrict(body.Data.Rule)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// with is rule with key set to a string; a new key goes last.
func with(rule *node, key, value string) *node {
	var b bytes.Buffer
	rule.encode(&b)
	n, _ := parseStrict(b.Bytes())
	if _, ok := n.props[key]; !ok {
		n.keys = append(n.keys, key)
	}
	n.props[key] = &node{kind: kindString, str: value}
	return n
}

func ruleJSON(rule *node) string {
	var b bytes.Buffer
	rule.encode(&b)
	return b.String()
}

type call struct {
	op    Op
	sheet string
}

// fakeAnalyzer answers each operation with its current reply and records every call.
type fakeAnalyzer struct {
	t           testing.TB
	mu          sync.Mutex
	calls       []call
	fingerprint func() Result
	analyze     func() Result
}

func (f *fakeAnalyzer) Call(ctx context.Context, op Op, sheetID string) Result {
	if db.Active(ctx) {
		f.t.Error("analyzer call inside a transaction")
	}
	f.mu.Lock()
	f.calls = append(f.calls, call{op, sheetID})
	reply := f.analyze
	if op == OpFingerprint {
		reply = f.fingerprint
	}
	f.mu.Unlock()
	return reply()
}

func (f *fakeAnalyzer) ops() []Op {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Op
	for _, c := range f.calls {
		out = append(out, c.op)
	}
	return out
}

func (f *fakeAnalyzer) reset() {
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
}

type viewerLink struct{ viewer, link uuid.UUID }

// fakeLinks stands in for links: which link shows what to whom, and which sheet URLs are not shared any more.
type fakeLinks struct {
	mu        sync.Mutex
	content   map[viewerLink]*ports.SharedLinkContent
	notShared map[string]bool
}

func (f *fakeLinks) SharedContent(_ context.Context, viewer, id uuid.UUID) (*ports.SharedLinkContent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.content[viewerLink{viewer, id}], nil
}

func (f *fakeLinks) IsShared(_ context.Context, url string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.notShared[url], nil
}

func (f *fakeLinks) show(viewer, link uuid.UUID, visibility wire.LinkVisibility, url string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.content[viewerLink{viewer, link}] = &ports.SharedLinkContent{Visibility: visibility, NormalizedURL: url}
}

// fakeLease is the leader lease of the test node.
type fakeLease struct {
	mu   sync.Mutex
	lost bool
}

func (l *fakeLease) Held() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.lost
}

func (l *fakeLease) Fence(context.Context) error {
	if !l.Held() {
		return errors.New("leader lease lost")
	}
	return nil
}

type harness struct {
	t        testing.TB
	db       *db.DB
	clock    *clock.Fake
	links    *fakeLinks
	analyzer *fakeAnalyzer
	lease    *fakeLease
	m        *Module
	viewer   uuid.UUID
	link     uuid.UUID
}

// newHarness builds the module over a test database; a request's kick runs the job at once, as the Kotlin test did
// with a synchronous executor.
func newHarness(t testing.TB, cfg config.SheetRules) *harness {
	h := &harness{t: t, db: pgtest.New(t), clock: clock.At(testNow),
		links:  &fakeLinks{content: map[viewerLink]*ports.SharedLinkContent{}, notShared: map[string]bool{}},
		lease:  &fakeLease{},
		viewer: uuid.New(), link: uuid.New()}
	h.analyzer = &fakeAnalyzer{t: t,
		fingerprint: func() Result { return Result{Fingerprint: fp1} },
		analyze:     func() Result { return Result{Fingerprint: fp1, Rule: sampleRule(t)} }}
	h.m = New(Deps{DB: h.db, Clock: h.clock, Config: cfg, Holder: "test-node", Lease: h.lease, Links: h.links,
		Analyzer: h.analyzer, Trigger: func(name string) (bool, error) {
			if name != JobName {
				t.Errorf("trigger of %s", name)
			}
			return true, h.m.j.Run(context.Background())
		}})
	h.shared(h.link, testSheet)
	return h
}

func (h *harness) shared(link uuid.UUID, sheet string) {
	h.links.show(h.viewer, link, wire.LinkVisibilityFlow, googleSheetURL(sheet))
}

func (h *harness) request(link uuid.UUID) (wire.SheetRuleResponse, error) {
	return h.m.s.request(context.Background(), h.viewer, link)
}

func (h *harness) mustRequest(link uuid.UUID) wire.SheetRuleResponse {
	h.t.Helper()
	out, err := h.request(link)
	if err != nil {
		h.t.Fatalf("request: %v", err)
	}
	return out
}

func (h *harness) rule(link uuid.UUID) wire.SheetRuleResponse {
	h.t.Helper()
	out, err := h.m.s.rule(context.Background(), h.viewer, link)
	if err != nil {
		h.t.Fatalf("rule: %v", err)
	}
	return out
}

func (h *harness) tickAfter(d time.Duration) {
	h.t.Helper()
	h.clock.Advance(d)
	if err := h.m.j.Run(context.Background()); err != nil {
		h.t.Fatalf("tick: %v", err)
	}
}

func (h *harness) exec(sql string, args ...any) {
	h.t.Helper()
	if _, err := h.db.Pool().Exec(context.Background(), sql, args...); err != nil {
		h.t.Fatal(err)
	}
}

// row is the status, fingerprint, model, attempts and whether a rule is stored, of the test sheet.
func (h *harness) row() string {
	h.t.Helper()
	var status string
	var fingerprint, model *string
	var attempts int
	var hasRule bool
	if err := h.db.Pool().QueryRow(context.Background(), `SELECT status, fingerprint, model, attempts, rule IS NOT NULL
		FROM sheet_rules WHERE sheet_id = $1`, testSheet).Scan(&status, &fingerprint, &model, &attempts, &hasRule); err != nil {
		h.t.Fatal(err)
	}
	str := func(s *string) string {
		if s == nil {
			return "null"
		}
		if len(*s) == 64 {
			return (*s)[:1] + "..."
		}
		return *s
	}
	return strings.Join([]string{status, str(fingerprint), str(model), strconv.Itoa(attempts), strconv.FormatBool(hasRule)}, " ")
}

func (h *harness) budgetUsed() int {
	h.t.Helper()
	var used int
	if err := h.db.Pool().QueryRow(context.Background(), `SELECT budget_used FROM sheet_rule_state`).Scan(&used); err != nil {
		h.t.Fatal(err)
	}
	return used
}

func (h *harness) stored() *row {
	h.t.Helper()
	r, err := h.m.s.st.find(context.Background(), testSheet)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

// expect compares a response with the wanted one, the rule semantically (jsonb keeps its own key order).
func expect(t testing.TB, got wire.SheetRuleResponse, status wire.SheetRuleState, rule *node, analyzedAt *time.Time, reason string) {
	t.Helper()
	want := wire.SheetRuleResponse{Status: status, AnalyzedAt: jsonx.InstantPtr(analyzedAt)}
	if rule != nil {
		want.Rule = json.RawMessage(ruleJSON(rule))
	}
	if reason != "" {
		want.Reason = &reason
	}
	w, err := jsonx.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	g, err := jsonx.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if err := contract.Equal(w, g); err != nil {
		t.Errorf("response %s\nwant %s\n%v", g, w, err)
	}
}

func expectCode(t testing.TB, err error, status int, message string) {
	t.Helper()
	e := apierr.From(err)
	if err == nil || e.Status != status || e.Message != message {
		t.Errorf("error %v, want %d %q", err, status, message)
	}
}

func ptr[T any](v T) *T { return &v }
