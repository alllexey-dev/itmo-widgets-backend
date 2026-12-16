package summary

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
)

// The model's answer and Gemini's envelope are foreign JSON read as a tree: an object keeps its keys in order and
// knows a repeated key, a number keeps its literal. The typed codec (jsonx) is for our own wire types.

type object struct {
	keys   []string
	values map[string]any
	dup    bool
}

func (o *object) get(key string) (any, bool) {
	v, ok := o.values[key]
	return v, ok
}

func (o *object) size() int { return len(o.keys) }

var errTrailing = errors.New("summary: trailing JSON")

// parseTree reads exactly one JSON value; strict also refuses a repeated key and anything after the value.
func parseTree(data []byte, strict bool) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := readValue(dec, strict)
	if err != nil {
		return nil, err
	}
	if strict {
		if _, err := dec.Token(); err != io.EOF {
			return nil, errTrailing
		}
	}
	return v, nil
}

var errDuplicate = errors.New("summary: duplicate JSON key")

func readValue(dec *json.Decoder, strict bool) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			o := &object{values: map[string]any{}}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, _ := keyTok.(string)
				v, err := readValue(dec, strict)
				if err != nil {
					return nil, err
				}
				if _, seen := o.values[key]; seen {
					if strict {
						return nil, errDuplicate
					}
					o.values[key] = v // the last one wins, as Jackson's lenient reader
					continue
				}
				o.keys = append(o.keys, key)
				o.values[key] = v
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return o, nil
		case '[':
			list := []any{}
			for dec.More() {
				v, err := readValue(dec, strict)
				if err != nil {
					return nil, err
				}
				list = append(list, v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return list, nil
		}
		return nil, errors.New("summary: unexpected delimiter")
	default:
		return t, nil
	}
}

// path follows object keys; a missing key or a non-object on the way is nil.
func path(v any, keys ...string) any {
	for _, k := range keys {
		o, ok := v.(*object)
		if !ok {
			return nil
		}
		v = o.values[k]
	}
	return v
}

// textOf is the string of a string node, nil otherwise.
func textOf(v any) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	return &s
}

var integral = regexp.MustCompile(`^-?[0-9]+$`)

// intOf is the value of an integer literal within int32, nil otherwise (Jackson's IntNode).
func intOf(v any) *int {
	n, ok := v.(json.Number)
	if !ok || !integral.MatchString(string(n)) {
		return nil
	}
	i, err := strconv.ParseInt(string(n), 10, 32)
	if err != nil {
		return nil
	}
	out := int(i)
	return &out
}

// boolOf is Jackson's asBoolean(false): a boolean, a string "true", a non-zero number.
func boolOf(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true"
	case json.Number:
		f, err := t.Float64()
		return err == nil && f != 0
	}
	return false
}
