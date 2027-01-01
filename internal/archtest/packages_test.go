package archtest

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
)

// features are the module directories under internal/feature, one per feature. A package belongs to the feature
// with the longest directory that contains it: internal/feature/reviews/store is reviews, internal/feature/reviews/
// isu/client is isu_verification. Sport catalog and sport queue, and the four reviews units, are separate features.
var features = []string{
	"activity", "admin", "app", "clients", "connections", "credentials", "links", "moderation", "push",
	"recap", "reviews", "reviews/isu", "reviews/summary", "reviews/sync", "schedule", "services", "sheets", "social",
	"sport/catalog", "sport/noqueue", "sport/queue", "users",
}

const (
	featureDir  = "internal/feature"
	platformDir = "internal/platform"
	wireDir     = "internal/wire"
	portsDir    = "internal/ports"
	appDir      = "internal/app"
	testkitDir  = "internal/testkit"
	cmdDir      = "cmd"
	// migrationsDir is the package that embeds the migration scripts: no Go of its own but the embed.
	migrationsDir = "migrations"
)

// pkg is one directory with non-test Go files and the module-local packages they import.
type pkg struct {
	dir     string   // relative to the module root, slash-separated; "" is the root package
	imports []string // module-local imports as directories; "" is the root package
	foreign []string // imports outside the module (standard library and third-party)
}

func modulePath(t *testing.T, root string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(rest)
		}
	}
	t.Fatal("go.mod has no module line")
	return ""
}

// packages parses the imports of every non-test Go file under the root package, cmd and internal.
func packages(t *testing.T) []pkg {
	t.Helper()
	root := contract.Root()
	module := modulePath(t, root)
	byDir := map[string]*pkg{}
	add := func(path string) {
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.ToSlash(rel)
		if dir == "." {
			dir = ""
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		p := byDir[dir]
		if p == nil {
			p = &pkg{dir: dir}
			byDir[dir] = p
		}
		for _, spec := range f.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case imp == module:
				p.imports = append(p.imports, "")
			case strings.HasPrefix(imp, module+"/"):
				p.imports = append(p.imports, strings.TrimPrefix(imp, module+"/"))
			default:
				p.foreign = append(p.foreign, imp)
			}
		}
	}
	goFile := func(name string) bool {
		return strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !e.IsDir() && goFile(e.Name()) {
			add(filepath.Join(root, e.Name()))
		}
	}
	for _, top := range []string{cmdDir, "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			if !d.IsDir() && goFile(d.Name()) {
				add(path)
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	var out []pkg
	for _, p := range byDir {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].dir < out[j].dir })
	return out
}

func under(dir, parent string) bool { return dir == parent || strings.HasPrefix(dir, parent+"/") }

// featureOf is the feature directory a package belongs to, and whether it is under internal/feature at all.
func featureOf(dir string) (string, bool) {
	if !under(dir, featureDir) {
		return "", false
	}
	best := ""
	for _, f := range features {
		if under(dir, featureDir+"/"+f) && len(f) > len(best) {
			best = f
		}
	}
	return best, true
}

// violations applies the rules to every package.
func violations(pkgs []pkg) []string {
	var out []string
	bad := func(p pkg, format string, a ...any) {
		out = append(out, fmt.Sprintf("%s: %s", show(p.dir), fmt.Sprintf(format, a...)))
	}
	for _, p := range pkgs {
		feature, isFeature := featureOf(p.dir)
		if isFeature && feature == "" {
			bad(p, "is under %s but in no module directory (%s)", featureDir, strings.Join(features, ", "))
		}
		for _, imp := range p.imports {
			impFeature, importsFeature := featureOf(imp)
			switch {
			// Only internal/app and cmd/** import features.
			case importsFeature && !isFeature && !under(p.dir, appDir) && !under(p.dir, cmdDir):
				bad(p, "imports the feature package %s; only %s and %s do", imp, appDir, cmdDir)
			// The test kit is for tests.
			case under(imp, testkitDir) && !under(p.dir, testkitDir):
				bad(p, "imports %s outside a test", imp)
			}
			switch {
			case isFeature:
				// A feature imports ports, wire, platform and its own packages only.
				ok := under(imp, portsDir) || under(imp, wireDir) || under(imp, platformDir) ||
					(importsFeature && impFeature == feature && feature != "")
				if !ok {
					if importsFeature {
						bad(p, "imports the feature %s (%s); features talk through internal/ports", show(impFeature), imp)
					} else {
						bad(p, "imports %s; a feature imports only %s, %s and %s/...", show(imp), portsDir, wireDir, platformDir)
					}
				}
			case under(p.dir, platformDir):
				if imp != migrationsDir && !under(imp, platformDir) {
					bad(p, "imports %s; platform imports only the standard library, third-party modules, %s and %s/...", show(imp), migrationsDir, platformDir)
				}
			case under(p.dir, wireDir):
				if !under(imp, platformDir) && !under(imp, wireDir) {
					bad(p, "imports %s; %s imports only %s/...", show(imp), wireDir, platformDir)
				}
			case under(p.dir, portsDir):
				if !under(imp, platformDir) && !under(imp, wireDir) && !under(imp, portsDir) {
					bad(p, "imports %s; %s imports only %s and %s/...", show(imp), portsDir, wireDir, platformDir)
				}
			}
		}
	}
	return out
}

