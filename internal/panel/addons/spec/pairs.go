package spec

import "slices"

// Pair is a pair of the consent window: what a permission reads and every channel the grant
// can send it out by (§4.2, И6). Objects is the selector as the permission counts (K2).
type Pair struct {
	Scope   string
	Objects Selector
	Fields  []FieldClass
	Refs    []string
	To      []Channel
}

// SettingsHost is a host the admin entered in a settings field with x-mikan-egress or
// x-mikan-links, by the field's extension (§3.3): consent covers it along with the field.
type SettingsHost struct {
	Extension, Host string
}

// settingsChannels are the channels that stand for the hosts of settings fields, by the
// extension of the field and with the kind an entered host takes.
var settingsChannels = map[ChannelKind]struct {
	extension string
	kind      ChannelKind
}{
	ChannelSettingsEgress: {ExtensionEgress, ChannelEgress},
	ChannelSettingsLinks:  {ExtensionLinks, ChannelLinks},
}

// Pairs pair every permission that reads with every channel of the grant: one approved read
// and one approved channel make a possible leak, so the window shows them together (§15). The
// hosts the admin entered in settings fields stand for their fields' channel. A scope's own
// change is no way out of what it reads, as it reads the objects it changes (a hook's subject,
// the orders of billing:checkout, the subscription update-user answers with); the holder's
// messages are, as they reach others than whose messages it reads. A read with no channel but
// its own change has no pair, nor has a change by an event: it answers nothing of the object
// (§4.1, И5).
func Pairs(a Assessment, settingsHosts []SettingsHost) []Pair {
	to := withSettingsHosts(a.Channels, settingsHosts)
	var out []Pair
	for _, ap := range a.Permissions {
		flow := flowOf(ap.Scope)
		if !flow.reads || flow.out == ChannelWrites && ap.Objects == SelectorEvent {
			continue
		}
		own := Channel{Kind: ChannelWrites, Target: ap.Scope}
		others := slices.DeleteFunc(slices.Clone(to), func(c Channel) bool { return c == own })
		if len(others) > 0 {
			out = append(out, Pair{Scope: ap.Scope, Objects: ap.Objects, Fields: ap.Fields, Refs: ap.Refs, To: others})
		}
	}
	return out
}

// withSettingsHosts puts the hosts the admin entered in place of their fields' channel; a
// field kind with no host entered yet keeps the channel that stands for it.
func withSettingsHosts(cs []Channel, hosts []SettingsHost) []Channel {
	var out channelList
	for _, c := range cs {
		sc, ok := settingsChannels[c.Kind]
		entered := false
		for _, h := range hosts {
			if ok && h.Extension == sc.extension {
				out.add(Channel{Kind: sc.kind, Target: h.Host})
				entered = true
			}
		}
		if !entered {
			out.add(c)
		}
	}
	return out
}
