package connections

import (
	"context"
	"slices"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The watch list is an account setting, not a series of deliveries. Every
// authorised agent reads the same current plan. Never accept an owner, sheet
// id or row selector from the agent. Do not copy the full phone settings here.
func (f *facade) watchSheets(ctx context.Context, agent *auth.Connection) ([]wire.WatchedSheet, error) {
	m := f.m
	s := m.service
	scope := string(wire.ConnectionScopeWatchSheets)
	if agent == nil || agent.Client != string(wire.ClientTypeAgent) || !slices.Contains(agent.Scopes, scope) ||
		!s.access.enabled(wire.ClientTypeAgent) || s.locker == nil || m.watched == nil {
		return nil, apierr.Denied()
	}
	var result []wire.WatchedSheet
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		found, err := s.locker.LockByID(ctx, agent.UserID)
		if err != nil {
			return err
		}
		if !found {
			return apierr.Denied()
		}
		allowed, err := s.store.canSignal(ctx, agent.ConnectionID, agent.UserID, agent.ApprovedAt, []string{scope}, nil, s.clock.Now())
		if err != nil {
			return err
		}
		if !allowed {
			return apierr.Denied()
		}
		enabled, err := syncEnabled(ctx, s.sheetSync, agent.UserID)
		if err != nil {
			return err
		}
		if !enabled {
			return apierr.Denied()
		}
		plans, err := m.watched.WatchSheets(ctx, agent.UserID)
		if err != nil {
			return err
		}
		result = make([]wire.WatchedSheet, 0, len(plans))
		for _, p := range plans {
			row := wire.WatchedSheet{SheetID: p.SheetID, Cells: make([]wire.WatchedCell, 0, len(p.Cells))}
			for _, cell := range p.Cells {
				row.Cells = append(row.Cells, wire.WatchedCell(cell))
			}
			result = append(result, row)
		}
		return nil
	})
	return result, err
}
