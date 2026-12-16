package replay

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
)

// Report is everything a run found.
type Report struct {
	Project   string           `json:"project"`
	Snapshot  string           `json:"snapshot"`
	Started   time.Time        `json:"started"`
	Finished  time.Time        `json:"finished"`
	Scenarios []ScenarioRecord `json:"scenarios"`
	Steps     []*StepRecord    `json:"steps"`
	DB        []Diff           `json:"db"`
	DBNotes   []string         `json:"dbNotes"`
	Schema    []Diff           `json:"schema"`
	Coverage  CoverageSummary  `json:"coverage"`
	Outbound  []OutboundRecord `json:"outbound"`
}

// ScenarioRecord is one scenario and the failures of its own expectations.
type ScenarioRecord struct {
	Name     string   `json:"name"`
	Failures []string `json:"failures,omitempty"`
}

// StepRecord is one step: the request and both answers, raw, and the differences.
type StepRecord struct {
	Scenario string        `json:"scenario"`
	N        int           `json:"n"`
	Name     string        `json:"name"`
	Op       string        `json:"op"`
	Method   string        `json:"method"`
	Path     [2]string     `json:"path"` // per side, variables substituted
	Auth     string        `json:"auth"`
	Want     int           `json:"want,omitempty"`
	Side     [2]SideRecord `json:"side"` // kotlin, go
	Diffs    []Diff        `json:"diffs,omitempty"`
}

// SideRecord is one side's answer to a step.
type SideRecord struct {
	Status   int         `json:"status"`
	Ms       float64     `json:"ms"`
	Header   http.Header `json:"header,omitempty"`
	Body     string      `json:"body,omitempty"`
	Err      string      `json:"err,omitempty"`
	Outbound []string    `json:"outbound,omitempty"`

	start, end time.Time // the request on this side, to tell its outside calls from a background job's
}

// BackgroundStep is the step of an outside call made while no request of its side was in flight.
const BackgroundStep = "between steps (background)"

// outboundSlack covers the clock of the fake (in the Docker VM) against the host's.
const outboundSlack = 25 * time.Millisecond

func (s SideRecord) during(t time.Time) bool {
	return !s.start.IsZero() && !t.Before(s.start.Add(-outboundSlack)) && !t.After(s.end.Add(outboundSlack))
}

// OutboundRecord is a call to the outside world and the step it happened in.
type OutboundRecord struct {
	Step string    `json:"step"`
	Call fake.Call `json:"call"`
}

// Counts are differences by class, new and accepted.
type Counts struct {
	New      map[string]int `json:"new"`
	Accepted map[string]int `json:"accepted"`
}

// Counts counts every difference of the run.
func (r *Report) Counts() Counts {
	c := Counts{New: map[string]int{}, Accepted: map[string]int{}}
	add := func(d Diff) {
		if d.Accepted != "" {
			c.Accepted[d.Class]++
		} else {
			c.New[d.Class]++
		}
	}
	for _, s := range r.Steps {
		for _, d := range s.Diffs {
			add(d)
		}
	}
	for _, d := range r.DB {
		add(d)
	}
	for _, d := range r.Schema {
		add(d)
	}
	for _, s := range r.Scenarios {
		for range s.Failures {
			c.New[ClassScenario]++
		}
	}
	return c
}

// Failed says whether a difference that is neither accepted nor soft was found.
func (r *Report) Failed() bool {
	for class, n := range r.Counts().New {
		if n > 0 && !Soft[class] {
			return true
		}
	}
	return false
}

// Write writes report.json and report.md into dir.
func (r *Report) Write(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(struct {
		*Report
		Counts Counts `json:"counts"`
	}{r, r.Counts()}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), b, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "report.md"), []byte(r.Markdown()), 0o644)
}

func countLine(m map[string]int) string {
	if len(m) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}

// Summary is the few lines printed at the end of a run.
func (r *Report) Summary() string {
	c := r.Counts()
	steps := len(r.Steps)
	diffSteps := 0
	for _, s := range r.Steps {
		for _, d := range s.Diffs {
			if d.Accepted == "" && !Soft[d.Class] {
				diffSteps++
				break
			}
		}
	}
	return fmt.Sprintf("scenarios %d, steps %d (%d with new differences)\nnew differences: %s\naccepted: %s\n"+
		"operations touched %d/%d, answered 2xx on both sides %d/%d\n",
		len(r.Scenarios), steps, diffSteps, countLine(c.New), countLine(c.Accepted),
		r.Coverage.Covered, r.Coverage.Operations, r.Coverage.Succeeded, r.Coverage.Operations)
}

