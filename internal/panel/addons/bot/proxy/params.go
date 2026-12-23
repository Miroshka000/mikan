package proxy

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/links"
	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/bot/values"
)

// reader reads the parameters of a call by their rules and makes each anew.
type reader struct {
	call  *Call
	files map[string]*upload // the files of the request, by its parts
	item  int                // of the array that is being read: the message of an album
}

const (
	whyUnknown = "an add-on may not set it"
	whyClosed  = "it is closed to add-ons"
	whyGranted = "it is not for a granted chat"
)

// deny refuses a call for what is at path.
func (r *reader) deny(path, why string) error {
	return Refuse(addonauth.CodeBotMethodDenied, r.call.Method+": "+path+": "+why)
}

// misplace keeps the first fault of a placeholder for Check.
func (r *reader) misplace(path string, err error) {
	if r.call.misplaced == nil {
		r.call.misplaced = refusal(path, err)
	}
}

// closed: a field or a form of the rule's is not for the chat of this call.
func (r *reader) closed(rule rules.Param, name string) bool {
	return r.call.Kind == rules.Granted && rule.Granted != nil && !slices.Contains(rule.Granted, name)
}

// names are the fields of an object that were given, in order. A null is none. One the rule does not
// have is refused.
func (r *reader) names(path string, rule rules.Param, in map[string]any) ([]string, error) {
	names := slices.DeleteFunc(slices.Sorted(maps.Keys(in)), func(name string) bool { return in[name] == nil })
	for _, name := range names {
		if _, ok := rule.Fields[name]; ok {
			if r.closed(rule, name) {
				return nil, r.deny(join(path, name), whyGranted)
			}
			continue
		}
		if _, ok := rule.Denied[name]; ok {
			return nil, r.deny(join(path, name), whyClosed)
		}
		return nil, r.deny(join(path, shown(name)), whyUnknown)
	}
	return names, nil
}

