package replay

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/jsontree"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/stand"
)

// Options of a run.
type Options struct {
	Stand *stand.Stand
	Root  string         // the repository root (docs/openapi.json, docs/go-rewrite/platform.md)
	Only  *regexp.Regexp // scenarios to run; nil: all
	// Settle is how long to wait after the last step before reading the databases. The daily counters reach the
	// database once a minute, so stats_daily is compared only when Settle is over a minute.
	Settle time.Duration
	SkipDB bool
	// Out is the directory of the report.
	Out string
}

// Runner sends the steps of the scenarios to both backends and collects the report.
type Runner struct {
	opt    Options
	realm  *stand.Realm
	client *http.Client
	base   [2]string
	norm   *Norm
	cov    *Coverage
	known  []Known
	fake   string

	other     *rsa.PrivateKey
	otherOnce sync.Once

	fakeSeq int64
	report  *Report
	// load are the requests the driver sent outside the compared steps, taken out of stats_daily before comparing.
	load driverLoad
	// async are the calls of each side to an AsyncHosts host during the running scenario, compared at its end.
	async [2][]string
	// snapshot are the ISU numbers of the users the snapshot brought, read before the first scenario.
	snapshot []int
}

// NewRunner prepares a run against the stand.
func NewRunner(opt Options) (*Runner, error) {
	key, err := stand.ReadRealmKey(opt.Stand.Dir)
	if err != nil {
		return nil, err
	}
	cov, err := LoadCoverage(opt.Root)
	if err != nil {
		return nil, err
	}
	fresh := time.Now().Add(-time.Hour)
	if at := opt.Stand.Get("REPLAY_RESET_AT", ""); at != "" {
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			fresh = t.Add(-time.Minute)
		}
	}
	r := &Runner{
		opt:    opt,
		realm:  &stand.Realm{Key: key},
		client: &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		base:   [2]string{opt.Stand.KotlinURL(), opt.Stand.GoURL()},
		norm:   NewNorm(fresh, 2*time.Minute),
		cov:    cov,
		known:  KnownDifferences(),
		fake:   opt.Stand.FakeURL(),
		report: &Report{Started: time.Now(), Project: opt.Stand.Project(), Snapshot: opt.Stand.Get("REPLAY_SNAPSHOT", "empty")},
	}
	return r, nil
}

// Report is the result so far.
func (r *Runner) Report() *Report { return r.report }

// Norm is the run's normalizer.
func (r *Runner) Norm() *Norm { return r.norm }

// Run runs the scenarios, then compares the databases, and fills the report.
func (r *Runner) Run(ctx context.Context) error {
	seq, err := r.fakeCalls(0)
	if err != nil {
		return fmt.Errorf("the fake's control API: %w", err)
	}
	for _, c := range seq {
		r.fakeSeq = max(r.fakeSeq, c.Seq)
		r.report.Outbound = append(r.report.Outbound, OutboundRecord{Step: "before the run", Call: c})
	}
	if r.snapshot, err = snapshotUsers(ctx, r.opt.Stand); err != nil {
		return fmt.Errorf("users of the snapshot: %w", err)
	}
	for _, sc := range Scenarios(r.opt.Only) {
		r.runScenario(sc)
	}
	r.report.Coverage = r.cov.Summary()
	if !r.opt.SkipDB {
		settled := r.opt.Settle > time.Minute
		if r.opt.Settle > 0 {
			time.Sleep(r.opt.Settle)
		}
		if settled {
			// The daily counters reach stats_daily once a minute, each side on its own phase, so the last minute of
			// counts (a job's pass during the settle) may be written on one side only when the tables are read. A
			// graceful stop writes every pending count on both; the backends are started again after the reading.
			if err := r.stopBackends(); err != nil {
				return fmt.Errorf("stopping the backends before the database comparison: %w", err)
			}
		}
		diffs, notes, err := CompareDatabases(ctx, r.opt.Stand, r.norm, settled, &r.load)
		if settled {
			if serr := r.startBackends(); serr != nil && err == nil {
				err = fmt.Errorf("starting the backends after the database comparison: %w", serr)
			}
		}
		if err != nil {
			return fmt.Errorf("database comparison: %w", err)
		}
		for i := range diffs {
			r.accept("", "", "", &diffs[i])
		}
		r.report.DB = diffs
		r.report.DBNotes = notes
		if r.opt.Stand.Get("REPLAY_SNAPSHOT", "empty") == "empty" {
			sd, err := CompareSchemas(ctx, r.opt.Stand)
			if err != nil {
				return fmt.Errorf("schema comparison: %w", err)
			}
			for i := range sd {
				r.accept("", "", "", &sd[i])
			}
			r.report.Schema = sd
			if len(sd) == 0 {
				r.report.DBNotes = append(r.report.DBNotes, "schemas (pg_dump --schema-only) and flyway_schema_history are the same on both sides")
			}
		}
	}
	r.report.Finished = time.Now()
	return nil
}

