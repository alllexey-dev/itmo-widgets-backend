package wire

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"

// ServiceVisibility is who a web service of the site opens for (docs/contracts/services.md): everyone, or only people
// with a role in it.
type ServiceVisibility string

const (
	ServiceVisibilityPublic ServiceVisibility = "public"
	ServiceVisibilityClosed ServiceVisibility = "closed"
)

func (ServiceVisibility) EnumValues() []string { return []string{"public", "closed"} }

// SiteNav is GET /api/nav: the visitor and the services they may open. User is null for an anonymous visitor.
type SiteNav struct {
	User     *SiteNavUser     `json:"user"`
	Services []SiteNavService `json:"services"`
}

// SiteNavUser is the signed-in visitor. Name is null when Backend does not know it.
type SiteNavUser struct {
	ISU  int     `json:"isu"`
	Name *string `json:"name"`
}

// SiteNavService is one menu entry; Path ends with a slash, Icon is a data: image.
type SiteNavService struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
	Icon string `json:"icon"`
}

// ServiceMember is one person of GET /internal/services/{id}/access.
type ServiceMember struct {
	ISU  int    `json:"isu"`
	Role string `json:"role"`
}

// AdminService is a registered web service; People is how many hold a role in it.
type AdminService struct {
	ID         string            `json:"id"`
	Path       string            `json:"path"`
	Name       string            `json:"name"`
	Icon       string            `json:"icon"`
	Visibility ServiceVisibility `json:"visibility"`
	Roles      []string          `json:"roles"`
	ClientID   *string           `json:"clientId"`
	People     int               `json:"people"`
}

// AdminServiceRequest is the whole entry of PUT /api/admin/services/{id}.
type AdminServiceRequest struct {
	Path       string            `json:"path" jsonx:"required"`
	Name       string            `json:"name" jsonx:"required"`
	Icon       string            `json:"icon" jsonx:"required"`
	Visibility ServiceVisibility `json:"visibility" jsonx:"required"`
	Roles      []string          `json:"roles" jsonx:"required"`
	ClientID   *string           `json:"clientId"`
}

// AdminServiceSaved is the saved entry; Secret is the secret of a new service, shown this once, null on a change.
type AdminServiceSaved struct {
	Service AdminService `json:"service"`
	Secret  *string      `json:"secret"`
}

// AdminServiceSecret is a replaced secret, shown this once.
type AdminServiceSecret struct {
	Secret string `json:"secret"`
}

// AdminServiceAccess is one person's role in a service. User is null while there is no account with this ISU, as is
// GrantedBy.
type AdminServiceAccess struct {
	ISU       int               `json:"isu"`
	Role      string            `json:"role"`
	User      *AdminUserSummary `json:"user"`
	GrantedBy *AdminUserSummary `json:"grantedBy"`
	GrantedAt jsonx.Instant     `json:"grantedAt"`
}

// AdminServiceAccessRequest is the role PUT /api/admin/services/{id}/access/{isu} grants.
type AdminServiceAccessRequest struct {
	Role string `json:"role" jsonx:"required"`
}

// AdminServiceRevocation is what DELETE /api/admin/services/{id}/access/{isu} took away: RevokedConnections counts the
// person's live connections of the service's client.
type AdminServiceRevocation struct {
	RevokedConnections int `json:"revokedConnections"`
}
