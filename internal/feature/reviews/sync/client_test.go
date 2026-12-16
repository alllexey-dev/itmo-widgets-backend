package reviewsync

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

type reply struct {
	status int
	body   string
	etag   string
	delay  time.Duration
}

type seenRequest struct {
	path, userAgent, accept, ifNoneMatch string
}

// fakeReviewsServer is the Reviews project: a reply per path, 404 otherwise.
type fakeReviewsServer struct {
	mu      sync.Mutex
	replies map[string]reply
	seen    []seenRequest
	server  *httptest.Server
}

func newFakeReviewsServer(t *testing.T) (*fakeReviewsServer, *HTTPClient) {
	f := &fakeReviewsServer{replies: map[string]reply{}}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seen = append(f.seen, seenRequest{r.URL.Path, r.Header.Get("User-Agent"), r.Header.Get("Accept"), r.Header.Get("If-None-Match")})
		rep, ok := f.replies[r.URL.Path]
		f.mu.Unlock()
		if !ok {
			rep = reply{status: 404}
		}
		if rep.delay > 0 {
			select {
			case <-time.After(rep.delay):
			case <-r.Context().Done():
				return
			}
		}
		if rep.etag != "" {
			w.Header().Set("ETag", rep.etag)
		}
		w.WriteHeader(rep.status)
		_, _ = w.Write([]byte(rep.body))
	}))
	t.Cleanup(f.server.Close)
	c, err := NewHTTPClient(config.ReviewsSync{
		Enabled: true, BaseURL: f.server.URL + "/", ConnectTimeout: time.Second, RequestTimeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

func (f *fakeReviewsServer) set(path string, r reply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies[path] = r
}

func (f *fakeReviewsServer) requests() []seenRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seenRequest{}, f.seen...)
}

func ptr[T any](v T) *T { return &v }

func failureOf(t *testing.T, err error) *Failure {
	t.Helper()
	var f *Failure
	if !errors.As(err, &f) {
		t.Fatalf("error = %v, want a *Failure", err)
	}
	return f
}

