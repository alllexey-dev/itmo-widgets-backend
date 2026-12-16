package sheets

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The shape check of an analyzer rule before it is stored (protocol version 1, docs/contracts/sheet-rules.md#rule).
// Exactly the documented keys, enums and nodes, bounded sizes; anything else rejects the whole rule, so no example,
// cell value, name or ISU can ride along. It checks shape only: the analyzer has checked the rule against the workbook.

const maxRuleJSONChars = 64 * 1024

var (
	topKeys      = []string{"schema_version", "decision", "summary", "tabs", "routes"}
	tabKeys      = []string{"sheet", "gid", "role"}
	routeKeys    = []string{"id", "purpose", "kind", "sheet", "gid", "identity", "source", "calculation", "blank_policy", "explanation", "review_required", "warnings"}
	identityKeys = []string{"sheet", "gid", "isu_column", "name_column", "first_student_row"}
	sourceKeys   = []string{"sheet", "gid", "column"}
	decisions    = []string{"direct", "compute", "mixed"}
	roles        = []string{"active_roster", "source", "rubric", "template", "archive", "empty", "auxiliary"}
	purposes     = []string{"current_accumulated", "official_total"}
	kinds        = []string{"direct", "compute"}
	blankRules   = []string{"preserve", "ignore_blank_inputs"}
	listOps      = []string{"sum", "multiply", "divide", "subtract", "min", "max"}
	columnRe     = regexp.MustCompile(`^[A-Z]{1,3}$`)
	gidRe        = regexp.MustCompile(`^[0-9]{1,12}$`)
	routeIDRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
)

const (
	maxTabs       = 100
	maxRoutes     = 100
	maxIdentities = 10
	maxWarnings   = 20
	maxArgs       = 200
	maxDepth      = 20
	maxNodes      = 2000
)

// rejection is a short code of the first shape violation, for logs.
type rejection string

func (r rejection) Error() string { return string(r) }

// rejectRule is "" when rule has the documented shape, otherwise a short rejection code; jsonChars is the length of
// its stored text.
func rejectRule(rule *node, jsonChars int) string {
	if jsonChars > maxRuleJSONChars {
		return "size"
	}
	if err := checkTop(rule); err != nil {
		return err.Error()
	}
	return ""
}

func need(ok bool, code string) error {
	if !ok {
		return rejection(code)
	}
	return nil
}

func checkTop(rule *node) error {
	if err := keys(rule, topKeys, "rule"); err != nil {
		return err
	}
	v, ok := rule.get("schema_version").int64Value()
	if err := need(ok && v == 1, "schema_version"); err != nil {
		return err
	}
	if _, err := oneOf(rule.get("decision"), decisions, "decision"); err != nil {
		return err
	}
	if err := text(rule.get("summary"), 500, "summary", true); err != nil {
		return err
	}
	tabs, err := list(rule.get("tabs"), 1, maxTabs, "tabs")
	if err != nil {
		return err
	}
	for _, tab := range tabs {
		if err := keys(tab, tabKeys, "tab"); err != nil {
			return err
		}
		if err := text(tab.get("sheet"), 200, "tab.sheet", false); err != nil {
			return err
		}
		if err := gid(tab.get("gid")); err != nil {
			return err
		}
		if _, err := oneOf(tab.get("role"), roles, "tab.role"); err != nil {
			return err
		}
	}
	routes, err := list(rule.get("routes"), 1, maxRoutes, "routes")
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, r := range routes {
		if err := checkRoute(r); err != nil {
			return err
		}
		ids[r.get("id").str] = true
	}
	return need(len(ids) == len(routes), "route.id")
}

func checkRoute(route *node) error {
	if err := keys(route, routeKeys, "route"); err != nil {
		return err
	}
	id := route.get("id")
	if err := need(id.isString() && routeIDRe.MatchString(id.str), "route.id"); err != nil {
		return err
	}
	if _, err := oneOf(route.get("purpose"), purposes, "route.purpose"); err != nil {
		return err
	}
	kind, err := oneOf(route.get("kind"), kinds, "route.kind")
	if err != nil {
		return err
	}
	if err := text(route.get("sheet"), 200, "route.sheet", false); err != nil {
		return err
	}
	if err := gid(route.get("gid")); err != nil {
		return err
	}
	identities, err := list(route.get("identity"), 1, maxIdentities, "identity")
	if err != nil {
		return err
	}
	for _, identity := range identities {
		if err := checkIdentity(identity); err != nil {
			return err
		}
	}
	source, calculation := route.get("source"), route.get("calculation")
	if kind == "direct" {
		if err := need(source.kind == kindObject && calculation.isNull(), "route.kind"); err != nil {
			return err
		}
		if err := keys(source, sourceKeys, "source"); err != nil {
			return err
		}
		if err := text(source.get("sheet"), 200, "source.sheet", false); err != nil {
			return err
		}
		if err := gid(source.get("gid")); err != nil {
			return err
		}
		if err := column(source.get("column"), "source.column"); err != nil {
			return err
		}
	} else {
		if err := need(source.isNull() && !calculation.isNull(), "route.kind"); err != nil {
			return err
		}
		count := 0
		if err := checkCalculation(calculation, 1, &count); err != nil {
			return err
		}
	}
	if _, err := oneOf(route.get("blank_policy"), blankRules, "route.blank_policy"); err != nil {
		return err
	}
	if err := text(route.get("explanation"), 1000, "route.explanation", true); err != nil {
		return err
	}
	review := route.get("review_required")
	if err := need(review.kind == kindBool && review.bool, "route.review_required"); err != nil {
		return err
	}
	warnings, err := list(route.get("warnings"), 0, maxWarnings, "route.warnings")
	if err != nil {
		return err
	}
	for _, w := range warnings {
		if err := text(w, 500, "route.warning", false); err != nil {
			return err
		}
	}
	return nil
}

func checkIdentity(identity *node) error {
	if err := keys(identity, identityKeys, "identity"); err != nil {
		return err
	}
	if err := text(identity.get("sheet"), 200, "identity.sheet", false); err != nil {
		return err
	}
	if err := gid(identity.get("gid")); err != nil {
		return err
	}
	isu, err := optionalColumn(identity.get("isu_column"), "identity.isu_column")
	if err != nil {
		return err
	}
	name, err := optionalColumn(identity.get("name_column"), "identity.name_column")
	if err != nil {
		return err
	}
	if err := need(isu || name, "identity.columns"); err != nil {
		return err
	}
	row, ok := identity.get("first_student_row").int64Value()
	return need(ok && row >= 1 && row <= 1_000_000, "identity.row")
}

func checkCalculation(n *node, depth int, count *int) error {
	*count++
	if err := need(depth <= maxDepth && *count <= maxNodes, "calculation.size"); err != nil {
		return err
	}
	if err := need(n.kind == kindObject, "calculation"); err != nil {
		return err
	}
	op := ""
	if o := n.get("op"); o.isString() {
		op = o.str
	}
	switch {
	case op == "cell":
		if err := keys(n, []string{"op", "sheet", "gid", "column"}, "calculation.cell"); err != nil {
			return err
		}
		if err := text(n.get("sheet"), 200, "calculation.sheet", false); err != nil {
			return err
		}
		if err := gid(n.get("gid")); err != nil {
			return err
		}
		return column(n.get("column"), "calculation.column")
	case op == "number":
		if err := keys(n, []string{"op", "value"}, "calculation.number"); err != nil {
			return err
		}
		v := n.get("value")
		finite := false
		if v.kind == kindNumber {
			f, _ := strconv.ParseFloat(string(v.num), 64)
			finite = !math.IsInf(f, 0) && !math.IsNaN(f)
		}
		return need(finite, "calculation.value")
	case op == "round":
		if err := keys(n, []string{"op", "arg", "digits"}, "calculation.round"); err != nil {
			return err
		}
		digits, ok := n.get("digits").int64Value()
		if err := need(ok && digits >= 0 && digits <= 6, "calculation.digits"); err != nil {
			return err
		}
		return checkCalculation(n.get("arg"), depth+1, count)
	case slices.Contains(listOps, op):
		if err := keys(n, []string{"op", "args"}, "calculation."+op); err != nil {
			return err
		}
		lo, hi := 1, maxArgs
		if op == "divide" || op == "subtract" {
			lo, hi = 2, 2
		}
		args, err := list(n.get("args"), lo, hi, "calculation.args")
		if err != nil {
			return err
		}
		for _, a := range args {
			if err := checkCalculation(a, depth+1, count); err != nil {
				return err
			}
		}
		return nil
	}
	return rejection("calculation.op")
}

// keys: n is an object with exactly the allowed keys.
func keys(n *node, allowed []string, code string) error {
	if n == nil || n.kind != kindObject || len(n.keys) != len(allowed) {
		return rejection(code)
	}
	for _, k := range n.keys {
		if !slices.Contains(allowed, k) {
			return rejection(code)
		}
	}
	return nil
}

// text: allowBlank for an empty summary or explanation, which the analyzer sends when the model gave none.
func text(n *node, maxChars int, code string, allowBlank bool) error {
	return need(n.isString() && (allowBlank || strings.TrimFunc(n.str, isJavaWhitespace) != "") && utf16Length(n.str) <= maxChars, code)
}

func oneOf(n *node, values []string, code string) (string, error) {
	if !n.isString() || !slices.Contains(values, n.str) {
		return "", rejection(code)
	}
	return n.str, nil
}

func gid(n *node) error {
	return need(n != nil && (n.isNull() || n.isString() && gidRe.MatchString(n.str)), "gid")
}

func column(n *node, code string) error {
	return need(n.isString() && columnRe.MatchString(n.str), code)
}

// optionalColumn is true when n names a column, false when it is null.
func optionalColumn(n *node, code string) (bool, error) {
	if n == nil {
		return false, rejection(code)
	}
	if n.isNull() {
		return false, nil
	}
	return true, column(n, code)
}

func list(n *node, lo, hi int, code string) ([]*node, error) {
	if n == nil || n.kind != kindArray || len(n.items) < lo || len(n.items) > hi {
		return nil, rejection(code)
	}
	return n.items, nil
}

// isJavaWhitespace is Kotlin's Char.isWhitespace, what isNotBlank skips.
func isJavaWhitespace(r rune) bool {
	switch {
	case r == ' ' || r >= '\t' && r <= '\r' || r >= 0x1c && r <= 0x1f:
		return true
	case r == 0xa0 || r == 0x1680 || r >= 0x2000 && r <= 0x200a || r == 0x2028 || r == 0x2029 ||
		r == 0x202f || r == 0x205f || r == 0x3000:
		return true
	}
	return false
}
