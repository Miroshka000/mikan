package model

import (
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/sub/memo"
)

// Core is a core the apps run, as a subscription template is written for it.
type Core string

const (
	CoreMihomo  Core = "mihomo"  // the Clash profile, YAML (mihomo.Template)
	CoreSingBox Core = "singbox" // the sing-box config, JSON (singbox.Template)
	CoreXray    Core = "xray"    // the list of xray configs, JSON (xray.Template)
)

// Template is an admin's own profile for one core, a subscription template: the core's
// config without the servers, which the panel puts the user's servers into. The zero
// Template is none: the built-in profile.
type Template struct {
	ID   int64
	Core Core
	Body string
	// Simple: a template of switches, with no Body: the built-in profile of every core, made
	// by a routing of the template's own (serve.Config.Routings; this package knows no
	// routing). It is a Clash template, so that sing-box and xray with no default of their own
	// take it as they take one.
	Simple bool
	// Default: the core's apps get it when no response rule names another.
	Default bool
	// Err records a pre-render error (for example an unresolved or cyclic snippet) so
	// Serve falls back to the built-in profile rather than serving raw placeholders.
	Err error
}

// TemplateError is a template that would break the profiles: a code for the admin panel
// and what it is about.
type TemplateError struct {
	Code   string
	Detail string
}

func (e *TemplateError) Error() string { return e.Code + ": " + e.Detail }

// TemplateErr is the *TemplateError of code and detail.
func TemplateErr(code, detail string) error { return &TemplateError{Code: code, Detail: detail} }

// Ask is what a group of a JSON template asks of the user's servers (its "mikan"): every
// server, narrowed to the nodes named (by the name the panel shows, or the id), to the
// protocols named (vless, hysteria2, ss or shadowsocks…), to the sections named (by name or
// id, #347; 0, as a proxy's Section, is the servers of none, and a section named "0" goes by
// its id) and to the names Filter matches. A list left empty narrows nothing.
type Ask struct {
	Nodes    []string `json:"nodes,omitempty"`
	Types    []string `json:"types,omitempty"`
	Sections []string `json:"sections,omitempty"`
	Filter   string   `json:"filter,omitempty"`
}

// noSection is how an ask names the servers of no section: their Proxy.Section.
const noSection = "0"

// Take are the proxies of ps the ask takes, in their order, of nodes and sections by the
// names and ids it gives; an error when Filter is no regular expression.
func (a Ask) Take(ps []Proxy, nodes []Node, sections []Section) ([]Proxy, error) {
	var re *regexp.Regexp
	if a.Filter != "" {
		var err error
		if re, err = memo.Regexp(a.Filter); err != nil {
			return nil, err
		}
	}
	wantNode := named(a.Nodes, nodes, func(n Node) (int64, string) { return n.ID, n.Name })
	// The word of no section is never a section's name: a section named so goes by its id.
	byName := slices.DeleteFunc(slices.Clone(a.Sections), func(v string) bool { return v == noSection })
	wantSection := named(byName, sections, func(s Section) (int64, string) { return s.ID, s.Name })
	wantSection[0] = len(byName) < len(a.Sections)
	wantType := map[string]bool{}
	for _, v := range a.Types {
		v = strings.ToLower(strings.TrimSpace(v))
		if v == "ss" {
			v = "shadowsocks" // mihomo's name of it
		}
		wantType[v] = true
	}
	var out []Proxy
	for _, x := range ps {
		switch {
		case len(a.Nodes) > 0 && !wantNode[x.Node], len(a.Sections) > 0 && !wantSection[x.Section]:
		case len(wantType) > 0 && !wantType[strings.ToLower(x.Type)], re != nil && !re.MatchString(x.Name):
		default:
			out = append(out, x)
		}
	}
	return out, nil
}

// named are the ids of those of all that words name, by their names or ids (key).
func named[T any](words []string, all []T, key func(T) (int64, string)) map[int64]bool {
	out := map[int64]bool{}
	for _, v := range words {
		for _, x := range all {
			if id, name := key(x); v == name || v == strconv.FormatInt(id, 10) {
				out[id] = true
			}
		}
	}
	return out
}

// ReadAsk reads the "mikan" of a group of a template, JSON or a Clash one's YAML: an object of
// nodes, types, sections (each a list, or one word) and filter. more takes a key of a core's
// own and says whether it is good; false for anything else, and for a key nobody knows: a typo
// must not widen a group to every server.
func ReadAsk(v any, more func(key string, v any) bool) (Ask, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return Ask{}, false
	}
	var a Ask
	for k, x := range m {
		switch k {
		case "nodes":
			a.Nodes, ok = words(x)
		case "types":
			a.Types, ok = words(x)
		case "sections":
			a.Sections, ok = words(x)
		case "filter":
			a.Filter, ok = x.(string)
		default:
			ok = more != nil && more(k, x)
		}
		if !ok {
			return Ask{}, false
		}
	}
	return a, true
}

// words are a list of words and numbers (a node's id, as JSON or YAML reads it), or one of
// them.
func words(v any) ([]string, bool) {
	switch x := v.(type) {
	case string:
		return []string{x}, true
	case json.Number:
		return []string{x.String()}, true
	case int:
		return []string{strconv.Itoa(x)}, true
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			w, ok := words(e)
			if !ok || len(w) != 1 {
				return nil, false
			}
			out = append(out, w[0])
		}
		return out, true
	}
	return nil, false
}

// FreeTag is base, or base with a number when the template took it (taken): base-2, base-3…
func FreeTag(base string, taken map[string]bool) string {
	tag := base
	for i := 2; taken[tag]; i++ {
		tag = base + "-" + strconv.Itoa(i)
	}
	return tag
}

// ParseJSONTemplate reads a JSON template: one object, its numbers as they are written
// (json.Number). template_json with the line of what does not parse, template_object for
// JSON of another kind, template_empty for nothing.
func ParseJSONTemplate(src string) (map[string]any, error) {
	if strings.TrimSpace(src) == "" {
		return nil, TemplateErr("template_empty", "")
	}
	dec := json.NewDecoder(strings.NewReader(src))
	dec.UseNumber()
	var v any
	err := dec.Decode(&v)
	if err == nil {
		// One object and nothing after it: a second one would be dropped unseen.
		if _, next := dec.Token(); next != io.EOF {
			err = &json.SyntaxError{Offset: dec.InputOffset()}
		}
	}
	if err != nil {
		var se *json.SyntaxError
		offset := int64(len(src))
		if errors.As(err, &se) {
			offset = se.Offset
		}
		return nil, TemplateErr("template_json", strconv.Itoa(strings.Count(src[:min(int(offset), len(src))], "\n")+1))
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, TemplateErr("template_object", "")
	}
	return m, nil
}
