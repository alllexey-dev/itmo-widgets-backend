package jsonx

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// Error is a value that could not be read: malformed JSON, a wrong type, a null or absent non-null field, an unknown
// enum value. A request body that fails with it is 400 invalid_request "Invalid request body". Path never carries
// values, only field names.
type Error struct {
	Path string
	Msg  string
	Err  error
}

func (e *Error) Error() string {
	if e.Path == "" {
		return "jsonx: " + e.Msg
	}
	return "jsonx: " + e.Path + ": " + e.Msg
}

func (e *Error) Unwrap() error { return e.Err }

// Defaulter is implemented by a pointer to a struct whose Kotlin original has default parameter values:
// SetDefaults runs before the fields are read, so an absent key keeps the default.
type Defaulter interface{ SetDefaults() }

// Enum is implemented by a string type with a closed set of wire values.
type Enum interface{ EnumValues() []string }

// Decode reads one JSON value from r into v (a pointer) and ignores whatever follows it.
func Decode(r io.Reader, v any) error {
	var raw json.RawMessage
	if err := json.NewDecoder(r).Decode(&raw); err != nil {
		return &Error{Msg: "malformed JSON", Err: err}
	}
	return decodeInto(raw, v, false)
}

// Unmarshal is [Decode] of a byte slice.
func Unmarshal(data []byte, v any) error { return Decode(bytes.NewReader(data), v) }

// UnmarshalStrict is [Unmarshal] that also fails on a key no field reads. Fixture tests use it to prove a wire type
// names every field; requests are never read this way.
func UnmarshalStrict(data []byte, v any) error {
	var raw json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&raw); err != nil {
		return &Error{Msg: "malformed JSON", Err: err}
	}
	return decodeInto(raw, v, true)
}

func decodeInto(raw json.RawMessage, v any, strict bool) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return &Error{Msg: "decode target is not a pointer"}
	}
	d := decoder{strict: strict}
	return d.value(raw, rv.Elem(), "")
}

type decoder struct{ strict bool }

var (
	unmarshalerType     = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
	enumType            = reflect.TypeFor[Enum]()
	uuidType            = reflect.TypeFor[uuid.UUID]()
)

// nullablePrimitive tells whether t is a numeric or boolean kind without its own reader: a null field of it reads
// as zero, as Jackson reads null for a Kotlin primitive.
func nullablePrimitive(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return !reflect.PointerTo(t).Implements(unmarshalerType)
	}
	return false
}

func fail(path, msg string) error { return &Error{Path: path, Msg: msg} }

func (d decoder) value(raw json.RawMessage, v reflect.Value, path string) error {
	raw = bytes.TrimSpace(raw)
	t := v.Type()
	if t == rawMessageType {
		v.SetBytes(slices.Clone(raw))
		return nil
	}
	if bytes.Equal(raw, []byte("null")) {
		switch v.Kind() {
		case reflect.Pointer, reflect.Interface:
			v.SetZero()
			return nil
		}
		if nullablePrimitive(t) {
			v.SetZero()
			return nil
		}
		return fail(path, "null for a non-null field")
	}
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			v.Set(reflect.New(t.Elem()))
		}
		return d.value(raw, v.Elem(), path)
	}
	if t == uuidType {
		return d.uuid(raw, v, path)
	}
	if v.CanAddr() {
		pt := reflect.PointerTo(t)
		if d.strict {
			if fu, ok := v.Addr().Interface().(interface{ UnmarshalFixture([]byte) error }); ok {
				if err := fu.UnmarshalFixture(raw); err != nil {
					return wrap(path, err)
				}
				return nil
			}
		}
		if pt.Implements(unmarshalerType) {
			if err := v.Addr().Interface().(json.Unmarshaler).UnmarshalJSON(raw); err != nil {
				return wrap(path, err)
			}
			return nil
		}
		if pt.Implements(textUnmarshalerType) {
			s, ok := stringLiteral(raw)
			if !ok {
				return fail(path, "expected a string")
			}
			if err := v.Addr().Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(s)); err != nil {
				return wrap(path, err)
			}
			return nil
		}
	}
	switch v.Kind() {
	case reflect.Interface:
		var x any
		if err := json.Unmarshal(raw, &x); err != nil {
			return wrap(path, err)
		}
		if x != nil {
			xv := reflect.ValueOf(x)
			if !xv.Type().AssignableTo(t) {
				return fail(path, "value does not fit the field")
			}
			v.Set(xv)
		}
		return nil
	case reflect.Struct:
		return d.object(raw, v, path)
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			var b []byte
			if err := json.Unmarshal(raw, &b); err != nil {
				return fail(path, "expected base64 text")
			}
			v.SetBytes(b)
			return nil
		}
		var items []json.RawMessage
		if raw[0] != '[' || json.Unmarshal(raw, &items) != nil {
			return fail(path, "expected an array")
		}
		out := reflect.MakeSlice(t, len(items), len(items))
		for i, item := range items {
			// A null element is a body error, not a zero: Kotlin kept the null in a List<Long> and failed later with
			// a 500 (an accident, platform.md), while a primitive field reads null as zero.
			if nullablePrimitive(t.Elem()) && bytes.Equal(bytes.TrimSpace(item), []byte("null")) {
				return fail(path+"["+strconv.Itoa(i)+"]", "null element in a list")
			}
			if err := d.value(item, out.Index(i), path+"["+strconv.Itoa(i)+"]"); err != nil {
				return err
			}
		}
		v.Set(out)
		return nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return fail(path, "unsupported map key")
		}
		var members map[string]json.RawMessage
		if raw[0] != '{' || json.Unmarshal(raw, &members) != nil {
			return fail(path, "expected an object")
		}
		out := reflect.MakeMapWithSize(t, len(members))
		for k, item := range members {
			ev := reflect.New(t.Elem()).Elem()
			if err := d.value(item, ev, join(path, k)); err != nil {
				return err
			}
			out.SetMapIndex(reflect.ValueOf(k).Convert(t.Key()), ev)
		}
		v.Set(out)
		return nil
	case reflect.String:
		return d.str(raw, v, path)
	case reflect.Bool:
		b, err := scalarBool(raw)
		if err != nil {
			return fail(path, err.Error())
		}
		v.SetBool(b)
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		bits := t.Bits()
		if v.Kind() == reflect.Int {
			bits = 32 // a Go int is a Kotlin Int; a Kotlin Long is int64
		}
		n, err := scalarInt(raw, bits)
		if err != nil {
			return fail(path, err.Error())
		}
		v.SetInt(n)
		return nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := scalarInt(raw, 64)
		if err != nil || n < 0 || v.OverflowUint(uint64(n)) {
			return fail(path, "expected an unsigned integer")
		}
		v.SetUint(uint64(n))
		return nil
	case reflect.Float32, reflect.Float64:
		text := string(raw)
		if s, ok := stringLiteral(raw); ok {
			text = strings.TrimSpace(s)
		}
		f, err := strconv.ParseFloat(text, t.Bits())
		if err != nil {
			return fail(path, "expected a number")
		}
		v.SetFloat(f)
		return nil
	}
	return fail(path, "unsupported type "+t.String())
}

