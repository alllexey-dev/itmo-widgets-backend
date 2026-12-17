package ports

import (
	"context"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: sheets (internal/feature/sheets). Only admin consumes it; the sheet analyzer is sheets' own integration.

// SheetRuleErrorCount is the failed sheets whose last reason code is Error, such as `closed` or `timeout`.
type SheetRuleErrorCount struct {
	Error  string
	Sheets int64
}

// SheetRuleStats is the state of the sheet rules now (Kotlin SheetRuleStats). Statuses has every SheetRuleStatus;
// BudgetUsed counts the analyses of BudgetDay, today in the budget zone.
type SheetRuleStats struct {
	Enabled        bool
	RunningSince   *time.Time
	Statuses       map[wire.SheetRuleStatus]int64
	Attempts       int64
	LastAnalyzedAt *time.Time
	Errors         []SheetRuleErrorCount
	BudgetDay      jsonx.LocalDate
	BudgetUsed     int
	DailyBudget    int
}

// SheetRuleStatistics is the sheets part of the admin pages.
//
// Consumer: admin (AdminSheetRulesService). Joins the caller's tx (read). Mirrors SheetRuleStatistics.stats.
type SheetRuleStatistics interface {
	Stats(ctx context.Context) (SheetRuleStats, error)
}