func (r *Runner) runScenario(sc Scenario) {
	s := &S{r: r, name: sc.Name, jobs: r.fakeSeq}
	r.async = [2][]string{}
	for _, side := range Sides {
		s.vars[side] = map[string]string{}
	}
	r.report.Scenarios = append(r.report.Scenarios, ScenarioRecord{Name: sc.Name})
	func() {
		defer func() {
			if p := recover(); p != nil {
				r.scenarioFailure(sc.Name, fmt.Sprintf("panic: %v", p))
			}
		}()
		sc.Run(s)
	}()
	r.compareAsync(s)
}

func (r *Runner) scenarioFailure(scenario, msg string) {
	for i := range r.report.Scenarios {
		if r.report.Scenarios[i].Name == scenario {
			r.report.Scenarios[i].Failures = append(r.report.Scenarios[i].Failures, msg)
		}
	}
}

// Step sends one request to both backends, compares the answers and records the step.
func (s *S) Step(name string, req Req) *Result {
	r := s.r
	s.steps++
	rec := &StepRecord{Scenario: s.name, N: s.steps, Name: name, Method: req.Method, Auth: s.Subst(Kotlin, req.Auth.Label), Want: req.Want}
	res := &Result{s: s, Step: rec}
	for _, side := range Sides {
		rec.Path[side] = s.Subst(side, req.Path)
		res.Resp[side] = r.send(s, side, req, &rec.Side[side])
		r.learn(side, res.Resp[side])
	}
	return s.record(rec, res, req)
}

// learn lets the normalizer see the UUIDs of an answer, in the order the answers came.
func (r *Runner) learn(side Side, resp *Resp) {
	if resp != nil && resp.JSON != nil {
		r.norm.Learn(side, resp.JSON)
	}
}

// record compares a step both sides answered and adds it to the report.
func (s *S) record(rec *StepRecord, res *Result, req Req) *Result {
	r := s.r
	pathOnly, _, _ := strings.Cut(rec.Path[Kotlin], "?")
	rec.Op = req.Op
	if rec.Op == "" {
		rec.Op = r.cov.Match(req.Method, pathOnly)
	} else {
		r.cov.Mark(rec.Op)
	}
	if k, g := res.Resp[Kotlin].Status, res.Resp[Go].Status; k/100 == 2 && g/100 == 2 {
		r.cov.Succeeded(rec.Op)
	}
	r.outbound(rec)
	rec.Diffs = r.compare(res)
	if req.Want != 0 && res.Resp[Kotlin].Status != req.Want && res.Resp[Go].Status != req.Want {
		rec.Diffs = append(rec.Diffs, Diff{Class: ClassScenario, Where: "status",
			Kotlin: fmt.Sprint(res.Resp[Kotlin].Status), Go: fmt.Sprint(res.Resp[Go].Status),
			Note: fmt.Sprintf("the scenario expects %d", req.Want)})
	}
	for i := range rec.Diffs {
		r.accept(rec.Scenario, rec.Name, rec.Op, &rec.Diffs[i])
	}
	r.report.Steps = append(r.report.Steps, rec)
	return res
}

