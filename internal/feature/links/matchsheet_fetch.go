package links

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/outbound"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	sheetMatchTimeout = 15 * time.Second
	sheetMaxBytes     = 32 << 20 // htmlview and all CSVs together
	sheetMaxPart      = 8 << 20  // one response: up to sheetParallelTabs of them are in memory
	sheetMaxCells     = 2_000_000
	sheetMaxTabs      = 100
	sheetParallelTabs = 10
	sheetMaxRedirects = 5
)

var (
	// Same public htmlview format and export shards as sheet-analyzer/sheet_analyzer/download.py.
	// Only read numeric gids. Never follow a pageUrl or a URL supplied by a user or a cell.
	sheetTab   = regexp.MustCompile(`items\.push\(\{\s*name:\s*"(?:[^"\\]|\\.)*",\s*pageUrl:\s*"(?:[^"\\]|\\.)*",\s*gid:\s*"([0-9]{1,12})"`)
	sheetShard = regexp.MustCompile(`^doc-[a-z0-9-]+-sheets\.googleusercontent\.com$`)
	sheetHTTP  = outbound.New(outbound.Options{
		ConnectTimeout: sheetMatchTimeout, Timeout: sheetMatchTimeout, MaxBody: sheetMaxPart,
		Redirects: outbound.RedirectNever,
	})
)

// fetchSheetMatch is the only network boundary of a match. Its input is the parsed ID from
// GoogleSheetID, not a URL; the transport has neither session cookies nor a proxy.
func fetchSheetMatch(ctx context.Context, sheetID string, flows []matchFlow, students []ports.FlowMember) []wire.LinkMatchOption {
	return fetchSheetMatchWith(ctx, sheetHTTP, sheetID, flows, students)
}

func fetchSheetMatchWith(ctx context.Context, client *outbound.Client, sheetID string, flows []matchFlow,
	students []ports.FlowMember) []wire.LinkMatchOption {
	ctx, cancel := context.WithTimeout(ctx, sheetMatchTimeout)
	defer cancel()
	rosters := makeSheetRosters(flows, students)
	if len(rosters.own.known) == 0 {
		return rosters.options(sheetPeople{}, "NO_AUDIENCE")
	}
	if !sheetIDPattern.MatchString(sheetID) {
		return rosters.options(sheetPeople{}, "NOT_GOOGLE")
	}
	var remaining atomic.Int64
	remaining.Store(sheetMaxBytes)
	base := "/spreadsheets/d/" + sheetID + "/"
	page, reason := fetchSheetPart(ctx, client, base+"htmlview", "", &remaining)
	if reason != "" {
		return rosters.options(sheetPeople{}, reason)
	}
	tabs := sheetTab.FindAllSubmatch(page, sheetMaxTabs+1)
	switch {
	case len(tabs) == 0:
		return rosters.options(sheetPeople{}, sheetPageReason(page))
	case len(tabs) > sheetMaxTabs:
		return rosters.options(sheetPeople{}, "TOO_LARGE")
	case bytes.Count(page, []byte("items.push({")) != len(tabs):
		// If Google changes part of the list, never silently match only the readable tabs.
		return rosters.options(sheetPeople{}, "NOT_TABLE")
	}

	// Queue only IDs. Each worker holds at most one CSV until it is parsed.
	gids := make(chan string, len(tabs))
	seen := make(map[string]bool)
	for _, tab := range tabs {
		gid := string(tab[1])
		if !seen[gid] {
			seen[gid] = true
			gids <- gid
		}
	}
	close(gids)

	// Only downloads overlap. Keep one cell budget and one set of people.
	var parse sync.Mutex
	people := sheetPeople{numbers: make(map[int]bool), names: make(map[string]bool)}
	cells := sheetMaxCells
	accept := func(data []byte, failure string) bool {
		parse.Lock()
		defer parse.Unlock()
		if reason != "" {
			return false
		}
		if failure == "" {
			failure = people.addTab(ctx, data, rosters, &cells)
		}
		if failure != "" {
			reason = failure
			cancel()
			return false
		}
		return true
	}

	var workers sync.WaitGroup
	for range min(sheetParallelTabs, len(gids)) {
		workers.Go(func() {
			for gid := range gids {
				data, failure := fetchSheetPart(ctx, client, base+"export", "format=csv&gid="+gid, &remaining)
				if !accept(data, failure) {
					return
				}
			}
		})
	}
	workers.Wait()
	// A partial workbook could fit the wrong flow. Discard its counts too.
	if reason != "" {
		return rosters.options(sheetPeople{}, reason)
	}
	if ctx.Err() != nil {
		return rosters.options(sheetPeople{}, "TIMEOUT")
	}
	return rosters.options(people, "")
}

func sheetPageReason(data []byte) string {
	if bytes.Contains(data, []byte("ServiceLogin")) || bytes.Contains(data, []byte("accounts.google.com/signin")) {
		return "PRIVATE"
	}
	return "NOT_TABLE"
}

// Each hop is an independent GET. Never forward cookies, authorization or a referrer.
// The caller sees only fixed reason codes, never an upstream URL, error or response.
func fetchSheetPart(ctx context.Context, client *outbound.Client, path, query string, remaining *atomic.Int64) ([]byte, string) {
	target := &url.URL{Scheme: "https", Host: "docs.google.com", Path: path, RawQuery: query}
	for hop := 0; hop <= sheetMaxRedirects; hop++ {
		if ctx.Err() != nil {
			return nil, "TIMEOUT"
		}
		resp, err := client.Send(ctx, outbound.Request{
			URL: target, ReadBody: func(status int) bool { return status == http.StatusOK },
		})
		if err != nil {
			var failure *outbound.Failure
			if ctx.Err() != nil || errors.As(err, &failure) && failure.Timeout() {
				return nil, "TIMEOUT"
			}
			return nil, "UNAVAILABLE"
		}
		switch resp.Status {
		case http.StatusOK:
			if resp.BodyState == outbound.BodyTooLarge || remaining.Add(-int64(len(resp.Body))) < 0 {
				return nil, "TOO_LARGE"
			}
			if query != "" {
				media, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
				switch strings.ToLower(strings.TrimSpace(media)) {
				case "text/csv", "text/plain", "application/octet-stream", "application/vnd.ms-excel":
				default:
					return nil, sheetPageReason(resp.Body)
				}
			}
			return resp.Body, ""
		case 301, 302, 303, 307, 308:
			next, ok := outbound.Resolve(target, resp.Header.Get("Location"))
			if !ok || next.Scheme != "https" || next.User != nil {
				return nil, "UNAVAILABLE"
			}
			host := strings.ToLower(next.Host)
			switch {
			case host == "accounts.google.com", strings.Contains(next.Path, "/ServiceLogin"):
				return nil, "PRIVATE"
			case host == "docs.google.com" && next.EscapedPath() == path:
			case query != "" && sheetShard.MatchString(host) && strings.HasPrefix(next.EscapedPath(), "/export/"):
			default:
				return nil, "UNAVAILABLE"
			}
			target = next
		case http.StatusUnauthorized, http.StatusForbidden:
			return nil, "PRIVATE"
		case http.StatusRequestEntityTooLarge:
			return nil, "TOO_LARGE"
		default:
			return nil, "UNAVAILABLE"
		}
	}
	return nil, "UNAVAILABLE"
}
