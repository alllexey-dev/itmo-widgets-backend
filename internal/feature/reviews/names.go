package reviews

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// teacherNames is the one way staff see a teacher's name, in the moderation queue and case, the audit and the AI
// summaries: the name of an active Reviews copy, otherwise the official name (at most 10 uncached My ITMO lookups per
// call). Call it after the transaction; nothing is stored.
type teacherNames struct {
	copies   ports.ExternalReviews
	official *officialNames
}

var _ ports.TeacherNames = teacherNames{}

// Of are the names of the known teachers among isus; a teacher neither source knows is absent.
func (t teacherNames) Of(ctx context.Context, isus []int) (map[int]string, error) {
	out := map[int]string{}
	if len(isus) == 0 {
		return out, nil
	}
	if t.copies != nil {
		fromCopies, err := t.copies.ActiveTeacherNames(ctx, distinct(isus))
		if err != nil {
			return nil, err
		}
		for isu, name := range fromCopies {
			out[isu] = name
		}
	}
	var rest []int
	for _, isu := range isus {
		if _, ok := out[isu]; !ok {
			rest = append(rest, isu)
		}
	}
	official, err := t.official.names(ctx, rest)
	if err != nil {
		return nil, err
	}
	for isu, name := range official {
		out[isu] = name
	}
	return out, nil
}

// errNameUnavailable is a failed directory lookup; temporary when it says nothing about the person (an outage).
type errNameUnavailable struct{ temporary bool }

func (e errNameUnavailable) Error() string { return "Person name unavailable" }

// nameSource is the full name of an ISU person from the official directory; "" when the directory has none.
type nameSource func(ctx context.Context, isu int) (string, error)

// myItmoNames reads only `fio` of the My ITMO personality, for staff; the name is never stored.
func myItmoNames(gateway ports.MyItmo) nameSource {
	return func(ctx context.Context, isu int) (string, error) {
		if db.Active(ctx) {
			return "", errors.New("reviews: directory I/O requires no transaction")
		}
		if gateway == nil {
			return "", errNameUnavailable{temporary: true}
		}
		result, err := gateway.Personality(ctx, isu)
		if err != nil {
			return "", errNameUnavailable{temporary: true}
		}
		if result.Failure != nil {
			return "", errNameUnavailable{temporary: result.Failure.Temporary}
		}
		if result.Value.ISU != int64(isu) || result.Value.Fio == nil {
			return "", nil
		}
		return trimJava(*result.Value.Fio), nil
	}
}

const (
	nameCacheEntries = 4096
	pageLookups      = 10
	nameTTL          = 12 * time.Hour
	nameRetryDelay   = 30 * time.Second
)

type nameEntry struct {
	isu     int
	name    string // "" when the directory has none or nothing was known before a failure
	retryAt time.Time
}

// officialNames are the official teacher names from My ITMO, cached in memory only (LRU by access, at most 4096). A
// name is kept 12 hours; a failed lookup keeps the previous name and is retried after 30 seconds, and an outage
// pauses every lookup for 30 seconds, so it does not cost a timeout for every case of the queue.
type officialNames struct {
	source nameSource
	clock  clock.Clock

	mu         sync.Mutex
	order      *list.List
	entries    map[int]*list.Element
	sourceWait time.Time

	locks [32]sync.Mutex
}

func newOfficialNames(source nameSource, c clock.Clock) *officialNames {
	return &officialNames{source: source, clock: c, order: list.New(), entries: map[int]*list.Element{}}
}

// cached is the entry of isu, touched as the most recently used; nil when there is none.
func (o *officialNames) cached(isu int) *nameEntry {
	o.mu.Lock()
	defer o.mu.Unlock()
	el, ok := o.entries[isu]
	if !ok {
		return nil
	}
	o.order.MoveToBack(el)
	e := *el.Value.(*nameEntry)
	return &e
}

func (o *officialNames) put(e nameEntry) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if el, ok := o.entries[e.isu]; ok {
		el.Value = &e
		o.order.MoveToBack(el)
		return
	}
	o.entries[e.isu] = o.order.PushBack(&e)
	if o.order.Len() > nameCacheEntries {
		eldest := o.order.Front()
		o.order.Remove(eldest)
		delete(o.entries, eldest.Value.(*nameEntry).isu)
	}
}

// name is the official name of isu; "" when the directory has none, or is unavailable and nothing was cached before.
// An error is a bug of the caller (a lookup inside a transaction), never an answer of the directory.
func (o *officialNames) name(ctx context.Context, isu int) (string, error) {
	lock := &o.locks[((isu%len(o.locks))+len(o.locks))%len(o.locks)]
	lock.Lock()
	defer lock.Unlock()
	now := o.clock.Now()
	previous := o.cached(isu)
	if previous != nil && now.Before(previous.retryAt) {
		return previous.name, nil
	}
	o.mu.Lock()
	paused := now.Before(o.sourceWait)
	o.mu.Unlock()
	if paused {
		if previous != nil {
			return previous.name, nil
		}
		return "", nil
	}
	found, err := o.source(ctx, isu)
	entry := nameEntry{isu: isu, name: found, retryAt: o.clock.Now().Add(nameTTL)}
	if err != nil {
		var unavailable errNameUnavailable
		if !errors.As(err, &unavailable) {
			return "", err
		}
		retryAt := o.clock.Now().Add(nameRetryDelay)
		if unavailable.temporary {
			o.mu.Lock()
			o.sourceWait = retryAt
			o.mu.Unlock()
		}
		entry = nameEntry{isu: isu, retryAt: retryAt}
		if previous != nil {
			entry.name = previous.name
		}
	}
	o.put(entry)
	return entry.name, nil
}

// names are the names of a list page, absent when unknown. Fresh cached names come at once; at most pageLookups
// others are looked up, in the order given, so a long page names its first rows and the rest on a later load. The
// others keep a name cached before, if any.
func (o *officialNames) names(ctx context.Context, isus []int) (map[int]string, error) {
	now := o.clock.Now()
	out := map[int]string{}
	lookups := 0
	for _, isu := range distinct(isus) {
		entry := o.cached(isu)
		var name string
		if (entry == nil || !now.Before(entry.retryAt)) && lookups < pageLookups {
			lookups++
			var err error
			if name, err = o.name(ctx, isu); err != nil {
				return nil, err
			}
		} else if entry != nil {
			name = entry.name
		}
		if name != "" {
			out[isu] = name
		}
	}
	return out, nil
}