func (r *Runner) send(s *S, side Side, req Req, out *SideRecord) *Resp {
	var body []byte
	switch {
	case req.JSON != nil:
		b, err := json.Marshal(req.JSON)
		if err != nil {
			panic(err)
		}
		body = []byte(s.Subst(side, string(b)))
	case req.Body != "":
		body = []byte(s.Subst(side, req.Body))
	}
	method := req.Method
	hreq, err := http.NewRequest(method, r.base[side]+s.Subst(side, req.Path), bytes.NewReader(body))
	if err != nil {
		out.Err = err.Error()
		return &Resp{Err: err}
	}
	if body == nil {
		hreq.Body = http.NoBody
		hreq.ContentLength = 0
	} else if req.Chunked {
		hreq.Body = io.NopCloser(bytes.NewReader(body))
		hreq.ContentLength = -1
	}
	ct := req.ContentType
	if ct == "" && (req.JSON != nil || req.Body != "") {
		ct = "application/json"
	}
	if ct != "" && !req.NoContentType {
		hreq.Header.Set("Content-Type", ct)
	}
	hreq.Header.Set("Accept", "application/json")
	hreq.Header.Set("User-Agent", "itmo-widgets-replay")
	if req.Auth.Authorization != "" {
		hreq.Header.Set("Authorization", s.Subst(side, req.Auth.Authorization))
	}
	if req.Auth.Cookie != "" {
		hreq.Header.Set("Cookie", s.Subst(side, req.Auth.Cookie))
	}
	for k, v := range req.Auth.Header {
		hreq.Header.Set(k, s.Subst(side, v))
	}
	for k, v := range req.Header {
		if v == "" {
			hreq.Header.Del(k)
			continue
		}
		hreq.Header.Set(k, s.Subst(side, v))
	}
	start := time.Now()
	out.start = start
	defer func() { out.end = time.Now() }()
	resp, err := r.client.Do(hreq)
	if err != nil {
		out.Ms = ms(time.Since(start))
		out.Err = err.Error()
		return &Resp{Err: err}
	}
	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	out.Ms = ms(time.Since(start))
	res := &Resp{Status: resp.StatusCode, Header: resp.Header, Body: b, Err: err}
	if err != nil {
		out.Err = err.Error()
	}
	if len(bytes.TrimSpace(b)) > 0 {
		if n, err := jsontree.Parse(b); err == nil {
			res.JSON = n
		}
	}
	out.Status = resp.StatusCode
	out.Header = resp.Header
	out.Body = string(b)
	return res
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func (r *Runner) compare(res *Result) []Diff {
	k, g := res.Resp[Kotlin], res.Resp[Go]
	if k.Err != nil || g.Err != nil {
		return []Diff{{Class: ClassTransport, Kotlin: errText(k.Err), Go: errText(g.Err)}}
	}
	var diffs []Diff
	if k.Status != g.Status {
		diffs = append(diffs, Diff{Class: ClassStatus, Kotlin: fmt.Sprint(k.Status), Go: fmt.Sprint(g.Status)})
	}
	diffs = append(diffs, CompareHeaders(r.norm, k.Header, g.Header)...)
	switch {
	case k.JSON != nil && g.JSON != nil:
		diffs = append(diffs, CompareJSONOp(r.norm, res.Step.Op, k.JSON, g.JSON)...)
	case k.JSON == nil && g.JSON == nil:
		kt, gt := r.norm.Text(Kotlin, string(k.Body)), r.norm.Text(Go, string(g.Body))
		if kt != gt {
			diffs = append(diffs, Diff{Class: ClassBody, Kotlin: clip(kt), Go: clip(gt), Note: "not JSON"})
		}
	default:
		diffs = append(diffs, Diff{Class: ClassBody, Kotlin: clip(string(k.Body)), Go: clip(string(g.Body)), Note: "JSON on one side only"})
	}
	if out := compareOutbound(res.Step); out != nil {
		diffs = append(diffs, *out)
	}
	return diffs
}

func errText(err error) string {
	if err == nil {
		return "ok"
	}
	return err.Error()
}

func clip(s string) string {
	if len(s) > 500 {
		return s[:500] + "..."
	}
	return s
}

func (r *Runner) fakeCalls(after int64) ([]fake.Call, error) {
	resp, err := r.client.Get(fmt.Sprintf("%s/_stand/calls?after=%d", r.fake, after))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var calls []fake.Call
	return calls, json.NewDecoder(resp.Body).Decode(&calls)
}

// outbound records the calls each side made to the outside world while the step ran. The key set fetches of the
// realm and the FCM token exchanges are left out: when each backend refreshes its cache is its own business.
func (r *Runner) outbound(rec *StepRecord) {
	calls, err := r.fakeCalls(r.fakeSeq)
	if err != nil {
		rec.Side[Kotlin].Outbound = []string{"<fake unreachable: " + err.Error() + ">"}
		return
	}
	for _, c := range calls {
		r.fakeSeq = max(r.fakeSeq, c.Seq)
		line := fmt.Sprintf("%s https://%s%s -> %d %s", c.Method, c.Host, c.Path, c.Status, c.Answer)
		side, ok := map[string]Side{"kotlin": Kotlin, "go": Go}[c.Side]
		if ok && AsyncHosts[c.Host] {
			// Sent after the commit on its own thread by both sides: it lands in or after a step's window by
			// chance, so it is compared per scenario (compareAsync), not per step.
			r.async[side] = append(r.async[side], line)
			step := BackgroundStep
			if rec.Side[side].during(c.Time) {
				step = rec.Scenario + " #" + fmt.Sprint(rec.N)
			}
			r.report.Outbound = append(r.report.Outbound, OutboundRecord{Step: step, Call: c})
			continue
		}
		// A call outside the side's request is a background job's (the jobs run on their own clocks on both
		// sides), so it is kept in the report but not held against the step that happened to be running.
		if !ok || !rec.Side[side].during(c.Time) {
			r.report.Outbound = append(r.report.Outbound, OutboundRecord{Step: BackgroundStep, Call: c})
			continue
		}
		r.report.Outbound = append(r.report.Outbound, OutboundRecord{Step: rec.Scenario + " #" + fmt.Sprint(rec.N), Call: c})
		// The FCM access token, like the realm's key set, is fetched when each side's cache wants it.
		if c.Answer == "realm" || c.Host == "oauth2.googleapis.com" {
			continue
		}
		rec.Side[side].Outbound = append(rec.Side[side].Outbound, line)
	}
}

// AsyncHosts are the outside hosts both backends call after the commit, on a thread of their own: FCM pushes.
var AsyncHosts = map[string]bool{"fcm.googleapis.com": true}

// asyncSettle is how long the end of a scenario waits for the two sides' AsyncHosts calls to come to the same number.
const asyncSettle = 3 * time.Second

// compareAsync compares the AsyncHosts calls of the scenario that just ended, as a multiset per side: when each
// side sent them is its thread's timing, whether and how often it sent them is behavior. A late call is waited for
// (asyncSettle); a call only one side makes still shows, as a step "async calls of the scenario".
func (r *Runner) compareAsync(s *S) {
	deadline := time.Now().Add(asyncSettle)
	rec := &StepRecord{Scenario: s.name, Name: "async calls of the scenario", Method: "OUTSIDE", Auth: "-"}
	for {
		r.outbound(rec)
		if len(r.async[Kotlin]) == len(r.async[Go]) || time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	for _, side := range Sides {
		rec.Side[side].Outbound = append(rec.Side[side].Outbound, r.async[side]...)
	}
	r.async = [2][]string{}
	out := compareOutbound(rec)
	if out == nil {
		return
	}
	s.steps++
	rec.N = s.steps
	out.Note = "calls sent after the commit, compared per scenario"
	r.accept(rec.Scenario, rec.Name, rec.Op, out)
	rec.Diffs = append(rec.Diffs, *out)
	r.report.Steps = append(r.report.Steps, rec)
}

func compareOutbound(rec *StepRecord) *Diff {
	k := append([]string(nil), rec.Side[Kotlin].Outbound...)
	g := append([]string(nil), rec.Side[Go].Outbound...)
	sort.Strings(k)
	sort.Strings(g)
	if strings.Join(k, "\n") == strings.Join(g, "\n") {
		return nil
	}
	return &Diff{Class: ClassOutbound, Kotlin: strings.Join(k, "; "), Go: strings.Join(g, "; ")}
}
