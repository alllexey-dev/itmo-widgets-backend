package sheets

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// WatchSheets projects the latest settings at read time. No per-agent state or
// copy of a workbook is needed. The connections module checks the grant first.
func (m *Module) WatchSheets(ctx context.Context, owner uuid.UUID) ([]ports.WatchedSheet, error) {
	if err := db.MustTx(ctx); err != nil {
		return nil, err
	}
	if m.s.agents == nil {
		return nil, apierr.Denied()
	}
	connected, err := m.s.agents.LockSheetAgent(ctx, owner)
	if err != nil {
		return nil, err
	}
	if !connected {
		return nil, apierr.Denied()
	}
	// Before the phone's first GET there is no generation and no selection.
	// An agent can read an empty plan but must never create a snapshot.
	snapshot, err := m.s.st.connections(ctx, owner)
	if err != nil {
		return nil, err
	}
	bySheet := make(map[string]map[ports.WatchedCell]bool)
	for _, entry := range snapshot.Entries {
		if len(entry.Connection) == 0 {
			continue
		}
		root, err := parseStrict(entry.Connection)
		if err != nil {
			continue
		}
		if _, ok := connectionJSON(root); !ok {
			continue // Never try to interpret another version or an invalid choice.
		}
		id := root.get("sheetId").str
		if bySheet[id] == nil {
			bySheet[id] = make(map[ports.WatchedCell]bool)
		}
		// The separate official total is display-only. Only the chosen formula drives notifications.
		collectCells(root.get("formula").get("node"), bySheet[id])
	}
	out := make([]ports.WatchedSheet, 0, len(bySheet))
	for _, id := range slices.Sorted(maps.Keys(bySheet)) {
		cells := slices.SortedFunc(maps.Keys(bySheet[id]), func(a, b ports.WatchedCell) int {
			return cmp.Or(cmp.Compare(a.GID, b.GID), cmp.Compare(a.Column, b.Column), cmp.Compare(a.HeaderHash, b.HeaderHash))
		})
		out = append(out, ports.WatchedSheet{SheetID: id, Cells: cells})
	}
	return out, nil
}

// Traverse only the bounded, already validated formula. Operators and constants stay private.
func collectCells(n *node, cells map[ports.WatchedCell]bool) {
	switch n.get("op").str {
	case "number":
		return
	case "cell":
		gid, _ := n.get("gid").int64Value()
		column, _ := n.get("column").int64Value()
		cells[ports.WatchedCell{GID: gid, Column: int(column), HeaderHash: n.get("headerHash").str}] = true
	default:
		for _, child := range n.get("args").items {
			collectCells(child, cells)
		}
	}
}
