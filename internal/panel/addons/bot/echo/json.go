package echo

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"unicode/utf8"
)

// ErrUnreadable: what came is not one JSON document in UTF-8. It may hold anything, so it is
// not to be passed on; the error quotes nothing of it.
var ErrUnreadable = errors.New("echo: not a JSON document")

// node is a value of a JSON document. What is not changed is written as it came: raw keeps the
// text of a string, a number or a literal.
type node struct {
	kind    kind
	raw     []byte
	str     string  // a string's text
	names   []*node // the names of an object's fields, strings, in the order of items
	items   []*node // the values of an object or an array
	changed bool    // of this node itself, not of those in it
}

type kind uint8

const (
	scalar kind = iota // a number, true, false or null
	text
	object
	array
)

func parse(b []byte) (*node, error) {
	if !utf8.Valid(b) || !json.Valid(b) {
		return nil, ErrUnreadable
	}
	p := parser{src: b, dec: json.NewDecoder(bytes.NewReader(b))}
	p.dec.UseNumber()
	return p.value()
}

type parser struct {
	src []byte
	dec *json.Decoder
}

// value reads the next value. The document is valid, so a value stands where one is read.
func (p *parser) value() (*node, error) {
	from := p.dec.InputOffset()
	token, err := p.dec.Token()
	if err != nil {
		return nil, ErrUnreadable
	}
	switch t := token.(type) {
	case string:
		return &node{kind: text, raw: p.written(from), str: t}, nil
	case json.Delim:
		if t == '{' {
			return p.members(&node{kind: object})
		}
		return p.members(&node{kind: array})
	}
	return &node{kind: scalar, raw: p.written(from)}, nil
}

// written is the text of the token that was read from offset from on.
func (p *parser) written(from int64) []byte {
	return bytes.TrimLeft(p.src[from:p.dec.InputOffset()], " \t\r\n,:")
}

// members reads what is in an object or an array, up to its end.
func (p *parser) members(n *node) (*node, error) {
	for p.dec.More() {
		if n.kind == object {
			name, err := p.value()
			if err != nil {
				return nil, err
			}
			n.names = append(n.names, name)
		}
		item, err := p.value()
		if err != nil {
			return nil, err
		}
		n.items = append(n.items, item)
	}
	if _, err := p.dec.Token(); err != nil {
		return nil, ErrUnreadable
	}
	return n, nil
}

// dirty: the node or one in it was changed.
func (n *node) dirty() bool {
	return n.changed || slices.ContainsFunc(n.names, (*node).dirty) || slices.ContainsFunc(n.items, (*node).dirty)
}

// append writes the node to b.
func (n *node) append(b []byte) []byte {
	switch n.kind {
	case object, array:
		open, end := byte('{'), byte('}')
		if n.kind == array {
			open, end = '[', ']'
		}
		b = append(b, open)
		for i, item := range n.items {
			if i > 0 {
				b = append(b, ',')
			}
			if n.kind == object {
				b = append(n.names[i].append(b), ':')
			}
			b = item.append(b)
		}
		return append(b, end)
	}
	return append(b, n.raw...)
}

// set gives a string another text.
func (n *node) set(s string) {
	if s != n.str {
		n.str, n.raw, n.changed = s, quoted(s), true
	}
}

// quoted is s as a JSON string, "<", ">" and "&" as they are, as Telegram writes them.
func quoted(s string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	// A string always encodes.
	_ = enc.Encode(s)
	return bytes.TrimRight(b.Bytes(), "\n")
}

// get is the field name of an object, nil without one.
func (n *node) get(name string) *node {
	if n == nil {
		return nil
	}
	for i, field := range n.names {
		if field.str == name {
			return n.items[i]
		}
	}
	return nil
}

// text is the string field name of an object, "" without one.
func (n *node) text(name string) string {
	if v := n.get(name); v != nil && v.kind == text {
		return v.str
	}
	return ""
}

// integer is a whole number; ok is false for anything else.
func (n *node) integer() (v int64, ok bool) {
	if n == nil || n.kind != scalar {
		return 0, false
	}
	v, err := strconv.ParseInt(string(n.raw), 10, 64)
	return v, err == nil
}

// setInteger puts a number in place of the node.
func (n *node) setInteger(v int64) {
	if had, ok := n.integer(); !ok || had != v {
		*n = node{kind: scalar, raw: strconv.AppendInt(nil, v, 10), changed: true}
	}
}

// remove takes the fields of an object that drop picks out of it.
func (n *node) remove(drop func(name string) bool) {
	kept := 0
	for i, name := range n.names {
		if drop(name.str) {
			continue
		}
		n.names[kept], n.items[kept] = name, n.items[i]
		kept++
	}
	if kept < len(n.names) {
		n.names, n.items, n.changed = n.names[:kept], n.items[:kept], true
	}
}

// add puts a field at the end of an object.
func (n *node) add(name string, value *node) {
	n.names = append(n.names, newText(name))
	n.items = append(n.items, value)
	n.changed = true
}

func newText(s string) *node { return &node{kind: text, str: s, raw: quoted(s)} }

func newInteger(v int64) *node {
	return &node{kind: scalar, raw: strconv.AppendInt(nil, v, 10)}
}
