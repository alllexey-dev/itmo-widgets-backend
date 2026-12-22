package ops

import (
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The registry of web services as the cabinet works it: every change is audited once, a repeated one records nothing,
// a secret is shown once and never audited, people are named when they have an account.
func TestServicesOfTheSite(t *testing.T) {
	w := newWorld(t)
	w.user(t, adminISU, wire.UserRoleAdmin)
	w.user(t, authorISU)
	w.serve(t)
	const path = "/api/admin/services/synthetic-service"
	const strangerISU = 975999

	var saved wire.AdminServiceSaved
	w.ok(t, adminISU, "PUT", path, serviceBody, &saved)
	if saved.Secret == nil || !strings.HasPrefix(*saved.Secret, "iwsvc_") || saved.Service.People != 0 {
		t.Fatalf("created %+v", saved)
	}
	var again wire.AdminServiceSaved
	w.ok(t, adminISU, "PUT", path, serviceBody, &again)
	if again.Secret != nil {
		t.Fatal("a second save shows a secret")
	}
	var secret wire.AdminServiceSecret
	w.ok(t, adminISU, "POST", path+"/secret", nil, &secret)
	if secret.Secret == *saved.Secret || !strings.HasPrefix(secret.Secret, "iwsvc_") {
		t.Fatal("the secret did not change")
	}

	var granted wire.AdminServiceAccess
	w.ok(t, adminISU, "PUT", path+"/access/975201", `{"role":"member"}`, &granted)
	if granted.User == nil || granted.User.ISU != authorISU || granted.GrantedBy == nil || granted.GrantedBy.ISU != adminISU {
		t.Fatalf("granted %+v", granted)
	}
	w.ok(t, adminISU, "PUT", path+"/access/975201", `{"role":"member"}`, nil)
	w.ok(t, adminISU, "PUT", path+"/access/975201", `{"role":"admin"}`, nil)
	// In advance, to a number without an account.
	w.ok(t, adminISU, "PUT", path+"/access/975999", `{"role":"member"}`, &granted)
	if granted.ISU != strangerISU || granted.User != nil {
		t.Fatalf("granted in advance %+v", granted)
	}
	var access []wire.AdminServiceAccess
	w.ok(t, adminISU, "GET", path+"/access", nil, &access)
	if len(access) != 2 || access[0].ISU != authorISU || access[0].Role != "admin" || access[1].ISU != strangerISU {
		t.Fatalf("access %+v", access)
	}
	var list []wire.AdminService
	w.ok(t, adminISU, "GET", "/api/admin/services", nil, &list)
	if len(list) != 1 || list[0].People != 2 {
		t.Fatalf("list %+v", list)
	}

	w.ok(t, adminISU, "DELETE", path+"/access/975201", nil, nil)
	w.ok(t, adminISU, "DELETE", path+"/access/975201", nil, nil)
	for _, r := range []route{{"POST", "/api/admin/services/nope/secret", nil}, {"GET", "/api/admin/services/nope/access", nil},
		{"PUT", "/api/admin/services/nope/access/975201", `{"role":"member"}`}, {"DELETE", "/api/admin/services/nope/access/975201", nil}} {
		w.fails(t, adminISU, r.method, r.path, r.body, 404, "not_found", "Service not found")
	}
	w.fails(t, adminISU, "PUT", path+"/access/975201", `{"role":"owner"}`, 400, "invalid_request_data", "The service has no such role")
	w.fails(t, adminISU, "PUT", path+"/access/abc", `{"role":"member"}`, 400, "invalid_request", "")

	w.wantAudits(t,
		"SERVICE_CHANGED service:synthetic-service created, closed, path /synthetic-service, roles member admin",
		"SERVICE_SECRET_REPLACED service:synthetic-service -",
		"SERVICE_ACCESS_GRANTED user:975201 service synthetic-service, role member",
		"SERVICE_ACCESS_GRANTED user:975201 service synthetic-service, role member -> admin",
		"SERVICE_ACCESS_GRANTED user:975999 service synthetic-service, role member",
		"SERVICE_ACCESS_REVOKED user:975201 service synthetic-service, role admin",
	)
}
