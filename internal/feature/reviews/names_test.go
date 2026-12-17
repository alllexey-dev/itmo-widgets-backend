package reviews

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
)

const nameless = 471000

// fakeNames is a directory that answers value, or names(isu), or fails with failure; it records its calls.
type fakeNames struct {
	mu      sync.Mutex
	calls   []int
	value   string
	names   func(int) string
	failure error
}

func (f *fakeNames) source(_ context.Context, isu int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, isu)
	if f.failure != nil {
		return "", f.failure
	}
	if f.names != nil {
		return f.names(isu), nil
	}
	return f.value, nil
}

func newNames() (*officialNames, *fakeNames, *clock.Fake) {
	c := clock.At(time.Date(2026, 9, 24, 9, 0, 0, 0, time.UTC))
	f := &fakeNames{}
	return newOfficialNames(f.source, c), f, c
}

func mustName(t *testing.T, o *officialNames, isu int) string {
	t.Helper()
	name, err := o.name(context.Background(), isu)
	if err != nil {
		t.Fatal(err)
	}
	return name
}

func TestANameIsCachedForTwelveHours(t *testing.T) {
	o, f, c := newNames()
	f.value = "Иванов Иван Иванович"
	if got := mustName(t, o, teacher); got != "Иванов Иван Иванович" {
		t.Fatal(got)
	}
	f.value = "Петров Пётр Петрович"
	c.Advance(12*time.Hour - time.Second)
	if got := mustName(t, o, teacher); got != "Иванов Иван Иванович" || !slices.Equal(f.calls, []int{teacher}) {
		t.Fatalf("%q %v", got, f.calls)
	}
	c.Advance(time.Second)
	if got := mustName(t, o, teacher); got != "Петров Пётр Петрович" || len(f.calls) != 2 {
		t.Fatalf("%q %v", got, f.calls)
	}
}

