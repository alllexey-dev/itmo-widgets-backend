package app

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/health"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
)

// goOnly are the routes Backend answers that the Kotlin OpenAPI document does not have.
var goOnly = map[string]bool{
	"GET " + health.HealthPath: true,
	"GET " + health.ReadyPath:  true,
}

var wildcard = regexp.MustCompile(`\{[^}]*\}`)

// routeKey is "METHOD /path" with every wildcard written {}: Spring and ServeMux use the same {name} syntax, and the
// names are not part of the wire.
func routeKey(method, path string) string {
	return strings.ToUpper(method) + " " + wildcard.ReplaceAllString(path, "{}")
}

func openAPIOperations(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(contract.Root(), "docs", "openapi.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	ops := map[string]string{}
	for path, item := range doc.Paths {
		for method := range item {
			switch method {
			case "get", "put", "post", "delete", "patch", "head", "options", "trace":
				ops[routeKey(method, path)] = strings.ToUpper(method) + " " + path
			}
		}
	}
	if len(ops) == 0 {
		t.Fatal("docs/openapi.json has no operations")
	}
	return ops
}

func pendingRoutes(t *testing.T) []string {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "routes_pending.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var lines []string
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}

// TestRouteSet is the route-set test: the routes the modules register against the operations of docs/openapi.json.
//
//   - Every registered route (method and path; wildcard names are not compared) must be an OpenAPI operation. The two
//     Go-only probes, GET /api/health and GET /api/ready, are answered by the health middleware, not registered, and
//     are allowlisted separately.
//   - Every OpenAPI operation must be registered or listed in testdata/routes_pending.txt. A pending entry that is
//     registered, or that is not an operation, fails, so the list can only shrink: the change that registers a route
//     removes its line.
//   - With ROUTE_SET_STRICT=1 the test also fails while the pending list is not empty. That is the "expected to fail
//     until wave 2" form (docs/go-rewrite/features.md, wave 0); without it go test ./... stays green.
func TestRouteSet(t *testing.T) {
	ops := openAPIOperations(t)
	cfg := testConfig(t, noDatabase, "n-test")
	a := build(t, cfg, newWorld(t).options(cfg, Options{}))

	registered := map[string]bool{}
	for _, r := range a.Routes() {
		key := routeKey(r.Method, r.Path)
		if goOnly[key] {
			t.Errorf("%s is answered by the health middleware and must not be registered (module %s)", r.Pattern, r.Module)
		}
		if _, ok := ops[key]; !ok {
			t.Errorf("%s (module %s) is not in docs/openapi.json", r.Pattern, r.Module)
		}
		registered[key] = true
	}

	pending := map[string]bool{}
	for _, line := range pendingRoutes(t) {
		method, path, ok := strings.Cut(line, " ")
		if !ok {
			t.Errorf("routes_pending.txt: %q is not \"METHOD /path\"", line)
			continue
		}
		key := routeKey(method, path)
		switch {
		case pending[key]:
			t.Errorf("routes_pending.txt: %s is listed twice", line)
		case registered[key]:
			t.Errorf("routes_pending.txt: %s is registered now; remove its line", line)
		}
		if _, ok := ops[key]; !ok {
			t.Errorf("routes_pending.txt: %s is not in docs/openapi.json; remove its line", line)
		}
		pending[key] = true
	}

	var missing []string
	for key, op := range ops {
		if !registered[key] && !pending[key] {
			missing = append(missing, op)
		}
	}
	sort.Strings(missing)
	for _, op := range missing {
		t.Errorf("%s is in docs/openapi.json but neither registered nor in routes_pending.txt", op)
	}

	if os.Getenv("ROUTE_SET_STRICT") == "1" && len(pending) > 0 {
		t.Errorf("ROUTE_SET_STRICT: %d of %d operations are still pending", len(pending), len(ops))
	}
	t.Logf("%d of %d OpenAPI operations registered, %d pending", len(registered), len(ops), len(pending))
}