// Markdown is the report for a person: the summary, the new differences step by step with both raw answers, the
// accepted ones in short, the databases, the coverage and the latencies.
func (r *Report) Markdown() string {
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	p("# Replay report\n\nStand `%s`, snapshot `%s`, %s, %s.\n\n", r.Project, r.Snapshot,
		r.Started.Format(time.RFC3339), r.Finished.Sub(r.Started).Round(time.Second))
	p("```\n%s```\n\n", r.Summary())

	failures := false
	for _, s := range r.Scenarios {
		for _, f := range s.Failures {
			if !failures {
				p("## Scenario failures\n\n")
				failures = true
			}
			p("- `%s`: %s\n", s.Name, f)
		}
	}
	if failures {
		p("\n")
	}

	p("## New differences\n\n")
	found := false
	for _, s := range r.Steps {
		var news []Diff
		for _, d := range s.Diffs {
			if d.Accepted == "" {
				news = append(news, d)
			}
		}
		if len(news) == 0 {
			continue
		}
		found = true
		p("### %s #%d %s\n\n`%s %s` (%s), auth: %s\n\n", s.Scenario, s.N, s.Name, s.Method, s.Path[Kotlin], s.Op, s.Auth)
		p("| Class | Where | Kotlin | Go | Note |\n|---|---|---|---|---|\n")
		for _, d := range news {
			p("| %s | `%s` | %s | %s | %s |\n", d.Class, d.Where, cell(d.Kotlin), cell(d.Go), cell(d.Note))
		}
		p("\n<details><summary>answers</summary>\n\n")
		for _, side := range Sides {
			sr := s.Side[side]
			p("%s: %d in %.1f ms\n\n```\n%s\n```\n\n", side, sr.Status, sr.Ms, clip(sr.Body))
		}
		p("</details>\n\n")
	}
	for _, d := range r.DB {
		if d.Accepted == "" {
			if !found {
				found = true
			}
			p("- db `%s`: kotlin %s / go %s %s\n", d.Where, cell(d.Kotlin), cell(d.Go), d.Note)
		}
	}
	for _, d := range r.Schema {
		if d.Accepted == "" {
			found = true
			p("- schema `%s`: kotlin %s / go %s %s\n", d.Where, cell(d.Kotlin), cell(d.Go), d.Note)
		}
	}
	if !found {
		p("None.\n")
	}

	p("\n## Accepted differences\n\n")
	accepted := map[string]int{}
	for _, s := range r.Steps {
		for _, d := range s.Diffs {
			if d.Accepted != "" {
				accepted[d.Accepted]++
			}
		}
	}
	for _, d := range append(append([]Diff(nil), r.DB...), r.Schema...) {
		if d.Accepted != "" {
			accepted[d.Accepted]++
		}
	}
	if len(accepted) == 0 {
		p("None.\n")
	}
	keys := make([]string, 0, len(accepted))
	for k := range accepted {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p("- %dx %s\n", accepted[k], k)
	}

	if len(r.DBNotes) > 0 {
		p("\n## Databases\n\n")
		for _, n := range r.DBNotes {
			p("- %s\n", n)
		}
	}

	p("\n## Coverage\n\n%d of %d operations touched, %d answered 2xx on both sides.\n\n", r.Coverage.Covered,
		r.Coverage.Operations, r.Coverage.Succeeded)
	if len(r.Coverage.Untouched) > 0 {
		p("Untouched:\n\n")
		for _, op := range r.Coverage.Untouched {
			p("- `%s`\n", op)
		}
		p("\n")
	}
	if len(r.Coverage.NeverSucceeded) > 0 {
		p("<details><summary>Touched, but never 2xx on both sides (%d)</summary>\n\n", len(r.Coverage.NeverSucceeded))
		for _, op := range r.Coverage.NeverSucceeded {
			p("- `%s`\n", op)
		}
		p("\n</details>\n\n")
	}

	p("## Latency by operation (ms, mean of the steps)\n\n| Operation | Steps | Kotlin | Go |\n|---|---|---|---|\n")
	type agg struct {
		n    int
		k, g float64
	}
	byOp := map[string]*agg{}
	for _, s := range r.Steps {
		a := byOp[s.Op]
		if a == nil {
			a = &agg{}
			byOp[s.Op] = a
		}
		a.n++
		a.k += s.Side[Kotlin].Ms
		a.g += s.Side[Go].Ms
	}
	ops := make([]string, 0, len(byOp))
	for op := range byOp {
		ops = append(ops, op)
	}
	sort.Strings(ops)
	for _, op := range ops {
		a := byOp[op]
		p("| `%s` | %d | %.1f | %.1f |\n", op, a.n, a.k/float64(a.n), a.g/float64(a.n))
	}

	refused := 0
	for _, o := range r.Outbound {
		if o.Call.Answer == "refused" {
			refused++
		}
	}
	p("\n## Outside calls\n\n%d calls reached the fake, %d of them refused (no canned answer). Every call is in report.json.\n",
		len(r.Outbound), refused)
	return b.String()
}

func cell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	if s == "" {
		return ""
	}
	return "`" + strings.ReplaceAll(s, "`", "'") + "`"
}
