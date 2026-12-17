package replay

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/jsontree"
)

// Side is one of the two backends.
type Side int

const (
	Kotlin Side = iota
	Go
)

// Sides are both, in the order every step sends to them.
var Sides = []Side{Kotlin, Go}

func (s Side) String() string {
	if s == Kotlin {
		return "kotlin"
	}
	return "go"
}

var (
	uuidRe     = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	uuidFullRe = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	// A date-time as the backends write it: ISO-8601 with an optional fraction and zone.
	timeRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d{1,9})?)?(Z|[+-]\d{2}:\d{2})?$`)
)

// OpaqueRule makes a value that is random by design (a token, a secret, a code), or a number that measures the
// speed of the side (a latency read from the HTTP counters), compare equal to the other side's value of the same
// rule. Path matches the dotted JSON path, '*' standing for one element; Pattern the value. A rule
// with both needs both. A value is opaque only when the values of both sides match the rule, so a token on one side
// and null or a number on the other is still a difference.
type OpaqueRule struct {
	Name    string
	Path    string
	Pattern *regexp.Regexp
}

var (
	opaqueMu sync.Mutex
	opaque   = []OpaqueRule{
		{Name: "connection token", Pattern: regexp.MustCompile(`^iwc_[A-Za-z0-9_-]{43}$`)},
		{Name: "JWT", Pattern: regexp.MustCompile(`^eyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*$`)},
		{Name: "pairing claim secret", Path: "data.claimSecret"},
		{Name: "pairing code", Path: "data.code", Pattern: regexp.MustCompile(`^[A-Z0-9]{4,16}$`)},
	}
)

// AddOpaque adds rules for random values (call it from init() of a scenario file).
func AddOpaque(rules ...OpaqueRule) {
	opaqueMu.Lock()
	defer opaqueMu.Unlock()
	opaque = append(opaque, rules...)
}

func opaqueRule(path, k, g string) (string, bool) {
	opaqueMu.Lock()
	defer opaqueMu.Unlock()
	for _, r := range opaque {
		if r.Path != "" && !pathMatch(r.Path, path) {
			continue
		}
		if r.Pattern != nil && (!r.Pattern.MatchString(k) || !r.Pattern.MatchString(g)) {
			continue
		}
		return r.Name, true
	}
	return "", false
}

// pathMatch matches a dotted path against a pattern where '*' is one element and '**' any number of them.
func pathMatch(pattern, path string) bool {
	return matchParts(strings.Split(pattern, "."), strings.Split(path, "."))
}

func matchParts(pat, p []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(p); i++ {
				if matchParts(pat[1:], p[i:]) {
					return true
				}
			}
			return false
		}
		if len(p) == 0 || pat[0] != "*" && pat[0] != p[0] {
			return false
		}
		pat, p = pat[1:], p[1:]
	}
	return len(p) == 0
}

// Norm holds what normalizing needs across a run: the UUIDs of each side by order of first appearance, and the
// labels of anchored UUIDs (a user's id is "user <isu>" on both sides).
type Norm struct {
	// Fresh: a date-time at or after it was made during the stand's life and compares by Tolerance.
	Fresh     time.Time
	Tolerance time.Duration

	mu      sync.Mutex
	ids     [2]map[string]int
	anchors [2]map[string]string
	// The fraction styles each side has shown per operation and JSON path, and the keys already reported.
	styles        map[string]*[2]int
	styleReported map[string]bool
}

// NewNorm is a normalizer for timestamps after fresh.
func NewNorm(fresh time.Time, tolerance time.Duration) *Norm {
	n := &Norm{Fresh: fresh, Tolerance: tolerance}
	for _, s := range Sides {
		n.ids[s] = map[string]int{}
		n.anchors[s] = map[string]string{}
	}
	return n
}

// Learn gives every UUID in node that side has not seen an ordinal, in document order.
func (n *Norm) Learn(side Side, node *jsontree.Node) {
	if node == nil {
		return
	}
	node.Walk(func(_ string, x *jsontree.Node) {
		if x.Kind == jsontree.String {
			n.LearnText(side, x.Text)
		}
	})
}

// LearnText gives every UUID in s that side has not seen an ordinal.
func (n *Norm) LearnText(side Side, s string) {
	for _, u := range uuidRe.FindAllString(s, -1) {
		n.label(side, u, true)
	}
}

// Anchor labels a UUID of one side with a name both sides share (for example "user 100001").
func (n *Norm) Anchor(side Side, id, label string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.anchors[side][strings.ToLower(id)] = label
}

// Label is the side-independent name of a UUID: its anchor, else its ordinal, else "uuid?" for one never seen.
func (n *Norm) Label(side Side, id string) string { return n.label(side, id, false) }

func (n *Norm) label(side Side, id string, learn bool) string {
	id = strings.ToLower(id)
	n.mu.Lock()
	defer n.mu.Unlock()
	if a, ok := n.anchors[side][id]; ok {
		return "<" + a + ">"
	}
	o, ok := n.ids[side][id]
	if !ok {
		if !learn {
			return "<uuid?>"
		}
		o = len(n.ids[side]) + 1
		n.ids[side][id] = o
	}
	return "<uuid#" + strconv.Itoa(o) + ">"
}

// Text replaces every UUID inside s by its label.
func (n *Norm) Text(side Side, s string) string {
	return uuidRe.ReplaceAllStringFunc(s, func(u string) string { return n.Label(side, u) })
}

// timeShape is the layout of a date-time with every digit replaced by 'd', so that "...12.5Z" and "...12.500Z" stay
// different; ok is false when s is not a date-time.
func timeShape(s string) (time.Time, string, bool) {
	if !timeRe.MatchString(s) {
		return time.Time{}, "", false
	}
	var t time.Time
	var err error
	switch {
	case strings.HasSuffix(s, "Z") || len(s) > 6 && (s[len(s)-6] == '+' || s[len(s)-6] == '-'):
		t, err = time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t, err = time.Parse("2006-01-02T15:04Z07:00", s)
		}
	default:
		// A local date-time (Moscow on the wire).
		t, err = time.ParseInLocation("2006-01-02T15:04:05.999999999", s, moscow)
		if err != nil {
			t, err = time.ParseInLocation("2006-01-02T15:04", s, moscow)
		}
	}
	if err != nil {
		return time.Time{}, "", false
	}
	shape := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return 'd'
		}
		return r
	}, s)
	return t, shape, true
}

// fraction is the number of fraction digits of a time shape.
func fraction(shape string) int {
	_, after, ok := strings.Cut(shape, ".")
	if !ok {
		return 0
	}
	return len(after) - len(strings.TrimLeft(after, "d"))
}

var moscow = func() *time.Location {
	l, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		return time.FixedZone("MSK", 3*3600)
	}
	return l
}()

// Fraction styles of a date-time text. Kotlin writes an Instant with the fraction in groups of three digits
// (ISO_INSTANT: .120Z) and an OffsetDateTime without trailing zeros (ISO_OFFSET_DATE_TIME: .12Z); the Go wire types
// jsonx.Instant and jsonx.OffsetDateTime do the same. One value often fits both (.123Z, no fraction); a fraction of
// three, six or nine digits ending in 0 can only be grouped, one of any other length only trimmed.
const (
	styleGrouped = 1 << iota
	styleTrimmed
)

func fractionStyle(shape string, s string) int {
	f := fraction(shape)
	if f == 0 {
		return 0
	}
	i := strings.IndexByte(s, '.')
	if f%3 != 0 {
		return styleTrimmed
	}
	if s[i+f] == '0' {
		return styleGrouped
	}
	return 0
}

// zonePart is the zone of a time shape: "Z", "+dd:dd", or "" for a local date-time.
func zonePart(s string) string {
	if strings.HasSuffix(s, "Z") {
		return "Z"
	}
	if len(s) > 6 && (s[len(s)-6] == '+' || s[len(s)-6] == '-') {
		return s[len(s)-6:]
	}
	return ""
}

// withoutFraction is a time shape without its fraction.
func withoutFraction(shape string) string {
	return strings.Replace(shape, "."+strings.Repeat("d", fraction(shape)), "", 1)
}

// NotePrecisionNearNow starts the note of two near-now date-times whose fraction lengths differ and nothing else: Go's
// has at most 6 digits, and neither value shows a grouping the other side's cannot write (a fraction of 3, 6 or 9
// digits ending in 0 is grouped, one of another length trimmed). Kotlin's clock gives nanoseconds, Go's
// clock.System microseconds, and a value's own trailing zeros shorten either side (docs/go-rewrite/platform.md,
// "Date-time precision"). It is the only date-time note a Known may accept.
const NotePrecisionNearNow = "date-time precision differs near now"

const noteGroupingSameInstant = "date-time fraction grouping differs for the same instant"

// observeStyle records the fraction style of one side's value at key (an operation and a JSON path) and says whether
// the two sides have now shown opposite styles there: Kotlin grouped and Go trimmed, or the other way round. That is a
// wrong Go wire type (Instant against OffsetDateTime) even when no single value shows it.
func (n *Norm) observeStyle(key string, side Side, style int) (conflict bool, styles [2]int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.styles == nil {
		n.styles = map[string]*[2]int{}
		n.styleReported = map[string]bool{}
	}
	st := n.styles[key]
	if st == nil {
		st = &[2]int{}
		n.styles[key] = st
	}
	st[side] |= style
	opposite := st[Kotlin]&styleGrouped != 0 && st[Go]&styleTrimmed != 0 ||
		st[Kotlin]&styleTrimmed != 0 && st[Go]&styleGrouped != 0
	if opposite && !n.styleReported[key] {
		n.styleReported[key] = true
		return true, *st
	}
	return false, *st
}

func styleName(s int) string {
	switch s {
	case styleGrouped:
		return "groups of three"
	case styleTrimmed:
		return "trailing zeros dropped"
	case styleGrouped | styleTrimmed:
		return "both"
	}
	return "undecided"
}

// sameTime says whether two date-time strings are the same moment for the comparison: equal text, or both made
// during the stand's life, of the same shape and within the tolerance. Hard differences, whatever the tolerance: a
// different offset or zone, a different grouping of the fraction of the same instant (.120Z against .12Z), a
// different layout. A different fraction length of two near-now values is NotePrecisionNearNow.
func (n *Norm) sameTime(k, g string) (equal bool, isTime bool, note string) {
	tk, sk, ok1 := timeShape(k)
	tg, sg, ok2 := timeShape(g)
	if !ok1 || !ok2 {
		return false, false, ""
	}
	if k == g {
		return true, true, ""
	}
	if zk, zg := zonePart(k), zonePart(g); zk != zg {
		if zk != "" && zg != "" {
			return false, true, "date-time offset differs: " + zk + " vs " + zg
		}
		return false, true, "date-time format differs: " + sk + " vs " + sg
	}
	if withoutFraction(sk) != withoutFraction(sg) {
		return false, true, "date-time format differs: " + sk + " vs " + sg
	}
	if tk.Equal(tg) {
		// Same instant, same zone, different text: only the fraction can differ.
		return false, true, noteGroupingSameInstant
	}
	// Equal at microseconds, Kotlin's longer: the clock precision row, fresh or not.
	if fk, fg := fraction(sk), fraction(sg); fk > fg && tk.Truncate(time.Microsecond).Equal(tg) && fractionStyle(sk, k)|fractionStyle(sg, g) != styleGrouped|styleTrimmed {
		return false, true, fmt.Sprintf("%s: %d vs %d fraction digits", NotePrecisionNearNow, fk, fg)
	}
	if tk.Before(n.Fresh) || tg.Before(n.Fresh) {
		return false, true, ""
	}
	d := tk.Sub(tg)
	if d < 0 {
		d = -d
	}
	if d > n.Tolerance {
		return false, true, "date-times " + d.Round(time.Millisecond).String() + " apart"
	}
	if fk, fg := fraction(sk), fraction(sg); fk != fg {
		stk, stg := fractionStyle(sk, k), fractionStyle(sg, g)
		if stk|stg == styleGrouped|styleTrimmed && stk != stg {
			return false, true, fmt.Sprintf("date-time fraction grouping differs: %d vs %d fraction digits", fk, fg)
		}
		if fg <= 6 {
			return false, true, fmt.Sprintf("%s: %d vs %d fraction digits", NotePrecisionNearNow, fk, fg)
		}
		return false, true, fmt.Sprintf("date-time precision differs: %d vs %d fraction digits", fk, fg)
	}
	return true, true, ""
}
