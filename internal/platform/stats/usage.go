package stats

import (
	"context"

	"github.com/google/uuid"
)

// FeatureUsage is how much one feature was used in a period: the Events the feature counts (nil for a feature
// without a countable event) and the distinct Users behind them. It never goes on the wire: the admin statistics
// answer events and the size of the set.
type FeatureUsage struct {
	Events *int64
	Users  map[uuid.UUID]struct{}
}

// UsageSource is one row of the feature-use statistics, owned by the feature it measures. A feature registers one
// source per row; the admin statistics collect every source, so a new row is one new source and no admin change.
// The users of every row that is an own action are united into the people who used any feature, which is why a
// source returns ids instead of a count. A source returns the ids its rows name as they are; the caller keeps only
// those of accounts, in one place for every source.
//
// A source reads only its own feature's tables, runs a fixed number of aggregate queries and loads no entities; the
// caller holds the read-only transaction and passes it in ctx.
type UsageSource interface {
	// Feature is the row's name on the wire, upper snake case and stable once released, e.g. SPORT_AUTO_SIGN.
	Feature() string

	// OwnAction reports whether the row counts what its users did themselves. A row of something that happens to
	// them without an action of theirs, such as the schedule the app uploads in the background, is false: it is
	// listed with its own users, but they do not count as people who used a feature. The Kotlin default is true:
	// embed OwnActions to get it.
	OwnAction() bool

	Usage(ctx context.Context, period Period) (FeatureUsage, error)
}

// OwnActions gives a UsageSource that embeds it the Kotlin default of OwnAction: true.
type OwnActions struct{}

func (OwnActions) OwnAction() bool { return true }
