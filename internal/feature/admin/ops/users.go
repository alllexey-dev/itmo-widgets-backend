package ops

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/admin/page"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The user search, user details and the moderator role (Kotlin AdminUsersService), and the friends graph (Kotlin
// AdminFriendsService). Admin only; ADMIN itself is granted only by SQL.

// restrictionHistory is how many restrictions the user details list, newest first.
const restrictionHistory = 50

// searchUsers is newest users first. A query matches an ISU prefix, or a part of the name or of a stored group name,
// ignoring case; role and restricted narrow the list further, and the total counts the narrowed list.
func (s *service) searchUsers(ctx context.Context, adminID uuid.UUID, query *string, role *wire.UserRole, restricted *bool,
	pageNo, size int) (wire.AdminPage[wire.AdminUserItem], error) {
	var out wire.AdminPage[wire.AdminUserItem]
	err := s.readOnly(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		text, err := searchOf(query)
		if err != nil {
			return err
		}
		req, err := page.Of(pageNo, size)
		if err != nil {
			return err
		}
		now := s.Clock.Now()
		filter := ports.UserSearch{Role: role, Restricted: restricted, Limit: req.Limit(), Offset: req.Offset()}
		if text != nil {
			filter.Pattern, filter.ISUPrefix = &text.pattern, text.isuPrefix
		}
		if restricted != nil {
			if filter.RestrictedIDs, err = s.ModerationReads.RestrictedUserIDs(ctx, now); err != nil {
				return err
			}
		}
		rows, total, err := s.Users.Search(ctx, filter)
		if err != nil {
			return err
		}
		ids := make([]uuid.UUID, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		found, err := s.summariesOfRows(ctx, rows)
		if err != nil {
			return err
		}
		roles, err := s.rolesOf(ctx, ids)
		if err != nil {
			return err
		}
		inForce := map[uuid.UUID]int64{}
		if len(ids) > 0 {
			counts, err := s.ModerationReads.CountActiveRestrictionsByUsers(ctx, ids, now)
			if err != nil {
				return err
			}
			for _, c := range counts {
				inForce[c.UserID] = c.Count
			}
		}
		items := make([]wire.AdminUserItem, len(rows))
		for i, r := range rows {
			summary := found[r.ID]
			items[i] = wire.AdminUserItem{
				ISU: summary.ISU, Name: summary.Name, PictureURL: summary.PictureURL, Groups: summary.Groups,
				Roles: orEmpty(roles[r.ID]), CreatedAt: jsonx.NewInstant(r.CreatedAt), ActiveRestrictions: int(inForce[r.ID]),
			}
		}
		out = page.Result(req, items, total)
		return nil
	})
	return out, err
}

// userDetail joins the user's roles, devices, friends, links, restrictions, latest activity and clients.
func (s *service) userDetail(ctx context.Context, adminID uuid.UUID, isu int) (wire.AdminUserDetail, error) {
	var out wire.AdminUserDetail
	err := s.readOnly(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		id, err := s.userID(ctx, isu)
		if err != nil {
			return err
		}
		rows, err := s.Users.SummaryRows(ctx, []uuid.UUID{id})
		if err != nil {
			return err
		}
		if len(rows) != 1 {
			return fmt.Errorf("admin: %d summary rows of one user", len(rows))
		}
		row := rows[0]
		stored, err := s.summariesOfRows(ctx, rows)
		if err != nil {
			return err
		}
		now := s.Clock.Now()
		restrictionRows, _, err := s.ModerationReads.RestrictionRows(ctx, &isu, false, now, 0, restrictionHistory, nil, "")
		if err != nil {
			return err
		}
		roles, err := s.rolesOf(ctx, []uuid.UUID{id})
		if err != nil {
			return err
		}
		devices, err := s.Push.AdminDevices(ctx, id)
		if err != nil {
			return err
		}
		friends, err := s.Social.CountFriendsOf(ctx, id)
		if err != nil {
			return err
		}
		links, err := s.Links.CountByOwner(ctx, id)
		if err != nil {
			return err
		}
		restrictions, err := s.restrictionViews(ctx, restrictionRows)
		if err != nil {
			return err
		}
		var lastSeen *jsonx.Instant
		if at, ok, err := s.LastSeen.LastSeen(ctx, id); err != nil {
			return err
		} else if ok {
			lastSeen = ptr(jsonx.NewInstant(at))
		}
		agent, err := s.Connections.IsAgentGranted(ctx, id)
		if err != nil {
			return err
		}
		clients, err := s.clientsOf(ctx, id)
		if err != nil {
			return err
		}
		summary := stored[row.ID]
		if devices == nil {
			devices = []wire.AdminDevice{}
		}
		out = wire.AdminUserDetail{
			User: summary, Roles: orEmpty(roles[row.ID]), Groups: summary.Groups, CreatedAt: jsonx.NewInstant(row.CreatedAt),
			Devices: devices, FriendsCount: friends, LinksCount: links, Restrictions: restrictions, LastSeen: lastSeen,
			AgentAccess: agent, Clients: clients,
		}
		return nil
	})
	return out, err
}

// clientsOf are the user's clients, most recently seen first; a connection is named by its connection.
func (s *service) clientsOf(ctx context.Context, userID uuid.UUID) ([]wire.AdminClient, error) {
	rows, err := s.Clients.InstancesOf(ctx, userID)
	if err != nil {
		return nil, err
	}
	var connections []uuid.UUID
	for _, r := range rows {
		if !r.Kind.IsApp() {
			connections = append(connections, r.InstanceID)
		}
	}
	names := map[uuid.UUID]string{}
	if len(connections) > 0 {
		if names, err = s.Connections.NamesOf(ctx, connections); err != nil {
			return nil, err
		}
	}
	out := make([]wire.AdminClient, len(rows))
	for i, r := range rows {
		var name *string
		if !r.Kind.IsApp() {
			if n, ok := names[r.InstanceID]; ok {
				name = ptr(n)
			}
		}
		out[i] = wire.AdminClient{
			Kind: r.Kind, Name: name, Version: r.Version, Build: r.Build, Channel: r.Channel, Source: r.Source,
			Commit: r.Commit, Base: r.Base, Custom: r.Custom, OS: r.OS, Browser: r.Browser,
			FirstSeenAt: jsonx.NewInstant(r.FirstSeenAt), LastSeenAt: jsonx.NewInstant(r.LastSeenAt),
		}
	}
	return out, nil
}

