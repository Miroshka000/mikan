package addonspec

import (
	"slices"
	"testing"
)

// bot: a framework calls the proxy by these methods, so a method, a parameter or a field that is
// closed, a placeholder taken away and a bound that is tightened break the holder's code.
func (r *breakReport) bot(released, current BotMethodsFile) {
	for _, name := range released.Methods.Keys {
		where := "bot method " + name
		old := released.Methods.Items[name]
		cur, ok := current.Methods.Get(name)
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		r.narrowed(where+" chats", old.Chats, cur.Chats)
		r.botParams(where, botParams(released, old), botParams(current, cur))
	}
	for _, name := range released.Placeholders.Items.Keys {
		where := "bot placeholder " + name
		old := released.Placeholders.Items.Items[name]
		cur, ok := current.Placeholders.Items.Get(name)
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		r.changed(where, "anchor", old.Anchor, cur.Anchor)
		r.raised(where, "phase", old.Phase, cur.Phase)
		r.dropped(where, "user", old.User, cur.User)
	}
	r.narrowed("bot mikan.link results", released.Updates.MikanField.LinkResults.Keys, current.Updates.MikanField.LinkResults.Keys)
}

// botParams are the parameters of m by the names of their rules, as the fields of an object are.
func botParams(f BotMethodsFile, m BotMethod) botScope {
	params, err := f.ParamsOf(m)
	if err != nil {
		return botScope{file: f}
	}
	fields := map[string]BotRule{}
	for name, rule := range params {
		fields[name] = BotRule{Name: rule}
	}
	return botScope{file: f, fields: fields}
}

// botScope are fields with the file their named rules are in.
type botScope struct {
	file   BotMethodsFile
	fields map[string]BotRule
}

func (s botScope) rule(r BotRule) BotRule {
	if r.Name == "" {
		return r
	}
	return s.file.Rules.Items[r.Name]
}

func (r *breakReport) botParams(where string, released, current botScope) {
	for name, field := range released.fields {
		cur, ok := current.fields[name]
		if !ok {
			r.addf("%s %s: removed or renamed", where, name)
			continue
		}
		r.botRule(where+" "+name, released, current, released.rule(field), current.rule(cur))
	}
}

func (r *breakReport) botRule(where string, released, current botScope, old, cur BotRule) {
	r.changed(where, "kind", old.Kind, cur.Kind)
	r.changed(where, "pattern", old.Pattern, cur.Pattern)
	r.changed(where, "deny_prefix", old.DenyPrefix, cur.DenyPrefix)
	r.tightenedMax(where, "max", old.Max, cur.Max)
	r.tightenedMax(where, "max_bytes", old.MaxBytes, cur.MaxBytes)
	r.raised(where, "min", old.Min, cur.Min)
	for _, list := range []struct {
		what     string
		old, cur []string
	}{
		{"placeholders", old.Placeholders, cur.Placeholders},
		{"whole placeholders", old.PlaceholdersWhole, cur.PlaceholdersWhole},
		{"accepts", old.Accepts, cur.Accepts},
	} {
		r.narrowed(where+" "+list.what, list.old, list.cur)
	}
	// An enum and a list of granted fields are open without values, so the first ones close them.
	if len(cur.Enum) > 0 {
		r.narrowed(where+" enum", old.Enum, cur.Enum)
		if len(old.Enum) == 0 {
			r.addf("%s: an enum was added", where)
		}
	}
	if len(cur.Granted) > 0 {
		r.narrowed(where+" granted", slices.Concat(old.Granted, onlyIf(len(old.Granted) == 0, old.Fields.Keys)), cur.Granted)
	}
	for _, chat := range old.Ledger.Keys {
		r.narrowed(where+" ledger "+chat, old.Ledger.Items[chat], cur.Ledger.Items[chat])
	}
	if old.Items != "" && cur.Items != "" {
		r.botRule(where+"[]", released, current, released.file.Rules.Items[old.Items], current.file.Rules.Items[cur.Items])
	}
	r.botParams(where, botScope{released.file, old.Fields.Items}, botScope{current.file, cur.Fields.Items})
	for _, name := range old.Types.Keys {
		form, ok := cur.Types.Get(name)
		if !ok {
			r.addf("%s type %s: removed or renamed", where, name)
			continue
		}
		r.botParams(where+" "+name, botScope{released.file, old.Types.Items[name].Fields.Items}, botScope{current.file, form.Fields.Items})
	}
}

// tightenedMax reports a maximum lowered or put where there was none; 0 is no maximum.
func (r *breakReport) tightenedMax(where, what string, released, current int) {
	if current != 0 && (released == 0 || current < released) {
		r.addf("%s: %s tightened from %d to %d", where, what, released, current)
	}
}

func onlyIf(ok bool, values []string) []string {
	if ok {
		return values
	}
	return nil
}

func botBreaks() []contractEdit {
	return []contractEdit{
		{"bot method removed", func(_ *testing.T, c *Contract) {
			delete(c.BotMethods.Methods.Items, "sendSticker")
		}, "bot method sendSticker: removed or renamed"},
		{"bot method closed in granted chats", func(t *testing.T, c *Contract) {
			editItem(t, c.BotMethods.Methods, "sendSticker", func(m *BotMethod) { m.Chats = []string{"contacts"} })
		}, "bot method sendSticker chats narrowed: granted dropped"},
		{"bot parameter removed", func(t *testing.T, c *Contract) {
			editItem(t, c.BotMethods.Methods, "sendPhoto", func(m *BotMethod) {
				m.Params.Keys = without(m.Params.Keys, "has_spoiler")
				delete(m.Params.Items, "has_spoiler")
			})
		}, "bot method sendPhoto has_spoiler: removed or renamed"},
		{"bot group parameter removed", func(t *testing.T, c *Contract) {
			editItem(t, c.BotMethods.ParamGroups, "send", func(g *Ordered[string]) {
				g.Keys = without(g.Keys, "protect_content")
				delete(g.Items, "protect_content")
			})
		}, "bot method sendMessage protect_content: removed or renamed"},
		{"bot button field removed", func(t *testing.T, c *Contract) {
			editItem(t, c.BotMethods.Rules, "inline_button", func(r *BotRule) { delete(r.Fields.Items, "copy_text") })
		}, "bot method sendMessage reply_markup inline_keyboard inline_keyboard[] copy_text: removed or renamed"},
		{"bot text shortened", func(t *testing.T, c *Contract) {
			editItem(t, c.BotMethods.Rules, "caption", func(r *BotRule) { r.Max = 512 })
		}, "bot method sendPhoto caption: max tightened from 1024 to 512"},
		{"bot placeholder removed", func(_ *testing.T, c *Contract) {
			delete(c.BotMethods.Placeholders.Items.Items, "happ_link")
		}, "bot placeholder happ_link: removed or renamed"},
		{"bot anchor narrowed", func(t *testing.T, c *Contract) {
			editItem(t, c.BotMethods.Placeholders.Items, "mini_app", func(p *BotPlaceholder) { p.Anchor = "^[a-z]$" })
		}, `bot placeholder mini_app: anchor changed from "^[a-z0-9_-]{1,32}$" to "^[a-z]$"`},
	}
}
