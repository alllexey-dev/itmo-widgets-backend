package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	maxName  = 60
	maxIcon  = 8192
	maxRoles = 10
	// secretPrefix lets a leaked secret be recognized.
	secretPrefix = "iwsvc_"
)

var (
	idPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	pathPattern = regexp.MustCompile(`^/[a-z0-9][a-z0-9-]{0,31}$`)
	rolePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	// reservedPaths are Backend's own.
	reservedPaths = []string{"/api", "/internal"}
)

// admin is ports.ServicesAdmin and ports.ServicesAccountDeletion. The caller checks the role of the admin and writes
// the audit. Logs carry service ids only.
type admin struct {
	db          *db.DB
	store       *store
	registry    *registry
	clock       clock.Clock
	locker      ports.UserLocker
	connections ports.ClientConnections
	log         *slog.Logger
}

func notFound() error { return apierr.NotFoundf("Service not found") }

func newSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("services: no randomness: " + err.Error())
	}
	return secretPrefix + base64.RawURLEncoding.EncodeToString(b)
}

func hashOf(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func secretMatches(secret, hash string) bool {
	return subtle.ConstantTimeCompare([]byte(hashOf(secret)), []byte(hash)) == 1
}

func (a *admin) Services(ctx context.Context) ([]ports.WebServiceEntry, error) {
	out := []ports.WebServiceEntry{}
	err := a.db.InReadTx(ctx, func(ctx context.Context) error {
		list, err := a.store.entries(ctx)
		if err != nil {
			return err
		}
		people, err := a.store.people(ctx)
		if err != nil {
			return err
		}
		for _, e := range list {
			out = append(out, ports.WebServiceEntry{Service: e.WebService, People: people[e.ID]})
		}
		return nil
	})
	return out, err
}

func (a *admin) SaveService(ctx context.Context, w ports.WebService) (ports.SavedWebService, error) {
	if err := db.MustTx(ctx); err != nil {
		return ports.SavedWebService{}, err
	}
	if err := validate(w); err != nil {
		return ports.SavedWebService{}, err
	}
	existing, err := a.store.lock(ctx, w.ID)
	if err != nil {
		return ports.SavedWebService{}, err
	}
	people, err := a.store.people(ctx)
	if err != nil {
		return ports.SavedWebService{}, err
	}
	out := ports.SavedWebService{Entry: ports.WebServiceEntry{Service: w, People: people[w.ID]}}
	if existing != nil && reflect.DeepEqual(existing.WebService, w) {
		return out, nil
	}
	if err := a.checkReferences(ctx, w); err != nil {
		return ports.SavedWebService{}, err
	}
	out.Changed = true
	if existing == nil {
		secret := newSecret()
		inserted, err := a.store.insert(ctx, w, hashOf(secret))
		if err != nil {
			return ports.SavedWebService{}, err
		}
		if !inserted {
			return ports.SavedWebService{}, apierr.AlreadyExists()
		}
		out.Created, out.Secret = true, &secret
	} else {
		used, err := a.store.usedRoles(ctx, w.ID)
		if err != nil {
			return ports.SavedWebService{}, err
		}
		for _, role := range used {
			if !slices.Contains(w.Roles, role) {
				return ports.SavedWebService{}, apierr.BusinessRulef("People still hold the role %s", role)
			}
		}
		if err := a.store.update(ctx, w); err != nil {
			return ports.SavedWebService{}, err
		}
	}
	a.registry.changed(ctx)
	a.log.Info("service saved", "service", w.ID, "created", out.Created)
	return out, nil
}

// validate holds the rules of an entry (400 invalid_request_data).
func validate(w ports.WebService) error {
	switch {
	case !idPattern.MatchString(w.ID):
		return apierr.InvalidRequestDataf("id is 1-32 characters of a-z, 0-9 and -, not starting with -")
	case !pathPattern.MatchString(w.Path):
		return apierr.InvalidRequestDataf("path is one segment: / and 1-32 characters of a-z, 0-9 and -")
	case slices.Contains(reservedPaths, w.Path):
		return apierr.InvalidRequestDataf("This path is taken by Backend")
	case w.Name == "" || strings.TrimSpace(w.Name) != w.Name || utf8.RuneCountInString(w.Name) > maxName:
		return apierr.InvalidRequestDataf("name must be 1-%d characters, trimmed", maxName)
	case !strings.HasPrefix(w.Icon, "data:image/") || len(w.Icon) > maxIcon:
		return apierr.InvalidRequestDataf("icon must be a data:image/ URI of at most %d characters", maxIcon)
	case len(w.Roles) == 0 || len(w.Roles) > maxRoles:
		return apierr.InvalidRequestDataf("roles must name 1 to %d roles", maxRoles)
	case w.ClientID != nil && w.Visibility != wire.ServiceVisibilityClosed:
		return apierr.InvalidRequestDataf("Only a closed service may have a connection client")
	}
	for i, role := range w.Roles {
		if !rolePattern.MatchString(role) {
			return apierr.InvalidRequestDataf("A role is 1-32 characters of a-z, 0-9, _ and -, starting with a letter")
		}
		if slices.Contains(w.Roles[:i], role) {
			return apierr.InvalidRequestDataf("Each role at most once")
		}
	}
	return nil
}

func (a *admin) checkReferences(ctx context.Context, w ports.WebService) error {
	if w.ClientID != nil {
		if ok, err := a.store.clientExists(ctx, *w.ClientID); err != nil {
			return err
		} else if !ok {
			return apierr.InvalidRequestDataf("Unknown clientId")
		}
	}
	path, client, err := a.store.taken(ctx, w)
	switch {
	case err != nil:
		return err
	case path:
		return apierr.BusinessRulef("Another service has this path")
	case client:
		return apierr.BusinessRulef("Another service has this connection client")
	}
	return nil
}

func (a *admin) NewSecret(ctx context.Context, id string) (string, error) {
	if err := db.MustTx(ctx); err != nil {
		return "", err
	}
	e, err := a.store.lock(ctx, id)
	if err != nil {
		return "", err
	}
	if e == nil {
		return "", notFound()
	}
	secret := newSecret()
	if err := a.store.setSecret(ctx, id, hashOf(secret)); err != nil {
		return "", err
	}
	a.registry.changed(ctx)
	a.log.Info("service secret replaced", "service", id)
	return secret, nil
}

func (a *admin) Access(ctx context.Context, id string) ([]ports.ServiceAccess, error) {
	var out []ports.ServiceAccess
	err := a.db.InReadTx(ctx, func(ctx context.Context) error {
		list, err := a.store.entries(ctx)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(list, func(e *entry) bool { return e.ID == id }) {
			return notFound()
		}
		out, err = a.store.access(ctx, id)
		return err
	})
	return out, err
}

func (a *admin) Grant(ctx context.Context, id string, isu int, role string, byISU int) (ports.ServiceAccess, *string, error) {
	var none ports.ServiceAccess
	if err := db.MustTx(ctx); err != nil {
		return none, nil, err
	}
	if isu <= 0 {
		return none, nil, apierr.InvalidRequestDataf("isu must be a positive ISU number")
	}
	e, err := a.store.lock(ctx, id)
	if err != nil {
		return none, nil, err
	}
	if e == nil {
		return none, nil, notFound()
	}
	if !slices.Contains(e.Roles, role) {
		return none, nil, apierr.InvalidRequestDataf("The service has no such role")
	}
	held, err := a.store.accessOf(ctx, id, isu)
	if err != nil {
		return none, nil, err
	}
	var previous *string
	if held != nil {
		if held.Role == role {
			return *held, &held.Role, nil
		}
		previous = &held.Role
	}
	granted := ports.ServiceAccess{ISU: isu, Role: role, GrantedByISU: byISU, GrantedAt: a.clock.Now()}
	if err := a.store.grant(ctx, id, granted); err != nil {
		return none, nil, err
	}
	a.registry.changed(ctx)
	a.log.Info("service role granted", "service", id)
	return granted, previous, nil
}

// Revoke locks the user before the service, as an approval of a pairing holds the user row while it asks MayPair: either
// the approval sees the role gone, or this sees its connection.
func (a *admin) Revoke(ctx context.Context, id string, isu int) (*ports.RevokedServiceAccess, error) {
	if err := db.MustTx(ctx); err != nil {
		return nil, err
	}
	userID, exists, err := a.locker.LockByISU(ctx, isu)
	if err != nil {
		return nil, err
	}
	e, err := a.store.lock(ctx, id)
	if err != nil {
		return nil, err
	}
	if e == nil {
		return nil, notFound()
	}
	held, err := a.store.accessOf(ctx, id, isu)
	if err != nil || held == nil {
		return nil, err
	}
	if err := a.store.revoke(ctx, id, isu); err != nil {
		return nil, err
	}
	out := &ports.RevokedServiceAccess{Role: held.Role}
	if exists && e.ClientID != nil {
		if out.Connections, err = a.connections.RevokeOfClient(ctx, userID, *e.ClientID); err != nil {
			return nil, err
		}
	}
	a.registry.changed(ctx)
	a.log.Info("service role revoked", "service", id, "connections", out.Connections)
	return out, nil
}

// DeleteAccount is ports.ServicesAccountDeletion.
func (a *admin) DeleteAccount(ctx context.Context, isu, placeholderISU int) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	gone, err := a.store.deleteAccount(ctx, isu, placeholderISU)
	if err != nil {
		return err
	}
	if gone {
		a.registry.changed(ctx)
	}
	return nil
}
