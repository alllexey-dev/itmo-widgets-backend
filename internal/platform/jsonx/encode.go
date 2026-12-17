package jsonx

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"unicode/utf8"
)

// Marshal writes v the way the HTTP mapper does: nulls kept, see the package comment.
func Marshal(v any) ([]byte, error) { return marshal(v, false) }

// MarshalOmitNull writes v the way the FCM and client-event mappers do: a null object member or map value is left out.
// Null elements of a list stay.
func MarshalOmitNull(v any) ([]byte, error) { return marshal(v, true) }

func marshal(v any, omitNull bool) ([]byte, error) {
	e := &encoder{omitNull: omitNull}
	if err := e.value(reflect.ValueOf(v)); err != nil {
		return nil, err
	}
	return e.buf.Bytes(), nil
}

type encoder struct {
	buf      bytes.Buffer
	omitNull bool
}

var (
	marshalerType     = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
	rawMessageType    = reflect.TypeFor[json.RawMessage]()
)

// isNull reports a value that is written as null: a nil pointer or interface, or an empty or null raw message.
// A nil slice or map is not null: it is an empty list or object.
func isNull(v reflect.Value) bool {
	if v.Type() == rawMessageType {
		return isNullRaw(v.Bytes())
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		return v.IsNil()
	}
	return false
}

func (e *encoder) value(v reflect.Value) error {
	if !v.IsValid() {
		e.buf.WriteString("null")
		return nil
	}
	t := v.Type()
	if t == rawMessageType {
		return e.raw(v.Bytes())
	}
	if (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) && v.IsNil() {
		e.buf.WriteString("null")
		return nil
	}
	if t.Implements(marshalerType) {
		return e.marshaler(v.Interface().(json.Marshaler))
	}
	if v.Kind() != reflect.Pointer && v.CanAddr() && reflect.PointerTo(t).Implements(marshalerType) {
		return e.marshaler(v.Addr().Interface().(json.Marshaler))
	}
	if t.Implements(textMarshalerType) {
		text, err := v.Interface().(encoding.TextMarshaler).MarshalText()
		if err != nil {
			return err
		}
		e.str(string(text))
		return nil
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		return e.value(v.Elem())
	case reflect.Bool:
		e.buf.WriteString(strconv.FormatBool(v.Bool()))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		e.buf.WriteString(strconv.FormatInt(v.Int(), 10))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		e.buf.WriteString(strconv.FormatUint(v.Uint(), 10))
	case reflect.Float32, reflect.Float64:
		b, err := json.Marshal(v.Interface())
		if err != nil {
			return err
		}
		e.buf.Write(b)
	case reflect.String:
		e.str(v.String())
	case reflect.Struct:
		return e.object(v)
	case reflect.Map:
		return e.mapValue(v)
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 && !t.Elem().Implements(marshalerType) {
			b, err := json.Marshal(v.Bytes())
			if err != nil {
				return err
			}
			e.buf.Write(b)
			return nil
		}
		return e.list(v)
	case reflect.Array:
		return e.list(v)
	default:
		return fmt.Errorf("jsonx: unsupported type %s", t)
	}
	return nil
}

func (e *encoder) marshaler(m json.Marshaler) error {
	b, err := m.MarshalJSON()
	if err != nil {
		return err
	}
	return e.raw(b)
}

// raw writes an already encoded value: compacted, and in omit-null mode without its null members.
func (e *encoder) raw(b []byte) error {
	if len(bytes.TrimSpace(b)) == 0 {
		e.buf.WriteString("null")
		return nil
	}
	if e.omitNull {
		return dropNulls(&e.buf, b)
	}
	return json.Compact(&e.buf, b)
}

func (e *encoder) object(v reflect.Value) error {
	e.buf.WriteByte('{')
	first := true
	for _, f := range fieldsOf(v.Type()) {
		fv := v.FieldByIndex(f.index)
		if (e.omitNull || f.omitNull) && isNull(fv) {
			continue
		}
		if !first {
			e.buf.WriteByte(',')
		}
		first = false
		e.str(f.name)
		e.buf.WriteByte(':')
		if err := e.value(fv); err != nil {
			return err
		}
	}
	e.buf.WriteByte('}')
	return nil
}

func isNullRaw(b []byte) bool {
	t := bytes.TrimSpace(b)
	return len(t) == 0 || bytes.Equal(t, []byte("null"))
}

