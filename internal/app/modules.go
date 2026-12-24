package app

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"

// wiring builds one module; name must equal the module's Name.
type wiring struct {
	name  string
	build func(a *App) module.Module
}

// wirings are the 21 modules, built in this order: a provider before its consumers where the order of
// docs/go-rewrite/features.md section 6 says so (U2, U3 -> U1 -> U10 -> U7 -> U4 -> U9 -> U6, U8 -> U5), admin last.
// Each one has its own wire_<name>.go.
var wirings = []wiring{
	{"app", wireApp},
	{"push", wirePush},
	{"clients", wireClients},
	{"activity", wireActivity},
	{"credentials", wireCredentials},
	{"schedule", wireSchedule},
	{"users", wireUsers},
	{"social", wireSocial},
	{"connections", wireConnections},
	{"services", wireServices},
	{"moderation", wireModeration},
	{"sport", wireSport},
	{"isu_verification", wireIsuVerification},
	{"reviews_sync", wireReviewsSync},
	{"ai_summary", wireAiSummary},
	{"links", wireLinks},
	{"sheets", wireSheets},
	{"reviews", wireReviews},
	{"sport_automation", wireSportAutomation},
	{"recap", wireRecap},
	{"admin", wireAdmin},
}
