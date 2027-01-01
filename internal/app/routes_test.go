package app

import (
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

// isInternal tells the routes only the reverse proxy and the site's services call (docs/contracts/services.md). They
// are no part of the API clients are generated from, so neither the document nor the fixtures hold them.
func isInternal(path string) bool { return strings.HasPrefix(path, "/internal/") }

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

// TestRouteSet is the route-set test: the routes the modules register against the operations of docs/openapi.json.
//
//   - Every registered route (method and path; wildcard names are not compared) must be an OpenAPI operation. The two
//     Go-only probes, GET /api/health and GET /api/ready, are answered by the health middleware, not registered, and
//     are allowlisted separately.
//   - Every OpenAPI operation must be registered. (Waves 0-2 kept a list of pending operations; it emptied with
//     wave 2, so the test is strict for good.)
func TestRouteSet(t *testing.T) {
	ops := openAPIOperations(t)
	cfg := testConfig(t, noDatabase, "n-test")
	a := build(t, cfg, newWorld(t).options(cfg, Options{}))

	registered := map[string]bool{}
	for _, r := range a.Routes() {
		if isInternal(r.Path) {
			continue
		}
		key := routeKey(r.Method, r.Path)
		if goOnly[key] {
			t.Errorf("%s is answered by the health middleware and must not be registered (module %s)", r.Pattern, r.Module)
		}
		if _, ok := ops[key]; !ok {
			t.Errorf("%s (module %s) is not in docs/openapi.json", r.Pattern, r.Module)
		}
		registered[key] = true
	}

	var missing []string
	for key, op := range ops {
		if _, path, _ := strings.Cut(op, " "); !registered[key] && !notBuilt(path) {
			missing = append(missing, op)
		}
	}
	sort.Strings(missing)
	for _, op := range missing {
		t.Errorf("%s is in docs/openapi.json but not registered", op)
	}

	t.Logf("%d of %d OpenAPI operations registered", len(registered), len(ops))
}
