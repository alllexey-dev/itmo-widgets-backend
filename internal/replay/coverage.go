package replay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Coverage maps requests to the operations of docs/openapi.json and counts which ones the scenarios touched.
type Coverage struct {
	mu      sync.Mutex
	ops     []operation
	hits    map[string]int
	ok      map[string]int // operations answered 2xx by both sides
	unknown map[string]int // requests that match no operation, "METHOD path"
}

type operation struct {
	method, template string
	segs             []string
	literals         int
	info             OperationInfo
}

// OperationInfo is what the auth matrix needs of an operation of docs/openapi.json.
type OperationInfo struct {
	Method   string
	Template string
	HasBody  bool
	// PathParams are the path parameters by name: type and format of their schema ("integer"/"int64",
	// "string"/"uuid").
	PathParams map[string][2]string
}

// Op is "METHOD template".
func (o operation) Op() string { return o.method + " " + o.template }

// LoadCoverage reads the operations from <root>/docs/openapi.json.
func LoadCoverage(root string) (*Coverage, error) {
	b, err := os.ReadFile(filepath.Join(root, "docs", "openapi.json"))
	if err != nil {
		return nil, err
	}
	return ParseCoverage(b)
}

// ParseCoverage reads the operations of an OpenAPI document.
func ParseCoverage(doc []byte) (*Coverage, error) {
	var d struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	type param struct {
		Name   string `json:"name"`
		In     string `json:"in"`
		Schema struct {
			Type   string `json:"type"`
			Format string `json:"format"`
		} `json:"schema"`
	}
	type opDoc struct {
		Parameters  []param         `json:"parameters"`
		RequestBody json.RawMessage `json:"requestBody"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		return nil, err
	}
	c := &Coverage{hits: map[string]int{}, ok: map[string]int{}, unknown: map[string]int{}}
	for p, methods := range d.Paths {
		for m, raw := range methods {
			switch m {
			case "get", "put", "post", "delete", "patch", "head", "options":
			default:
				continue
			}
			var od opDoc
			if err := json.Unmarshal(raw, &od); err != nil {
				return nil, err
			}
			o := operation{method: strings.ToUpper(m), template: p, segs: strings.Split(strings.Trim(p, "/"), "/")}
			o.info = OperationInfo{Method: o.method, Template: p, HasBody: len(od.RequestBody) > 0, PathParams: map[string][2]string{}}
			for _, prm := range od.Parameters {
				if prm.In == "path" {
					o.info.PathParams[prm.Name] = [2]string{prm.Schema.Type, prm.Schema.Format}
				}
			}
			for _, s := range o.segs {
				if !strings.HasPrefix(s, "{") {
					o.literals++
				}
			}
			c.ops = append(c.ops, o)
		}
	}
	// The most literal template first: /api/users/me/data before /api/users/{isu}/friends.
	sort.Slice(c.ops, func(i, j int) bool {
		if c.ops[i].literals != c.ops[j].literals {
			return c.ops[i].literals > c.ops[j].literals
		}
		return c.ops[i].Op() < c.ops[j].Op()
	})
	return c, nil
}

// Operations is the number of operations.
func (c *Coverage) Operations() int { return len(c.ops) }

// Infos is every operation, sorted by "METHOD template".
func (c *Coverage) Infos() []OperationInfo {
	out := make([]OperationInfo, 0, len(c.ops))
	for _, o := range c.ops {
		out = append(out, o.info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Template+out[i].Method < out[j].Template+out[j].Method })
	return out
}

// All is every operation, "METHOD template", sorted.
func (c *Coverage) All() []string {
	out := make([]string, 0, len(c.ops))
	for _, o := range c.ops {
		out = append(out, o.Op())
	}
	sort.Strings(out)
	return out
}

// Template is the operation of a method and a concrete path (no query), or "".
func (c *Coverage) Template(method, path string) string {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	for _, o := range c.ops {
		if o.method != method || len(o.segs) != len(segs) {
			continue
		}
		ok := true
		for i, s := range o.segs {
			if !strings.HasPrefix(s, "{") && s != segs[i] {
				ok = false
				break
			}
			if strings.HasPrefix(s, "{") && segs[i] == "" {
				ok = false
				break
			}
		}
		if ok {
			return o.Op()
		}
	}
	return ""
}

// Match maps a request to its operation and counts it; a request that matches none is counted as unknown and
// "METHOD path" is returned.
func (c *Coverage) Match(method, path string) string {
	op := c.Template(method, path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if op == "" {
		key := method + " " + path
		c.unknown[key]++
		return key
	}
	c.hits[op]++
	return op
}

// Mark counts an operation named by the scenario.
func (c *Coverage) Mark(op string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hits[op]++
}

// Succeeded counts an operation both sides answered with 2xx.
func (c *Coverage) Succeeded(op string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ok[op]++
}

// CoverageSummary is what the report shows.
type CoverageSummary struct {
	Operations int      `json:"operations"`
	Covered    int      `json:"covered"`
	Untouched  []string `json:"untouched"`
	// Succeeded is the operations some step got a 2xx for on both sides; NeverSucceeded the touched rest (the auth
	// matrix touches every operation, but only with credentials or bodies that fail).
	Succeeded      int            `json:"succeeded"`
	NeverSucceeded []string       `json:"neverSucceeded"`
	Hits           map[string]int `json:"hits"`
	Unknown        map[string]int `json:"unknown"` // requests outside docs/openapi.json (edges, probes)
}

// Summary is the coverage so far.
func (c *Coverage) Summary() CoverageSummary {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := CoverageSummary{Operations: len(c.ops), Hits: map[string]int{}, Unknown: map[string]int{}, Untouched: []string{},
		NeverSucceeded: []string{}}
	for _, o := range c.ops {
		if n := c.hits[o.Op()]; n > 0 {
			s.Covered++
			s.Hits[o.Op()] = n
			if c.ok[o.Op()] > 0 {
				s.Succeeded++
			} else {
				s.NeverSucceeded = append(s.NeverSucceeded, o.Op())
			}
		} else {
			s.Untouched = append(s.Untouched, o.Op())
		}
	}
	for k, v := range c.unknown {
		s.Unknown[k] = v
	}
	sort.Strings(s.Untouched)
	sort.Strings(s.NeverSucceeded)
	return s
}
