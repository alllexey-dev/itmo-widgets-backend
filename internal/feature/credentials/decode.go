package credentials

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// The My ITMO and ITMO.ID answers are read the way MyItmoApi 2.5.1 reads them with kotlinx.serialization
// (ItmoApiJson: unknown keys ignored, null for a field with a default reads as the default, numbers may be quoted,
// strings must be JSON strings). jsonx reads the structure; these field types add the kotlinx scalar rules, which are
// stricter than jsonx's Jackson coercions. Only the fields Backend uses are read, so a malformed field Backend never
// looks at no longer fails the whole answer.

var errScalar = errors.New("credentials: unexpected JSON scalar")

// kotlinLong parses text the way kotlinx reads a Long: optional minus and decimal digits, nothing else.
func kotlinLong(text string) (int64, bool) {
	digits := strings.TrimPrefix(text, "-")
	if digits == "" {
		return 0, false
	}
	for _, c := range digits {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(text, 10, 64)
	return n, err == nil
}

// primitiveContent is the content of a JSON primitive as kotlinx sees it: the text of a string, the literal of a
// number, boolean or null; false for an object or an array.
func primitiveContent(raw json.RawMessage) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] == '{' || raw[0] == '[' {
		return "", false
	}
	if raw[0] == '"' {
		var s string
		if jsonx.Unmarshal(raw, &s) != nil {
			return "", false
		}
		return s, true
	}
	return string(raw), true
}

// intOrNull is kotlinx JsonPrimitive.intOrNull of a member: nil for an absent member, a non-primitive, or content
// that is no Int.
func intOrNull(raw json.RawMessage) *int {
	if raw == nil {
		return nil
	}
	content, ok := primitiveContent(raw)
	if !ok {
		return nil
	}
	n, ok := kotlinLong(content)
	if !ok || n < math.MinInt32 || n > math.MaxInt32 {
		return nil
	}
	v := int(n)
	return &v
}

// kLong is a kotlinx Long: a JSON number or a quoted one. A nil *kLong is an absent field or null, which reads as the
// default.
type kLong int64

func (k *kLong) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] == 't' || raw[0] == 'f' {
		return errScalar
	}
	content, ok := primitiveContent(raw)
	if !ok {
		return errScalar
	}
	n, ok := kotlinLong(content)
	if !ok {
		return errScalar
	}
	*k = kLong(n)
	return nil
}

// kInt is a kotlinx Int: a kLong within the Int range.
type kInt int32

func (k *kInt) UnmarshalJSON(raw []byte) error {
	var n kLong
	if err := n.UnmarshalJSON(raw); err != nil {
		return err
	}
	if n < math.MinInt32 || n > math.MaxInt32 {
		return errScalar
	}
	*k = kInt(n)
	return nil
}

// kString is a kotlinx String: only a JSON string, a number or a boolean is no string (isLenient = false).
type kString string

func (k *kString) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '"' {
		return errScalar
	}
	var s string
	if err := jsonx.Unmarshal(raw, &s); err != nil {
		return err
	}
	*k = kString(s)
	return nil
}

// kInstant is MyItmoApi's WireInstant: `yyyy-MM-ddTHH:mm[:ss[.f]]` with an ISO offset, read as an instant.
type kInstant time.Time

func (k *kInstant) UnmarshalJSON(raw []byte) error {
	var s kString
	if err := s.UnmarshalJSON(raw); err != nil {
		return err
	}
	t, ok := parseWireInstant(string(s))
	if !ok {
		return errScalar
	}
	*k = kInstant(t)
	return nil
}

// parseWireInstant reads `yyyy-MM-ddTHH:mm`, then optionally `:ss` and `.f` (1 to 9 digits), then `Z` or
// `+HH:MM[:SS]`, as the kotlinx DateTimeComponents format of WireInstantSerializer.
func parseWireInstant(s string) (time.Time, bool) {
	num := func(from, n int) (int, bool) {
		if from+n > len(s) {
			return 0, false
		}
		v := 0
		for _, c := range s[from : from+n] {
			if c < '0' || c > '9' {
				return 0, false
			}
			v = v*10 + int(c-'0')
		}
		return v, true
	}
	at := func(i int, c byte) bool { return i < len(s) && s[i] == c }
	year, ok1 := num(0, 4)
	month, ok2 := num(5, 2)
	day, ok3 := num(8, 2)
	hour, ok4 := num(11, 2)
	minute, ok5 := num(14, 2)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !at(4, '-') || !at(7, '-') || !at(10, 'T') || !at(13, ':') {
		return time.Time{}, false
	}
	i := 16
	second, nanos := 0, 0
	if at(i, ':') {
		v, ok := num(i+1, 2)
		if !ok {
			return time.Time{}, false
		}
		second = v
		i += 3
		if at(i, '.') {
			j := i + 1
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			digits := j - i - 1
			if digits < 1 || digits > 9 {
				return time.Time{}, false
			}
			frac, _ := strconv.Atoi(s[i+1 : j])
			for range 9 - digits {
				frac *= 10
			}
			nanos = frac
			i = j
		}
	}
	offset := 0
	switch {
	case i == len(s)-1 && (s[i] == 'Z' || s[i] == 'z'):
	case at(i, '+') || at(i, '-'):
		sign := 1
		if s[i] == '-' {
			sign = -1
		}
		oh, ok1 := num(i+1, 2)
		om, ok2 := num(i+4, 2)
		if !ok1 || !ok2 || !at(i+3, ':') {
			return time.Time{}, false
		}
		os, end := 0, i+6
		if at(end, ':') {
			v, ok := num(end+1, 2)
			if !ok {
				return time.Time{}, false
			}
			os, end = v, end+3
		}
		if end != len(s) || oh > 18 || om > 59 || os > 59 {
			return time.Time{}, false
		}
		offset = sign * (oh*3600 + om*60 + os)
	default:
		return time.Time{}, false
	}
	if month < 1 || month > 12 || hour > 23 || minute > 59 || second > 59 {
		return time.Time{}, false
	}
	t := time.Date(year, time.Month(month), day, hour, minute, second, nanos, time.FixedZone("", offset))
	if t.Day() != day { // 31 April and the like
		return time.Time{}, false
	}
	return t.UTC(), true
}

