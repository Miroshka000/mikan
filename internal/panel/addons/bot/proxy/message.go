package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"mikan/internal/panel/addons/bot/links"
	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/bot/values"
	"mikan/internal/tgtext"
)

const (
	fieldParseMode = "parse_mode"
	fieldPreview   = "link_preview_options"
)

// text is a text of a call with its entities, taken apart from its markup.
type text struct {
	path         string
	rule         rules.Param
	read         tgtext.Text
	placeholders []values.Placeholder
	// shown: Telegram shows it and makes links of the addresses in it. The text of a button that copies
	// is not, and the marks of tgtext.Defuse would be copied with it.
	shown bool
	set   func(tgtext.Text)
}

// text reads the parameter name of an object: a text goes with the parse mode and the entities beside
// it. Telegram gets the entities the panel read and no parse mode.
func (r *reader) text(at, name string, rule rules.Param, in, out map[string]any) error {
	if in[name] == nil {
		return nil
	}
	path, marks := join(at, name), fieldOf(rule.Fields, rules.KindEntities)
	src, ok := scalar(in[name])
	if !ok {
		return wrongType(path, "a string")
	}
	read, err := r.marked(at, marks, src, rule.Fields[marks], in)
	if err == nil {
		t := text{path: path, rule: rule.Fields[name], read: read, shown: marks != "", set: func(t tgtext.Text) {
			out[name] = t.Plain
			delete(out, marks) // those of the text before, with other offsets
			if len(t.Entities) > 0 {
				out[marks] = t.Entities
			}
		}}
		if t.placeholders, err = values.Find(read, t.rule.Placeholders); err == nil {
			t.set(read)
			r.call.texts = append(r.call.texts, t)
			return nil
		}
	}
	var misplaced *values.Refusal
	if errors.As(err, &misplaced) {
		r.misplace(path, err)
		return nil
	}
	return refusal(path, err)
}

// marked reads src by the parse mode, or by the entities when there is none, as Telegram does.
func (r *reader) marked(at, marks, src string, rule rules.Param, in map[string]any) (tgtext.Text, error) {
	mode := tgtext.Plain
	if marks != "" && in[fieldParseMode] != nil {
		written, ok := in[fieldParseMode].(string)
		if !ok {
			return tgtext.Text{}, wrongType(join(at, fieldParseMode), "a string")
		}
		var err error
		if mode, err = tgtext.ModeOf(written); err != nil {
			return tgtext.Text{}, err
		}
	}
	if mode != tgtext.Plain || marks == "" || in[marks] == nil {
		return values.Parse(mode, src)
	}
	entities, err := r.entities(join(at, marks), rule, in[marks])
	if err != nil {
		return tgtext.Text{}, err
	}
	return values.FromEntities(src, entities)
}

// entities reads the entities of a text; tgtext checks what is in them.
func (r *reader) entities(path string, rule rules.Param, v any) ([]tgtext.Entity, error) {
	items, ok := v.([]any)
	if !ok {
		return nil, wrongType(path, "an array")
	}
	for i, item := range items {
		entity, ok := item.(map[string]any)
		if !ok {
			return nil, wrongType(index(path, i), "an object")
		}
		if _, err := r.names(index(path, i), *rule.Items, entity); err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	var out []tgtext.Entity
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, badRequest("can't parse MessageEntity: a field of %s has a wrong type", path)
	}
	return out, nil
}

// text is the text of a call with every address in it checked. One with a scheme, a link of the
// author's and an account are refused when the policy does not let them in; one that Telegram alone
// would make a link of loses the link.
func (k *checker) text(ctx context.Context, t text) (tgtext.Text, error) {
	clean := map[string]string{} // the address to send, by the one of a text_link that came
	var at []tgtext.Replacement
	for _, l := range t.links(t.read) {
		address, err := k.textLink(ctx, l)
		if err != nil {
			return tgtext.Text{}, err
		}
		if l.Kind == tgtext.LinkText {
			clean[l.URL] = address
		}
		if l.Kind == tgtext.LinkScheme && address != l.URL {
			at = append(at, tgtext.Replacement{Start: l.Start, End: l.End, With: address})
		}
	}
	out := tgtext.Text{Plain: t.read.Plain, Entities: slices.Clone(t.read.Entities)}
	for i := range out.Entities {
		if e := &out.Entities[i]; e.Type == tgtext.TextLink {
			e.URL = clean[e.URL]
		}
	}
	if len(at) > 0 {
		out = out.Splice(at)
		if err := k.rewritten(ctx, t, out); err != nil {
			return tgtext.Text{}, err
		}
	}
	if !t.shown {
		return out, nil
	}
	return k.defuse(ctx, out)
}

// links are the links of read, which is t or what became of it, but for those Defuse takes off.
func (t text) links(read tgtext.Text) []tgtext.Link {
	if !t.shown {
		return tgtext.CopiedLinks(read.Plain)
	}
	return slices.DeleteFunc(tgtext.Links(read), func(l tgtext.Link) bool {
		return l.Kind == tgtext.LinkURL || l.Kind == tgtext.LinkEmail || l.Kind == tgtext.LinkMention
	})
}

// rewritten checks a text the panel put addresses into: what stands beside one may make another
// address of it, and the policy is to give each as it is now.
func (k *checker) rewritten(ctx context.Context, t text, now tgtext.Text) error {
	for _, l := range t.links(now) {
		address, err := k.textLink(ctx, l)
		if err != nil {
			return err
		}
		if l.Kind == tgtext.LinkScheme && address != l.URL {
			return &links.Denied{}
		}
	}
	return nil
}

// defuse takes the link off the addresses without a scheme and the names the policy does not let in.
func (k *checker) defuse(ctx context.Context, t tgtext.Text) (tgtext.Text, error) {
	var failed error
	out := tgtext.Defuse(t, func(l tgtext.Link) bool {
		if failed != nil {
			return false
		}
		_, err := k.textLink(ctx, l)
		var denied *links.Denied
		if err != nil && !errors.As(err, &denied) {
			failed = err
		}
		return err == nil
	})
	return out, failed
}