func (e *encoder) mapValue(v reflect.Value) error {
	if v.Type().Key().Kind() != reflect.String {
		return fmt.Errorf("jsonx: map key of %s is not a string", v.Type())
	}
	keys := v.MapKeys()
	sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
	if v.Type().Key().Implements(enumType) {
		// Kotlin builds an enum-keyed map as Enum.entries.associateWith (a LinkedHashMap), so Jackson writes it in
		// declaration order; keys outside the enum follow in name order.
		order := reflect.Zero(v.Type().Key()).Interface().(Enum).EnumValues()
		rank := func(k reflect.Value) int {
			if i := slices.Index(order, k.String()); i >= 0 {
				return i
			}
			return len(order)
		}
		sort.SliceStable(keys, func(i, j int) bool { return rank(keys[i]) < rank(keys[j]) })
	}
	e.buf.WriteByte('{')
	first := true
	for _, k := range keys {
		mv := v.MapIndex(k)
		if e.omitNull && isNull(mv) {
			continue
		}
		if !first {
			e.buf.WriteByte(',')
		}
		first = false
		e.str(k.String())
		e.buf.WriteByte(':')
		if err := e.value(mv); err != nil {
			return err
		}
	}
	e.buf.WriteByte('}')
	return nil
}

func (e *encoder) list(v reflect.Value) error {
	e.buf.WriteByte('[')
	for i := 0; i < v.Len(); i++ {
		if i > 0 {
			e.buf.WriteByte(',')
		}
		if err := e.value(v.Index(i)); err != nil {
			return err
		}
	}
	e.buf.WriteByte(']')
	return nil
}

func (e *encoder) str(s string) { writeString(&e.buf, s) }

const hexDigits = "0123456789ABCDEF"

// writeString quotes s as Jackson does: only the quote, the backslash and control characters are escaped.
func writeString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	start := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if c >= 0x20 && c != '"' && c != '\\' {
				i++
				continue
			}
			buf.WriteString(s[start:i])
			switch c {
			case '"', '\\':
				buf.WriteByte('\\')
				buf.WriteByte(c)
			case '\b':
				buf.WriteString(`\b`)
			case '\f':
				buf.WriteString(`\f`)
			case '\n':
				buf.WriteString(`\n`)
			case '\r':
				buf.WriteString(`\r`)
			case '\t':
				buf.WriteString(`\t`)
			default:
				buf.WriteString(`\u00`)
				buf.WriteByte(hexDigits[c>>4])
				buf.WriteByte(hexDigits[c&0xF])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			buf.WriteString(s[start:i])
			buf.WriteString("\uFFFD")
			i += size
			start = i
			continue
		}
		i += size
	}
	buf.WriteString(s[start:])
	buf.WriteByte('"')
}

// dropNulls copies the JSON value in b to buf compacted, leaving out object members whose value is null.
func dropNulls(buf *bytes.Buffer, b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	return copyValue(buf, dec)
}

func copyValue(buf *bytes.Buffer, dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	return copyToken(buf, dec, tok)
}

func copyToken(buf *bytes.Buffer, dec *json.Decoder, tok json.Token) error {
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			buf.WriteByte('{')
			first := true
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return err
				}
				valTok, err := dec.Token()
				if err != nil {
					return err
				}
				if valTok == nil {
					continue
				}
				if !first {
					buf.WriteByte(',')
				}
				first = false
				writeString(buf, keyTok.(string))
				buf.WriteByte(':')
				if err := copyToken(buf, dec, valTok); err != nil {
					return err
				}
			}
			if _, err := dec.Token(); err != nil {
				return err
			}
			buf.WriteByte('}')
		case '[':
			buf.WriteByte('[')
			first := true
			for dec.More() {
				if !first {
					buf.WriteByte(',')
				}
				first = false
				if err := copyValue(buf, dec); err != nil {
					return err
				}
			}
			if _, err := dec.Token(); err != nil {
				return err
			}
			buf.WriteByte(']')
		}
	case nil:
		buf.WriteString("null")
	case bool:
		buf.WriteString(strconv.FormatBool(t))
	case json.Number:
		buf.WriteString(t.String())
	case string:
		writeString(buf, t)
	default:
		return fmt.Errorf("jsonx: unexpected token %T", tok)
	}
	return nil
}
