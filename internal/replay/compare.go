package replay

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/jsontree"
)

// Difference classes.
const (
	ClassStatus    = "status"    // the HTTP status
	ClassError     = "error"     // error.code or error.message of the envelope
	ClassBody      = "body"      // any other part of the body
	ClassHeader    = "header"    // a response header
	ClassKeyOrder  = "key-order" // the order of object keys or cookie attributes (soft: never fails a run)
	ClassOutbound  = "outbound"  // the calls a step made to the outside world
	ClassDB        = "db"        // rows of a table at the end of the run
	ClassSchema    = "schema"    // the schema or the Flyway history
	ClassScenario  = "scenario"  // the scenario's own expectation failed on both sides, or a capture failed
	ClassTransport = "transport" // the request failed on one side (connection refused, timeout)
)

// Soft classes are reported but never make the run fail.
var Soft = map[string]bool{ClassKeyOrder: true}

// Diff is one difference between the two sides.
type Diff struct {
	Class    string `json:"class"`
	Where    string `json:"where"` // JSON path, header name, table, or "" for the whole answer
	Kotlin   string `json:"kotlin"`
	Go       string `json:"go"`
	Note     string `json:"note,omitempty"`
	Accepted string `json:"accepted,omitempty"` // the known difference that covers it: "<id>: <reason>"
}

// comparer compares the JSON bodies of one step.
type comparer struct {
	norm  *Norm
	op    string
	diffs []Diff
}

// CompareJSON compares two bodies: types strict, null and absent different, arrays in order, numbers by their
// literal text. UUIDs compare by label, opaque values by rule, date-times of the stand's life by tolerance.
func CompareJSON(norm *Norm, k, g *jsontree.Node) []Diff { return CompareJSONOp(norm, "", k, g) }

// CompareJSONOp is CompareJSON for an answer of op: the fraction style of a date-time is remembered per operation
// and JSON path over the run, so a field Kotlin writes as an Instant and Go as an OffsetDateTime (or the other way
// round) is reported once both sides have shown a value that only one style can write.
func CompareJSONOp(norm *Norm, op string, k, g *jsontree.Node) []Diff {
	c := &comparer{norm: norm, op: op}
	c.value("", k, g)
	return c.diffs
}

var indexRe = regexp.MustCompile(`(^|\.)\d+(\.|$)`)

// styleKey is op and path with array indices as '*'.
func styleKey(op, path string) string {
	for {
		p := indexRe.ReplaceAllString(path, "$1*$2")
		if p == path {
			return op + " " + p
		}
		path = p
	}
}

// timeStyles records the fraction style of both values at path and reports a grouping that differs between the
// sides for that field.
// A value that already shows the grouping itself (the same instant) is the report; the field is then not reported
// again.
func (c *comparer) timeStyles(path, k, g string, shown bool) {
	_, sk, ok1 := timeShape(k)
	_, sg, ok2 := timeShape(g)
	if !ok1 || !ok2 {
		return
	}
	key := styleKey(c.op, path)
	c.norm.observeStyle(key, Kotlin, fractionStyle(sk, k))
	if conflict, st := c.norm.observeStyle(key, Go, fractionStyle(sg, g)); conflict && !shown {
		c.add(ClassBody, path, k+" ("+styleName(st[Kotlin])+")", g+" ("+styleName(st[Go])+")",
			"date-time fraction grouping differs for this field (Instant against OffsetDateTime)")
	}
}

func (c *comparer) add(class, where, k, g, note string) {
	if class == ClassBody && (where == "error.code" || where == "error.message") {
		class = ClassError
	}
	c.diffs = append(c.diffs, Diff{Class: class, Where: where, Kotlin: k, Go: g, Note: note})
}