func (d decoder) object(raw json.RawMessage, v reflect.Value, path string) error {
	var members map[string]json.RawMessage
	if raw[0] != '{' || json.Unmarshal(raw, &members) != nil {
		return fail(path, "expected an object")
	}
	if v.CanAddr() {
		if def, ok := v.Addr().Interface().(Defaulter); ok {
			def.SetDefaults()
		}
	}
	fields := fieldsOf(v.Type())
	seen := 0
	for _, f := range fields {
		item, ok := members[f.name]
		if !ok {
			if f.required {
				return fail(join(path, f.name), "missing")
			}
			continue
		}
		seen++
		if err := d.value(item, fieldByIndex(v, f.index), join(path, f.name)); err != nil {
			return err
		}
	}
	if d.strict && seen != len(members) {
		known := make(map[string]bool, len(fields))
		for _, f := range fields {
			known[f.name] = true
		}
		for k := range members {
			if !known[k] {
				return fail(join(path, k), "unknown field")
			}
		}
	}
	return nil
}

// fieldByIndex is reflect.Value.FieldByIndex that allocates embedded pointers on the way.
func fieldByIndex(v reflect.Value, index []int) reflect.Value {
	for _, i := range index {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				v.Set(reflect.New(v.Type().Elem()))
			}
			v = v.Elem()
		}
		v = v.Field(i)
	}
	return v
}

func (d decoder) str(raw json.RawMessage, v reflect.Value, path string) error {
	s, isString := stringLiteral(raw)
	if v.Type().Implements(enumType) {
		if !isString {
			return fail(path, "expected an enum name")
		}
		if !slices.Contains(v.Interface().(Enum).EnumValues(), s) {
			return fail(path, "unknown enum value")
		}
		v.SetString(s)
		return nil
	}
	if !isString {
		switch raw[0] {
		case '{', '[':
			return fail(path, "expected a string")
		}
		s = string(raw) // Jackson coerces a number or a boolean to its text
	}
	v.SetString(s)
	return nil
}

// uuid reads a UUID in the canonical form only: 36 characters, hexadecimal groups of 8-4-4-4-12 separated by dashes,
// in any case (the rule of client.ParseUUID and httpx.PathUUID). uuid.UUID.UnmarshalText would also take 32 bare
// hex digits, braces and a urn:uuid: prefix.
func (d decoder) uuid(raw json.RawMessage, v reflect.Value, path string) error {
	s, ok := stringLiteral(raw)
	if !ok {
		return fail(path, "expected a string")
	}
	if len(s) != 36 {
		return fail(path, "expected a canonical UUID")
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return fail(path, "expected a canonical UUID")
	}
	v.Set(reflect.ValueOf(id))
	return nil
}

func stringLiteral(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func scalarBool(raw json.RawMessage) (bool, error) {
	text := string(raw)
	if s, ok := stringLiteral(raw); ok {
		text = strings.TrimSpace(s)
		switch text {
		case "true", "True", "TRUE":
			return true, nil
		case "false", "False", "FALSE":
			return false, nil
		}
		return false, errors.New("expected a boolean")
	}
	switch text {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	if n, err := strconv.ParseInt(text, 10, 64); err == nil {
		return n != 0, nil
	}
	return false, errors.New("expected a boolean")
}

func scalarInt(raw json.RawMessage, bits int) (int64, error) {
	text := string(raw)
	if s, ok := stringLiteral(raw); ok {
		text = strings.TrimSpace(s)
	} else if raw[0] == 't' || raw[0] == 'f' || raw[0] == '{' || raw[0] == '[' {
		return 0, errors.New("expected an integer")
	}
	if n, err := strconv.ParseInt(text, 10, bits); err == nil {
		return n, nil
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, errors.New("expected an integer")
	}
	f = math.Trunc(f)
	limit := math.Ldexp(1, bits-1)
	if f >= limit || f < -limit {
		return 0, errors.New("integer out of range")
	}
	return int64(f), nil
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func wrap(path string, err error) error {
	var je *Error
	if errors.As(err, &je) && je.Path == "" {
		return &Error{Path: path, Msg: je.Msg, Err: je.Err}
	}
	return &Error{Path: path, Msg: "invalid value", Err: fmt.Errorf("%w", err)}
}
