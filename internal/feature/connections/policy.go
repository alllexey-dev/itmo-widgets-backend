package connections

import (
	"regexp"
	"slices"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The routes a connection may call (docs/contracts/connections.md#scopes). A listed route needs its scope and client
// type; `user` (the web) reaches every other route except the client routes and the phone-only ones. Everything else
// is denied before a handler runs. Paths are matched whole, as sent (not decoded).

// route: scope empty means any connection of clients; events is the long-poll with its own rate limit; selfRevoke
// is the connection ending itself, which works with its client type off too, since it only takes access away.
type route struct {
	method     string
	path       *regexp.Regexp
	scope      wire.ConnectionScope
	clients    []wire.ClientType
	events     bool
	selfRevoke bool
}

const (
	idPart  = "[0-9]+"
	anyPart = "[^/]+"
)

func whole(pattern string) *regexp.Regexp { return regexp.MustCompile("^(?:" + pattern + ")$") }

var itmoClients = []wire.ClientType{wire.ClientTypeAgent, wire.ClientTypeMcp}

var routes = []route{
	{method: "GET", path: whole("/api/client/me")},
	{method: "DELETE", path: whole("/api/client/self"), selfRevoke: true},
	{method: "POST", path: whole("/api/client/sso"), clients: []wire.ClientType{wire.ClientTypeWeb}},
	{method: "POST", path: whole("/api/client/pair/renew")},
	{method: "GET", path: whole(agentDeliveryPath), clients: []wire.ClientType{wire.ClientTypeAgent}},
	{method: "POST", path: whole(agentDeliveryPath + "/register"), clients: []wire.ClientType{wire.ClientTypeAgent}},
	{method: "POST", path: whole(agentDeliveryPath + "/decision"), clients: []wire.ClientType{wire.ClientTypeAgent}},
	{method: "PUT", path: whole("/api/client/status"), clients: itmoClients},
	{method: "GET", path: whole("/api/client/sheets"), clients: []wire.ClientType{wire.ClientTypeAgent}, scope: wire.ConnectionScopeWatchMarks},
	// The body determines which watch grants the agent needs. The service checks every one.
	{method: "POST", path: whole("/api/client/signals"), clients: []wire.ClientType{wire.ClientTypeAgent}},
	{method: "GET", path: whole("/api/client/events"), clients: []wire.ClientType{wire.ClientTypeAgent}, events: true},
	{method: "POST", path: whole("/api/client/sport/attempts/rejected"), scope: wire.ConnectionScopeSport, clients: []wire.ClientType{wire.ClientTypeAgent}},
	{method: "GET", path: whole("/api/app/.+")},
	{method: "GET", path: whole("/api/sport/(auto|free)-sign/entry/my"), scope: wire.ConnectionScopeSport},
	{method: "POST", path: whole("/api/sport/(auto|free)-sign/lesson/" + idPart + "/(mark-satisfied|cancel)"), scope: wire.ConnectionScopeSport},
	{method: "POST", path: whole("/api/sport/sign/sync"), scope: wire.ConnectionScopeSport},
	{method: "GET", path: whole("/api/friends"), scope: wire.ConnectionScopeFriendsRead},
	{method: "POST", path: whole("/api/schedule/lessons/sync"), scope: wire.ConnectionScopeScheduleWrite},
	{method: "GET", path: whole("/api/teachers/" + idPart + "/reviews"), scope: wire.ConnectionScopeReviewsRead},
	{method: "GET", path: whole("/api/teachers/summary-levels"), scope: wire.ConnectionScopeReviewsRead},
	{method: "GET", path: whole("/api/subjects/" + anyPart + "/links"), scope: wire.ConnectionScopeLinksRead},
	{method: "GET", path: whole("/api/sport/auto-sign/limits"), scope: wire.ConnectionScopeSportQueue},
	{method: "POST", path: whole("/api/sport/(auto|free)-sign/entry/create"), scope: wire.ConnectionScopeSportQueue},
	{method: "GET", path: whole("/api/sport/(auto|free)-sign/entry/my"), scope: wire.ConnectionScopeSportQueue},
	{method: "POST", path: whole("/api/sport/(auto|free)-sign/entry/" + idPart + "/cancel"), scope: wire.ConnectionScopeSportQueue},
}

// phoneOnly are the app's ITMO.ID bearer's alone: approving clients, consent, the app's own identity, push
// registration, private sheet sync and the sport attempt reports of its pushes. An empty method is any.
var phoneOnly = []struct {
	method string
	path   *regexp.Regexp
}{
	{"", whole("/api/users/me/pair/.*")},
	{"", whole("/api/users/me/connections/" + anyPart + "/itmo-delivery(?:/.*)?")},
	{"PUT", whole("/api/users/me/consent")},
	{"PUT", whole("/api/users/me/id-token")},
	{"", whole("/api/device/.*")},
	{"", whole("/api/sheets/connections(?:/.*)?")},
	{"POST", whole("/api/users/me/connections/" + anyPart + "/itmo-ended")},
	{"POST", whole("/api/users/me/connections/" + anyPart + "/itmo-closed")},
	{"POST", whole("/api/sport/attempts/report")},
}

var userRoute = &route{method: "*", scope: wire.ConnectionScopeUser}

// permitted is the route a connection of client with scopes may call, nil when it is denied.
func permitted(client wire.ClientType, scopes []wire.ConnectionScope, method, path string) *route {
	for i := range routes {
		r := &routes[i]
		if r.method == method && r.path.MatchString(path) && (r.clients == nil || slices.Contains(r.clients, client)) &&
			(r.scope == "" || slices.Contains(scopes, r.scope)) {
			return r
		}
	}
	if !slices.Contains(scopes, wire.ConnectionScopeUser) || strings.HasPrefix(path, "/api/client/") {
		return nil
	}
	for _, p := range phoneOnly {
		if (p.method == "" || p.method == method) && p.path.MatchString(path) {
			return nil
		}
	}
	return userRoute
}
