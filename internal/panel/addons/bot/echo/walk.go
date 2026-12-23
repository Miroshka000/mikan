package echo

import (
	"slices"
	"strings"

	"mikan/internal/tgtext"
)

// walk goes over the strings of a document.
type walk struct {
	find  finder
	media map[string]bool   // unique ids of the pictures the panel sent
	lost  map[int64][]int64 // when a picture went to a chat and no answer told its ids
	// own are the messages, and the quotes of them, the bot itself sent: their texts went
	// through tgtext.Defuse.
	own map[*node]bool
	// edits are what was done to the texts of the messages, by the text.
	edits map[*node]*tgtext.Edit
}

// ask gives c every word and file of a document it could need.
func (w *walk) ask(n *node, c *candidates) {
	f := finder{judge: c}
	switch n.kind {
	case text:
		f.spans(n.str)
	case object:
		if p, ok := pictureOf(n); ok {
			c.chats[p.chat] = struct{}{}
			c.forwarded = c.forwarded || p.forwarded
		}
		for i, name := range n.names {
			f.spans(name.str)
			if name.str == fieldFileUnique && n.items[i].kind == text && possible(n.items[i].str) {
				c.files[n.items[i].str] = struct{}{}
			}
		}
	}
	for _, item := range n.items {
		w.ask(item, c)
	}
}

// document cleans a document. In the answer to a call the message, or the album, it is about is
// the bot's own even where Telegram does not say whose, as in a channel.
func (w *walk) document(doc *node, answer bool) {
	w.own, w.edits = map[*node]bool{}, map[*node]*tgtext.Edit{}
	if answer {
		if result := doc.get("result"); result != nil {
			w.own[result] = true
			for _, item := range result.items {
				w.own[item] = true
			}
		}
	}
	w.value(doc)
}

func (w *walk) value(n *node) {
	switch n.kind {
	case text:
		n.set(newEdit(n.str, w.find.spans(n.str), false).Text())
	case array:
		for _, item := range n.items {
			w.value(item)
		}
	case object:
		w.object(n)
	}
}

// isLost: p may be a picture of the panel's whose ids no answer has told. One that was forwarded says
// nothing of the chat it went to first.
func (w *walk) isLost(p picture) bool {
	if !p.forwarded {
		return slices.ContainsFunc(w.lost[p.chat], p.couldBe)
	}
	for _, sent := range w.lost {
		if slices.ContainsFunc(sent, p.couldBe) {
			return true
		}
	}
	return false
}

// object cleans an object, a message or any other.
func (w *walk) object(n *node) {
	own := w.own[n] || sentByBot(n)
	if p, ok := pictureOf(n); ok && w.isLost(p) {
		for _, field := range pictureFields {
			withoutIDs(n.get(field))
		}
	}
	reply := n.get(fieldReply)
	if quote := n.get(fieldQuote); quote != nil {
		w.own[quote] = sentByBot(reply)
	}
	quoted := n.get(fieldQuote).text("text")
	for i, item := range n.items {
		name := n.names[i]
		if item.kind == text {
			w.text(n, name.str, item, own)
		} else {
			w.value(item)
		}
	}
	for _, name := range n.names {
		w.value(name)
	}
	w.requote(n, reply, quoted)
	if w.media[n.text(fieldFileUnique)] {
		withoutIDs(n)
	}
}

// sentByBot: message is of a bot, and a bot sees no messages of others.
func sentByBot(message *node) bool { return isBot(message.get("from")) }

func isBot(account *node) bool {
	flag := account.get("is_bot")
	return flag != nil && string(flag.raw) == "true"
}

// text cleans a string field of an object together with its entities.
func (w *walk) text(n *node, name string, field *node, own bool) {
	marked := name == "text" || name == "caption"
	before := field.str
	cut := w.find.spans(before)
	edit := newEdit(before, cut, own && marked)
	if edit.Text() == before {
		return
	}
	field.set(edit.Text())
	if marked {
		w.edits[field] = edit
	}
	lists := []string{name + "_entities"}
	if name == "text" {
		lists = append(lists, "entities")
	}
	for _, list := range lists {
		if entities := n.get(list); entities != nil && entities.kind == array {
			moveEntities(entities, edit, inUnits(before, cut))
		}
	}
}

// newEdit cuts the spans out of s, and with fused what Defuse put in.
func newEdit(s string, cut []span, fused bool) *tgtext.Edit {
	at := make([]tgtext.Replacement, 0, len(cut))
	for _, c := range cut {
		at = append(at, tgtext.Replacement{Start: c.start, End: c.end, With: c.with})
	}
	if fused {
		at = append(at, joiners(s)...)
	}
	return tgtext.NewEdit(s, at)
}

// wordJoiner is what Defuse puts behind the dots and "@" of an address Telegram would make a
// link of. Undefuse takes the same off a string that has no entities.
const wordJoiner = "\u2060"

func joiners(s string) []tgtext.Replacement {
	var at []tgtext.Replacement
	for i := range len(s) {
		if (s[i] == '.' || s[i] == '@') && strings.HasPrefix(s[i+1:], wordJoiner) {
			at = append(at, tgtext.Replacement{Start: i + 1, End: i + 1 + len(wordJoiner)})
		}
	}
	return at
}

// units is a piece of a text in UTF-16 units, as entities are laid out.
type units struct{ start, end int }

func inUnits(s string, cut []span) []units {
	out := make([]units, len(cut))
	for i, c := range cut {
		start := tgtext.Len(s[:c.start])
		out[i] = units{start, start + tgtext.Len(s[c.start:c.end])}
	}
	return out
}

// moveEntities puts the entities of a text where their text went and drops those with nothing
// of it left. A link Telegram made itself of an address cut out goes too: the author's text had
// a placeholder there and no link.
func moveEntities(entities *node, edit *tgtext.Edit, cut []units) {
	kept := entities.items[:0]
	for _, e := range entities.items {
		offset, okOffset := e.get("offset").integer()
		length, okLength := e.get("length").integer()
		if !okOffset || !okLength {
			continue
		}
		from, to := int(offset), int(offset+length)
		if e.text("type") == "url" && slices.ContainsFunc(cut, func(u units) bool { return u.start < to && from < u.end }) {
			continue
		}
		from, size, ok := edit.Range(from, to-from)
		if !ok {
			continue
		}
		e.get("offset").setInteger(int64(from))
		e.get("length").setInteger(int64(size))
		kept = append(kept, e)
	}
	if len(kept) < len(entities.items) {
		entities.items, entities.changed = kept, true
	}
}

// requote sets right the quote of a message: where in its text it begins, when that was changed.
// A quote may begin or end inside an address, and a piece of one is not known for what it is: a
// quote that is no piece of the text as it is now is taken out, also of a text its author has
// changed since. quoted is the quote as it came.
func (w *walk) requote(n, reply *node, quoted string) {
	quote := n.get(fieldQuote)
	if quote == nil {
		return
	}
	source := reply.get("text")
	if source == nil {
		source = reply.get("caption")
	}
	if source == nil {
		return
	}
	at := quote.get("position")
	position, ok := at.integer()
	edit := w.edits[source]
	if ok && edit != nil {
		position, ok = moved(edit, position, quoted)
	}
	if !ok || !strings.Contains(source.str, quote.text("text")) {
		n.remove(func(name string) bool { return name == fieldQuote })
		return
	}
	at.setInteger(position)
}

// moved is where a quote that began at position begins in the edited text.
func moved(edit *tgtext.Edit, position int64, quoted string) (int64, bool) {
	start, _, ok := edit.Range(int(position), tgtext.Len(quoted))
	return int64(start), ok
}
