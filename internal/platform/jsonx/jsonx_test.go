package jsonx

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type color string

func (color) EnumValues() []string { return []string{"RED", "GREEN"} }

type inner struct {
	Name string `json:"name"`
}

type sample struct {
	ID       int64           `json:"id"`
	Title    *string         `json:"title"`
	Tags     []string        `json:"tags"`
	Maybe    *[]string       `json:"maybe"`
	Extra    map[string]*int `json:"extra"`
	Inner    inner           `json:"inner"`
	Opt      *inner          `json:"opt"`
	Proto    *int            `json:"protocol" jsonx:"omitnull"`
	Raw      json.RawMessage `json:"raw"`
	IsMine   bool            `json:"isMine"`
	hidden   int
	Internal string `json:"-"`
}

func TestMarshalKeepsNullsAndWritesEmptyLists(t *testing.T) {
	got, err := Marshal(sample{ID: 7, Raw: json.RawMessage(`{"a": 0.5, "b": [1, 2]}`)})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":7,"title":null,"tags":[],"maybe":null,"extra":{},"inner":{"name":""},"opt":null,"raw":{"a":0.5,"b":[1,2]},"isMine":false}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestMarshalWritesRawUTF8WithoutHTMLEscapes(t *testing.T) {
	got, _ := Marshal(map[string]string{"k": "Привет <b> & \"q\" \\ \n\t\x01"})
	want := `{"k":"Привет <b> & \"q\" \\ \n\t\u0001"}`
	if string(got) != want {
		t.Fatalf("got %s want %s", got, want)
	}
	if strings.HasSuffix(string(got), "\n") {
		t.Fatal("trailing newline")
	}
}

func TestMarshalUnitIsAnEmptyObject(t *testing.T) {
	got, _ := Marshal(struct{}{})
	if string(got) != "{}" {
		t.Fatalf("got %s", got)
	}
}

func TestMarshalOmitNullDropsMembersAndMapValuesButNotListElements(t *testing.T) {
	one := 1
	v := sample{ID: 1, Extra: map[string]*int{"a": nil, "b": &one}, Raw: json.RawMessage(`{"x":null,"y":[null,{"z":null,"w":1}]}`)}
	got, err := MarshalOmitNull(v)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":1,"tags":[],"extra":{"b":1},"inner":{"name":""},"raw":{"y":[null,{"w":1}]},"isMine":false}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestInstantFractionComesInGroupsOfThree(t *testing.T) {
	base := time.Date(2026, 10, 5, 9, 0, 0, 0, time.FixedZone("MSK", 3*3600))
	cases := map[int]string{
		0:           "2026-10-05T06:00:00Z",
		120_000_000: "2026-10-05T06:00:00.120Z",
		123_456_000: "2026-10-05T06:00:00.123456Z",
		123_456_789: "2026-10-05T06:00:00.123456789Z",
	}
	for ns, want := range cases {
		if got := NewInstant(base.Add(time.Duration(ns))).String(); got != want {
			t.Errorf("%d ns: got %s want %s", ns, got, want)
		}
	}
}

func TestOffsetDateTimeKeepsItsOffsetAndTrimsTheFraction(t *testing.T) {
	msk := time.FixedZone("", 3*3600)
	got := NewOffsetDateTime(time.Date(2026, 9, 30, 10, 0, 0, 120_000_000, msk)).String()
	if got != "2026-09-30T10:00:00.12+03:00" {
		t.Fatalf("got %s", got)
	}
	if got := NewOffsetDateTime(time.Date(2026, 9, 30, 7, 0, 0, 0, time.UTC)).String(); got != "2026-09-30T07:00:00Z" {
		t.Fatalf("got %s", got)
	}
}

