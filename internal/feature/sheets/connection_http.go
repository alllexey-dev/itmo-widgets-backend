package sheets

import (
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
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
func phone(fn func(*http.Request, uuid.UUID) (any, error)) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := auth.Require(r.Context())
		if err != nil {
			return err
		}
		if !p.IsBearer() {
			return apierr.Denied()
		}
		if r.Method != http.MethodDelete && r.URL.RawQuery != "" {
			return apierr.InvalidParameter()
		}
		if r.Method != http.MethodPut && r.ContentLength != 0 {
			return apierr.InvalidBody()
		}
		out, err := fn(r, p.UserID)
		if err != nil {
			return err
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

func (s *store) connectionsHTTP(r *http.Request, owner uuid.UUID) (any, error) {
	return s.connections(r.Context(), owner)
}

func (s *service) setSyncHTTP(r *http.Request, owner uuid.UUID) (any, error) {
	n, err := connectionBody(r)
	if err != nil {
		return nil, err
	}
	enabled := n.get("enabled")
	if !only(n, "enabled", "generation") || enabled == nil || enabled.kind != kindBool {
		return nil, apierr.InvalidBody()
	}
	req := wire.SheetSyncRequest{Enabled: enabled.bool}
	if g := n.get("generation"); g != nil && !g.isNull() {
		id, ok := nonzeroUUID(g)
		if !ok {
			return nil, apierr.InvalidBody()
		}
		req.Generation = &id
	}
	return s.setSync(r.Context(), owner, req)
}

func (s *service) editEntryHTTP(r *http.Request, owner uuid.UUID) (any, error) {
	id, err := httpx.PathInt64(r, "subjectId")
	period := r.PathValue("periodKey")
	if err != nil || id < 1 || !connectionPeriod.MatchString(period) {
		return nil, apierr.InvalidParameter()
	}
	entry := wire.SheetConnectionEntry{SubjectID: id, PeriodKey: period}
	var generation uuid.UUID
	var ok bool
	if r.Method == http.MethodDelete {
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(q) != 2 || len(q["generation"]) != 1 || len(q["updatedAt"]) != 1 {
			return nil, apierr.InvalidParameter()
		}
		generation, ok = client.ParseUUID(q.Get("generation"))
		entry.UpdatedAt, err = strconv.ParseInt(q.Get("updatedAt"), 10, 64)
		if !ok || generation == uuid.Nil || err != nil {
			return nil, apierr.InvalidParameter()
		}
	} else {
		n, err := connectionBody(r)
		if err != nil {
			return nil, err
		}
		if !only(n, "generation", "updatedAt", "connection") {
			return nil, apierr.InvalidBody()
		}
		generation, ok = nonzeroUUID(n.get("generation"))
		if !ok {
			return nil, apierr.InvalidBody()
		}
		entry.UpdatedAt, ok = n.get("updatedAt").int64Value()
		if !ok {
			return nil, apierr.InvalidBody()
		}
		entry.Connection, ok = connectionJSON(n.get("connection"))
		if !ok {
			return nil, apierr.InvalidBody()
		}
	}
	return s.editEntry(r.Context(), owner, generation, entry)
}
