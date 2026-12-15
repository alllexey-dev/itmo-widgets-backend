// Package contract reads the golden fixtures of src/test/resources/contract and compares JSON the way their README
// defines: object key order is ignored, two ISO date-times are equal when their instant and offset are, everything
// else is exact, including integral against floating numbers.
package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// Dir is the fixture directory relative to the repository root.
const Dir = "src/test/resources/contract"

var (
	rootOnce sync.Once
	rootDir  string
)

// Root is the repository root: the nearest parent directory with go.mod.
func Root() string {
	rootOnce.Do(func() {
		dir, err := os.Getwd()
		if err != nil {
			panic(err)
		}
		for {
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
				rootDir = dir
				return
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				panic("contract: go.mod not found above the working directory")
			}
			dir = parent
		}
	})
	return rootDir
}

// Read returns the fixture file, e.g. "http/users/me.json".
func Read(t testing.TB, file string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(Root(), Dir, filepath.FromSlash(file)))
	if err != nil {
		t.Fatalf("fixture %s: %v", file, err)
	}
	return b
}

// Entry is one line of index.json.
type Entry struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"` // http, request, fcm, error
	Method  *string `json:"method"`
	Path    *string `json:"path"`
	File    string  `json:"file"`
	MinCore string  `json:"minCore"`
}

// Index is index.json: one entry per fixture, sorted by id.
func Index(t testing.TB) []Entry {
	t.Helper()
	var entries []Entry
	if err := json.Unmarshal(Read(t, "index.json"), &entries); err != nil {
		t.Fatalf("index.json: %v", err)
	}
	return entries
}

// Equal compares two JSON documents semantically and describes the first difference.
func Equal(want, got []byte) error {
	w, err := parse(want)
	if err != nil {
		return fmt.Errorf("want: %w", err)
	}
	g, err := parse(got)
	if err != nil {
		return fmt.Errorf("got: %w", err)
	}
	return diff("$", w, g, false)
}

// Covers checks that every member of the request fixture want is in got with an equal value; got may have more
// members (defaults and nulls the client did not send). Times compare by value, so 08:20 equals 08:20:00.
func Covers(want, got []byte) error {
	w, err := parse(want)
	if err != nil {
		return fmt.Errorf("want: %w", err)
	}
	g, err := parse(got)
	if err != nil {
		return fmt.Errorf("got: %w", err)
	}
	return diff("$", w, g, true)
}

