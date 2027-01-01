package app

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// A module that is switched off is still built, so its ports still answer for the modules that are on: its tables
// exist and what is stored in them stays readable (an admin page, a profile, the statistics). What a module that is
// off must not do is its work. standIns are what replaces each port that would do it: send, call an upstream, run a
// queue pass, trigger a job of the module, record activity, or authenticate a caller. Kotlin has no switched-off
// feature, so each stand-in is the least surprising answer: nothing to do, not reachable, nobody.
//
// A nil stand-in leaves the port unbound: the security middlewares then authenticate nobody by connection token,
// and credentials notifies no listener.
var standIns = map[reflect.Type]any{
	// push: nothing is sent and no device can be reached.
	key[ports.PushSender]():         noPush{},
	key[ports.CheckRequestSender](): noPush{},
	key[ports.Deliverability]():     noPush{},
	// clients: no session or sign-out is recorded.
	key[ports.ItmoSessionRecorder](): noClients{},
	key[ports.PushSignOutClearer]():  noClients{},
	// credentials: My ITMO is not configured, so the sport catalog stays idle; the ISU cookie has no value to use.
	key[ports.MyItmo]():             noMyItmo{},
	key[ports.MyItmoAuthFailures](): noMyItmo{},
	key[ports.CredentialRotation](): noMyItmo{},
	// connections: no agent is live, no event is written, no connection token or client session is known.
	key[ports.SheetAgentPresence](): nil,
	key[ports.AgentEvents]():        noAgents{},
	key[ports.AgentReachability]():  noAgents{},
	key[auth.ConnectionResolver]():  nil,
	key[ports.BrowserSessions]():    nil,
	key[auth.ClientSessions]():      nil,
	key[ports.AgentSportReports]():  nil,
	// social: friendship notices are delivered to nobody.
	key[ports.FriendshipNotifier](): noFriendshipNotices{},
	// isu_verification: its job is not registered, so nothing is kicked or fetched and nobody is a known flow member;
	// a credential replacement has nobody to tell.
	key[ports.IsuVerificationKick]():        noIsu{},
	key[ports.IsuFlowMembers]():             noFlowMembers{},
	key[ports.CredentialReplacedListener](): nil,
	// sport_automation: the catalog jobs run no queue pass.
	key[ports.SportQueueRuns](): noQueuePasses{},
	// links: no link is shared, so no sheet rule is shown or analyzed.
	key[ports.SharedLinks](): noSharedLinks{},
}

func key[T any]() reflect.Type { return reflect.TypeFor[T]() }

type noPush struct{}

func (noPush) SendCheckRequest(context.Context, uuid.UUID, []wire.CheckKind) error { return nil }

func (noPush) SendData(context.Context, uuid.UUID, wire.FcmPayload, time.Time, wire.PushAlert, map[string]string) error {
	return nil
}

func (noPush) SendTyped(context.Context, uuid.UUID, string, any, time.Time, wire.PushAlert) error {
	return nil
}

func (noPush) HasAlertingIOSDevice(context.Context, uuid.UUID) (bool, error) { return false, nil }
func (noPush) HasDeliverableDevice(context.Context, uuid.UUID) (bool, error) { return false, nil }

type noClients struct{}

func (noClients) RecordItmoSession(context.Context, uuid.UUID, *client.ClientHeader, string) error {
	return nil
}

func (noClients) ClearPushSignedOut(context.Context, uuid.UUID, uuid.UUID) error { return nil }

// noMyItmo is My ITMO without the technical credential: Configured is false and a call fails as one without a
// refresh token does (AUTH, CREDENTIAL_REFRESH_FAILED), uncounted.
type noMyItmo struct{}

var errNoMyItmo = errors.New("app: the credentials module is off")

func noCredential[T any]() (ports.MyItmoResult[T], error) {
	return ports.MyItmoResult[T]{Failure: &ports.MyItmoFailure{Reason: ports.MyItmoFailureCredentialRefresh,
		Kind: wire.MyItmoFailureKindAuth, Temporary: true, Cause: errNoMyItmo}}, nil
}

