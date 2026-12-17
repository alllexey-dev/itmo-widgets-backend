package replay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
)

// Stub sets a canned answer of the fake for both sides (Side empty) or one; the newest matching stub answers.
func (s *S) Stub(st fake.Stub) {
	b, _ := json.Marshal(st)
	resp, err := s.r.client.Post(s.r.fake+"/_stand/stubs", "application/json", bytes.NewReader(b))
	if err != nil {
		s.failf("stub %s: %v", st.Path, err)
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		s.failf("stub %s: the fake answered %d", st.Path, resp.StatusCode)
	}
}

// ClearStubs removes every stub of the fake.
func (s *S) ClearStubs() {
	req, _ := http.NewRequest(http.MethodDelete, s.r.fake+"/_stand/stubs", nil)
	resp, err := s.r.client.Do(req)
	if err != nil {
		s.failf("clear stubs: %v", err)
		return
	}
	_ = resp.Body.Close()
}

// Await waits for a background job's effect: it sends req to each side, unrecorded, until done holds for that side's
// answer or timeout passes, then sends it once more as a compared step. The outside calls to hosts that a side made
// outside any request since the scenario's previous Await (or its start) count as that step's calls of the side, so
// the two jobs' calls are compared too: a job may start on one side while a step is still running. A side that never
// got there is a scenario failure.
func (s *S) Await(name string, req Req, timeout time.Duration, done func(*Resp) bool, hosts ...string) *Result {
	r := s.r
	background := map[int64]bool{}
	for _, o := range r.report.Outbound {
		if o.Step == BackgroundStep && o.Call.Seq > s.jobs {
			background[o.Call.Seq] = true
		}
	}
	deadline := time.Now().Add(timeout)
	for _, side := range Sides {
		for {
			var rec SideRecord
			resp := r.send(s, side, req, &rec)
			r.load.add(side, r.cov, req.Method, s.Subst(side, req.Path), resp.Status, rec.start)
			if done(resp) {
				break
			}
			if time.Now().After(deadline) {
				s.failf("%s: %s did not get there in %s", name, side, timeout)
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	jobs := [2][]string{}
	if calls, err := r.fakeCalls(s.jobs); err == nil {
		for _, c := range calls {
			s.jobs = max(s.jobs, c.Seq)
			if c.Seq <= r.fakeSeq && !background[c.Seq] {
				continue // a step's own call, already compared there
			}
			side, ok := map[string]Side{"kotlin": Kotlin, "go": Go}[c.Side]
			if !ok || c.Answer == "realm" || !slices.Contains(hosts, c.Host) {
				continue
			}
			// The step's own lines have this form too: a job's call that lands while the step's request is in flight
			// is listed with the step's calls, so the two lists compare whole.
			jobs[side] = append(jobs[side], fmt.Sprintf("%s https://%s%s -> %d %s", c.Method, c.Host, c.Path, c.Status, c.Answer))
		}
	}
	res := s.Step(name, req)
	rec := res.Step
	for _, side := range Sides {
		rec.Side[side].Outbound = append(rec.Side[side].Outbound, jobs[side]...)
	}
	rec.Diffs = slices.DeleteFunc(rec.Diffs, func(d Diff) bool { return d.Class == ClassOutbound })
	if out := compareOutbound(rec); out != nil {
		r.accept(rec.Scenario, rec.Name, rec.Op, out)
		rec.Diffs = append(rec.Diffs, *out)
	}
	return res
}