func TestAMissingNameIsCachedLikeAFoundOne(t *testing.T) {
	o, f, _ := newNames()
	if mustName(t, o, teacher) != "" || mustName(t, o, teacher) != "" || !slices.Equal(f.calls, []int{teacher}) {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestATemporaryFailureKeepsTheLastNameAndPausesEveryLookup(t *testing.T) {
	o, f, c := newNames()
	f.value = "Иванов Иван Иванович"
	mustName(t, o, teacher)
	c.Advance(12 * time.Hour)
	f.failure = errNameUnavailable{temporary: true}

	if got := mustName(t, o, teacher); got != "Иванов Иван Иванович" {
		t.Fatal(got)
	}
	if got := mustName(t, o, otherTeacher); got != "" {
		t.Fatal(got)
	}
	if !slices.Equal(f.calls, []int{teacher, teacher}) {
		t.Fatalf("the outage pauses lookups of other teachers: %v", f.calls)
	}

	c.Advance(30 * time.Second)
	f.failure, f.value = nil, "Петров Пётр Петрович"
	if mustName(t, o, otherTeacher) != "Петров Пётр Петрович" || mustName(t, o, teacher) != "Петров Пётр Петрович" {
		t.Fatal("not renamed")
	}
	if !slices.Equal(f.calls, []int{teacher, teacher, otherTeacher, teacher}) {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestAFailureForOnePersonRetriesThatPersonOnlyAfterThirtySeconds(t *testing.T) {
	o, f, c := newNames()
	f.failure = errNameUnavailable{temporary: false}
	if mustName(t, o, teacher) != "" || mustName(t, o, teacher) != "" {
		t.Fatal("a name")
	}
	f.failure, f.value = nil, "Петров Пётр Петрович"
	if mustName(t, o, otherTeacher) != "Петров Пётр Петрович" || !slices.Equal(f.calls, []int{teacher, otherTeacher}) {
		t.Fatalf("calls %v", f.calls)
	}
	c.Advance(30 * time.Second)
	if mustName(t, o, teacher) != "Петров Пётр Петрович" {
		t.Fatal("not retried")
	}
}

func TestAPageGetsCachedNamesAtOnceAndLooksUpAtMostTenOthers(t *testing.T) {
	o, f, _ := newNames()
	f.value = "Кэшированный Преподаватель"
	mustName(t, o, teacher)
	f.calls = nil
	f.names = func(isu int) string {
		if isu == nameless {
			return ""
		}
		return "Преподаватель " + strconv.Itoa(isu)
	}
	var others []int
	for i := 1; i <= 12; i++ {
		others = append(others, otherTeacher+i)
	}
	named := func(isus []int) map[int]string {
		out := map[int]string{}
		for _, isu := range isus {
			out[isu] = "Преподаватель " + strconv.Itoa(isu)
		}
		return out
	}

	page := append(append([]int{teacher, nameless}, others...), teacher)
	names, err := o.names(context.Background(), page)
	if err != nil {
		t.Fatal(err)
	}

	if want := append([]int{nameless}, others[:9]...); !slices.Equal(f.calls, want) {
		t.Fatalf("ten lookups in page order, the cached name none: %v", f.calls)
	}
	want := named(others[:9])
	want[teacher] = "Кэшированный Преподаватель"
	if !maps.Equal(names, want) {
		t.Fatalf("names %v", names)
	}

	f.calls = nil
	next, _ := o.names(context.Background(), others)
	if !slices.Equal(f.calls, others[9:]) || !maps.Equal(next, named(others)) {
		t.Fatalf("the next load names the rest: %v %v", f.calls, next)
	}
	if empty, _ := o.names(context.Background(), nil); len(empty) != 0 {
		t.Fatalf("empty %v", empty)
	}
}

func TestAnOutageCostsAPageOneLookupAndKeepsTheNamesItHad(t *testing.T) {
	o, f, c := newNames()
	f.value = "Иванов Иван Иванович"
	mustName(t, o, teacher)
	c.Advance(12 * time.Hour)
	f.calls, f.failure = nil, errNameUnavailable{temporary: true}

	names, err := o.names(context.Background(), []int{otherTeacher, teacher, otherTeacher + 1})

	if err != nil || !slices.Equal(f.calls, []int{otherTeacher}) || !maps.Equal(names, map[int]string{teacher: "Иванов Иван Иванович"}) {
		t.Fatalf("calls %v, names %v, %v", f.calls, names, err)
	}
}

func TestTheCacheKeepsTheMostRecentlyUsedNames(t *testing.T) {
	o, f, _ := newNames()
	f.names = func(isu int) string { return strconv.Itoa(isu) }
	for isu := 1; isu <= nameCacheEntries; isu++ {
		mustName(t, o, isu)
	}
	mustName(t, o, 1) // used again: the eldest is now 2
	mustName(t, o, nameCacheEntries+1)
	f.calls = nil
	mustName(t, o, 1)
	mustName(t, o, 2)
	if !slices.Equal(f.calls, []int{2}) {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestACallerErrorIsNotCachedAsAnOutage(t *testing.T) {
	o, f, _ := newNames()
	bug := errors.New("synthetic bug")
	f.failure = bug
	if _, err := o.name(context.Background(), teacher); !errors.Is(err, bug) {
		t.Fatal(err)
	}
	f.failure, f.value = nil, "Иванов Иван Иванович"
	if mustName(t, o, otherTeacher) != "Иванов Иван Иванович" {
		t.Fatal("paused by a bug")
	}
}

// fakeMyItmo answers Personality with answer; every other call is a bug of the test.
type fakeMyItmo struct {
	ports.MyItmo
	calls  []int
	answer func(isu int) (ports.MyItmoResult[ports.MyItmoPersonality], error)
}

func (f *fakeMyItmo) Personality(_ context.Context, isu int) (ports.MyItmoResult[ports.MyItmoPersonality], error) {
	f.calls = append(f.calls, isu)
	return f.answer(isu)
}

func personality(isu int, fio *string) func(int) (ports.MyItmoResult[ports.MyItmoPersonality], error) {
	return func(int) (ports.MyItmoResult[ports.MyItmoPersonality], error) {
		return ports.MyItmoResult[ports.MyItmoPersonality]{Value: ports.MyItmoPersonality{ISU: int64(isu), Fio: fio}}, nil
	}
}

func TestTheMyItmoSourceReadsOnlyTheTrimmedNameOfTheRequestedPerson(t *testing.T) {
	gateway := &fakeMyItmo{answer: personality(teacher, ptr("  Иванов Иван Иванович  "))}
	if got, err := myItmoNames(gateway)(context.Background(), teacher); err != nil || got != "Иванов Иван Иванович" {
		t.Fatalf("%q %v", got, err)
	}
	if !slices.Equal(gateway.calls, []int{teacher}) {
		t.Fatalf("calls %v", gateway.calls)
	}
	for _, answer := range []func(int) (ports.MyItmoResult[ports.MyItmoPersonality], error){
		personality(otherTeacher, ptr("Петров Пётр Петрович")),
		personality(teacher, ptr("   ")),
		personality(teacher, nil),
	} {
		if got, err := myItmoNames(&fakeMyItmo{answer: answer})(context.Background(), teacher); err != nil || got != "" {
			t.Errorf("%q %v", got, err)
		}
	}
}

func TestMyItmoFailuresAreTemporaryOnlyForOutages(t *testing.T) {
	failure := func(temporary bool) func(int) (ports.MyItmoResult[ports.MyItmoPersonality], error) {
		return func(int) (ports.MyItmoResult[ports.MyItmoPersonality], error) {
			return ports.MyItmoResult[ports.MyItmoPersonality]{Failure: &ports.MyItmoFailure{Temporary: temporary}}, nil
		}
	}
	for _, c := range []struct {
		answer    func(int) (ports.MyItmoResult[ports.MyItmoPersonality], error)
		temporary bool
	}{
		{failure(true), true},
		{failure(false), false},
		{func(int) (ports.MyItmoResult[ports.MyItmoPersonality], error) {
			return ports.MyItmoResult[ports.MyItmoPersonality]{}, errors.New("synthetic")
		}, true},
	} {
		_, err := myItmoNames(&fakeMyItmo{answer: c.answer})(context.Background(), teacher)
		var unavailable errNameUnavailable
		if !errors.As(err, &unavailable) || unavailable.temporary != c.temporary || err.Error() != "Person name unavailable" {
			t.Errorf("%v, want temporary %t", err, c.temporary)
		}
	}
	var unavailable errNameUnavailable
	if _, err := myItmoNames(nil)(context.Background(), teacher); !errors.As(err, &unavailable) || !unavailable.temporary {
		t.Errorf("no gateway: %v", err)
	}
}

func TestTheMyItmoSourceRefusesToRunInsideATransaction(t *testing.T) {
	e := newEnv(t)
	gateway := &fakeMyItmo{answer: personality(teacher, ptr("Иванов Иван Иванович"))}
	err := e.db.InReadTx(e.ctx(), func(ctx context.Context) error {
		_, err := myItmoNames(gateway)(ctx, teacher)
		return err
	})
	var unavailable errNameUnavailable
	if err == nil || errors.As(err, &unavailable) || len(gateway.calls) != 0 {
		t.Fatalf("%v, calls %v", err, gateway.calls)
	}
}

func TestTeacherNamesPreferTheNameOfACopy(t *testing.T) {
	e := newEnv(t)
	e.copy(teacher, nil)
	gateway := &fakeMyItmo{answer: func(isu int) (ports.MyItmoResult[ports.MyItmoPersonality], error) {
		return personality(isu, ptr("Официальный "+strconv.Itoa(isu)))(isu)
	}}
	deps := e.deps()
	deps.MyItmo = gateway
	names := New(deps).Names()

	got, err := names.Of(e.ctx(), []int{teacher, otherTeacher, teacher})
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, map[int]string{teacher: "Synthetic teacher", otherTeacher: "Официальный " + strconv.Itoa(otherTeacher)}) {
		t.Fatalf("names %v", got)
	}
	if !slices.Equal(gateway.calls, []int{otherTeacher}) {
		t.Fatalf("calls %v", gateway.calls)
	}
	if empty, _ := names.Of(e.ctx(), nil); len(empty) != 0 {
		t.Fatalf("empty %v", empty)
	}
}