func parse(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

var (
	dateTimePattern  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d+)?)?(Z|[+-]\d{2}:\d{2})$`)
	localTimePattern = regexp.MustCompile(`^\d{2}:\d{2}(:\d{2}(\.\d+)?)?$`)
)

func parseDateTime(s string) (time.Time, bool) {
	if !dateTimePattern.MatchString(s) {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func sameString(want, got string, request bool) bool {
	if want == got {
		return true
	}
	wt, wok := parseDateTime(want)
	gt, gok := parseDateTime(got)
	if wok && gok {
		_, wo := wt.Zone()
		_, gofs := gt.Zone()
		// A request reader normalizes offsets to UTC, so a request compares by instant alone.
		return wt.Equal(gt) && (request || wo == gofs)
	}
	if request && localTimePattern.MatchString(want) && localTimePattern.MatchString(got) {
		w, err1 := jsonx.ParseLocalTime(want)
		g, err2 := jsonx.ParseLocalTime(got)
		return err1 == nil && err2 == nil && w == g
	}
	return false
}

func diff(path string, want, got any, subset bool) error {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: want an object, got %s", path, kind(got))
		}
		keys := make([]string, 0, len(w))
		for k := range w {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			gv, present := g[k]
			if !present {
				return fmt.Errorf("%s.%s: missing", path, k)
			}
			if err := diff(path+"."+k, w[k], gv, subset); err != nil {
				return err
			}
		}
		if !subset {
			for k := range g {
				if _, present := w[k]; !present {
					return fmt.Errorf("%s.%s: unexpected", path, k)
				}
			}
		}
	case []any:
		g, ok := got.([]any)
		if !ok {
			return fmt.Errorf("%s: want an array, got %s", path, kind(got))
		}
		if len(w) != len(g) {
			return fmt.Errorf("%s: want %d elements, got %d", path, len(w), len(g))
		}
		for i := range w {
			if err := diff(fmt.Sprintf("%s[%d]", path, i), w[i], g[i], subset); err != nil {
				return err
			}
		}
	case string:
		g, ok := got.(string)
		if !ok || !sameString(w, g, subset) {
			return fmt.Errorf("%s: want %q, got %s", path, w, show(got))
		}
	case json.Number:
		g, ok := got.(json.Number)
		if !ok || w.String() != g.String() {
			return fmt.Errorf("%s: want %s, got %s", path, w, show(got))
		}
	case bool:
		g, ok := got.(bool)
		if !ok || w != g {
			return fmt.Errorf("%s: want %t, got %s", path, w, show(got))
		}
	case nil:
		if got != nil {
			return fmt.Errorf("%s: want null, got %s", path, show(got))
		}
	}
	return nil
}

func kind(v any) string {
	switch v.(type) {
	case map[string]any:
		return "an object"
	case []any:
		return "an array"
	case string:
		return "a string"
	case json.Number:
		return "a number"
	case bool:
		return "a boolean"
	case nil:
		return "null"
	}
	return fmt.Sprintf("%T", v)
}

func show(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	if len(b) > 120 {
		return string(b[:120]) + "..."
	}
	return string(b)
}

var (
	coveredMu sync.Mutex
	covered   = map[string]bool{}
)

func markCovered(file string) {
	coveredMu.Lock()
	defer coveredMu.Unlock()
	covered[file] = true
}

// Uncovered lists the index entries no RoundTrip or Request call of this test process has read, sorted.
func Uncovered(t testing.TB) []string {
	t.Helper()
	coveredMu.Lock()
	defer coveredMu.Unlock()
	var missing []string
	for _, e := range Index(t) {
		if !covered[e.File] {
			missing = append(missing, e.File)
		}
	}
	sort.Strings(missing)
	return missing
}

// RoundTrip proves that T names every field of the fixture document with the right nullability: the fixture is read
// into T with unknown keys refused, written again and compared semantically. T is the whole document.
func RoundTrip[T any](t *testing.T, file string) T {
	t.Helper()
	return roundTrip[T](t, file, jsonx.Marshal)
}

// RoundTripHTTP is [RoundTrip] of a response fixture whose data is T, inside the envelope.
func RoundTripHTTP[T any](t *testing.T, file string) T {
	t.Helper()
	return roundTrip[apierr.Response[T]](t, file, jsonx.Marshal).Data
}

// FCM is the shape of an fcm/<TYPE>.json fixture: the data map of one message with its `data` JSON string parsed.
type FCM[P any] struct {
	Data         FCMData[P] `json:"data"`
	RecipientISU string     `json:"recipient_isu"`
}

// FCMData is the typed wrapper inside the FCM data string.
type FCMData[P any] struct {
	Type    string `json:"type"`
	Payload P      `json:"payload"`
}

// RoundTripFCM is [RoundTrip] of an FCM fixture with payload P, written the way the FCM mapper writes: nulls left out.
func RoundTripFCM[P any](t *testing.T, file string) P {
	t.Helper()
	return roundTrip[FCM[P]](t, file, jsonx.MarshalOmitNull).Data.Payload
}

func roundTrip[T any](t *testing.T, file string, marshal func(any) ([]byte, error)) T {
	t.Helper()
	markCovered(file)
	want := Read(t, file)
	var v T
	if err := jsonx.UnmarshalStrict(want, &v); err != nil {
		t.Fatalf("%s: decode: %v", file, err)
	}
	got, err := marshal(v)
	if err != nil {
		t.Fatalf("%s: encode: %v", file, err)
	}
	if err := Equal(want, got); err != nil {
		t.Fatalf("%s: round trip differs: %v", file, err)
	}
	return v
}

// Request reads a requests/<Type>.json fixture, what a released client sends, with the request reader and checks
// that every member the client sent arrived in T.
func Request[T any](t *testing.T, file string) T {
	t.Helper()
	markCovered(file)
	want := Read(t, file)
	var v T
	if err := jsonx.Unmarshal(want, &v); err != nil {
		t.Fatalf("%s: decode: %v", file, err)
	}
	got, err := jsonx.Marshal(v)
	if err != nil {
		t.Fatalf("%s: encode: %v", file, err)
	}
	if err := Covers(want, got); err != nil {
		t.Fatalf("%s: a field the client sends is not read: %v", file, err)
	}
	return v
}