func show(n *jsontree.Node) string {
	if n == nil {
		return "<absent>"
	}
	s := n.String()
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

func (c *comparer) value(path string, k, g *jsontree.Node) {
	if k == nil || g == nil {
		if k != g {
			c.add(ClassBody, path, show(k), show(g), "absent on one side")
		}
		return
	}
	if k.Kind != g.Kind {
		c.add(ClassBody, path, show(k), show(g), fmt.Sprintf("type %s vs %s", k.Kind, g.Kind))
		return
	}
	switch k.Kind {
	case jsontree.Object:
		c.object(path, k, g)
	case jsontree.Array:
		if len(k.Items) != len(g.Items) {
			c.add(ClassBody, path, fmt.Sprintf("%d items", len(k.Items)), fmt.Sprintf("%d items", len(g.Items)), "array length")
		}
		for i := 0; i < min(len(k.Items), len(g.Items)); i++ {
			c.value(jsontree.Join(path, fmt.Sprint(i)), k.Items[i], g.Items[i])
		}
	case jsontree.String:
		c.str(path, k.Text, g.Text)
	default:
		if k.Text != g.Text {
			if _, ok := opaqueRule(path, k.Text, g.Text); ok && k.Kind == jsontree.Number {
				return
			}
			c.add(ClassBody, path, k.Text, g.Text, "")
		}
	}
}

func (c *comparer) object(path string, k, g *jsontree.Node) {
	if d := dupKeys(k); d != "" {
		c.add(ClassBody, path, "duplicate key "+d, "", "")
	}
	if d := dupKeys(g); d != "" {
		c.add(ClassBody, path, "", "duplicate key "+d, "")
	}
	var common []string
	for i, key := range k.Keys {
		if g.Has(key) {
			common = append(common, key)
		} else {
			c.add(ClassBody, jsontree.Join(path, key), show(k.Vals[i]), "<absent>", "key only on kotlin")
		}
	}
	for i, key := range g.Keys {
		if !k.Has(key) {
			c.add(ClassBody, jsontree.Join(path, key), "<absent>", show(g.Vals[i]), "key only on go")
		}
	}
	var gOrder []string
	for _, key := range g.Keys {
		if k.Has(key) {
			gOrder = append(gOrder, key)
		}
	}
	if !slices.Equal(common, gOrder) {
		c.add(ClassKeyOrder, path, strings.Join(common, ","), strings.Join(gOrder, ","), "")
	}
	for _, key := range common {
		c.value(jsontree.Join(path, key), k.Get(key), g.Get(key))
	}
}

func dupKeys(n *jsontree.Node) string {
	seen := map[string]bool{}
	for _, k := range n.Keys {
		if seen[k] {
			return k
		}
		seen[k] = true
	}
	return ""
}

func (c *comparer) str(path, k, g string) {
	if _, ok := opaqueRule(path, k, g); ok {
		return
	}
	if uuidFullRe.MatchString(k) && uuidFullRe.MatchString(g) {
		lk, lg := c.norm.Label(Kotlin, k), c.norm.Label(Go, g)
		if lk != lg {
			c.add(ClassBody, path, k+" "+lk, g+" "+lg, "different ids")
		}
		return
	}
	if equal, isTime, note := c.norm.sameTime(k, g); isTime {
		c.timeStyles(path, k, g, strings.Contains(note, "grouping"))
		if !equal {
			c.add(ClassBody, path, k, g, note)
		}
		return
	}
	if k == g {
		return
	}
	nk, ng := c.norm.Text(Kotlin, k), c.norm.Text(Go, g)
	if nk != ng {
		c.add(ClassBody, path, nk, ng, "")
	}
}

// IgnoredHeaders are never compared: per connection or per process, or set only by Go on purpose (X-Node,
// docs/go-rewrite/platform.md "Node header").
var IgnoredHeaders = map[string]bool{
	"Date": true, "X-Node": true, "Content-Length": true, "Transfer-Encoding": true, "Connection": true,
	"Keep-Alive": true,
}

// CompareHeaders compares every response header but the ignored ones. Set-Cookie is compared by cookie: name,
// value (opaque tokens by rule), attributes; Expires by tolerance.
func CompareHeaders(norm *Norm, k, g http.Header) []Diff {
	var diffs []Diff
	names := map[string]bool{}
	for n := range k {
		names[http.CanonicalHeaderKey(n)] = true
	}
	for n := range g {
		names[http.CanonicalHeaderKey(n)] = true
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	for _, name := range sorted {
		if IgnoredHeaders[name] {
			continue
		}
		kv, gv := k.Values(name), g.Values(name)
		if name == "Set-Cookie" {
			diffs = append(diffs, compareCookies(norm, kv, gv)...)
			continue
		}
		ks, gs := strings.Join(kv, ", "), strings.Join(gv, ", ")
		switch {
		case len(kv) == 0:
			diffs = append(diffs, Diff{Class: ClassHeader, Where: name, Kotlin: "<absent>", Go: gs})
		case len(gv) == 0:
			diffs = append(diffs, Diff{Class: ClassHeader, Where: name, Kotlin: ks, Go: "<absent>"})
		case ks != gs:
			diffs = append(diffs, Diff{Class: ClassHeader, Where: name, Kotlin: ks, Go: gs})
		}
	}
	return diffs
}

type cookie struct {
	name, value string
	attrs       []string // "Path=/api", "Secure", in order
}

func parseCookie(s string) cookie {
	parts := strings.Split(s, ";")
	var c cookie
	c.name, c.value, _ = strings.Cut(strings.TrimSpace(parts[0]), "=")
	for _, p := range parts[1:] {
		if p = strings.TrimSpace(p); p != "" {
			c.attrs = append(c.attrs, p)
		}
	}
	return c
}

func compareCookies(norm *Norm, kv, gv []string) []Diff {
	var diffs []Diff
	byName := func(vs []string) (map[string]cookie, []string) {
		m := map[string]cookie{}
		var order []string
		for _, v := range vs {
			c := parseCookie(v)
			m[c.name] = c
			order = append(order, c.name)
		}
		return m, order
	}
	km, korder := byName(kv)
	gm, gorder := byName(gv)
	for _, name := range korder {
		if _, ok := gm[name]; !ok {
			diffs = append(diffs, Diff{Class: ClassHeader, Where: "Set-Cookie " + name, Kotlin: strings.Join(kv, " | "), Go: "<absent>"})
		}
	}
	for _, name := range gorder {
		if _, ok := km[name]; !ok {
			diffs = append(diffs, Diff{Class: ClassHeader, Where: "Set-Cookie " + name, Kotlin: "<absent>", Go: strings.Join(gv, " | ")})
		}
	}
	for _, name := range korder {
		kc, ok := km[name]
		gc, ok2 := gm[name]
		if !ok || !ok2 {
			continue
		}
		where := "Set-Cookie " + name
		if kc.value != gc.value {
			if _, opaque := opaqueRule("", kc.value, gc.value); !opaque {
				diffs = append(diffs, Diff{Class: ClassHeader, Where: where + " value", Kotlin: kc.value, Go: gc.value})
			}
		}
		attrMap := func(c cookie) (map[string]string, []string) {
			m := map[string]string{}
			var order []string
			for _, a := range c.attrs {
				n, v, _ := strings.Cut(a, "=")
				key := strings.ToLower(n)
				m[key] = n + "=" + v
				if !strings.Contains(a, "=") {
					m[key] = n
				}
				order = append(order, key)
			}
			return m, order
		}
		ka, ko := attrMap(kc)
		ga, gorder := attrMap(gc)
		for _, key := range unionKeys(ko, gorder) {
			a, b := ka[key], ga[key]
			if key == "expires" && a != "" && b != "" {
				if note := sameHTTPDate(norm, a, b); note != "" {
					diffs = append(diffs, Diff{Class: ClassHeader, Where: where + " Expires", Kotlin: a, Go: b, Note: note})
				}
				continue
			}
			if a != b {
				diffs = append(diffs, Diff{Class: ClassHeader, Where: where + " " + key, Kotlin: orAbsent(a), Go: orAbsent(b)})
			}
		}
		if !slices.Equal(ko, gorder) {
			diffs = append(diffs, Diff{Class: ClassKeyOrder, Where: where + " attributes", Kotlin: strings.Join(ko, ";"), Go: strings.Join(gorder, ";")})
		}
	}
	return diffs
}

// sameHTTPDate compares two "Expires=<RFC 1123 date>" attributes: the same text, or both GMT dates of the stand's life
// within the tolerance. It returns why they differ, or "".
func sameHTTPDate(norm *Norm, a, b string) string {
	if a == b {
		return ""
	}
	_, av, _ := strings.Cut(a, "=")
	_, bv, _ := strings.Cut(b, "=")
	ta, err1 := time.Parse(http.TimeFormat, av)
	tb, err2 := time.Parse(http.TimeFormat, bv)
	if err1 != nil || err2 != nil {
		return "not both RFC 1123 GMT dates"
	}
	if ta.Before(norm.Fresh) || tb.Before(norm.Fresh) {
		return "different dates"
	}
	d := ta.Sub(tb)
	if d < 0 {
		d = -d
	}
	if d > norm.Tolerance {
		return "dates " + d.String() + " apart"
	}
	return ""
}

func unionKeys(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, k := range append(append([]string{}, a...), b...) {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func orAbsent(s string) string {
	if s == "" {
		return "<absent>"
	}
	return s
}