// grantRole is idempotent; only an actual change is audited. The user's roles afterwards.
func (s *service) grantRole(ctx context.Context, adminID uuid.UUID, isu int, role string) ([]string, error) {
	return s.changeRole(ctx, adminID, isu, role, true)
}

func (s *service) revokeRole(ctx context.Context, adminID uuid.UUID, isu int, role string) ([]string, error) {
	return s.changeRole(ctx, adminID, isu, role, false)
}

func (s *service) changeRole(ctx context.Context, adminID uuid.UUID, isu int, role string, grant bool) ([]string, error) {
	var out []string
	err := s.DB.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		if role != string(wire.UserRoleModerator) {
			return apierr.InvalidRequestDataf("Only the MODERATOR role is managed here")
		}
		managed := wire.UserRoleModerator
		id, err := s.userID(ctx, isu)
		if err != nil {
			return err
		}
		var changed int
		action := audit.RoleGranted
		if grant {
			changed, err = s.Users.Grant(ctx, id, managed, s.Clock.Now())
		} else {
			action = audit.RoleRevoked
			changed, err = s.Users.Revoke(ctx, id, managed)
		}
		if err != nil {
			return err
		}
		if changed > 0 {
			if err := s.record(ctx, adminID, action, userTarget(isu), ptr("role "+string(managed))); err != nil {
				return err
			}
		}
		roles, err := s.rolesOf(ctx, []uuid.UUID{id})
		out = orEmpty(roles[id])
		return err
	})
	return out, err
}

// setAgentAccess stores the inert grant of the closed agent beta (connections.md): idempotent, only an actual
// change is audited.
func (s *service) setAgentAccess(ctx context.Context, adminID uuid.UUID, isu int, enabled bool) (wire.AdminAgentAccess, error) {
	err := s.DB.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		id, err := s.userID(ctx, isu)
		if err != nil {
			return err
		}
		changed, err := s.Connections.SetAgentGranted(ctx, id, enabled)
		if err != nil || !changed {
			return err
		}
		action := audit.AgentAccessRevoked
		if enabled {
			action = audit.AgentAccessGranted
		}
		return s.record(ctx, adminID, action, userTarget(isu), nil)
	})
	return wire.AdminAgentAccess{Enabled: enabled}, err
}

// userID is the id of the user of isu; 404 "User not found" when there is none.
func (s *service) userID(ctx context.Context, isu int) (uuid.UUID, error) {
	id, ok, err := s.Users.IDByISU(ctx, isu)
	if err != nil {
		return uuid.Nil, err
	}
	if !ok {
		return uuid.Nil, apierr.NotFoundf("User not found")
	}
	return id, nil
}

// rolesOf are the role names of each user in enum order, the same as `/api/client/me`.
func (s *service) rolesOf(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]string, error) {
	out := map[uuid.UUID][]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.Users.RoleIDsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	byUser := map[uuid.UUID][]wire.UserRole{}
	for _, r := range rows {
		byUser[r.UserID] = append(byUser[r.UserID], r.Role)
	}
	order := wire.UserRole("").EnumValues()
	for id, roles := range byUser {
		slices.SortFunc(roles, func(a, b wire.UserRole) int {
			return cmp.Compare(slices.Index(order, string(a)), slices.Index(order, string(b)))
		})
		names := make([]string, len(roles))
		for i, r := range roles {
			names[i] = string(r)
		}
		out[id] = names
	}
	return out, nil
}

func userTarget(isu int) string { return fmt.Sprintf("user:%d", isu) }

func orEmpty[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// friendsGraph is every user by ISU and every friendship row split by its status, in three queries whatever the size.
func (s *service) friendsGraph(ctx context.Context, adminID uuid.UUID) (wire.AdminFriendsGraph, error) {
	var out wire.AdminFriendsGraph
	err := s.readOnly(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		rows, err := s.Users.GraphRows(ctx)
		if err != nil {
			return err
		}
		groupRows, err := s.Users.AllGroupRows(ctx)
		if err != nil {
			return err
		}
		groups := groupsByUser(groupRows)
		links, err := s.Social.GraphRows(ctx)
		if err != nil {
			return err
		}
		out = wire.AdminFriendsGraph{
			Users: make([]wire.AdminGraphUser, len(rows)), Friendships: []wire.AdminGraphLink{}, Requests: []wire.AdminGraphLink{},
		}
		for i, r := range rows {
			name := ""
			if r.Name != nil {
				name = *r.Name
			}
			var group *wire.GroupData
			if sorted := sortedGroups(groups[r.ID]); len(sorted) > 0 {
				group = &sorted[0]
			}
			out.Users[i] = wire.AdminGraphUser{ISU: r.ISU, Name: name, PictureURL: r.PictureURL, Group: group}
		}
		for _, l := range links {
			link := wire.AdminGraphLink{From: l.RequesterISU, To: l.AddresseeISU}
			if l.Status == ports.FriendshipStatusAccepted {
				out.Friendships = append(out.Friendships, link)
			} else {
				out.Requests = append(out.Requests, link)
			}
		}
		return nil
	})
	return out, err
}
