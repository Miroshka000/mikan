package manifest

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

// checkRules checks what the schema cannot say and what needs neither the tier nor the panel:
// ref lies in the publisher's namespace, whose key is a key; no id repeats in its list and a slot
// names a page there is; the form is sound; and what a secret takes from the form is there.
func (m *Manifest) checkRules() *Error {
	if e := m.checkPublisher(); e != nil {
		return e
	}
	if e := m.Contributes.checkIDs(); e != nil {
		return e
	}
	if e := m.Contributes.UI.checkSlots(); e != nil {
		return e
	}
	if e := m.Settings.checkForm(); e != nil {
		return e
	}
	for _, name := range slices.Sorted(maps.Keys(m.Secrets)) {
		if e := m.Settings.checkSecret(join("/secrets", name), m.Secrets[name]); e != nil {
			return e
		}
	}
	return nil
}

func (m *Manifest) checkPublisher() *Error {
	if m.Publisher == nil {
		return nil // unsigned: the schema has held ref to local/<name>
	}
	ns, _, _ := strings.Cut(m.Ref, "/")
	if ns != m.Publisher.NS {
		return invalid("/ref", "ref lies outside of the publisher's namespace "+m.Publisher.NS)
	}
	if _, err := addontrust.ParsePublisherKey(m.Publisher.Key); err != nil {
		return invalid("/publisher/key", err.Error())
	}
	return nil
}

// idList is a list of contributes with the field that names its items.
type idList struct {
	at, field string // the pointer of the list and the name of the field
	ids       []string
}

func idsOf[T any](at, field string, list []T, id func(T) string) idList {
	ids := make([]string, 0, len(list))
	for _, item := range list {
		ids = append(ids, id(item))
	}
	return idList{at: pointerContributes + at, field: field, ids: ids}
}

// idLists are the lists whose items are told apart by a field of theirs.
func (c *Contributes) idLists() []idList {
	lists := []idList{
		idsOf("/routes", "id", c.Routes, func(r Route) string { return r.ID }),
		idsOf("/jobs", "id", c.Jobs, func(j Job) string { return j.ID }),
		idsOf("/hooks", "point", c.Hooks, func(h Hook) string { return h.Point }),
	}
	if c.Events != nil {
		lists = append(lists, idsOf("/events/publish", "type", c.Events.Publish, func(p Publish) string { return p.Type }))
	}
	if c.Bot != nil {
		lists = append(lists,
			idsOf("/bot/commands", "command", c.Bot.Commands, func(c Command) string { return c.Command }),
			idsOf("/bot/menu", "id", c.Bot.Menu, func(m MenuItem) string { return m.ID }),
			idsOf("/bot/deeplinks", "prefix", c.Bot.Deeplinks, func(d Deeplink) string { return d.Prefix }))
		if c.Bot.MiniApp != nil {
			lists = append(lists, idsOf("/bot/miniapp/pages", "id", c.Bot.MiniApp.Pages, func(p MiniAppPage) string { return p.ID }))
		}
	}
	if c.UI != nil {
		lists = append(lists, idsOf("/ui/pages", "id", c.UI.Pages, func(p Page) string { return p.ID }))
	}
	if c.Notify != nil {
		lists = append(lists, idsOf("/notify/channels", "id", c.Notify.Channels, func(c Channel) string { return c.ID }))
	}
	if c.Transform != nil {
		lists = append(lists, idsOf("/transform/formats", "id", c.Transform.Formats, func(f Format) string { return f.ID }))
	}
	return lists
}

// checkIDs refuses a list that gives one id twice: the panel calls the addon, and the admin
// tells its parts, by the id.
func (c *Contributes) checkIDs() *Error {
	for _, l := range c.idLists() {
		seen := make(map[string]bool, len(l.ids))
		for i, id := range l.ids {
			if seen[id] {
				return invalid(fmt.Sprintf("%s/%d/%s", l.at, i, l.field), fmt.Sprintf("%s %s repeats", l.field, id))
			}
			seen[id] = true
		}
	}
	return nil
}

func (u *UI) checkSlots() *Error {
	if u == nil {
		return nil
	}
	for i, slot := range u.Slots {
		if !slices.ContainsFunc(u.Pages, func(p Page) bool { return p.ID == slot.Page }) {
			return invalid(fmt.Sprintf("%s/ui/slots/%d/page", pointerContributes, i), "ui.pages has no page "+slot.Page)
		}
	}
	return nil
}

// checkSecret checks the settings fields a secret, the one at the pointer at, takes values
// from. s may be nil: a manifest without a form.
func (s *Settings) checkSecret(at string, secret Secret) *Error {
	for i, host := range secret.Hosts {
		if e := s.checkRef(fmt.Sprintf("%s/hosts/%d", at, i), host, (*Field).opensEgress, "a field with x-mikan-egress"); e != nil {
			return e
		}
	}
	if secret.Inject == nil {
		return nil
	}
	const wantText = "a field of type string or integer, or an enum"
	if basic := secret.Inject.Basic; basic != nil {
		if e := s.checkRef(at+"/inject/basic/user", basic.User, (*Field).holdsText, wantText); e != nil {
			return e
		}
	}
	if sig := secret.Inject.SigV4; sig != nil {
		if e := s.checkRef(at+"/inject/sigv4/region", sig.Region, (*Field).holdsText, wantText); e != nil {
			return e
		}
		return s.checkRef(at+"/inject/sigv4/key_id", sig.KeyID, (*Field).holdsText, wantText)
	}
	return nil
}

// checkRef checks that the settings field v names, when it names one, is there and fits.
func (s *Settings) checkRef(at string, v Value, fits func(*Field) bool, want string) *Error {
	if v.Setting == "" {
		return nil
	}
	var field *Field
	if s != nil {
		field = s.Properties[v.Setting]
	}
	if field == nil {
		return invalid(at+"/setting", "settings has no field "+v.Setting)
	}
	if !fits(field) {
		return invalid(at+"/setting", "settings field "+v.Setting+": want "+want)
	}
	return nil
}

func (f *Field) opensEgress() bool { return f.Egress }

// holdsText says whether the field's value goes into a request as one text.
func (f *Field) holdsText() bool {
	return f.Type == typeString || f.Type == typeInteger || f.Type == ""
}
