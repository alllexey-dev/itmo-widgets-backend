package links

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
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
		ConnectTimeout: sheetMatchTimeout, Timeout: sheetMatchTimeout, MaxBody: sheetMaxPart,
		Redirects: outbound.RedirectNever,
		Transport: sheetRoundTrip(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.User != nil ||
				req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" || req.Header.Get("Referer") != "" {
				t.Error("request was not an anonymous HTTPS GET")
				return nil, errors.New("invalid request")
			}
			deadline, ok := req.Context().Deadline()
			if !ok || time.Until(deadline) > sheetMatchTimeout {
				t.Error("request had no bounded deadline")
				return nil, errors.New("missing deadline")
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
	var n atomic.Int32
	var deadline time.Time
	c := sheetClient(t, func(req *http.Request) (*http.Response, error) {
		n.Add(1)
		actual, _ := req.Context().Deadline()
		if req.URL.Host == "docs.google.com" && req.URL.RequestURI() == path+"/htmlview" {
			deadline = actual
			return sheetResponse(200, "text/html", tabHTML("0")+tabHTML("0")+tabHTML("524215")), nil
		}
		if !actual.Equal(deadline) {
			t.Error("each hop must share the workbook deadline")
		}
		switch {
		case req.URL.Host == "docs.google.com" && req.URL.RequestURI() == path+"/export?format=csv&gid=0":
			return sheetRedirect("https://" + shard + "/export/abc"), nil
		case req.URL.Host == shard && req.URL.RequestURI() == "/export/abc":
			return sheetResponse(200, "text/csv; charset=utf-8", "ИСУ\n310001\n310002\n310003\n"), nil
		case req.URL.Host == "docs.google.com" && req.URL.RequestURI() == path+"/export?format=csv&gid=524215":
			return sheetResponse(200, "text/csv", "310003\n310004\n310005\n"), nil
		default:
			t.Error("unexpected target")
			return nil, errors.New("unexpected target")
		}
	})
	results := fetchSheetMatchWith(t.Context(), c, sampleSheetID, []matchFlow{sheetFlow(1, 1, 310001, 5)}, nil)
	if n.Load() != 4 {
		t.Fatalf("%d requests, want 4", n.Load())
	}
	assertSheetResult(t, results[1], "STRONG", 5, 5, 5, true)
}

func TestSheetMatchFetchesTenCSVsAtATime(t *testing.T) {
	for _, count := range []int{sheetParallelTabs, sheetParallelTabs + 1} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var page strings.Builder
				for i := range count {
					page.WriteString(tabHTML(strconv.Itoa(310001 + i)))
				}
				c := sheetClient(t, func(req *http.Request) (*http.Response, error) {
					gid := req.URL.Query().Get("gid")
					if gid == "" {
						return sheetResponse(200, "text/html", page.String()), nil
					}
					// The virtual clock advances only when every download is blocked.
					select {
					case <-time.After(time.Second):
						return sheetResponse(200, "text/csv", "ИСУ\n"+gid+"\n"), nil
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
				})
				start := time.Now()
				results := fetchSheetMatchWith(t.Context(), c, sampleSheetID, []matchFlow{sheetFlow(1, 1, 310001, count)}, nil)
				want := time.Duration((count+sheetParallelTabs-1)/sheetParallelTabs) * time.Second
				if got := time.Since(start); got != want {
					t.Errorf("downloads took %v, want %v", got, want)
				}
				assertSheetResult(t, results[1], "STRONG", count, count, count, true)
			})
		})
	}
}

func TestSheetMatchCancelsOtherDownloadsOnFailure(t *testing.T) {
	for _, tc := range []struct {
		reason string
		resp   *http.Response
	}{
		{"PRIVATE", sheetResponse(403, "", "")},
		{"NOT_TABLE", sheetResponse(200, "text/csv", "\"not closed")},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var canceled atomic.Int32
				c := sheetClient(t, func(req *http.Request) (*http.Response, error) {
					switch req.URL.Query().Get("gid") {
					case "":
						var page strings.Builder
						for i := range sheetParallelTabs + 2 {
							page.WriteString(tabHTML(strconv.Itoa(i + 1)))
						}
						return sheetResponse(200, "text/html", page.String()), nil
					case "1":
						return sheetResponse(200, "text/csv", "310001\n310002\n310003\n310004\n310005\n"), nil
					case "2":
						// Fail only after tab 1 was counted and the next queued tab started.
						time.Sleep(time.Second)
						return tc.resp, nil
					case strconv.Itoa(sheetParallelTabs + 2):
						t.Error("queued export started after a failed tab")
						return nil, errors.New("unexpected tab")
					default:
						<-req.Context().Done()
						if errors.Is(req.Context().Err(), context.Canceled) {
							canceled.Add(1)
						}
						return nil, req.Context().Err()
					}
				})
				for _, option := range fetchSheetMatchWith(t.Context(), c, sampleSheetID, []matchFlow{sheetFlow(1, 1, 310001, 5)}, nil) {
					assertSheetUnknown(t, option, tc.reason)
				}
				if got := canceled.Load(); got != sheetParallelTabs-1 {
					t.Errorf("%d sibling exports canceled before return, want %d", got, sheetParallelTabs-1)
				}
			})
		})
	}
}