// orderedObject is a JSON object with its members in document order, as a kotlinx LinkedHashMap keeps them. A
// duplicate key keeps its first position and its last value.
type orderedObject struct {
	keys   []string
	values map[string]json.RawMessage
}

func (o *orderedObject) UnmarshalJSON(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return errScalar
	}
	o.values = map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := tok.(string)
		if !ok {
			return errScalar
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return err
		}
		if _, seen := o.values[key]; !seen {
			o.keys = append(o.keys, key)
		}
		o.values[key] = value
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errScalar
	}
	return nil
}

func longOr(v *kLong) int64 {
	if v == nil {
		return 0
	}
	return int64(*v)
}

func intOr(v *kInt) int {
	if v == nil {
		return 0
	}
	return int(*v)
}

func stringOr(v *kString) string {
	if v == nil {
		return ""
	}
	return string(*v)
}

// Wire shapes of the five sport calls and the personality call (MyItmoApi models), reduced to the fields Backend reads.

type sportSemesterWire struct {
	ID        *kLong    `json:"id"`
	DateStart *kInstant `json:"date_start"`
	DateEnd   *kInstant `json:"date_end"`
}

type timeSlotWire struct {
	ID        *kLong   `json:"id"`
	TimeStart *kString `json:"time_start"`
	TimeEnd   *kString `json:"time_end"`
}

type idValueWire struct {
	ID    *kLong   `json:"id"`
	Value *kString `json:"value"`
}

type sportFiltersWire struct {
	BuildingID *[]*idValueWire `json:"building_id"`
	SectionID  *[]*idValueWire `json:"section_id"`
	TeacherISU *[]*idValueWire `json:"teacher_isu"`
}

type sportScheduleWire struct {
	Lessons *[]*sportLessonWire `json:"lessons"`
}

type sportLessonWire struct {
	ID            *kLong    `json:"id"`
	Date          *kInstant `json:"date"`
	DateEnd       *kInstant `json:"date_end"`
	SectionID     *kLong    `json:"section_id"`
	SectionName   *kString  `json:"section_name"`
	SectionLevel  *kLong    `json:"section_level"`
	LessonLevel   *kLong    `json:"lesson_level"`
	TypeID        *kLong    `json:"type_id"`
	BuildingID    *kLong    `json:"building_id"`
	RoomID        *kLong    `json:"room_id"`
	RoomName      *kString  `json:"room_name"`
	Available     *kLong    `json:"available"`
	TimeSlotID    *kLong    `json:"time_slot_id"`
	TimeSlotStart *kString  `json:"time_slot_start"`
	TimeSlotEnd   *kString  `json:"time_slot_end"`
	TeacherISU    *kLong    `json:"teacher_isu"`
	TeacherFio    *kString  `json:"teacher_fio"`
}

type signLimitWire struct {
	Limit     *kInt `json:"limit"`
	Available *kInt `json:"available"`
}

type personalityWire struct {
	ISU *kLong   `json:"isu"`
	Fio *kString `json:"fio"`
}

// tokenWire is the ITMO.ID token answer: every field required and non-null.
type tokenWire struct {
	AccessToken      *kString `json:"access_token"`
	ExpiresIn        *kLong   `json:"expires_in"`
	RefreshToken     *kString `json:"refresh_token"`
	RefreshExpiresIn *kLong   `json:"refresh_expires_in"`
	IDToken          *kString `json:"id_token"`
}

func (tokenWire) String() string { return "TokenWire(redacted)" }

// GoString keeps %#v as safe as %v.
func (w tokenWire) GoString() string { return w.String() }
