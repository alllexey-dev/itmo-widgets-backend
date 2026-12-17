package adminstats

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// features is the features tab: every usage source's row, composed with the friendship, connection and account
// figures (Kotlin AdminFeatureStatsService). The ids the sources name are united here and narrowed to accounts in one
// query, so the placeholder of a deleted account uses no feature whichever source names it; only counts leave.
func (s *service) features(ctx context.Context, adminID uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminFeatureStats, error) {
	var out wire.AdminFeatureStats
	err := s.readTx(ctx, func(ctx context.Context) error {
		period, err := s.adminPeriod(ctx, adminID, from, to)
		if err != nil {
			return err
		}
		sources, err := sortedSources(s.deps.Usage())
		if err != nil {
			return err
		}
		reported := make([]stats.FeatureUsage, len(sources))
		everyone := map[uuid.UUID]struct{}{}
		for i, source := range sources {
			if reported[i], err = source.Usage(ctx, period); err != nil {
				return err
			}
			for id := range reported[i].Users {
				everyone[id] = struct{}{}
			}
		}
		accounts, err := s.deps.Users.AccountsAmong(ctx, everyone)
		if err != nil {
			return err
		}
		social, err := s.deps.Social.Stats(ctx, period)
		if err != nil {
			return err
		}
		connections, err := s.deps.Connections.Stats(ctx, period)
		if err != nil {
			return err
		}
		users, err := s.deps.Users.Stats(ctx)
		if err != nil {
			return err
		}
		pairing, err := s.deps.Connections.Pairing(ctx, period)
		if err != nil {
			return err
		}
		// Both series have one row per day of the period; like the Kotlin zip, a longer one is cut to the shorter.
		days := min(len(social.Days), len(connections.Days))

		out = wire.AdminFeatureStats{
			From: period.From(), To: period.To(),
			Users: users.Accounts, UsersWithFriends: social.UsersWithFriends,
			Features: make([]wire.AdminFeatureUsage, len(sources)),
			Days:     make([]wire.AdminFeatureStatsDay, days),
			Privacy:  wire.AdminPrivacyStats{Schedule: users.Privacy.Schedule, Sport: users.Privacy.Sport, Friends: users.Privacy.Friends},
			Pairing:  make([]wire.AdminPairingFunnel, len(pairing)),
		}
		socialUsers := map[uuid.UUID]struct{}{}
		for i, source := range sources {
			var users int64
			for id := range reported[i].Users {
				if _, ok := accounts[id]; !ok {
					continue
				}
				users++
				if source.OwnAction() {
					socialUsers[id] = struct{}{}
				}
			}
			out.Features[i] = wire.AdminFeatureUsage{Feature: source.Feature(), Events: reported[i].Events, Users: users}
		}
		out.SocialUsers = int64(len(socialUsers))
		for i, friends := range social.Days[:days] {
			clients := connections.Days[i]
			out.Days[i] = wire.AdminFeatureStatsDay{
				Date: friends.Day, FriendRequests: friends.Requests, FriendAccepts: friends.Accepts,
				ConnectionsCreated: clients.Created, ConnectionsRevoked: clients.Revoked,
			}
		}
		for i, p := range pairing {
			out.Pairing[i] = wire.AdminPairingFunnel{
				Client: p.Client, Created: p.Steps[ports.PairingStepCreated], Opened: p.Steps[ports.PairingStepOpened],
				Approved: p.Steps[ports.PairingStepApproved], Claimed: p.Steps[ports.PairingStepClaimed],
				Expired: p.Steps[ports.PairingStepExpired],
			}
		}
		return nil
	})
	return out, err
}

// ValidateUsage fails when two usage sources measure one feature: a wiring error.
func ValidateUsage(sources []stats.UsageSource) error {
	_, err := sortedSources(sources)
	return err
}

// sortedSources are the usage sources by feature name, so the rows keep their order whatever order the modules
// register them in. Two sources of one feature are a wiring error (Kotlin fails the start with it; the list is
// complete only after every module is built, so here the route answers 500).
func sortedSources(sources []stats.UsageSource) ([]stats.UsageSource, error) {
	sorted := slices.Clone(sources)
	slices.SortStableFunc(sorted, func(a, b stats.UsageSource) int { return cmp.Compare(a.Feature(), b.Feature()) })
	var repeated []string
	for i := 1; i < len(sorted); i++ {
		if f := sorted[i].Feature(); f == sorted[i-1].Feature() && (len(repeated) == 0 || repeated[len(repeated)-1] != f) {
			repeated = append(repeated, f)
		}
	}
	if len(repeated) > 0 {
		return nil, fmt.Errorf("Usage sources repeat the features %v", repeated)
	}
	return sorted, nil
}
