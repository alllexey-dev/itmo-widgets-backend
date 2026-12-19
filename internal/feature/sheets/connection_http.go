package sheets

import (
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const connectionPath = "/api/sheets/connections"

func connectionRoutes(r *httpx.Router, s *service) {
	r.Handle("GET "+connectionPath, phone(s.st.connectionsHTTP))
	r.Handle("PUT "+connectionPath+"/sync", phone(s.setSyncHTTP))
	r.Handle("PUT "+connectionPath+"/{subjectId}/{periodKey}", phone(s.editEntryHTTP))
	r.Handle("DELETE "+connectionPath+"/{subjectId}/{periodKey}", phone(s.editEntryHTTP))
}

// Check again at the handler: connection route policy operates on the original
// path whereas the router may also recognize an escaped path segment.
func phone(fn func(*http.Request, uuid.UUID) (wire.SheetConnections, error)) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := auth.Require(r.Context())
		if err != nil {
			return err
		}
		if !p.IsBearer() {
			return apierr.Denied()
		}
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			return apierr.InvalidParameter()
		}
		if r.Method != http.MethodPut && r.ContentLength != 0 {
			return apierr.InvalidBody()
		}
		out, err := fn(r, p.UserID)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		if out.Generation != nil {
			w.Header().Set("ETag", syncVersion{*out.Generation, out.Revision}.etag())
		}
		return httpx.OK(w, out)
	}
}

// Unlike the general wire reader, sync must reject duplicate keys, coercions
// and trailing input. Never echo a parser message or an offending field.
func connectionBody(r *http.Request) (*node, error) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return nil, apierr.Unhandled(http.StatusUnsupportedMediaType)
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxConnectionBytes+1))
	if err != nil || len(data) > maxConnectionBytes || !utf8.Valid(data) {
		return nil, apierr.InvalidBody()
	}
	n, err := parseStrict(data)
	if err != nil {
		return nil, apierr.InvalidBody()
	}
	return n, nil
}

func (s *store) connectionsHTTP(r *http.Request, owner uuid.UUID) (wire.SheetConnections, error) {
	return s.connections(r.Context(), owner)
}

func (s *service) setSyncHTTP(r *http.Request, owner uuid.UUID) (wire.SheetConnections, error) {
	n, err := connectionBody(r)
	if err != nil {
		return wire.SheetConnections{}, err
	}
	enabled := n.get("enabled")
	if !only(n, "enabled", "generation") || enabled == nil || enabled.kind != kindBool {
		return wire.SheetConnections{}, apierr.InvalidBody()
	}
	req := wire.SheetSyncRequest{Enabled: enabled.bool}
	if g := n.get("generation"); g != nil && !g.isNull() {
		id, ok := nonzeroUUID(g)
		if !ok {
			return wire.SheetConnections{}, apierr.InvalidBody()
		}
		req.Generation = &id
	}
	return s.setSync(r.Context(), owner, req)
}

func (v syncVersion) etag() string {
	return `"` + v.generation.String() + ":" + strconv.FormatInt(v.revision, 10) + `"`
}

// Require a single strong tag in the exact form we issue. No weak tags, wildcards,
// alternative spellings, lists or duplicate header lines.
func ifMatch(r *http.Request) (syncVersion, bool) {
	values := r.Header.Values("If-Match")
	if len(values) != 1 {
		return syncVersion{}, false
	}
	generation, revision, found := strings.Cut(strings.Trim(values[0], `"`), ":")
	id, ok := client.ParseUUID(generation)
	n, err := strconv.ParseInt(revision, 10, 64)
	v := syncVersion{id, n}
	return v, found && ok && id != uuid.Nil && err == nil && n >= 0 && v.etag() == values[0]
}

func (s *service) editEntryHTTP(r *http.Request, owner uuid.UUID) (wire.SheetConnections, error) {
	id, err := httpx.PathInt64(r, "subjectId")
	period := r.PathValue("periodKey")
	expected, ok := ifMatch(r)
	if !ok || err != nil || id < 1 || !connectionPeriod.MatchString(period) {
		return wire.SheetConnections{}, apierr.InvalidParameter()
	}
	entry := wire.SheetConnectionEntry{SubjectID: id, PeriodKey: period}
	if r.Method == http.MethodPut {
		n, err := connectionBody(r)
		if err != nil {
			return wire.SheetConnections{}, err
		}
		if !only(n, "connection") {
			return wire.SheetConnections{}, apierr.InvalidBody()
		}
		entry.Connection, ok = connectionJSON(n.get("connection"))
		if !ok {
			return wire.SheetConnections{}, apierr.InvalidBody()
		}
	}
	return s.editEntry(r.Context(), owner, expected, entry)
}