func TestRegistryMergesBothNameMapsIntoUniqueISUIDsAndSendsTheStoredETagOnlyWhenPresent(t *testing.T) {
	f, c := newFakeReviewsServer(t)
	ctx := context.Background()
	f.set("/registry", reply{status: 200, etag: `"v2"`, body: `
		{"original": {"Иванов И. И.": 100003, "Петров П. П.": 100001, "Локальный": 12},
		 "normalized": {"иванов и и": 100003, "сидоров с с": 100002},
		 "insights": {"ignored": true}, "extra": 1}`})

	got, err := c.Registry(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := Registry{ETag: ptr(`"v2"`), TeacherIDs: []int64{100001, 100002, 100003}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("registry = %+v, want %+v", got, want)
	}
	if seen := f.requests(); !reflect.DeepEqual(seen, []seenRequest{{"/registry", UserAgent, "application/json", ""}}) {
		t.Fatalf("seen = %+v", seen)
	}

	f.set("/registry", reply{status: 304, etag: `"v2"`})
	got, err = c.Registry(ctx, ptr(`"v2"`))
	if err != nil || !got.NotModified {
		t.Fatalf("registry = %+v, %v; want not modified", got, err)
	}
	last := f.requests()[1]
	if last.ifNoneMatch != `"v2"` || last.userAgent != UserAgent {
		t.Fatalf("last = %+v", last)
	}
}

func TestTeacherCommentsAreTrimmedWithoutNULAndBlankTextsAndNonWebLinksAreDropped(t *testing.T) {
	f, c := newFakeReviewsServer(t)
	ctx := context.Background()
	f.set("/teacher/100123", reply{status: 200, body: `
		{"id": 100123, "name": "  Иванов Иван  ", "comments": [
		  {"id": 1, "date": " 12:18 25.01.2025 ", "text": "  Хороший\u0000 преподаватель  ",
		   "subject": {"title": " Математика "}, "source": {"title": " Канал ", "link": " https://t.me/example/1 "}},
		  {"id": 2, "date": "", "text": "   ", "subject": {"title": "Физика"}, "source": {"title": "Канал"}},
		  {"id": 3, "text": "Без даты", "subject": {"title": "  "}, "source": {"title": "Таблица", "link": "javascript:alert(1)"}},
		  {"id": 4, "date": "до 2024", "text": "Старый", "source": {"link": "ftp://example.org/file"}}
		]}`})

	got, err := c.Teacher(ctx, 100123)
	if err != nil {
		t.Fatal(err)
	}
	want := &Teacher{ID: 100123, Name: "Иванов Иван", Comments: []Comment{
		{ID: 1, DateRaw: "12:18 25.01.2025", Text: "Хороший преподаватель", SubjectTitle: ptr("Математика"), SourceTitle: ptr("Канал"), SourceLink: ptr("https://t.me/example/1")},
		{ID: 3, DateRaw: "", Text: "Без даты", SourceTitle: ptr("Таблица")},
		{ID: 4, DateRaw: "до 2024", Text: "Старый"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("teacher = %+v, want %+v", got, want)
	}
	if seen := f.requests(); !reflect.DeepEqual(seen, []seenRequest{{"/teacher/100123", UserAgent, "application/json", ""}}) {
		t.Fatalf("seen = %+v", seen)
	}

	f.set("/teacher/100124", reply{status: 200, body: `{"id": 100124, "name": " ", "comments": []}`})
	got, err = c.Teacher(ctx, 100124)
	if err != nil || !reflect.DeepEqual(got, &Teacher{ID: 100124, Name: "#100124", Comments: []Comment{}}) {
		t.Fatalf("teacher = %+v, %v", got, err)
	}
}

func TestAnUnknownTeacherIsNil(t *testing.T) {
	_, c := newFakeReviewsServer(t)
	got, err := c.Teacher(context.Background(), 100404)
	if err != nil || got != nil {
		t.Fatalf("teacher = %+v, %v; want nil", got, err)
	}
}

func TestServerErrorsAndRateLimitsFailWithTheHTTPStatus(t *testing.T) {
	f, c := newFakeReviewsServer(t)
	ctx := context.Background()
	for _, status := range []int{500, 429} {
		f.set("/teacher/100123", reply{status: status, body: "synthetic upstream content"})
		_, err := c.Teacher(ctx, 100123)
		failure := failureOf(t, err)
		if failure.Category != HTTP || failure.Status != status || failure.Summary() != "HTTP "+strconv.Itoa(status)+" /teacher/100123" {
			t.Fatalf("failure = %+v %q", failure, failure.Summary())
		}
	}
	f.set("/registry", reply{status: 503})
	_, err := c.Registry(ctx, nil)
	if s := failureOf(t, err).Summary(); s != "HTTP 503 /registry" {
		t.Fatalf("summary = %q", s)
	}
}

func TestMalformedBodiesForeignTeachersCommentsWithoutIDAndAnEmptyRegistryAreMappingFailures(t *testing.T) {
	f, c := newFakeReviewsServer(t)
	ctx := context.Background()
	f.set("/registry", reply{status: 200, body: "{not json"})
	_, err := c.Registry(ctx, nil)
	if s := failureOf(t, err).Summary(); s != "MAPPING /registry" {
		t.Fatalf("summary = %q", s)
	}
	for _, empty := range []string{`{"original": {}, "normalized": {}}`, `{"original": {"Локальный": 12}}`, `{}`} {
		f.set("/registry", reply{status: 200, body: empty})
		_, err := c.Registry(ctx, nil)
		if s := failureOf(t, err).Summary(); s != "MAPPING /registry empty" {
			t.Fatalf("%s: summary = %q", empty, s)
		}
	}
	for _, body := range []string{
		`{"id": 100999, "name": "Другой", "comments": []}`,
		`{"id": 100123, "name": "Иванов", "comments": [{"text": "Без id"}]}`,
		`{"id": 100123, "name": "Иванов"}`,
		`[]`,
	} {
		f.set("/teacher/100123", reply{status: 200, body: body})
		_, err := c.Teacher(ctx, 100123)
		failure := failureOf(t, err)
		if failure.Category != Mapping || failure.Summary() != "MAPPING /teacher/100123" {
			t.Fatalf("%s: failure = %q", body, failure.Summary())
		}
	}
}

func TestAResponseSlowerThanTheRequestTimeoutIsANetworkFailure(t *testing.T) {
	f, c := newFakeReviewsServer(t)
	f.set("/teacher/100123", reply{status: 200, body: `{"id": 100123, "name": "Иванов", "comments": []}`, delay: time.Second})
	_, err := c.Teacher(context.Background(), 100123)
	failure := failureOf(t, err)
	if failure.Category != Network || failure.Summary() != "NETWORK /teacher/100123" {
		t.Fatalf("failure = %q", failure.Summary())
	}
}

func TestNetworkCallsCannotRunInsideAnActiveTransaction(t *testing.T) {
	f, c := newFakeReviewsServer(t)
	err := pgtest.New(t).InTx(context.Background(), func(ctx context.Context) error {
		if _, err := c.Registry(ctx, nil); !errors.Is(err, ErrInTransaction) {
			t.Errorf("registry: %v", err)
		}
		if _, err := c.Teacher(ctx, 100123); !errors.Is(err, ErrInTransaction) {
			t.Errorf("teacher: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.requests()) != 0 {
		t.Fatal("a request went out inside a transaction")
	}
}

func TestWebLinks(t *testing.T) {
	for link, want := range map[string]bool{
		"https://t.me/example/1": true, "HTTP://example.org": true, "http://example.org:8080/a?b=c#d": true,
		"javascript:alert(1)": false, "ftp://example.org/file": false, "https://": false, "https:///path": false,
		"https://example.org/a b": false, "https://exa_mple.org/": false, "//example.org": false, "example.org": false,
	} {
		if got := isWebLink(link); got != want {
			t.Errorf("isWebLink(%q) = %v, want %v", link, got, want)
		}
	}
}

func TestADateWithTimeKeepsOnlyTheDateAndABeforeYearOnlyTheYear(t *testing.T) {
	on, before := parseDate("12:18 25.01.2025")
	if on == nil || on.String() != "2025-01-25" || before != nil {
		t.Fatalf("parse = %v %v", on, before)
	}
	on, before = parseDate("1:15 07.07.2026")
	if on == nil || on.String() != "2026-07-07" || before != nil {
		t.Fatalf("parse = %v %v", on, before)
	}
	on, before = parseDate("до 2024")
	if on != nil || before == nil || *before != 2024 {
		t.Fatalf("parse = %v %v", on, before)
	}
	for _, raw := range []string{"", "вчера", "12:18 31.02.2025", "25.01.2025"} {
		if on, before := parseDate(raw); on != nil || before != nil {
			t.Errorf("parse(%q) = %v %v, want neither", raw, on, before)
		}
	}
}
