package connections

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
)

const maxDeliveryBody = 24 << 10

// Unlike ordinary forwards-compatible DTOs, an offer must contain exactly the agreed fields.
// Never pass a decoder error (which can include private inputs) through to the log or caller.
func readDelivery(r *http.Request, target any, keys ...string) error {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		return apierr.Unhandled(http.StatusUnsupportedMediaType)
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxDeliveryBody+1))
	if err != nil || len(data) > maxDeliveryBody || !utf8.Valid(data) || !deliveryObject(data, keys...) || json.Unmarshal(data, target) != nil {
		return apierr.InvalidBody()
	}
	return nil
}

// Fixed depth: one object with scalar fields, a string array and optionally one ItmoSession.
// Token keys are decoded first, so an escaped spelling cannot hide a duplicate.
func deliveryObject(data []byte, keys ...string) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || !slices.Contains(keys, key) || seen[key] {
			return false
		}
		seen[key] = true
		var raw json.RawMessage
		if d.Decode(&raw) != nil || bytes.Equal(raw, []byte("null")) {
			return false
		}
		switch key {
		case "pairingId", "deliveryId":
			var text string
			if json.Unmarshal(raw, &text) != nil {
				return false
			}
			if id, ok := client.ParseUUID(text); !ok || id == uuid.Nil {
				return false
			}
		case "version", "expectedVersion":
			n, err := strconv.ParseInt(string(raw), 10, 64)
			if err != nil || n < 0 || (key == "version" && n == 0) {
				return false
			}
		case "expectedApprovedAt", "expiresAt":
			var text string
			if json.Unmarshal(raw, &text) != nil || !deliveryInstant.MatchString(text) {
				return false
			}
		case "itmo":
			if !deliveryObject(raw, "sid", "expiresAt") {
				return false
			}
		}
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || len(seen) != len(keys) {
		return false
	}
	_, err = d.Token()
	return err == io.EOF
}

// UTC with at most PostgreSQL's microsecond precision, never floating Unix seconds.
var deliveryInstant = whole(`[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,6})?Z`)
