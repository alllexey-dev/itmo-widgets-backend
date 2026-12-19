package wire

import (
	"encoding/json"

	"github.com/google/uuid"
)

// SheetConnections is one owner's complete snapshot. Without an opt-in the
// generation is nil, revision is zero and entries is empty.
type SheetConnections struct {
	Enabled    bool                   `json:"enabled"`
	Generation *uuid.UUID             `json:"generation"`
	Revision   int64                  `json:"revision"`
	Entries    []SheetConnectionEntry `json:"entries"`
}

// The versioned payload stays opaque here; sheets validates every field before storage.
type SheetConnectionEntry struct {
	SubjectID  int64           `json:"subjectId"`
	PeriodKey  string          `json:"periodKey"`
	Connection json.RawMessage `json:"connection"`
}

type SheetSyncRequest struct {
	Enabled    bool       `json:"enabled" jsonx:"required"`
	Generation *uuid.UUID `json:"generation"`
}

type PutSheetConnectionRequest struct {
	Connection json.RawMessage `json:"connection" jsonx:"required"`
}
