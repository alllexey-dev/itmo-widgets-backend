package sheets

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

const shapeRule = `{"schema_version":1,"decision":"mixed","summary":"Сумма баллов",
 "tabs":[{"sheet":"Группа 1","gid":"0","role":"active_roster"},{"sheet":"Шаблон","gid":null,"role":"template"}],
 "routes":[
  {"id":"r1","purpose":"current_accumulated","kind":"compute","sheet":"Группа 1","gid":"0",
   "identity":[{"sheet":"Группа 1","gid":"0","isu_column":"B","name_column":"C","first_student_row":4}],
   "source":null,
   "calculation":{"op":"sum","args":[{"op":"cell","sheet":"Группа 1","gid":"0","column":"D"},{"op":"number","value":0.5},
     {"op":"max","args":[{"op":"cell","sheet":"Группа 1","gid":null,"column":"AA"},{"op":"number","value":0}]},
     {"op":"round","arg":{"op":"subtract","args":[{"op":"number","value":10},{"op":"cell","sheet":"Группа 1","gid":"0","column":"E"}]},"digits":1}]},
   "blank_policy":"ignore_blank_inputs","explanation":"Сумма работ","review_required":true,"warnings":[]},
  {"id":"r2","purpose":"official_total","kind":"direct","sheet":"Группа 1","gid":"0",
   "identity":[{"sheet":"Группа 1","gid":"0","isu_column":null,"name_column":"C","first_student_row":4}],
   "source":{"sheet":"Группа 1","gid":"0","column":"R"},"calculation":null,
   "blank_policy":"preserve","explanation":"Итог преподавателя","review_required":true,"warnings":["Итог может быть 0"]}
 ]}`

type obj = map[string]any

