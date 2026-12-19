package links

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/outbound"
)

const sampleSheetID = "synthetic_Sheet-123"

// Fakes only the transport: exercise the real outbound cap, redirect policy and context propagation.
type sheetRoundTrip func(*http.Request) (*http.Response, error)

func (f sheetRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func sheetClient(t *testing.T, run sheetRoundTrip) *outbound.Client {
	t.Helper()
	return outbound.New(outbound.Options{
		ConnectTimeout: sheetMatchTimeout, Timeout: sheetMatchTimeout, MaxBody: sheetMaxBytes,
		Redirects: outbound.RedirectNever,
		Transport: sheetRoundTrip(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.User != nil ||
				req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" || req.Header.Get("Referer") != "" {
				t.Fatal("request was not an anonymous HTTPS GET")
			}
			deadline, ok := req.Context().Deadline()
			if !ok || time.Until(deadline) > sheetMatchTimeout {
				t.Fatal("request had no bounded deadline")
			}
			resp, err := run(req)
			if resp != nil {
				resp.Request = req
				resp.Header.Set("Set-Cookie", "synthetic=secret; Path=/")
			}
			return resp, err
		}),
	})
}

func sheetResponse(code int, media, content string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {media}}, Body: io.NopCloser(strings.NewReader(content))}
}

func sheetRedirect(location string) *http.Response {
	response := sheetResponse(307, "", "")
	response.Header.Set("Location", location)
	return response
}

func tabHTML(gid string) string {
	return `items.push({name: "A \"sheet\"", pageUrl: "https://ignored.invalid/", gid: "` + gid + `"});`
}

func TestSheetMatchFetchesOnlyTheListedGIDsAndCombinesTheCSVs(t *testing.T) {
	const shard = "doc-10-88-sheets.googleusercontent.com"
	const path = "/spreadsheets/d/" + sampleSheetID
	n := 0
	var deadline time.Time
	c := sheetClient(t, func(req *http.Request) (*http.Response, error) {
		n++
		actual, _ := req.Context().Deadline()
		if n == 1 {
			deadline = actual
		} else if !actual.Equal(deadline) {
			t.Fatal("each hop must share the workbook deadline")
		}
		switch {
		case req.URL.Host == "docs.google.com" && req.URL.RequestURI() == path+"/htmlview":
			return sheetResponse(200, "text/html", tabHTML("0")+tabHTML("0")+tabHTML("524215")), nil
		case req.URL.Host == "docs.google.com" && req.URL.RequestURI() == path+"/export?format=csv&gid=0":
			return sheetRedirect("https://" + shard + "/export/abc"), nil
		case req.URL.Host == shard && req.URL.RequestURI() == "/export/abc":
			return sheetResponse(200, "text/csv; charset=utf-8", "ИСУ\n310001\n310002\n310003\n"), nil
		case req.URL.Host == "docs.google.com" && req.URL.RequestURI() == path+"/export?format=csv&gid=524215":
			return sheetResponse(200, "text/csv", "310003\n310004\n310005\n"), nil
		default:
			t.Fatal("unexpected target")
			return nil, nil
		}
	})
	results := fetchSheetMatchWith(t.Context(), c, sampleSheetID, []matchFlow{sheetFlow(1, 1, 310001, 5)})
	if n != 4 {
		t.Fatalf("%d requests, want 4", n)
	}
	assertSheetResult(t, results[1], "STRONG", 5, 5, 5, true)
}

func TestSheetMatchRejectsAnUnparsedIDBeforeAnyRequest(t *testing.T) {
	c := sheetClient(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("unparsed ID was fetched")
		return nil, nil
	})
	flows := []matchFlow{sheetFlow(1, 1, 310001, 5)}
	for _, id := range []string{"", "https://example.invalid/", "/../abc", "id?gid=3", "id#gid=3", "a%2fb", strings.Repeat("x", 129)} {
		for _, option := range fetchSheetMatchWith(t.Context(), c, id, flows) {
			assertSheetUnknown(t, option, "NOT_GOOGLE")
		}
	}
}

func TestSheetMatchRejectsRedirectsOutsideSheetHostsAndPaths(t *testing.T) {
	for _, target := range []string{
		"http://docs.google.com/spreadsheets/d/" + sampleSheetID + "/export",
		"https://accounts.google.com.evil.invalid/",
		"https://docs.google.com@elsewhere.invalid/",
		"https://name:pw@doc-1-sheets.googleusercontent.com/export/a",
		"//docs.google.com:8443/spreadsheets/d/" + sampleSheetID + "/export",
		"https://evil.googleusercontent.com/export/a",
		"https://doc-1-sheets.googleusercontent.com.evil.invalid/export/a",
		"https://doc-1-sheets.googleusercontent.com/elsewhere",
		"/spreadsheets/d/other/export",
		"/forms/",
		"//127.0.0.1/x",
		"file:///tmp/x",
	} {
		n := 0
		c := sheetClient(t, func(*http.Request) (*http.Response, error) {
			n++
			switch n {
			case 1:
				return sheetResponse(200, "text/html", tabHTML("0")), nil
			case 2:
				return sheetRedirect(target), nil
			default:
				t.Fatal("unauthorized redirect was followed")
				return nil, nil
			}
		})
		for _, option := range fetchSheetMatchWith(t.Context(), c, sampleSheetID, []matchFlow{sheetFlow(1, 1, 310001, 5)}) {
			assertSheetUnknown(t, option, "UNAVAILABLE")
		}
	}
}

