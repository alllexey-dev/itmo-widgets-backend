package scenarios

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/jsontree"
)

// The crawl signs in as every user the snapshot brought and reads: every GET operation, the ones with path
// parameters filled from what the earlier answers of the same user held. It sends no write, so it can run on a
// copy of a real database; on the empty snapshot there are no users and it does nothing. Step names carry an
// ordinal, not the ISU number, so a report summary can be shared without naming the user.
func init() {
	replay.Register(replay.Scenario{Name: "crawl/existing-users", Run: crawl})
}

// crawlWeek is the range of the schedule reads; any fixed week works, both sides get the same one.
const (
	crawlFrom = "2026-12-14"
	crawlTo   = "2026-12-20"
)

// crawlPerParam caps the values tried for one path parameter, so a long list does not multiply the steps.
const crawlPerParam = 2

func crawl(s *replay.S) {
	var gets []replay.OperationInfo
	for _, op := range s.Operations() {
		if op.Method == "GET" {
			gets = append(gets, op)
		}
	}
	// Literal routes first, then the parameterized ones over two passes: a value may come from an answer of the
	// first pass (a lesson gives a subject, its links give a link id).
	slices.SortStableFunc(gets, func(a, b replay.OperationInfo) int { return len(a.PathParams) - len(b.PathParams) })
	for i, isu := range s.SnapshotUsers() {
		c := &crawler{s: s, n: i + 1, isu: isu, seen: map[string]bool{}, found: map[string][]string{}, byLast: map[string]map[string][]string{}}
		c.auth = replay.Bearer(s.Existing(isu).AccessToken(), fmt.Sprintf("user #%d", c.n))
		for pass := 0; pass < 2; pass++ {
			for _, op := range gets {
				c.visit(op)
			}
		}
	}
}

type crawler struct {
	s    *replay.S
	n    int
	isu  int
	auth replay.Auth
	seen map[string]bool // paths already read
	// found are the scalar values by object key over every answer; byLast the same by the last literal segment of
	// the route that answered, for {id} parameters.
	found  map[string][]string
	byLast map[string]map[string][]string
}

func (c *crawler) visit(op replay.OperationInfo) {
	values := map[string][]string{}
	for name := range op.PathParams {
		v := c.param(op.Template, name)
		if len(v) == 0 {
			return
		}
		values[name] = v
	}
	query, ok := c.query(op.Template)
	if !ok {
		return
	}
	for _, path := range expand(op.Template, values) {
		if query != "" {
			path += "?" + query
		}
		if c.seen[path] {
			continue
		}
		c.seen[path] = true
		res := c.s.Step(fmt.Sprintf("user #%d GET %s", c.n, op.Template), replay.Req{Method: "GET", Path: path, Auth: c.auth})
		if k := res.K(); k != nil && k.JSON != nil && k.Status/100 == 2 {
			c.learn(lastLiteral(op.Template), k.JSON)
		}
	}
}

// param is the values to try for a path parameter of the template.
func (c *crawler) param(template, name string) []string {
	var out []string
	if name == "isu" {
		out = append(out, fmt.Sprint(c.isu))
	}
	if name == "id" {
		seg := segmentBefore(template, "{id}")
		out = append(out, c.byLast[seg]["id"]...)
	} else {
		out = append(out, c.found[name]...)
	}
	out = uniq(out)
	if len(out) > crawlPerParam {
		out = out[:crawlPerParam]
	}
	return out
}

// query fills the required query parameters of the routes that have them; false skips the route.
func (c *crawler) query(template string) (string, bool) {
	q := url.Values{}
	switch template {
	case "/api/moderation/restrictions", "/api/teachers/summary-levels":
		q.Set("isu", fmt.Sprint(c.isu))
	case "/api/schedule/lessons/user/{isu}":
		q.Set("from", crawlFrom)
		q.Set("to", crawlTo)
	case "/api/schedule/lessons/{pairId}/friends":
		q.Set("date", crawlFrom)
	case "/api/sport/sections/slots":
		v := c.found["lessonId"]
		if len(v) == 0 {
			return "", false
		}
		q.Set("lessonIds", v[0])
	case "/api/subjects/{subjectId}/links":
		v := c.found["period"]
		if len(v) == 0 {
			return "", false
		}
		q.Set("period", v[0])
	case "/api/client/events":
		// A bearer is not a connection: both refuse it, and wait=0 keeps a mistaken long poll short.
		q.Set("wait", "0")
	}
	return q.Encode(), true
}

func (c *crawler) learn(last string, n *jsontree.Node) {
	if c.byLast[last] == nil {
		c.byLast[last] = map[string][]string{}
	}
	var walk func(*jsontree.Node)
	walk = func(n *jsontree.Node) {
		switch n.Kind {
		case jsontree.Array:
			for _, it := range n.Items {
				walk(it)
			}
		case jsontree.Object:
			for i, k := range n.Keys {
				v := n.Vals[i]
				if v.Kind == jsontree.String || v.Kind == jsontree.Number {
					if v.Text != "" && len(c.found[k]) < 20 {
						c.found[k] = uniq(append(c.found[k], v.Text))
					}
					if len(c.byLast[last][k]) < 20 {
						c.byLast[last][k] = uniq(append(c.byLast[last][k], v.Text))
					}
				}
				walk(v)
			}
		}
	}
	walk(n)
}

// expand is every path of the template over the values of its parameters.
func expand(template string, values map[string][]string) []string {
	paths := []string{template}
	for name, vs := range values {
		var next []string
		for _, p := range paths {
			for _, v := range vs {
				next = append(next, strings.ReplaceAll(p, "{"+name+"}", url.PathEscape(v)))
			}
		}
		paths = next
	}
	return paths
}

// segmentBefore is the literal segment right before the placeholder: "links" for /api/links/{id}/sheet-rule.
func segmentBefore(template, placeholder string) string {
	head, _, _ := strings.Cut(template, "/"+placeholder)
	return head[strings.LastIndex(head, "/")+1:]
}

// lastLiteral is the last segment of the template that is not a placeholder.
func lastLiteral(template string) string {
	parts := strings.Split(template, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if !strings.HasPrefix(parts[i], "{") {
			return parts[i]
		}
	}
	return ""
}

func uniq(v []string) []string {
	out := v[:0:0]
	for _, s := range v {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