func show(dir string) string {
	if dir == "" {
		return "the module root package"
	}
	return dir
}

func TestPackageRules(t *testing.T) {
	pkgs := packages(t)
	if len(pkgs) < 20 {
		t.Fatalf("found only %d packages; is the walk wrong?", len(pkgs))
	}
	for _, v := range violations(pkgs) {
		t.Error(v)
	}
}

// Every module directory exists, so the list above stays the list of features. The closed sport queues are there only
// where they are checked out (docs/development.md, "Sport queues").
func TestFeatureDirectoriesExist(t *testing.T) {
	root := contract.Root()
	for _, f := range features {
		if _, err := os.Stat(filepath.Join(root, featureDir, f)); err != nil && f != "sport/queue" {
			t.Errorf("module directory %s/%s: %v", featureDir, f, err)
		}
	}
}

// The rules themselves, on a made-up tree.
func TestRulesCatchViolations(t *testing.T) {
	pkgs := []pkg{
		{dir: "internal/feature/users", imports: []string{"internal/ports", "internal/wire", "internal/platform/db", "internal/feature/users/store"}},
		{dir: "internal/feature/users/store", imports: []string{"internal/platform/db"}},
		{dir: "internal/feature/social", imports: []string{"internal/feature/users"}},
		{dir: "internal/feature/reviews", imports: []string{"internal/feature/reviews/isu"}},
		{dir: "internal/feature/sport/queue", imports: []string{"internal/feature/sport/catalog"}},
		{dir: "internal/feature/sport", imports: nil},
		{dir: "internal/feature/links", imports: []string{"internal/app"}},
		{dir: "internal/platform/db", imports: []string{migrationsDir, "internal/platform/clock"}},
		{dir: "internal/platform/auth", imports: []string{"internal/ports"}},
		{dir: "internal/wire", imports: []string{"internal/platform/jsonx", "internal/ports"}},
		{dir: "internal/ports", imports: []string{"internal/wire", "internal/platform/auth", "internal/feature/users"}},
		{dir: "internal/app", imports: []string{"internal/feature/users", "internal/testkit/fakes"}},
		{dir: "cmd/backend", imports: []string{"internal/app"}},
		{dir: "internal/testkit/fakes", imports: []string{"internal/platform/auth", "internal/testkit/clock"}},
	}
	got := violations(pkgs)
	want := []string{
		"internal/feature/social: imports the feature users",
		"internal/feature/reviews: imports the feature reviews/isu",
		"internal/feature/sport/queue: imports the feature sport/catalog",
		"internal/feature/sport: is under internal/feature but in no module directory",
		"internal/feature/links: imports internal/app;",
		"internal/platform/auth: imports internal/ports;",
		"internal/wire: imports internal/ports;",
		"internal/ports: imports the feature package internal/feature/users;",
		"internal/ports: imports internal/feature/users; internal/ports imports only",
		"internal/app: imports internal/testkit/fakes outside a test",
	}
	if len(got) != len(want) {
		t.Errorf("got %d violations, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for _, w := range want {
		found := false
		for _, g := range got {
			if strings.HasPrefix(g, w) {
				found = true
			}
		}
		if !found {
			t.Errorf("no violation %q in:\n%s", w, strings.Join(got, "\n"))
		}
	}
}