func (noMyItmo) SportTimeSlots(context.Context) (ports.MyItmoResult[[]*ports.MyItmoTimeSlot], error) {
	return noCredential[[]*ports.MyItmoTimeSlot]()
}

func (noMyItmo) SportFilters(context.Context) (ports.MyItmoResult[ports.MyItmoSportFilters], error) {
	return noCredential[ports.MyItmoSportFilters]()
}

func (noMyItmo) SportSemester(context.Context) (ports.MyItmoResult[ports.MyItmoSportSemester], error) {
	return noCredential[ports.MyItmoSportSemester]()
}

func (noMyItmo) SportSchedule(context.Context, jsonx.LocalDate, jsonx.LocalDate) (ports.MyItmoResult[[]*ports.MyItmoSportLesson], error) {
	return noCredential[[]*ports.MyItmoSportLesson]()
}

func (noMyItmo) SportSignLimits(context.Context) (ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit], error) {
	return noCredential[map[int64]ports.MyItmoSportSignLimit]()
}

func (noMyItmo) Personality(context.Context, int) (ports.MyItmoResult[ports.MyItmoPersonality], error) {
	return noCredential[ports.MyItmoPersonality]()
}

func (noMyItmo) Configured(context.Context) (bool, error) { return false, nil }

func (noMyItmo) RecordAuthFailure(context.Context, string) error { return nil }

func (noMyItmo) Rotate(context.Context, wire.ServiceCredential,
	func(context.Context, string, ports.ServiceCredentialState) (*string, *time.Time, error)) (bool, error) {
	return false, nil
}

type noAgents struct{}

func (noAgents) Append(context.Context, uuid.UUID, string, string, any, time.Time) (bool, error) {
	return false, nil
}

func (noAgents) IsLive(context.Context, uuid.UUID, wire.ConnectionScope) (bool, error) {
	return false, nil
}

type noFriendshipNotices struct{}

func (noFriendshipNotices) Deliver(context.Context, ports.FriendshipNotice) error { return nil }

type noIsu struct{}

func (noIsu) Kick(context.Context) error { return nil }

// noFlowMembers answers that nobody is a member of a flow: a FLOW link is shown to nobody but its owner.
type noFlowMembers struct{}

func (noFlowMembers) MatchMembers(context.Context, uuid.UUID, []int64) (map[int64][]ports.FlowMember, error) {
	return nil, nil
}

func (noFlowMembers) IsMember(context.Context, uuid.UUID, int64) (bool, error) { return false, nil }

type noQueuePasses struct{}

func (noQueuePasses) ProcessSections(context.Context) error                     { return nil }
func (noQueuePasses) ReconcileForecasts(context.Context, map[int64]int64) error { return nil }
func (noQueuePasses) NotifyAutoQueue(context.Context, map[int64]ports.MyItmoSportSignLimit) error {
	return nil
}
func (noQueuePasses) NotifyFreeQueue(context.Context, map[int64]ports.MyItmoSportSignLimit) error {
	return nil
}

type noSharedLinks struct{}

func (noSharedLinks) SharedContent(context.Context, uuid.UUID, uuid.UUID) (*ports.SharedLinkContent, error) {
	return nil, nil
}

func (noSharedLinks) IsShared(context.Context, string) (bool, error) { return false, nil }

// Each stand-in implements its port.
var (
	_ ports.PushSender          = noPush{}
	_ ports.CheckRequestSender  = noPush{}
	_ ports.Deliverability      = noPush{}
	_ ports.ItmoSessionRecorder = noClients{}
	_ ports.PushSignOutClearer  = noClients{}
	_ ports.MyItmo              = noMyItmo{}
	_ ports.MyItmoAuthFailures  = noMyItmo{}
	_ ports.CredentialRotation  = noMyItmo{}
	_ ports.AgentEvents         = noAgents{}
	_ ports.AgentReachability   = noAgents{}
	_ ports.FriendshipNotifier  = noFriendshipNotices{}
	_ ports.IsuVerificationKick = noIsu{}
	_ ports.IsuFlowMembers      = noFlowMembers{}
	_ ports.SportQueueRuns      = noQueuePasses{}
	_ ports.SharedLinks         = noSharedLinks{}
)
