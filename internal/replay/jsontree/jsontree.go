// Package jsontree reads JSON into a tree that keeps what encoding/json drops and the replay comparison needs: the
// order of object keys, duplicate keys and the literal text of every number (1, 1.0 and 1e0 stay different).
package jsontree

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Kind is the JSON type of a node.
type Kind int

const (
	Null Kind = iota
	Bool
	Number
	String
	Array
	Object
)

func (k Kind) String() string {
	return [...]string{"null", "boolean", "number", "string", "array", "object"}[k]
}

// Node is one JSON value. Text is the string value, or the literal of a number, or "true"/"false".
type Node struct {
	Kind  Kind
	Text  string
	Items []*Node  // Array
	Keys  []string // Object, in document order, duplicates kept
	Vals  []*Node  // Object, Vals[i] belongs to Keys[i]
}

// Parse reads exactly one JSON value; trailing content other than white space is an error.
func Parse(b []byte) (*Node, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	n, err := parse(d)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("jsontree: trailing content after the value")
	}
	return n, nil
}

func parse(d *json.Decoder) (*Node, error) {
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch v := t.(type) {
	case nil:
		return &Node{Kind: Null}, nil
	case bool:
		return &Node{Kind: Bool, Text: strconv.FormatBool(v)}, nil
	case json.Number:
		return &Node{Kind: Number, Text: string(v)}, nil
	case string:
		return &Node{Kind: String, Text: v}, nil
	case json.Delim:
		switch v {
		case '[':
			n := &Node{Kind: Array, Items: []*Node{}}
			for d.More() {
				item, err := parse(d)
				if err != nil {
					return nil, err
				}
				n.Items = append(n.Items, item)
			}
			_, err := d.Token()
			return n, err
		case '{':
			n := &Node{Kind: Object}
			for d.More() {
				kt, err := d.Token()
				if err != nil {
					return nil, err
				}
				key, _ := kt.(string)
				val, err := parse(d)
				if err != nil {
					return nil, err
				}
				n.Keys = append(n.Keys, key)
				n.Vals = append(n.Vals, val)
			}
			_, err := d.Token()
			return n, err
		}
	}
	return nil, fmt.Errorf("jsontree: unexpected token %v", t)
}

// Get is the value of the first key name of an object, or nil.
func (n *Node) Get(name string) *Node {
	if n == nil || n.Kind != Object {
		return nil
	}
	for i, k := range n.Keys {
		if k == name {
			return n.Vals[i]
		}
	}
	return nil
}

// Has says whether an object has the key.
func (n *Node) Has(name string) bool {
	if n == nil || n.Kind != Object {
		return false
	}
	for _, k := range n.Keys {
		if k == name {
			return true
		}
	}
	return false
}

// At follows a dotted path: object keys and array indexes ("data.items.0.id"). Empty path is n itself.
func (n *Node) At(p string) *Node {
	if p == "" {
		return n
	}
	cur := n
	for _, part := range strings.Split(p, ".") {
		if cur == nil {
			return nil
		}
		switch cur.Kind {
		case Object:
			cur = cur.Get(part)
		case Array:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(cur.Items) {
				return nil
			}
			cur = cur.Items[i]
		default:
			return nil
		}
	}
	return cur
}

// String is the compact JSON of the node, keys in document order.
func (n *Node) String() string {
	var b strings.Builder
	n.write(&b)
	return b.String()
}

func (n *Node) write(b *strings.Builder) {
	if n == nil {
		b.WriteString("<absent>")
		return
	}
	switch n.Kind {
	case Null:
		b.WriteString("null")
	case Bool, Number:
		b.WriteString(n.Text)
	case String:
		q, _ := json.Marshal(n.Text)
		b.Write(q)
	case Array:
		b.WriteByte('[')
		for i, it := range n.Items {
			if i > 0 {
				b.WriteByte(',')
			}
			it.write(b)
		}
		b.WriteByte(']')
	case Object:
		b.WriteByte('{')
		for i, k := range n.Keys {
			if i > 0 {
				b.WriteByte(',')
			}
			q, _ := json.Marshal(k)
			b.Write(q)
			b.WriteByte(':')
			n.Vals[i].write(b)
		}
		b.WriteByte('}')
	}
}

// Walk calls f for every node in document order (pre-order) with its dotted path.
func (n *Node) Walk(f func(path string, n *Node)) {
	walk(n, "", f)
}

func walk(n *Node, p string, f func(string, *Node)) {
	f(p, n)
	switch n.Kind {
	case Array:
		for i, it := range n.Items {
			walk(it, Join(p, strconv.Itoa(i)), f)
		}
	case Object:
		for i, k := range n.Keys {
			walk(n.Vals[i], Join(p, k), f)
		}
	}
}

// Join appends a path element.
func Join(p, elem string) string {
	if p == "" {
		return elem
	}
	return p + "." + elem
}