func decodeTree(t *testing.T, data []byte) obj {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out obj
	if err := dec.Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func shapeTree(t *testing.T) obj { return decodeTree(t, []byte(shapeRule)) }

func deepCopy(t *testing.T, v obj) obj {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return decodeTree(t, b)
}

func route(r obj, i int) obj    { return r["routes"].([]any)[i].(obj) }
func calculation(r obj) obj     { return route(r, 0)["calculation"].(obj) }
func arg(r obj, i int) obj      { return calculation(r)["args"].([]any)[i].(obj) }
func identity(r obj, i int) obj { return route(r, i)["identity"].([]any)[0].(obj) }
func tab(r obj, i int) obj      { return r["tabs"].([]any)[i].(obj) }
func cell() obj                 { return obj{"op": "cell", "sheet": "Группа 1", "gid": "0", "column": "D"} }

// reject runs the shape check on tree as the job does: parsed strictly, sized in UTF-16 units of the written rule.
func reject(t *testing.T, tree obj) string {
	t.Helper()
	b, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	n, err := parseStrict(b)
	if err != nil {
		t.Fatal(err)
	}
	return rejectRule(n, utf16Length(ruleJSON(n)))
}

func TestDocumentedRulePasses(t *testing.T) {
	if got := reject(t, shapeTree(t)); got != "" {
		t.Errorf("rejected: %s", got)
	}
	sample := sampleRule(t)
	if got := rejectRule(sample, utf16Length(ruleJSON(sample))); got != "" {
		t.Errorf("the contract sample is rejected: %s", got)
	}
}

func TestEmptySummaryOrExplanationPasses(t *testing.T) {
	r := shapeTree(t)
	r["summary"] = ""
	if got := reject(t, r); got != "" {
		t.Errorf("summary: %s", got)
	}
	r = shapeTree(t)
	route(r, 0)["explanation"] = ""
	if got := reject(t, r); got != "" {
		t.Errorf("explanation: %s", got)
	}
}

func TestUnknownOrMissingKeyRejectsTheWholeRule(t *testing.T) {
	for _, c := range []struct {
		code   string
		change func(r obj)
	}{
		{"rule", func(r obj) { r["examples"] = "B4" }},
		{"rule", func(r obj) { delete(r, "summary") }},
		{"route", func(r obj) { route(r, 0)["student"] = "Иванов" }},
		{"identity", func(r obj) { identity(r, 0)["isu"] = "123456" }},
		{"calculation.number", func(r obj) { arg(r, 1)["cached"] = 7 }},
	} {
		r := shapeTree(t)
		c.change(r)
		if got := reject(t, r); got != c.code {
			t.Errorf("%s: got %q", c.code, got)
		}
	}
}

func TestEnumsNodesAndReferencesMustBeTheDocumentedOnes(t *testing.T) {
	for _, c := range []struct {
		code   string
		change func(r obj)
	}{
		{"schema_version", func(r obj) { r["schema_version"] = 2 }},
		{"decision", func(r obj) { r["decision"] = "insufficient" }},
		{"tab.role", func(r obj) { tab(r, 0)["role"] = "students" }},
		{"gid", func(r obj) { tab(r, 0)["gid"] = "12a" }},
		{"route.purpose", func(r obj) { route(r, 0)["purpose"] = "final" }},
		{"route.kind", func(r obj) { route(r, 0)["kind"] = "insufficient" }},
		{"route.review_required", func(r obj) { route(r, 0)["review_required"] = false }},
		{"route.blank_policy", func(r obj) { route(r, 0)["blank_policy"] = "zero" }},
		{"route.id", func(r obj) { route(r, 0)["id"] = "r 1" }},
		{"route.id", func(r obj) { route(r, 1)["id"] = "r1" }},
		{"route.kind", func(r obj) { route(r, 1)["calculation"] = deepCopy(t, calculation(r)) }},
		{"source.column", func(r obj) { route(r, 1)["source"].(obj)["column"] = "R1" }},
		{"identity.columns", func(r obj) { identity(r, 0)["isu_column"] = nil; identity(r, 0)["name_column"] = nil }},
		{"calculation.op", func(r obj) { arg(r, 0)["op"] = "formula" }},
		{"calculation.column", func(r obj) { arg(r, 0)["column"] = "$D$4" }},
		{"calculation.args", func(r obj) { calculation(r)["op"] = "divide" }},
		{"route.warning", func(r obj) { route(r, 0)["warnings"] = []any{" "} }},
	} {
		r := shapeTree(t)
		c.change(r)
		if got := reject(t, r); got != c.code {
			t.Errorf("%s: got %q", c.code, got)
		}
	}
	// U+0085 is no whitespace to Kotlin, so a warning of it alone is not blank.
	r := shapeTree(t)
	route(r, 0)["warnings"] = []any{"\u0085"}
	if got := reject(t, r); got != "" {
		t.Errorf("U+0085: got %q", got)
	}
}

func TestSizeAndDepthAreBounded(t *testing.T) {
	n, err := parseStrict([]byte(shapeRule))
	if err != nil {
		t.Fatal(err)
	}
	if got := rejectRule(n, maxRuleJSONChars+1); got != "size" {
		t.Errorf("size: got %q", got)
	}
	deep := cell()
	for range 20 {
		deep = obj{"op": "round", "digits": 0, "arg": deep}
	}
	r := shapeTree(t)
	route(r, 0)["calculation"] = deep
	if got := reject(t, r); got != "calculation.size" {
		t.Errorf("depth: got %q", got)
	}
	var args []any
	for range 201 {
		args = append(args, cell())
	}
	r = shapeTree(t)
	route(r, 0)["calculation"] = obj{"op": "sum", "args": args}
	if got := reject(t, r); got != "calculation.args" {
		t.Errorf("width: got %q", got)
	}
}

func TestStrictParsingRefusesDuplicatesAndTrailingContent(t *testing.T) {
	for _, s := range []string{`{"a":1,"a":2}`, `{"a":1} x`, `{"a":1}{}`, `not json`, ``} {
		if _, err := parseStrict([]byte(s)); err == nil {
			t.Errorf("%q was read", s)
		}
	}
	n, err := parseStrict([]byte(`{"b":1.50,"a":["x<",null,true]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := ruleJSON(n); got != `{"b":1.50,"a":["x<",null,true]}` {
		t.Errorf("written back as %s", got)
	}
	if strings.Contains(ruleJSON(n), `\u003c`) {
		t.Error("HTML escaping")
	}
}
