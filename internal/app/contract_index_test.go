package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
)

// The port of the Kotlin ContractIndexTest over the Go router: index.json lists every fixture file and nothing else,
// every http fixture's method and path is a registered route, and every registered route but the admin ones has a
// fixture (the admin routes have theirs too: 49 of them).
func TestContractIndex(t *testing.T) {
	entries := contract.Index(t)
	cfg := testConfig(t, noDatabase, "n-test")
	a := build(t, cfg, newWorld(t).options(cfg, Options{}))
	registered := map[string]bool{}
	for _, r := range a.Routes() {
		if isInternal(r.Path) {
			continue
		}
		registered[routeKey(r.Method, r.Path)] = true
	}

	ids := map[string]bool{}
	var indexed []string
	covered := map[string]bool{}
	admin := 0
	for _, e := range entries {
		if ids[e.ID] {
			t.Errorf("index.json: id %s is listed twice", e.ID)
		}
		ids[e.ID] = true
		indexed = append(indexed, e.File)
		if e.Kind != "http" {
			if e.Method != nil || e.Path != nil {
				t.Errorf("index.json: %s of kind %s has a method or a path", e.ID, e.Kind)
			}
			continue
		}
		if e.Method == nil || e.Path == nil {
			t.Errorf("index.json: http fixture %s has no method or path", e.ID)
			continue
		}
		key := routeKey(*e.Method, *e.Path)
		if !registered[key] && !notBuilt(*e.Path) {
			t.Errorf("fixture %s: %s %s is not a registered route", e.ID, *e.Method, *e.Path)
		}
		covered[key] = true
		if strings.HasPrefix(*e.Path, "/api/admin/") {
			admin++
		}
	}
	for key := range registered {
		if !covered[key] {
			t.Errorf("route %s has no fixture in index.json", key)
		}
	}
	if admin < 49 {
		t.Errorf("%d admin fixtures, want at least the 49 admin routes", admin)
	}

	var present []string
	root := filepath.Join(contract.Root(), contract.Dir)
	for _, dir := range []string{"http", "requests", "fcm", "errors"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".json") {
				return err
			}
			rel, err := filepath.Rel(root, path)
			present = append(present, filepath.ToSlash(rel))
			return err
		})
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	slices.Sort(present)
	slices.Sort(indexed)
	if !slices.Equal(present, indexed) {
		for _, f := range present {
			if !slices.Contains(indexed, f) {
				t.Errorf("%s is not in index.json: the fixture of a removed route or type", f)
			}
		}
		for _, f := range indexed {
			if !slices.Contains(present, f) {
				t.Errorf("index.json lists %s, which does not exist", f)
			}
		}
	}
}
