package replay

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// BenchRoute is one route of the bench. Body is sent as JSON when not empty.
type BenchRoute struct {
	Method, Path, Body string
}

func (b BenchRoute) String() string { return b.Method + " " + b.Path }

// BenchRoutes are the read routes of docs/go-rewrite/probe.sh and the top routes of docs/go-rewrite/baseline.md
// that need no outside answer.
func BenchRoutes() []BenchRoute {
	day := time.Now().In(moscow).Format(time.DateOnly)
	lesson := fmt.Sprintf(`{"pairId":900001,"date":"%s","start":"08:20","end":"09:50","type":"Лекция","typeId":1,`+
		`"note":null,"subjectName":"Тестовый предмет","subjectId":900001,"groupName":"R3999","flowId":900001,`+
		`"flowTypeId":2,"teacherIsu":null,"teacherFio":null,"room":"1000","building":"Кронверкский пр., д.49, лит.А",`+
		`"buildingId":13,"mainBuildingId":13,"format":"Очно","formatId":1}`, day)
	routes := []BenchRoute{}
	for _, p := range []string{
		"/api/app/version-info",
		"/api/sport/free-sign/entry/my",
		"/api/sport/auto-sign/entry/my",
		"/api/users/me/data",
		"/api/friends",
		"/api/friends/requests/incoming",
		"/api/friends/requests/outgoing",
		"/api/users/me/devices",
		"/api/users/me/moderation-notices",
		"/api/sport/friends/sport-bookings",
		"/api/sport/auto-sign/limits",
		"/api/sport/sections/my",
		"/api/sport/sections/slots?lessonIds=1",
		"/api/sport/free-sign/queue/current",
		"/api/teachers/summary-levels?isu=100001",
		"/api/subjects/900001/links",
	} {
		routes = append(routes, BenchRoute{Method: "GET", Path: p})
	}
	return append(routes,
		BenchRoute{Method: "POST", Path: "/api/sport/auto-sign/queue/current"},
		BenchRoute{Method: "POST", Path: "/api/schedule/lessons/sync",
			Body: fmt.Sprintf(`{"lessons":[%s],"from":"%s","to":"%s"}`, lesson, day, day)},
		BenchRoute{Method: "PUT", Path: "/api/users/me/id-token", Body: "{{idToken}}"},
	)
}

// BenchOptions of a bench run.
type BenchOptions struct {
	Rounds      int // measured rounds of every route, sequentially and again with concurrency
	Warmup      int
	Concurrency int
}

type samples map[string][]float64

// Bench enrolls a bench user on both sides, warms up, then times every route on one side at a time: Rounds
// sequential calls, then Rounds calls by Concurrency workers. It returns a Markdown table.
func (r *Runner) Bench(ctx context.Context, opt BenchOptions) (string, error) {
	s := &S{r: r, name: "bench/setup"}
	for _, side := range Sides {
		s.vars[side] = map[string]string{}
	}
	r.report.Scenarios = append(r.report.Scenarios, ScenarioRecord{Name: s.name})
	user := s.User(390001)
	user.Enroll()
	if fails := r.report.Scenarios[len(r.report.Scenarios)-1].Failures; len(fails) > 0 {
		return "", fmt.Errorf("bench setup: %s", strings.Join(fails, "; "))
	}
	routes := BenchRoutes()
	token := user.AccessToken()
	idToken := `{"idToken":"` + user.IDToken(nil) + `"}`
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 64}}
	call := func(side Side, rt BenchRoute) (float64, int) {
		body := strings.ReplaceAll(rt.Body, "{{idToken}}", idToken)
		req, _ := http.NewRequestWithContext(ctx, rt.Method, r.base[side]+rt.Path, bytes.NewReader([]byte(body)))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		start := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			return ms(time.Since(start)), 0
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return ms(time.Since(start)), resp.StatusCode
	}
	var seq, conc [2]samples
	statuses := [2]map[string]map[int]int{{}, {}}
	for _, side := range Sides {
		seq[side], conc[side] = samples{}, samples{}
		for i := 0; i < opt.Warmup; i++ {
			for _, rt := range routes {
				call(side, rt)
			}
		}
		for i := 0; i < opt.Rounds; i++ {
			for _, rt := range routes {
				d, st := call(side, rt)
				seq[side][rt.String()] = append(seq[side][rt.String()], d)
				if statuses[side][rt.String()] == nil {
					statuses[side][rt.String()] = map[int]int{}
				}
				statuses[side][rt.String()][st]++
			}
		}
		var mu sync.Mutex
		var wg sync.WaitGroup
		per := max(1, opt.Rounds/max(1, opt.Concurrency))
		for w := 0; w < opt.Concurrency; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				for i := 0; i < per; i++ {
					for j := range routes {
						rt := routes[(j+w)%len(routes)]
						d, _ := call(side, rt)
						mu.Lock()
						conc[side][rt.String()] = append(conc[side][rt.String()], d)
						mu.Unlock()
					}
				}
			}(w)
		}
		wg.Wait()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Bench: %d warm-up rounds, %d sequential rounds, then %d workers x %d rounds; one side at a time; ms.\n\n",
		opt.Warmup, opt.Rounds, opt.Concurrency, max(1, opt.Rounds/max(1, opt.Concurrency)))
	fmt.Fprintf(&b, "| Route | Status K/G | K p50 | K p95 | K p99 | G p50 | G p95 | G p99 | K p50 c | K p95 c | K p99 c | G p50 c | G p95 c | G p99 c |\n")
	fmt.Fprintf(&b, "|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, rt := range routes {
		n := rt.String()
		fmt.Fprintf(&b, "| `%s` | %s/%s |", n, statusSet(statuses[Kotlin][n]), statusSet(statuses[Go][n]))
		for _, set := range [][2]samples{seq, conc} {
			for _, side := range Sides {
				v := set[side][n]
				fmt.Fprintf(&b, " %.1f | %.1f | %.1f |", pct(v, 50), pct(v, 95), pct(v, 99))
			}
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

func statusSet(m map[int]int) string {
	var keys []int
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprint(k))
	}
	return strings.Join(parts, ",")
}

// pct is the p-th percentile by the nearest-rank method.
func pct(v []float64, p float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	k := int(math.Ceil(p/100*float64(len(s)))) - 1
	return s[max(0, min(k, len(s)-1))]
}
