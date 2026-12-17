package httpx

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// Unit is the data of a route that answers no data: it is written as {}.
var Unit = struct{}{}

// OK answers 200 with data in the envelope.
func OK(w http.ResponseWriter, data any) error { return Respond(w, http.StatusOK, data) }

// Accepted answers 202 with data in the envelope (a pending pairing claim, a queued sheet rule).
func Accepted(w http.ResponseWriter, data any) error { return Respond(w, http.StatusAccepted, data) }

// Respond answers status with {"success":true,"data":<data>,"error":null}, written by jsonx.
func Respond(w http.ResponseWriter, status int, data any) error {
	body, err := jsonx.Marshal(apierr.Response[any]{Success: true, Data: data})
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", apierr.ContentTypeJSON)
	w.WriteHeader(status)
	_, _ = w.Write(body)
	return nil
}

// Raw answers 200 with v as the whole body, without the envelope (GET /api/pair/jwks).
func Raw(w http.ResponseWriter, v any) error {
	body, err := jsonx.Marshal(v)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", apierr.ContentTypeJSON)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
	return nil
}

// ReadJSON reads the request body into v with the rules of jsonx:
//   - a Content-Type that is not a JSON media type (application/json or application/*+json), or none: 415
//     "Request could not be handled", whatever the method and whether or not there is a body;
//   - an empty or unreadable body, bad JSON, a wrong type, an unknown enum value, a missing or null required field, a
//     body over the size limit: 400 invalid_request "Invalid request body";
//   - a UTF-8 byte order mark before the value is skipped; bytes that are not UTF-8 in the value are 400 as above;
//   - an *apierr.Error raised by a type's own reader (a documented rule of that body) is answered as it is.
func ReadJSON(r *http.Request, v any) error {
	if !isJSON(r.Header.Get("Content-Type")) {
		return apierr.Unhandled(http.StatusUnsupportedMediaType)
	}
	var src io.Reader = http.NoBody
	if r.Body != nil {
		src = r.Body
	}
	body := bufio.NewReader(src)
	if _, err := body.Peek(1); err != nil {
		return apierr.InvalidBody()
	}
	// Jackson skips a UTF-8 byte order mark (a .NET or PowerShell client writes one) and refuses bytes that are not
	// UTF-8; encoding/json would refuse the first and turn the second into U+FFFD.
	if bom, _ := body.Peek(3); string(bom) == "\xef\xbb\xbf" {
		_, _ = body.Discard(3)
	}
	var raw json.RawMessage
	if err := json.NewDecoder(body).Decode(&raw); err != nil || !utf8.Valid(raw) {
		return apierr.InvalidBody()
	}
	if err := jsonx.Unmarshal(raw, v); err != nil {
		var own *apierr.Error
		if errors.As(err, &own) {
			return own
		}
		return apierr.InvalidBody()
	}
	return nil
}

func isJSON(contentType string) bool {
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	return media == "application/json" || (strings.HasPrefix(media, "application/") && strings.HasSuffix(media, "+json"))
}

// PathInt is a path segment read as a decimal 32-bit integer. A value that is not one is 400 "Invalid request
// parameter".
func PathInt(r *http.Request, name string) (int, error) {
	n, err := strconv.ParseInt(r.PathValue(name), 10, 32)
	if err != nil {
		return 0, apierr.InvalidParameter()
	}
	return int(n), nil
}

// PathInt64 is a path segment read as a decimal 64-bit integer.
func PathInt64(r *http.Request, name string) (int64, error) {
	n, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		return 0, apierr.InvalidParameter()
	}
	return n, nil
}

// PathUUID is a path segment read as a canonical UUID (client.ParseUUID). Anything else is 400 "Invalid request
// parameter".
func PathUUID(r *http.Request, name string) (uuid.UUID, error) {
	id, ok := client.ParseUUID(r.PathValue(name))
	if !ok {
		return uuid.Nil, apierr.InvalidParameter()
	}
	return id, nil
}

// Query is an optional query parameter: nil when it is absent. Of a repeated parameter the first value wins.
func Query(r *http.Request, name string) *string {
	values, ok := r.URL.Query()[name]
	if !ok || len(values) == 0 {
		return nil
	}
	return &values[0]
}

// RequiredQuery is a query parameter that must be present; without it the answer is 400 invalid_request "Request
// could not be handled".
func RequiredQuery(r *http.Request, name string) (string, error) {
	v := Query(r, name)
	if v == nil {
		return "", apierr.Unhandled(http.StatusBadRequest)
	}
	return *v, nil
}

// QueryInt is an optional Int query parameter. An absent or empty one is nil; a value that is not an Int is 400
// "Invalid request parameter".
func QueryInt(r *http.Request, name string) (*int, error) {
	v := Query(r, name)
	if v == nil || *v == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(*v, 10, 32)
	if err != nil {
		return nil, apierr.InvalidParameter()
	}
	i := int(n)
	return &i, nil
}

// QueryInt64 is an optional Long query parameter.
func QueryInt64(r *http.Request, name string) (*int64, error) {
	v := Query(r, name)
	if v == nil || *v == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(*v, 10, 64)
	if err != nil {
		return nil, apierr.InvalidParameter()
	}
	return &n, nil
}

// QueryDate is an optional LocalDate query parameter in ISO form (2026-10-05).
func QueryDate(r *http.Request, name string) (*jsonx.LocalDate, error) {
	v := Query(r, name)
	if v == nil || *v == "" {
		return nil, nil
	}
	d, err := jsonx.ParseLocalDate(*v)
	if err != nil {
		return nil, apierr.InvalidParameter()
	}
	return &d, nil
}

// QueryEnum is an optional enum query parameter; names are case-sensitive, as on the wire.
func QueryEnum[T ~string](r *http.Request, name string, values []string) (*T, error) {
	v := Query(r, name)
	if v == nil || *v == "" {
		return nil, nil
	}
	for _, allowed := range values {
		if *v == allowed {
			t := T(*v)
			return &t, nil
		}
	}
	return nil, apierr.InvalidParameter()
}
