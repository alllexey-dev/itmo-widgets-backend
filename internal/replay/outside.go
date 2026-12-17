package replay

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/jsontree"
)

// OutsideMark is the sequence number of the fake's latest call: CompareOutside after it sees only later calls.
func (s *S) OutsideMark() int64 {
	calls, err := s.r.fakeCalls(0)
	if err != nil {
		s.failf("the fake's calls: %v", err)
		return 0
	}
	var m int64
	for _, c := range calls {
		m = max(m, c.Seq)
	}
	return m
}

// Outside selects and shows calls to the outside world for CompareOutside.
type Outside struct {
	Match func(fake.Call) bool // the calls to compare
	View  func(fake.Call) any  // what of a call is compared (marshaled to JSON)
	// Key, when not nil, orders the calls of each side, for calls whose order has no meaning (one push to several
	// devices); else they stay in the order the fake got them.
	Key  func(fake.Call) string
	Want int           // wait until each side made at least this many matching calls
	Wait time.Duration // but no longer than this
}

// CompareOutside compares what the two backends sent to the outside world since mark, including calls of
// background work (a push sent after the commit): it waits until each side made o.Want matching calls (or o.Wait
// passed), then records a step named name whose answer per side is the JSON array of o.View of its calls, compared
// like any answer (UUID labels, date-times, opaque values). Use it for outside effects that carry content, such as
// the FCM messages of a push; the request steps compare only the method and URL of a call.
func (s *S) CompareOutside(name string, mark int64, o Outside) [2][]fake.Call {
	match, view, want, wait := o.Match, o.View, o.Want, o.Wait
	var got [2][]fake.Call
	deadline := time.Now().Add(wait)
	for {
		calls, err := s.r.fakeCalls(mark)
		if err != nil {
			s.failf("the fake's calls: %v", err)
			return got
		}
		got = [2][]fake.Call{}
		for _, c := range calls {
			side, ok := map[string]Side{"kotlin": Kotlin, "go": Go}[c.Side]
			if ok && match(c) {
				got[side] = append(got[side], c)
			}
		}
		if len(got[Kotlin]) >= want && len(got[Go]) >= want || time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if o.Key != nil {
		for _, side := range Sides {
			sortCalls(got[side], o.Key)
		}
	}
	s.steps++
	rec := &StepRecord{Scenario: s.name, N: s.steps, Name: name, Method: "OUTSIDE", Auth: "-", Want: want}
	res := &Result{s: s, Step: rec}
	for _, side := range Sides {
		views := make([]any, 0, len(got[side]))
		for _, c := range got[side] {
			views = append(views, view(c))
		}
		b, err := json.Marshal(views)
		if err != nil {
			panic(err)
		}
		n, err := jsontree.Parse(b)
		if err != nil {
			panic(err)
		}
		s.r.norm.Learn(side, n)
		if len(got[side]) > 0 {
			rec.Path[side] = "https://" + got[side][0].Host + got[side][0].Path
		}
		rec.Side[side] = SideRecord{Status: 200, Body: string(b)}
		res.Resp[side] = &Resp{Status: 200, Body: b, JSON: n}
	}
	// The calls seen so far are taken here (as background calls of no request), so that one that came while the
	// comparison waited is not held against the step after it.
	s.r.outbound(rec)
	rec.Diffs = s.r.compare(res)
	if want > 0 && len(got[Kotlin]) < want && len(got[Go]) < want {
		rec.Diffs = append(rec.Diffs, Diff{Class: ClassScenario, Where: "calls",
			Kotlin: fmt.Sprint(len(got[Kotlin])), Go: fmt.Sprint(len(got[Go])),
			Note: fmt.Sprintf("the scenario expects %d calls within %s", want, wait)})
	}
	for i := range rec.Diffs {
		s.r.accept(rec.Scenario, rec.Name, rec.Op, &rec.Diffs[i])
	}
	s.r.report.Steps = append(s.r.report.Steps, rec)
	return got
}

func sortCalls(calls []fake.Call, key func(fake.Call) string) {
	slices.SortStableFunc(calls, func(a, b fake.Call) int {
		ka, kb := key(a), key(b)
		switch {
		case ka < kb:
			return -1
		case ka > kb:
			return 1
		}
		return 0
	})
}

// ExecBoth runs one SQL statement on the database of each side, with each side's variables substituted ({{name}} in
// the query; args are the same on both sides), and returns the rows each side changed. It is for the state a scenario
// cannot reach through the API in reasonable time, such as moving a connection's last use 31 days back: both
// databases change the same way, so the comparison still holds. A side that fails is a scenario failure.
func (s *S) ExecBoth(query string, args ...any) [2]int64 {
	var n [2]int64
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, side := range Sides {
		conn, err := pgx.Connect(ctx, s.r.opt.Stand.DSN(Databases[side]))
		if err != nil {
			s.failf("exec on %s: %v", side, err)
			continue
		}
		tag, err := conn.Exec(ctx, s.Subst(side, query), args...)
		_ = conn.Close(ctx)
		if err != nil {
			s.failf("exec on %s: %v", side, err)
			continue
		}
		n[side] = tag.RowsAffected()
	}
	return n
}

// Overlapping sends two requests that overlap in time, on each side in turn: the first, then after delay the second
// while the first is still in flight (a long poll and the poll that supersedes it). Both are recorded and compared
// as steps, the first one first. The sides never overlap each other: Kotlin's pair ends before Go's starts.
func (s *S) Overlapping(firstName string, first Req, delay time.Duration, secondName string, second Req) (*Result, *Result) {
	r := s.r
	var recs [2]*StepRecord
	var ress [2]*Result
	reqs := [2]Req{first, second}
	for i, name := range []string{firstName, secondName} {
		s.steps++
		recs[i] = &StepRecord{Scenario: s.name, N: s.steps, Name: name, Method: reqs[i].Method,
			Auth: s.Subst(Kotlin, reqs[i].Auth.Label), Want: reqs[i].Want}
		ress[i] = &Result{s: s, Step: recs[i]}
	}
	for _, side := range Sides {
		for i := range reqs {
			recs[i].Path[side] = s.Subst(side, reqs[i].Path)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			ress[0].Resp[side] = r.send(s, side, reqs[0], &recs[0].Side[side])
		}()
		time.Sleep(delay)
		ress[1].Resp[side] = r.send(s, side, reqs[1], &recs[1].Side[side])
		<-done
		r.learn(side, ress[0].Resp[side])
		r.learn(side, ress[1].Resp[side])
	}
	return s.record(recs[0], ress[0], reqs[0]), s.record(recs[1], ress[1], reqs[1])
}

// Ms is how long a side took to answer a step, in milliseconds.
func (r *Result) Ms(side Side) float64 { return r.Step.Side[side].Ms }
