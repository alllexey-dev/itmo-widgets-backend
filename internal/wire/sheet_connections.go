package wire

import (
	"encoding/json"

	"github.com/google/uuid"
)

// SheetConnections is one owner's complete sync snapshot, tombstones included.
// Without an opt-in the generation is nil and entries is empty.
type SheetConnections struct {
	Enabled    bool                   `json:"enabled"`
	Generation *uuid.UUID             `json:"generation"`
	Entries    []SheetConnectionEntry `json:"entries"`
}

// SheetConnectionEntry holds the winning edit. A null connection means deleted.
// Keep the versioned payload opaque here; sheets validates every field before storage.
type SheetConnectionEntry struct {
	SubjectID  int64           `json:"subjectId"`
	PeriodKey  string          `json:"periodKey"`
	UpdatedAt  int64           `json:"updatedAt"`
	Connection json.RawMessage `json:"connection"`
}

type SheetSyncRequest struct {
	Enabled    bool       `json:"enabled" jsonx:"required"`
	Generation *uuid.UUID `json:"generation"`
}

type PutSheetConnectionRequest struct {
	Generation uuid.UUID       `json:"generation" jsonx:"required"`
	UpdatedAt  int64           `json:"updatedAt" jsonx:"required"`
	Connection json.RawMessage `json:"connection" jsonx:"required"`
}