func TestSheetMatchFailuresDiscardEarlierTabs(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		response     *http.Response
		err          error
	}{
		{"sign in", "PRIVATE", sheetRedirect("https://accounts.google.com/ServiceLogin"), nil},
		{"login page", "PRIVATE", sheetResponse(200, "text/html", "<a href='/ServiceLogin'>"), nil},
		{"forbidden", "PRIVATE", sheetResponse(403, "", ""), nil},
		{"unavailable", "UNAVAILABLE", sheetResponse(503, "", ""), nil},
		{"size status", "TOO_LARGE", sheetResponse(413, "", ""), nil},
		{"binary", "NOT_TABLE", sheetResponse(200, "application/octet-stream", "PK\x00\x01"), nil},
		{"wide row", "TOO_LARGE", sheetResponse(200, "text/csv", strings.Repeat(",", 4096)), nil},
		{"timeout", "TIMEOUT", nil, context.DeadlineExceeded},
		{"transport", "UNAVAILABLE", nil, errors.New("private upstream error")},
		{"bad CSV", "NOT_TABLE", sheetResponse(200, "text/csv", "\"not closed"), nil},
		{"not a table", "NOT_TABLE", sheetResponse(200, "text/html", "<body>Other document</body>"), nil},
		{"total bytes", "TOO_LARGE", sheetResponse(200, "text/csv", strings.Repeat("x", sheetMaxBytes)), nil},
		{"body cap", "TOO_LARGE", sheetResponse(200, "text/csv", strings.Repeat("x", sheetMaxBytes+1)), nil},
		{"cells", "TOO_LARGE", sheetResponse(200, "text/csv", strings.Repeat(",", sheetMaxCells+1)), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			c := sheetClient(t, func(*http.Request) (*http.Response, error) {
				n++
				switch n {
				case 1:
					return sheetResponse(200, "text/html", tabHTML("1")+tabHTML("2")), nil
				case 2:
					return sheetResponse(200, "text/csv", "310001\n310002\n310003\n310004\n310005\n"), nil
				default:
					return tc.response, tc.err
				}
			})
			for _, option := range fetchSheetMatchWith(t.Context(), c, sampleSheetID, []matchFlow{sheetFlow(1, 1, 310001, 5)}) {
				assertSheetUnknown(t, option, tc.reason)
			}
		})
	}
}

func TestSheetMatchBoundsTabsAndRedirects(t *testing.T) {
	flows := []matchFlow{sheetFlow(1, 1, 310001, 5)}
	calls := 0
	c := sheetClient(t, func(*http.Request) (*http.Response, error) {
		calls++
		if calls > sheetMaxRedirects+1 {
			t.Fatal("redirect loop")
		}
		return sheetRedirect("?again=1"), nil
	})
	assertSheetUnknown(t, fetchSheetMatchWith(t.Context(), c, sampleSheetID, flows)[0], "UNAVAILABLE")
	if calls != sheetMaxRedirects+1 {
		t.Fatalf("got %d requests", calls)
	}

	c = sheetClient(t, func(*http.Request) (*http.Response, error) {
		return sheetResponse(200, "text/html", strings.Repeat(tabHTML("1"), sheetMaxTabs+1)), nil
	})
	assertSheetUnknown(t, fetchSheetMatchWith(t.Context(), c, sampleSheetID, flows)[0], "TOO_LARGE")
}

func TestSheetMatchNeverFetchesAPartiallyParsedTabList(t *testing.T) {
	c := sheetClient(t, func(req *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(req.URL.Path, "/htmlview") {
			t.Fatal("fetched a partial roster")
		}
		return sheetResponse(200, "text/html", tabHTML("1")+tabHTML("malformed&gid=2")), nil
	})
	flows := []matchFlow{sheetFlow(1, 1, 310001, 5)}
	assertSheetUnknown(t, fetchSheetMatchWith(t.Context(), c, sampleSheetID, flows)[0], "NOT_TABLE")
}

func TestSheetMatchDeadlineAndMissingRostersSkipNetwork(t *testing.T) {
	c := sheetClient(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected download")
		return nil, nil
	})
	flows := []matchFlow{sheetFlow(1, 1, 310001, 5)}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assertSheetUnknown(t, fetchSheetMatchWith(ctx, c, sampleSheetID, flows)[0], "TIMEOUT")
	assertSheetUnknown(t, fetchSheetMatchWith(t.Context(), c, sampleSheetID, nil)[0], "NO_AUDIENCE")
}

func TestSheetMatchRejectsSignInInsteadOfTheTabList(t *testing.T) {
	c := sheetClient(t, func(*http.Request) (*http.Response, error) {
		return sheetResponse(200, "text/html", "<a href='/ServiceLogin'>Sign in</a>"), nil
	})
	flows := []matchFlow{sheetFlow(1, 1, 310001, 5)}
	assertSheetUnknown(t, fetchSheetMatchWith(t.Context(), c, sampleSheetID, flows)[0], "PRIVATE")
}