func TestSheetMatchSharesByteAndCellLimitsAcrossCSVs(t *testing.T) {
	const sharedTabs = 5 // each of them is within the limit of one response
	var tabs strings.Builder
	for i := range sharedTabs {
		tabs.WriteString(tabHTML(strconv.Itoa(i + 1)))
	}
	for _, tc := range []struct{ name, csv string }{
		{"bytes including htmlview", strings.Repeat("x", sheetMaxBytes/sharedTabs)},
		{"cells", strings.Repeat(strings.Repeat(",", 999)+"\n", sheetMaxCells/1000/sharedTabs+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := sheetClient(t, func(req *http.Request) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/htmlview") {
					return sheetResponse(200, "text/html", tabs.String()), nil
				}
				return sheetResponse(200, "text/csv", tc.csv), nil
			})
			for _, option := range fetchSheetMatchWith(t.Context(), c, sampleSheetID, []matchFlow{sheetFlow(1, 1, 310001, 5)}, nil) {
				assertSheetUnknown(t, option, "TOO_LARGE")
			}
		})
	}
}

func TestSheetMatchRejectsAnUnparsedIDBeforeAnyRequest(t *testing.T) {
	c := sheetClient(t, func(*http.Request) (*http.Response, error) {
		t.Error("unparsed ID was fetched")
		return nil, errors.New("unexpected download")
	})
	flows := []matchFlow{sheetFlow(1, 1, 310001, 5)}
	for _, id := range []string{"", "https://example.invalid/", "/../abc", "id?gid=3", "id#gid=3", "a%2fb", strings.Repeat("x", 129)} {
		for _, option := range fetchSheetMatchWith(t.Context(), c, id, flows, nil) {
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
		c := sheetClient(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.RequestURI() {
			case "/spreadsheets/d/" + sampleSheetID + "/htmlview":
				return sheetResponse(200, "text/html", tabHTML("0")), nil
			case "/spreadsheets/d/" + sampleSheetID + "/export?format=csv&gid=0":
				return sheetRedirect(target), nil
			default:
				t.Error("unauthorized redirect was followed")
				return nil, errors.New("unexpected redirect")
			}
		})
		for _, option := range fetchSheetMatchWith(t.Context(), c, sampleSheetID, []matchFlow{sheetFlow(1, 1, 310001, 5)}, nil) {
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
		{"body cap", "TOO_LARGE", sheetResponse(200, "text/csv", strings.Repeat("x", sheetMaxPart+1)), nil},
		{"cells", "TOO_LARGE", sheetResponse(200, "text/csv", strings.Repeat(",", sheetMaxCells+1)), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := sheetClient(t, func(req *http.Request) (*http.Response, error) {
				switch req.URL.Query().Get("gid") {
				case "":
					return sheetResponse(200, "text/html", tabHTML("1")+tabHTML("2")), nil
				case "1":
					return sheetResponse(200, "text/csv", "310001\n310002\n310003\n310004\n310005\n"), nil
				case "2":
					return tc.response, tc.err
				default:
					t.Error("unexpected tab")
					return nil, errors.New("unexpected tab")
				}
			})
			for _, option := range fetchSheetMatchWith(t.Context(), c, sampleSheetID, []matchFlow{sheetFlow(1, 1, 310001, 5)}, nil) {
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
			t.Error("redirect loop")
			return nil, errors.New("redirect loop")
		}
		return sheetRedirect("?again=1"), nil
	})
	assertSheetUnknown(t, fetchSheetMatchWith(t.Context(), c, sampleSheetID, flows, nil)[0], "UNAVAILABLE")
	if calls != sheetMaxRedirects+1 {
		t.Fatalf("got %d requests", calls)
	}

	c = sheetClient(t, func(*http.Request) (*http.Response, error) {
		return sheetResponse(200, "text/html", strings.Repeat(tabHTML("1"), sheetMaxTabs+1)), nil
	})
	assertSheetUnknown(t, fetchSheetMatchWith(t.Context(), c, sampleSheetID, flows, nil)[0], "TOO_LARGE")
}

func TestSheetMatchNeverFetchesAPartiallyParsedTabList(t *testing.T) {
	c := sheetClient(t, func(req *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(req.URL.Path, "/htmlview") {
			t.Error("fetched a partial roster")
			return nil, errors.New("unexpected download")
		}
		return sheetResponse(200, "text/html", tabHTML("1")+tabHTML("malformed&gid=2")), nil
	})
	flows := []matchFlow{sheetFlow(1, 1, 310001, 5)}
	assertSheetUnknown(t, fetchSheetMatchWith(t.Context(), c, sampleSheetID, flows, nil)[0], "NOT_TABLE")
}

func TestSheetMatchDeadlineAndMissingRostersSkipNetwork(t *testing.T) {
	c := sheetClient(t, func(*http.Request) (*http.Response, error) {
		t.Error("unexpected download")
		return nil, errors.New("unexpected download")
	})
	flows := []matchFlow{sheetFlow(1, 1, 310001, 5)}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assertSheetUnknown(t, fetchSheetMatchWith(ctx, c, sampleSheetID, flows, nil)[0], "TIMEOUT")
	assertSheetUnknown(t, fetchSheetMatchWith(t.Context(), c, sampleSheetID, nil, nil)[0], "NO_AUDIENCE")
}

func TestSheetMatchRejectsSignInInsteadOfTheTabList(t *testing.T) {
	c := sheetClient(t, func(*http.Request) (*http.Response, error) {
		return sheetResponse(200, "text/html", "<a href='/ServiceLogin'>Sign in</a>"), nil
	})
	flows := []matchFlow{sheetFlow(1, 1, 310001, 5)}
	assertSheetUnknown(t, fetchSheetMatchWith(t.Context(), c, sampleSheetID, flows, nil)[0], "PRIVATE")
}
