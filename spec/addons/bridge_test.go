package addonspec

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// bridgeName is what a message, a field, a token and a code of the bridge are named like.
var bridgeName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// readTypes are the types of a field the panel reads; it only sends the rest.
var readTypes = []string{BridgeString, BridgeInteger, BridgeBoolean, BridgeEnum, BridgeJSON, BridgeBytes}

// Every shell belongs to a point and opens with it, and every message names shells that are there.
func TestBridgeShellsOpenWithTheirPoints(t *testing.T) {
	c := load(t)
	shells := c.Bridge.Bridge.Shells
	for _, name := range shells.Keys {
		s := shells.Items[name]
		p, ok := c.Points.Points.Get(s.Point)
		if !ok || !slices.Contains(p.Phase.Values(), s.Phase) {
			t.Errorf("shell %s: point %q of phase %d; points.yaml has %v", name, s.Point, s.Phase, p.Phase.Values())
		}
	}
	for _, name := range c.Bridge.Bridge.Messages.Keys {
		m := c.Bridge.Bridge.Messages.Items[name]
		if !bridgeName.MatchString(name) || len(m.Shells) == 0 {
			t.Errorf("message %q of shells %v", name, m.Shells)
		}
		for _, shell := range m.Shells {
			if _, ok := shells.Get(shell); !ok {
				t.Errorf("message %s: shell %q", name, shell)
			}
		}
	}
}

// A message goes one way. The panel's own has no gesture and no answer; one that takes a gesture
// is answered, so that a page without one learns why nothing happened.
func TestBridgeMessagesGoOneWay(t *testing.T) {
	messages := load(t).Bridge.Bridge.Messages
	for _, name := range messages.Keys {
		m := messages.Items[name]
		switch m.Direction {
		case BridgeToFrame:
			if m.Gesture || m.Answer != nil || len(m.OneOf) > 0 {
				t.Errorf("%s: a message to the frame has a gesture, an answer or one_of", name)
			}
		case BridgeToPanel:
			if m.Gesture && m.Answer == nil && m.Phase == 1 {
				t.Errorf("%s: takes a gesture and is not answered", name)
			}
		default:
			t.Errorf("%s: direction %q", name, m.Direction)
		}
		if m.Phase == 1 && len(m.Fields.Keys) == 0 {
			t.Errorf("%s: no fields", name)
		}
		for _, field := range m.OneOf {
			if f, ok := m.Fields.Get(field); !ok || f.Required {
				t.Errorf("%s: one_of names %q, which is no optional field", name, field)
			}
		}
	}
}

// Every field has one of the types with the bounds the type takes and words in both languages;
// what the panel reads is bounded, but for a boolean and an enum.
func TestBridgeFieldsAreBounded(t *testing.T) {
	b := load(t).Bridge.Bridge
	checkBridgeFields(t, "envelope", BridgeMessage{Fields: b.Envelope}, append(slices.Clone(readTypes), BridgeID))
	checkBridgeFields(t, "error", BridgeMessage{Fields: b.Error, Direction: BridgeToFrame}, readTypes)
	for _, name := range b.Messages.Keys {
		m, types := b.Messages.Items[name], readTypes
		if m.Direction == BridgeToFrame {
			types = append(slices.Clone(readTypes), BridgeColours, BridgeObject, BridgeList)
		}
		checkBridgeFields(t, name, m, types)
		if m.Answer != nil {
			answer := m
			answer.Fields, answer.Direction = *m.Answer, BridgeToFrame
			checkBridgeFields(t, name+".result", answer, readTypes)
		}
	}
}

func checkBridgeFields(t *testing.T, message string, m BridgeMessage, types []string) {
	t.Helper()
	for _, name := range m.Fields.Keys {
		f, w := m.Fields.Items[name], message+"."+name
		if !bridgeName.MatchString(name) || !slices.Contains(types, f.Type) || f.Note["ru"] == "" || f.Note["en"] == "" {
			t.Errorf("%s: a field of type %q with the note %v", w, f.Type, f.Note)
		}
		if values := m.ValuesOf(f); (f.Type == BridgeEnum) != (len(values) > 0) || f.ValuesFrom != "" && f.Values != nil {
			t.Errorf("%s: type %s with values %v", w, f.Type, values)
		}
		if _, err := regexp.Compile(f.Pattern); err != nil || f.Pattern != "" && (f.Type != BridgeString || !strings.HasPrefix(f.Pattern, "^") || !strings.HasSuffix(f.Pattern, "$")) {
			t.Errorf("%s: pattern %q of a %s (%v)", w, f.Pattern, f.Type, err)
		}
		bounded := f.Type != BridgeBoolean && f.Type != BridgeEnum
		if !bounded && (f.Min != nil || f.Max != nil) || f.Min != nil && f.Max != nil && *f.Min > *f.Max {
			t.Errorf("%s: a %s of %v to %v", w, f.Type, f.Min, f.Max)
		}
		if bounded && f.Max == nil && m.Direction == BridgeToPanel && m.Phase == 1 {
			t.Errorf("%s: a %s the panel reads without a max", w, f.Type)
		}
	}
}

