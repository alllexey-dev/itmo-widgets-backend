package services

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	headerUser   = "X-IW-User"
	headerRole   = "X-IW-Role"
	headerSecret = "X-IW-Secret"
	// headerMethod is the method of the visitor's request; the proxy asks with a GET of its own.
	headerMethod = "X-Forwarded-Method"
)

// nav is the site's menu: the visitor and the services they may open, public ones for everyone.
func (m *Module) nav(w http.ResponseWriter, r *http.Request) error {
	state, err := m.registry.get(r.Context())
	if err != nil {
		return err
	}
	out := wire.SiteNav{Services: []wire.SiteNavService{}}
	isu := 0
	if p := auth.From(r.Context()); p != nil {
		user, err := m.deps.Users.User(r.Context(), p.UserID)
		if err != nil {
			return err
		}
		isu = user.ISU
		out.User = &wire.SiteNavUser{ISU: user.ISU, Name: user.Name}
	}
	for _, e := range state.list {
		if e.allows(e.roleOf[isu]) {
			out.Services = append(out.Services, wire.SiteNavService{ID: e.ID, Name: e.Name, Path: e.Path + "/", Icon: e.Icon})
		}
	}
	return httpx.OK(w, out)
}

// authz answers the proxy about one request to a service: 200 with who the visitor is, 404 when the service is
// unknown or closed to them (the two are the same to the caller), 403 when the request would change data and does not
// come from the site's own pages. The visitor's Authorization header decides nothing: only iw_sso names them.
func (m *Module) authz(w http.ResponseWriter, r *http.Request) error {
	state, err := m.registry.get(r.Context())
	if err != nil {
		return err
	}
	e := state.byID[r.URL.Query().Get("service")]
	if e == nil {
		return notFound()
	}
	isu := 0
	if cookies := r.CookiesNamed(auth.SSOCookieName); len(cookies) > 0 && m.deps.Sessions != nil {
		session, err := m.deps.Sessions.BrowserSession(r.Context(), cookies[0].Value)
		if err != nil {
			return err
		}
		if session != nil {
			isu = session.ISU
		}
	}
	role := e.roleOf[isu]
	if !e.allows(role) {
		return notFound()
	}
	if !safeMethod(r.Header.Get(headerMethod)) && r.Header.Get("Origin") != m.deps.SiteOrigin {
		return apierr.New(http.StatusForbidden, apierr.CSRF, "Requests that change data come from the site only")
	}
	if isu != 0 {
		w.Header().Set(headerUser, strconv.Itoa(isu))
	}
	if role != "" {
		w.Header().Set(headerRole, role)
	}
	w.WriteHeader(http.StatusOK)
	return nil
}

// safeMethod: anything else, an absent method included, counts as changing data.
func safeMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

// members is everyone with a role in the service, for its background work that no visitor's request carries. The
// service's own secret is the credential; a wrong one and an unknown service get the same answer.
func (m *Module) members(w http.ResponseWriter, r *http.Request) error {
	state, err := m.registry.get(r.Context())
	if err != nil {
		return err
	}
	e := state.byID[r.PathValue("id")]
	if e == nil || !secretMatches(r.Header.Get(headerSecret), e.secretHash) {
		return apierr.AuthenticationFailed()
	}
	out := make([]wire.ServiceMember, 0, len(e.roleOf))
	for isu, role := range e.roleOf {
		out = append(out, wire.ServiceMember{ISU: isu, Role: role})
	}
	slices.SortFunc(out, func(a, b wire.ServiceMember) int { return cmp.Compare(a.ISU, b.ISU) })
	return httpx.OK(w, out)
}
