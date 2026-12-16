package replay

import (
	"regexp"
	"strings"
	"sync"
)

// Known is an accepted difference: one that docs/go-rewrite/platform.md lists as intended. Every non-empty field
// must match; '*' in a field matches any run of characters. Reason names the platform.md row that justifies it.
type Known struct {
	ID       string
	Class    string // a Class* constant
	Op       string // the operation, "GET /api/users/{isu}", or a pattern of it; "" any (database and schema too)
	Scenario string
	Step     string // a pattern of the step's name
	Where    string // the JSON path, header, table
	Kotlin   string // a pattern of Kotlin's value
	Go       string // a pattern of Go's value
	Note     string // a pattern of the difference's note
	Reason   string
}

var (
	knownMu sync.Mutex
	known   []Known
)

// Accept adds known differences; call it from init() of the file next to the scenarios that hit them.
func Accept(k ...Known) {
	knownMu.Lock()
	defer knownMu.Unlock()
	known = append(known, k...)
}

// KnownDifferences is every accepted difference.
func KnownDifferences() []Known {
	knownMu.Lock()
	defer knownMu.Unlock()
	return append([]Known(nil), known...)
}

func (k Known) matches(scenario, step, op string, d *Diff) bool {
	return (k.Class == "" || k.Class == d.Class) && glob(k.Op, op) && glob(k.Scenario, scenario) && glob(k.Step, step) &&
		glob(k.Where, d.Where) && glob(k.Kotlin, d.Kotlin) && glob(k.Go, d.Go) && glob(k.Note, d.Note)
}

func (r *Runner) accept(scenario, step, op string, d *Diff) {
	for _, k := range r.known {
		if k.matches(scenario, step, op, d) {
			d.Accepted = k.ID + ": " + k.Reason
			return
		}
	}
}

var globCache sync.Map

// glob matches s against a pattern where '*' is any run of characters; an empty pattern matches anything.
func glob(pattern, s string) bool {
	if pattern == "" {
		return true
	}
	re, ok := globCache.Load(pattern)
	if !ok {
		parts := strings.Split(pattern, "*")
		for i, p := range parts {
			parts[i] = regexp.QuoteMeta(p)
		}
		re = regexp.MustCompile("(?s)^" + strings.Join(parts, ".*") + "$")
		globCache.Store(pattern, re)
	}
	return re.(*regexp.Regexp).MatchString(s)
}