// rpc is the item ui.rpc of the inbox: one deadline, and a method the addon gets as it was sent.
func TestBridgeCallIsUIRPC(t *testing.T) {
	c := load(t)
	rpc := c.Bridge.Bridge.Messages.Items["rpc"]
	kind, ok := c.Inbox.Kinds.Get(rpc.DeliversAs)
	if !ok || kind.DeadlineMS == nil {
		t.Fatalf("rpc is delivered as %q", rpc.DeliversAs)
	}
	deadline := rpc.Fields.Items["deadline_ms"]
	if *deadline.Min != kind.DeadlineMS.Min || *deadline.Max != kind.DeadlineMS.Max || deadline.Default != kind.DeadlineMS.Default {
		t.Errorf("deadline_ms is %d to %d, %v by default; inbox.yaml has %+v", *deadline.Min, *deadline.Max, deadline.Default, *kind.DeadlineMS)
	}
	for _, part := range rpc.ContextByPanel["admin"] {
		if !slices.Contains(kind.Ctx, part) {
			t.Errorf("the panel tells %s, which ctx of %s has not", part, rpc.DeliversAs)
		}
	}
}

// A refusal of the bridge by a name errors.yaml has is that very error, so a page reads one code
// one way whoever refused it.
func TestBridgeRefusalsAreTheErrorsOfTheirNames(t *testing.T) {
	c := load(t)
	refusals := c.Bridge.Bridge.Errors
	for _, code := range refusals.Keys {
		r := refusals.Items[code]
		if !bridgeName.MatchString(code) || r.Note["ru"] == "" || r.Note["en"] == "" || r.Status != 0 && (r.Status < 400 || r.Status > 599) {
			t.Errorf("%s: %+v", code, r)
		}
		if e, ok := c.Errors.Errors.Get(code); ok && (e.Status != r.Status || e.Retry != r.Retry) {
			t.Errorf("%s: status %d, retry %t; errors.yaml has %d, %t", code, r.Status, r.Retry, e.Status, e.Retry)
		}
	}
}

// A page saves data alone: each type has an extension of its own, and none of them is one never
// closes (§8.6).
func TestBridgeDownloadsAreData(t *testing.T) {
	b := load(t).Bridge.Bridge
	types := b.Messages.Items["download"].Types
	var extensions []string
	for _, name := range types.Keys {
		ext := types.Items[name]
		if !bridgeName.MatchString(ext) || slices.Contains(extensions, ext) {
			t.Errorf("%s: extension %q", name, ext)
		}
		extensions = append(extensions, ext)
		for _, never := range b.Never {
			if strings.HasPrefix(never.What, "download") && strings.Contains(never.What, name) {
				t.Errorf("%s is among what never opens: %s", name, never.What)
			}
		}
	}
	if len(types.Keys) == 0 {
		t.Fatal("download has no types")
	}
}

// A link leads to exact names, as those of contributes.bot.links are.
func TestBridgeLinkHostsAreNames(t *testing.T) {
	hosts := load(t).Bridge.Bridge.Messages.Items["open_external"].Hosts
	if len(hosts) == 0 {
		t.Error("no host is open to every addon")
	}
	for _, host := range hosts {
		if strings.ContainsFunc(host, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '-' }) || !strings.Contains(host, ".") {
			t.Errorf("host %q", host)
		}
	}
}

// The theme is named by what a colour is for, in both languages, and the limits are there.
func TestBridgeThemeAndLimits(t *testing.T) {
	b := load(t).Bridge.Bridge
	if !slices.Equal(b.Theme.Schemes, []string{"light", "dark"}) || len(b.Theme.Tokens.Keys) == 0 {
		t.Errorf("theme: %+v", b.Theme)
	}
	for _, token := range b.Theme.Tokens.Keys {
		if note := b.Theme.Tokens.Items[token]; !bridgeName.MatchString(token) || note["ru"] == "" || note["en"] == "" {
			t.Errorf("token %q: %v", token, note)
		}
	}
	l := b.Limits
	if min(l.RPCInFlight, l.Dialogs, l.Toasts, l.ToastsWindowMS, l.MessagesPerSecond) < 1 {
		t.Errorf("limits: %+v", l)
	}
}
