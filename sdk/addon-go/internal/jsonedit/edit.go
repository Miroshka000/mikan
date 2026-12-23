// Package jsonedit changes a value inside a JSON file and leaves every other byte as its author
// wrote it: the indents, the order of the keys and the line ends of mikan.addon.json.
package jsonedit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ErrNotFound says that the document has no value at the pointer.
var ErrNotFound = errors.New("no such value")

// pointerEscapes are those of a JSON pointer's segment (RFC 6901).
var pointerEscapes = strings.NewReplacer("~1", "/", "~0", "~")

// Replace is doc with the value at pointer, a JSON pointer such as /publisher/key, replaced by
// value, which is JSON itself. It adds nothing: a pointer to a key the document does not have is
// ErrNotFound. Of a key that comes twice it takes the first; a manifest has none (manifest.Parse).
func Replace(doc []byte, pointer string, value []byte) ([]byte, error) {
	if !json.Valid(doc) || !json.Valid(value) {
		return nil, errors.New("jsonedit: not a JSON document")
	}
	var path []string
	if pointer != "" {
		rest, ok := strings.CutPrefix(pointer, "/")
		if !ok {
			return nil, fmt.Errorf("jsonedit: %q is no JSON pointer", pointer)
		}
		path = strings.Split(rest, "/")
		for i := range path {
			path[i] = pointerEscapes.Replace(path[i])
		}
	}
	start, end, err := locate(doc, path)
	if err != nil {
		return nil, fmt.Errorf("jsonedit: %s: %w", pointer, err)
	}
	return slices.Concat(doc[:start], value, doc[end:]), nil
}

// Add is doc, an object that has no key name, with name and value, which is JSON itself, after its
// last key. What stands before the first key, such as a new line and an indent, stands before the
// new one too.
func Add(doc []byte, name string, value []byte) ([]byte, error) {
	if !json.Valid(doc) || !json.Valid(value) {
		return nil, errors.New("jsonedit: not a JSON document")
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return nil, errors.New("jsonedit: not an object")
	}
	first := int(dec.InputOffset())
	indent := doc[first : len(doc)-len(bytes.TrimLeft(doc[first:], " \t\r\n"))]
	end := 0 // of the last value
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if key == name {
			return nil, fmt.Errorf("jsonedit: the document has %q already", name)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		end = int(dec.InputOffset())
	}
	if end == 0 {
		return nil, errors.New("jsonedit: an object without a key")
	}
	key, err := json.Marshal(name)
	if err != nil {
		return nil, err
	}
	return slices.Concat(doc[:end], []byte(","), indent, key, []byte(": "), value, doc[end:]), nil
}

// locate finds the value of path in doc, which is valid JSON.
func locate(doc []byte, path []string) (start, end int, err error) {
	if len(path) == 0 {
		start = len(doc) - len(bytes.TrimLeft(doc, " \t\r\n"))
		return start, len(bytes.TrimRight(doc, " \t\r\n")), nil
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	open, err := dec.Token()
	if err != nil {
		return 0, 0, err
	}
	if open != json.Delim('{') && open != json.Delim('[') {
		return 0, 0, ErrNotFound
	}
	for i := 0; dec.More(); i++ {
		name := strconv.Itoa(i)
		if open == json.Delim('{') {
			key, err := dec.Token()
			if err != nil {
				return 0, 0, err
			}
			name = key.(string) // valid JSON has nothing else for a key
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return 0, 0, err
		}
		if name != path[0] {
			continue
		}
		at := int(dec.InputOffset()) - len(raw)
		start, end, err := locate(raw, path[1:])
		return at + start, at + end, err
	}
	return 0, 0, ErrNotFound
}