// object reads the fields of an object.
func (r *reader) object(path string, rule rules.Param, in map[string]any) (map[string]any, error) {
	names, err := r.names(path, rule, in)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(names))
	text := fieldOf(rule.Fields, rules.KindText)
	if text != "" {
		if err := r.text(path, text, rule, in, out); err != nil {
			return nil, err
		}
	}
	for _, name := range names {
		field := rule.Fields[name]
		if text != "" && (name == text || name == fieldParseMode || field.Kind == rules.KindEntities) {
			continue // read with the text; without one they are of nothing
		}
		if err := r.value(join(path, name), field, in[name], func(v any) { out[name] = v }); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// value reads v by the rule and gives it to set; what is an address or a placeholder is given once
// more by Check.
func (r *reader) value(path string, rule rules.Param, v any, set func(any)) error {
	out, err := r.read(path, rule, v, set)
	if err != nil {
		return err
	}
	set(out)
	return nil
}

func (r *reader) read(path string, rule rules.Param, v any, set func(any)) (any, error) {
	switch rule.Kind {
	case rules.KindFlag:
		return flag(path, v)
	case rules.KindInteger:
		return integer(path, rule, v)
	case rules.KindPlain, rules.KindString, rules.KindCallbackQuery:
		return r.word(path, rule, v)
	case rules.KindSaid:
		return r.said(path, rule, v)
	case rules.KindChat:
		return r.call.Chat, nil // read before the others
	case rules.KindThread:
		return r.thread(path, rule, v)
	case rules.KindMessage:
		return r.message(path, rule, v)
	case rules.KindObject:
		in, ok := v.(map[string]any)
		if !ok {
			return nil, wrongType(path, "an object")
		}
		return r.object(path, rule, in)
	case rules.KindVariant:
		return r.variant(path, rule, v)
	case rules.KindMarkup:
		return r.markup(path, rule, v)
	case rules.KindRows:
		return r.rows(path, rule, v)
	case rules.KindArray:
		return r.array(path, rule, v)
	case rules.KindFileID:
		return r.file(path, v)
	case rules.KindMedia:
		return r.media(path, rule, v, set)
	case rules.KindLink, rules.KindBotLink, rules.KindPlaceholder:
		s, ok := v.(string)
		if !ok {
			return nil, wrongType(path, "a string")
		}
		return r.address(path, rule, s, useOf(path, rule), set)
	}
	// The contract has a kind this code does not know: nothing goes out unread.
	return nil, fmt.Errorf("proxy: %s has no check of the kind %q", path, rule.Kind)
}

// useOf is what the message has the address at path for.
func useOf(path string, rule rules.Param) links.Use {
	switch {
	case rule.Kind == rules.KindBotLink:
		return links.UseCallback
	case path == fieldPreview+".url":
		return links.UsePreview
	}
	return links.UseLink
}

// address reads a value that is one address or one placeholder and leaves it to Check.
func (r *reader) address(path string, rule rules.Param, s string, use links.Use, set func(any)) (any, error) {
	placeholder, ok, err := values.Whole(s, rule.Whole)
	switch {
	case err != nil:
		r.misplace(path, err)
		return s, nil
	case !ok && rule.Kind == rules.KindPlaceholder:
		return nil, r.deny(path, "it takes no address, only a placeholder: "+strings.Join(rule.Whole, ", "))
	}
	r.call.fields = append(r.call.fields, field{
		path: path, raw: s, use: use, placeholder: placeholder, message: r.item, set: func(v string) { set(v) },
	})
	return s, nil
}

// word reads a number or a string that is shown or passed on as it is.
func (r *reader) word(path string, rule rules.Param, v any) (any, error) {
	s, ok := scalar(v)
	if !ok {
		return nil, wrongType(path, "a string")
	}
	// A placeholder is not for such a field, and it is no text either.
	if _, _, err := values.Whole(s, nil); err != nil {
		r.misplace(path, err)
	}
	switch {
	case rule.DenyPrefix != "" && strings.HasPrefix(s, rule.DenyPrefix):
		return nil, r.deny(path, "only the panel begins it with "+rule.DenyPrefix)
	case rule.MaxBytes > 0 && len(s) > rule.MaxBytes:
		return nil, r.deny(path, fmt.Sprintf("it is longer than %d bytes", rule.MaxBytes))
	case rule.Kind == rules.KindPlain && isNumber(v):
		return v, nil
	case rule.Max > 0 && utf8.RuneCountInString(s) > rule.Max:
		return nil, r.deny(path, fmt.Sprintf("it is longer than %d characters", rule.Max))
	case rule.Enum != nil && !slices.Contains(rule.Enum, s):
		return nil, r.deny(path, "it is one of "+strings.Join(rule.Enum, ", "))
	case rule.Pattern != nil && !rule.Pattern.MatchString(s):
		return nil, r.deny(path, "it does not match "+rule.Pattern.String())
	}
	if rule.Kind == rules.KindCallbackQuery {
		r.call.CallbackQuery = s
	}
	return s, nil
}

// said reads a text the subscriber sends as his own, and leaves its addresses to Check.
func (r *reader) said(path string, rule rules.Param, v any) (any, error) {
	word, err := r.word(path, rule, v)
	if s, ok := word.(string); ok {
		r.call.said = append(r.call.said, said{path: path, text: s})
	}
	return word, err
}

func (r *reader) thread(path string, rule rules.Param, v any) (any, error) {
	n, err := integer(path, rule, v)
	r.call.Thread = n
	return n, err
}

// message reads the number of a message; whose it may be depends on the kind of the chat.
func (r *reader) message(path string, rule rules.Param, v any) (any, error) {
	id, err := integer(path, rule, v)
	if err != nil {
		return nil, err
	}
	sources := rule.Ledger[r.call.Kind]
	if len(sources) == 0 {
		return nil, r.deny(path, whyGranted)
	}
	r.call.Messages = append(r.call.Messages, Message{ID: id, Sources: sources})
	return id, nil
}

// array reads an array of so many items as the rule takes.
func (r *reader) array(path string, rule rules.Param, v any) (any, error) {
	if items, ok := v.([]any); ok && (len(items) < rule.Min || rule.Max > 0 && len(items) > rule.Max) {
		return nil, r.deny(path, fmt.Sprintf("it takes from %d to %d items", rule.Min, rule.Max))
	}
	return r.items(path, *rule.Items, v)
}

func (r *reader) items(path string, rule rules.Param, v any) ([]any, error) {
	items, ok := v.([]any)
	if !ok {
		return nil, wrongType(path, "an array")
	}
	out := make([]any, len(items))
	outer := r.item
	defer func() { r.item = outer }()
	for i, item := range items {
		r.item = i
		if err := r.value(index(path, i), rule, item, func(v any) { out[i] = v }); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// flag reads a boolean by the words Telegram takes for one.
func flag(path string, v any) (any, error) {
	if b, ok := v.(bool); ok {
		return b, nil
	}
	s, _ := scalar(v)
	switch strings.ToLower(s) {
	case "true", "yes", "1":
		return true, nil
	case "false", "no", "0":
		return false, nil
	}
	return nil, wrongType(path, "true or false")
}

// integer reads a whole number and, as Telegram does, takes one out of the range to its end.
func integer(path string, rule rules.Param, v any) (int64, error) {
	s, _ := scalar(v)
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, wrongType(path, "a whole number")
	}
	if rule.Max > 0 {
		n = min(max(n, int64(rule.Min)), int64(rule.Max))
	}
	return n, nil
}

func isNumber(v any) bool {
	_, ok := v.(json.Number)
	return ok
}

// scalar is a string, or a number as it was written.
func scalar(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	}
	return "", false
}

// structured are the kinds whose value is an object or an array.
var structured = map[rules.Kind]bool{
	rules.KindEntities: true, rules.KindObject: true, rules.KindVariant: true, rules.KindMarkup: true,
	rules.KindArray: true, rules.KindRows: true,
}

// unfold reads the parameters that are JSON in a string, as a form has all of them and some libraries
// have them in JSON too. An empty string is no value, as Telegram has it.
func unfold(fields map[string]rules.Param, params map[string]any) error {
	for name, v := range params {
		s, ok := v.(string)
		switch {
		case !ok:
		case s == "":
			delete(params, name)
		case structured[fields[name].Kind]:
			value, err := decode(name, []byte(s))
			if err != nil {
				return err
			}
			params[name] = value
		}
	}
	return nil
}

// fieldOf is the first field of the kind, "" when there is none. An object has no two of those asked
// for here.
func fieldOf(fields map[string]rules.Param, kind rules.Kind) string {
	for name, rule := range fields {
		if rule.Kind == kind {
			return name
		}
	}
	return ""
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func index(path string, i int) string { return path + "[" + strconv.Itoa(i) + "]" }
