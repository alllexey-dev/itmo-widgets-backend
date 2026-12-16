package replay

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/jsontree"
)

// Scenario is a sequence of steps; each step goes to both backends and the answers are compared. Name is
// "<area>/<what>", for example "users/first-sign-in"; the area is the file the scenario lives in.
type Scenario struct {
	Name string
	Run  func(s *S)
}

var (
	registryMu sync.Mutex
	registry   []Scenario
)

// Register adds scenarios; call it from init() of a file of scenarios (internal/replay/scenarios/<area>.go).
func Register(sc ...Scenario) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry = append(registry, sc...)
}

// Scenarios are the registered scenarios sorted by name, those matching only when it is not nil.
func Scenarios(only *regexp.Regexp) []Scenario {
	registryMu.Lock()
	defer registryMu.Unlock()
	out := slices.Clone(registry)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if only != nil {
		out = slices.DeleteFunc(out, func(s Scenario) bool { return !only.MatchString(s.Name) })
	}
	return out
}

// Req is one request of a step. Path, header values, Body and the strings of JSON may hold {{name}}, which is
// replaced per side by the variable of that side (Result.Capture, S.Set).
type Req struct {
	Method string
	Path   string // with the query, if any
	Header map[string]string
	Auth   Auth
	// JSON is marshaled as the body; Body is a raw body. At most one of them.
	JSON any
	Body string
	// ContentType defaults to application/json when there is a body; NoContentType sends none.
	ContentType   string
	NoContentType bool
	// Chunked sends the body with Transfer-Encoding: chunked instead of a Content-Length.
	Chunked bool
	// Want, when not 0, is the status the scenario expects; both sides answering otherwise is a scenario failure
	// (the step did not test what it meant to).
	Want int
	// Op names the operation of docs/openapi.json for the coverage when the path alone cannot ("GET /api/x/{id}").
	Op string
}

// Auth is the credential of a request: header values, templated like the rest of the request.
type Auth struct {
	Authorization string // the whole Authorization header value
	Cookie        string // the whole Cookie header value
	Header        map[string]string
	Label         string // shown in the report
}

// WithHeader is the credential plus one more request header (X-Web-Request: 1 for a cookie write).
func (a Auth) WithHeader(name, value string) Auth {
	h := maps.Clone(a.Header)
	if h == nil {
		h = map[string]string{}
	}
	h[name] = value
	a.Header = h
	a.Label += " +" + name
	return a
}

// Anonymous is no credential.
var Anonymous = Auth{Label: "anonymous"}

// Bearer is the same bearer token on both sides (an ITMO.ID token the driver minted).
func Bearer(token, label string) Auth {
	return Auth{Authorization: "Bearer " + token, Label: label}
}

// BearerVar is a per-side bearer token held in a variable (a connection token of an agent or MCP).
func BearerVar(name string) Auth {
	return Auth{Authorization: "Bearer {{" + name + "}}", Label: "bearer {{" + name + "}}"}
}

// CookieVar is the web cookie iw_client with the per-side token held in a variable.
func CookieVar(name string) Auth {
	return Auth{Cookie: "iw_client={{" + name + "}}", Label: "cookie {{" + name + "}}"}
}

// RawAuthorization is any Authorization header value, sent as it is on both sides.
func RawAuthorization(value, label string) Auth { return Auth{Authorization: value, Label: label} }

// Result is the answer of both sides to one step.
type Result struct {
	s    *S
	Step *StepRecord
	Resp [2]*Resp
}

// Resp is one side's answer.
type Resp struct {
	Status int
	Header http.Header
	Body   []byte
	JSON   *jsontree.Node // nil when the body is not JSON
	Err    error
}

// K and G are the answers of Kotlin and Go.
func (r *Result) K() *Resp { return r.Resp[Kotlin] }
func (r *Result) G() *Resp { return r.Resp[Go] }

// Capture stores the value at the dotted JSON path of each side's body (a string, or a number's literal) as the
// variable name of that side. A side without the value is a scenario failure.
func (r *Result) Capture(name, path string) *Result {
	for _, side := range Sides {
		resp := r.Resp[side]
		var n *jsontree.Node
		if resp != nil && resp.JSON != nil {
			n = resp.JSON.At(path)
		}
		if n == nil || n.Kind == jsontree.Null || n.Kind == jsontree.Object || n.Kind == jsontree.Array {
			r.s.failf("capture %s: no value at %s on %s", name, path, side)
			continue
		}
		r.s.vars[side][name] = n.Text
	}
	return r
}

// CaptureCookie stores the value of cookie from each side's Set-Cookie as the variable name.
func (r *Result) CaptureCookie(name, cookie string) *Result {
	for _, side := range Sides {
		resp := r.Resp[side]
		found := false
		if resp != nil {
			for _, v := range resp.Header.Values("Set-Cookie") {
				c := parseCookie(v)
				if c.name == cookie && c.value != "" {
					r.s.vars[side][name] = c.value
					found = true
				}
			}
		}
		if !found {
			r.s.failf("capture %s: no cookie %s on %s", name, cookie, side)
		}
	}
	return r
}

// Str is the text at a dotted path of one side's JSON body, or "".
func (r *Result) Str(side Side, path string) string {
	if resp := r.Resp[side]; resp != nil && resp.JSON != nil {
		if n := resp.JSON.At(path); n != nil {
			return n.Text
		}
	}
	return ""
}

// S is the run of one scenario.
type S struct {
	r     *Runner
	name  string
	vars  [2]map[string]string
	steps int
	// jobs is the fake's call number after which an Await looks for background calls of jobs.
	jobs int64
}

// Set sets a variable of each side.
func (s *S) Set(name, kotlin, goValue string) {
	s.vars[Kotlin][name] = kotlin
	s.vars[Go][name] = goValue
}

// Operations are the operations of docs/openapi.json.
func (s *S) Operations() []OperationInfo { return s.r.cov.Infos() }

// Get is a variable of one side.
func (s *S) Get(side Side, name string) string { return s.vars[side][name] }

// Vars is a copy of one side's variables.
func (s *S) Vars(side Side) map[string]string { return maps.Clone(s.vars[side]) }

// Failf records a failure of the scenario itself (not a difference between the sides).
func (s *S) Failf(format string, a ...any) { s.failf(format, a...) }

func (s *S) failf(format string, a ...any) {
	s.r.scenarioFailure(s.name, fmt.Sprintf(format, a...))
}

var varRe = regexp.MustCompile(`\{\{([A-Za-z0-9_.-]+)\}\}`)

// Subst replaces {{name}} by the side's variable; an unknown name stays as it is and fails the scenario.
func (s *S) Subst(side Side, text string) string {
	return substitute(s.vars[side], text, func(name string) { s.failf("no variable %s on %s", name, side) })
}

func substitute(vars map[string]string, text string, missing func(string)) string {
	if !strings.Contains(text, "{{") {
		return text
	}
	return varRe.ReplaceAllStringFunc(text, func(m string) string {
		name := m[2 : len(m)-2]
		if v, ok := vars[name]; ok {
			return v
		}
		if missing != nil {
			missing(name)
		}
		return m
	})
}
