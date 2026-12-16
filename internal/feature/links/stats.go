package links

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// admin is ports.LinksAdmin: the caller holds a read-only tx.
type admin struct{ st *store }

var _ ports.LinksAdmin = admin{}

// VotesPerDay are the link votes that still stand, one row per day of the period by the day they were first cast:
// taking a vote back deletes it, changing its value keeps its day.
func (a admin) VotesPerDay(ctx context.Context, period stats.Period) ([]stats.DayCount, error) {
	counts, err := a.st.votesPerDay(ctx, period)
	if err != nil {
		return nil, err
	}
	return period.ZeroFilled(counts)
}

func (a admin) CountByOwner(ctx context.Context, ownerID uuid.UUID) (int64, error) {
	return a.st.countByOwner(ctx, ownerID)
}

func (a admin) CountByOwnerStatus(ctx context.Context) ([]ports.LabelCount, error) {
	return a.st.countByOwnerStatus(ctx)
}

func (a admin) CountCreatedPerDay(ctx context.Context, from time.Time, zone string) ([]ports.LabelCount, error) {
	return a.st.countCreatedPerDay(ctx, from, zone)
}

// usageSource is a row of the feature-use statistics: what was created in the period and by whom.
type usageSource struct {
	stats.OwnActions
	feature string
	usage   func(ctx context.Context, period stats.Period) (stats.FeatureUsage, error)
}

func (u usageSource) Feature() string { return u.feature }

func (u usageSource) Usage(ctx context.Context, period stats.Period) (stats.FeatureUsage, error) {
	return u.usage(ctx, period)
}

func usageSources(st *store) []stats.UsageSource {
	return []stats.UsageSource{
		// LINKS: subject links created.
		usageSource{feature: "LINKS", usage: st.linkUsage},
		// LINK_VOTES: votes cast on subject links that still stand.
		usageSource{feature: "LINK_VOTES", usage: st.voteUsage},
	}
}