func TestDateTimesReadWithoutSecondsAndNormalizeToUTC(t *testing.T) {
	var v struct {
		At   OffsetDateTime `json:"at"`
		Then Instant        `json:"then"`
	}
	if err := Unmarshal([]byte(`{"at":"2026-11-04T10:00+03:00","then":"2026-11-04T07:00Z"}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.At.String() != "2026-11-04T07:00:00Z" || v.Then.String() != "2026-11-04T07:00:00Z" {
		t.Fatalf("got %s %s", v.At, v.Then)
	}
}

func TestLocalTimeAndDate(t *testing.T) {
	var v struct {
		Start LocalTime `json:"start"`
		End   LocalTime `json:"end"`
		Day   LocalDate `json:"day"`
	}
	if err := Unmarshal([]byte(`{"start":"08:20","end":"09:50:00","day":"2026-10-06"}`), &v); err != nil {
		t.Fatal(err)
	}
	got, _ := Marshal(v)
	if string(got) != `{"start":"08:20:00","end":"09:50:00","day":"2026-10-06"}` {
		t.Fatalf("got %s", got)
	}
	if v.Day.AddDays(26).String() != "2026-11-01" || !v.Day.Before(v.Day.AddDays(1)) {
		t.Fatal("date arithmetic")
	}
}

type request struct {
	Name   string     `json:"name" jsonx:"required"`
	Count  int        `json:"count"`
	Flag   bool       `json:"flag"`
	Color  color      `json:"color"`
	Note   *string    `json:"note"`
	Items  []int64    `json:"items"`
	Strict StrictBool `json:"strict"`
	Limit  int        `json:"limit"`
}

func (r *request) SetDefaults() { r.Limit = 20; r.Color = "RED" }

func TestDecodeIsLenientTheWayJacksonIs(t *testing.T) {
	var r request
	body := `{"name":"a","Name":"ignored","count":null,"flag":null,"unknown":{"x":1},"name":"last wins","items":["3",4.9]} trailing`
	if err := Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	if r.Name != "last wins" || r.Count != 0 || r.Flag || r.Limit != 20 || r.Color != "RED" || r.Note != nil {
		t.Fatalf("got %+v", r)
	}
	if len(r.Items) != 2 || r.Items[0] != 3 || r.Items[1] != 4 {
		t.Fatalf("items %v", r.Items)
	}
}

func TestDecodeNullForAPrimitiveIsZeroNotTheDefault(t *testing.T) {
	var r request
	if err := Unmarshal([]byte(`{"name":"a","limit":null}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.Limit != 0 {
		t.Fatalf("limit %d", r.Limit)
	}
}

func TestDecodeNullElementOfANumberListIsAnError(t *testing.T) {
	var ids []int64
	err := Unmarshal([]byte(`[null]`), &ids)
	var je *Error
	if !errors.As(err, &je) || je.Path != "[0]" {
		t.Fatalf("got %v", err)
	}
	var refs []*int64
	if err := Unmarshal([]byte(`[null,2]`), &refs); err != nil || refs[0] != nil || *refs[1] != 2 {
		t.Fatalf("pointer list: %v %v", err, refs)
	}
}

func TestDecodeRejects(t *testing.T) {
	cases := map[string]string{
		"missing required":    `{}`,
		"null for a string":   `{"name":null}`,
		"null for a list":     `{"name":"a","items":null}`,
		"unknown enum":        `{"name":"a","color":"BLUE"}`,
		"enum ordinal":        `{"name":"a","color":0}`,
		"lowercase enum":      `{"name":"a","color":"red"}`,
		"object for a string": `{"name":{}}`,
		"string for a list":   `{"name":"a","items":"x"}`,
		"non-boolean strict":  `{"name":"a","strict":1}`,
		"text for an int":     `{"name":"a","count":"x"}`,
		"boolean for an int":  `{"name":"a","count":true}`,
		"malformed":           `{"name":`,
		"not an object":       `[1]`,
		"int overflow":        `{"name":"a","items":[1e40]}`,
		"null list element":   `{"name":"a","items":[1,null]}`,
	}
	for name, body := range cases {
		var r request
		err := Unmarshal([]byte(body), &r)
		var je *Error
		if !errors.As(err, &je) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestDecodeCoercesScalars(t *testing.T) {
	var r request
	if err := Unmarshal([]byte(`{"name":12,"count":"7","flag":"true","strict":true}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.Name != "12" || r.Count != 7 || !r.Flag || !bool(r.Strict) {
		t.Fatalf("got %+v", r)
	}
}

// A Go int is a Kotlin Int: Jackson refuses a value outside 32 bits, so it must not reach a 32-bit column. A Kotlin
// Long is an int64.
func TestDecodeIntIsThirtyTwoBits(t *testing.T) {
	var v struct {
		Int   int     `json:"int"`
		Ptr   *int    `json:"ptr"`
		List  []int   `json:"list"`
		Long  int64   `json:"long"`
		Longs []int64 `json:"longs"`
	}
	ok := `{"int":2147483647,"ptr":-2147483648,"list":[1,2147483647],"long":99999999999,"longs":[99999999999]}`
	if err := Unmarshal([]byte(ok), &v); err != nil || v.Int != 2147483647 || *v.Ptr != -2147483648 || v.Long != 99999999999 {
		t.Fatalf("%v %+v", err, v)
	}
	for _, body := range []string{`{"int":2147483648}`, `{"int":99999999999}`, `{"ptr":-2147483649}`, `{"list":[1,4294967296]}`,
		`{"int":"99999999999"}`, `{"int":3e10}`} {
		if err := Unmarshal([]byte(body), &v); err == nil {
			t.Errorf("%s accepted", body)
		}
	}
}

func TestStrictRefusesUnknownKeysAndKeepsOffsets(t *testing.T) {
	var v struct {
		At OffsetDateTime `json:"at"`
	}
	if err := UnmarshalStrict([]byte(`{"at":"2026-09-30T10:00:00+03:00"}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.At.String() != "2026-09-30T10:00:00+03:00" {
		t.Fatalf("got %s", v.At)
	}
	if err := UnmarshalStrict([]byte(`{"at":"2026-09-30T10:00:00+03:00","more":1}`), &v); err == nil {
		t.Fatal("unknown key accepted")
	}
}

type failing struct{}

var errCustom = errors.New("custom")

func (*failing) UnmarshalJSON([]byte) error { return errCustom }

func TestACustomReaderErrorStaysInTheChain(t *testing.T) {
	var v struct {
		F failing `json:"f"`
	}
	if err := Unmarshal([]byte(`{"f":{}}`), &v); !errors.Is(err, errCustom) {
		t.Fatalf("got %v", err)
	}
}

type ids struct {
	ID    uuid.UUID            `json:"id"`
	Ref   *uuid.UUID           `json:"ref"`
	List  []uuid.UUID          `json:"list"`
	ByKey map[string]uuid.UUID `json:"byKey"`
}

func TestDecodeUUIDOnlyInTheCanonicalForm(t *testing.T) {
	const canonical = "123e4567-e89b-12d3-a456-426614174000"
	want := uuid.MustParse(canonical)
	var v ids
	body := `{"id":"123E4567-E89B-12D3-A456-426614174000","ref":"` + canonical + `","list":["` + canonical +
		`"],"byKey":{"a":"` + canonical + `"}}`
	if err := Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(err)
	}
	if v.ID != want || v.Ref == nil || *v.Ref != want || len(v.List) != 1 || v.List[0] != want || v.ByKey["a"] != want {
		t.Errorf("decoded %+v", v)
	}
	if err := Unmarshal([]byte(`{"ref":null}`), &v); err != nil || v.Ref != nil {
		t.Errorf("null pointer: %v %v", err, v.Ref)
	}

	for _, bad := range []string{
		"123e4567e89b12d3a456426614174000",
		"{123e4567-e89b-12d3-a456-426614174000}",
		"urn:uuid:123e4567-e89b-12d3-a456-426614174000",
		" 123e4567-e89b-12d3-a456-426614174000",
		"123e4567-e89b-12d3-a456-42661417400g",
		"123e4567+e89b-12d3-a456-426614174000",
		"",
	} {
		for _, body := range []string{
			`{"id":"` + bad + `"}`,
			`{"ref":"` + bad + `"}`,
			`{"list":["` + canonical + `","` + bad + `"]}`,
			`{"byKey":{"a":"` + bad + `"}}`,
		} {
			var v ids
			var je *Error
			if err := Unmarshal([]byte(body), &v); !errors.As(err, &je) {
				t.Errorf("%s: got %v", body, err)
			}
		}
	}
	for _, body := range []string{`{"id":12}`, `{"id":null}`, `{"id":{}}`} {
		var v ids
		var je *Error
		if err := Unmarshal([]byte(body), &v); !errors.As(err, &je) {
			t.Errorf("%s: got %v", body, err)
		}
	}
}

func TestMarshalUUIDIsItsCanonicalText(t *testing.T) {
	id := uuid.MustParse("123E4567-E89B-12D3-A456-426614174000")
	got, err := Marshal(ids{ID: id, Ref: &id})
	if err != nil {
		t.Fatal(err)
	}
	const c = `"123e4567-e89b-12d3-a456-426614174000"`
	if want := `{"id":` + c + `,"ref":` + c + `,"list":[],"byKey":{}}`; string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// Jackson's LocalDate and LocalTime readers accept more than ISO text in a body; a client posting them got 200 from
// Kotlin.
func TestLocalDateAndTimeJacksonForms(t *testing.T) {
	dates := map[string]string{
		`"2026-12-07"`:               "2026-12-07",
		`" 2026-12-07 "`:             "2026-12-07",
		`"2026-12-07T23:30:00"`:      "2026-12-07",
		`"2026-12-07T23:30"`:         "2026-12-07",
		`"2026-12-06T23:30:00Z"`:     "2026-12-06",
		`"2026-12-06T23:30:00.120Z"`: "2026-12-06",
		`20429`:                      "2025-12-07",
		`0`:                          "1970-01-01",
		`[2026, 12, 7]`:              "2026-12-07",
	}
	for in, want := range dates {
		var d LocalDate
		if err := d.UnmarshalJSON([]byte(in)); err != nil || d.String() != want {
			t.Errorf("%s: got %s %v, want %s", in, d, err, want)
		}
	}
	for _, in := range []string{`""`, `"20429"`, `20429.5`, `"2026-12-07T00:00:00+03:00"`, `"2026-12-06T23:30Z"`, `[2026, 13, 1]`,
		`[2026, 2, 30]`, `[2026, 12]`, `["2026", 12, 7]`, `3000000000`, `true`, `{}`} {
		var d LocalDate
		if err := d.UnmarshalJSON([]byte(in)); err == nil {
			t.Errorf("%s: read as %s", in, d)
		}
	}
	times := map[string]string{
		`"10:00"`:               "10:00:00",
		`" 10:00:30.5 "`:        "10:00:30.5",
		`"2026-12-07T10:15"`:    "10:15:00",
		`[10, 0]`:               "10:00:00",
		`[10, 0, 30]`:           "10:00:30",
		`[10, 0, 30, 5000000]`:  "10:00:30.005",
		`"2026-12-07T10:15:01"`: "10:15:01",
	}
	for in, want := range times {
		var l LocalTime
		if err := l.UnmarshalJSON([]byte(in)); err != nil || l.String() != want {
			t.Errorf("%s: got %s %v, want %s", in, l, err, want)
		}
	}
	for _, in := range []string{`36000`, `[10]`, `[24, 0]`, `[10, 60]`, `"25:00"`, `"10"`} {
		var l LocalTime
		if err := l.UnmarshalJSON([]byte(in)); err == nil {
			t.Errorf("%s: read as %s", in, l)
		}
	}
}

type testLevel string

func (testLevel) EnumValues() []string { return []string{"LOW", "HIGH", "ALL"} }

func TestMarshalEnumKeyedMapInEnumOrder(t *testing.T) {
	got, err := Marshal(map[testLevel]int{"ALL": 1, "HIGH": 2, "LOW": 3, "ZED": 4, "EXTRA": 5})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"LOW":3,"HIGH":2,"ALL":1,"EXTRA":5,"ZED":4}`; string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	got, err = Marshal(map[string]int{"b": 1, "a": 2})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"a":2,"b":1}`; string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
