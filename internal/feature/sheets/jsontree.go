package sheets

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf16"
)

// node is a JSON value as the analyzer sent it: object keys keep their order, numbers their literal text. The rule is
// stored written back from it, so nothing the shape check did not see can reach the database.
type node struct {
	kind  nodeKind
	str   string      // kindString
	num   json.Number // kindNumber
	bool  bool        // kindBool
	items []*node     // kindArray
	keys  []string    // kindObject, in order
	props map[string]*node
}

type nodeKind int

const (
	kindNull nodeKind = iota
	kindBool
	kindNumber
	kindString
	kindArray
	kindObject
)

var errNotStrict = errors.New("sheets: not exactly one JSON value without duplicate keys")

// parseStrict reads exactly one JSON value; duplicate keys and trailing content fail, as the strict analyzer reader
// of the Kotlin client refused them.
func parseStrict(data []byte) (*node, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	n, err := readNode(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errNotStrict
	}
	return n, nil
}

func readNode(dec *json.Decoder) (*node, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return nodeOf(dec, tok)
}

func nodeOf(dec *json.Decoder, tok json.Token) (*node, error) {
	switch v := tok.(type) {
	case nil:
		return &node{kind: kindNull}, nil
	case bool:
		return &node{kind: kindBool, bool: v}, nil
	case json.Number:
		return &node{kind: kindNumber, num: v}, nil
	case string:
		return &node{kind: kindString, str: v}, nil
	case json.Delim:
		switch v {
		case '[':
			n := &node{kind: kindArray, items: []*node{}}
			for dec.More() {
				item, err := readNode(dec)
				if err != nil {
					return nil, err
				}
				n.items = append(n.items, item)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return n, nil
		case '{':
			n := &node{kind: kindObject, props: map[string]*node{}}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, errNotStrict
				}
				if _, dup := n.props[key]; dup {
					return nil, errNotStrict
				}
				value, err := readNode(dec)
				if err != nil {
					return nil, err
				}
				n.keys = append(n.keys, key)
				n.props[key] = value
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return n, nil
		}
	}
	return nil, errNotStrict
}

// get is the member key of an object node; nil when n is no object or has no such member.
func (n *node) get(key string) *node {
	if n == nil || n.kind != kindObject {
		return nil
	}
	return n.props[key]
}

func (n *node) isString() bool { return n != nil && n.kind == kindString }

func (n *node) isNull() bool { return n != nil && n.kind == kindNull }

// isIntegral is Jackson's isIntegralNumber: a number written without a fraction or an exponent.
func (n *node) isIntegral() bool {
	return n != nil && n.kind == kindNumber && !strings.ContainsAny(string(n.num), ".eE")
}

// int64Value is the value of an integral node; ok false when it does not fit.
func (n *node) int64Value() (int64, bool) {
	if !n.isIntegral() {
		return 0, false
	}
	v, err := n.num.Int64()
	return v, err == nil
}

// encode writes n compactly, keys in their order, strings with only the escapes JSON needs.
func (n *node) encode(b *bytes.Buffer) {
	switch n.kind {
	case kindNull:
		b.WriteString("null")
	case kindBool:
		if n.bool {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case kindNumber:
		b.WriteString(string(n.num))
	case kindString:
		encodeString(b, n.str)
	case kindArray:
		b.WriteByte('[')
		for i, item := range n.items {
			if i > 0 {
				b.WriteByte(',')
			}
			item.encode(b)
		}
		b.WriteByte(']')
	case kindObject:
		b.WriteByte('{')
		for i, key := range n.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			encodeString(b, key)
			b.WriteByte(':')
			n.props[key].encode(b)
		}
		b.WriteByte('}')
	}
}

func encodeString(b *bytes.Buffer, s string) {
	enc := json.NewEncoder(b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b.Truncate(b.Len() - 1) // the encoder's newline
}

// utf16Length is the length of s in UTF-16 code units, the unit of Kotlin's String.length.
func utf16Length(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}
