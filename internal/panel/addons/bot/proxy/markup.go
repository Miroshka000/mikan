package proxy

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"mikan/internal/panel/addons/bot/rules"
)

// fieldType chooses the form of an object of rules.KindVariant.
const fieldType = "type"

// replyKeyboard is the form of a keyboard whose button may be a bare string, its text.
const replyKeyboard = "keyboard"

// markup reads a keyboard: an object of one form, told by the field that has its name. An empty object
// is no keyboard.
func (r *reader) markup(path string, rule rules.Param, v any) (any, error) {
	in, ok := v.(map[string]any)
	if !ok {
		return nil, wrongType(path, "an object")
	}
	form := ""
	for _, name := range slices.Sorted(maps.Keys(rule.Types)) {
		if in[name] == nil {
			continue
		}
		if form != "" {
			return nil, r.deny(path, "it is one keyboard: "+form+" or "+name)
		}
		form = name
	}
	if form != "" && r.closed(rule, form) {
		return nil, r.deny(join(path, form), whyGranted)
	}
	if rows := rule.Types[form].Fields[form]; rows.Kind == rules.KindRows && buttons(in[form]) > rows.Max {
		// Before each is read, which takes many times the room of its text.
		return nil, r.deny(join(path, form), fmt.Sprintf("it takes up to %d buttons", rows.Max))
	}
	if form == replyKeyboard {
		spellButtons(in)
	}
	return r.object(path, rule.Types[form], in)
}

// buttons is how many buttons the rows of a keyboard have; a row counts for one at least.
func buttons(keyboard any) int {
	rows, _ := keyboard.([]any)
	n := 0
	for _, row := range rows {
		buttons, _ := row.([]any)
		n += max(1, len(buttons))
	}
	return n
}

// spellButtons writes the buttons of a keyboard that are strings as objects.
func spellButtons(keyboard map[string]any) {
	rows, _ := keyboard[replyKeyboard].([]any)
	for _, row := range rows {
		buttons, _ := row.([]any)
		for i, button := range buttons {
			if text, ok := button.(string); ok {
				buttons[i] = map[string]any{"text": text}
			}
		}
	}
}

// variant reads an object whose field type tells what others it has.
func (r *reader) variant(path string, rule rules.Param, v any) (any, error) {
	in, ok := v.(map[string]any)
	if !ok {
		return nil, wrongType(path, "an object")
	}
	name, _ := in[fieldType].(string)
	form, ok := rule.Types[name]
	if !ok {
		return nil, r.deny(join(path, fieldType), "it is one of "+strings.Join(slices.Sorted(maps.Keys(rule.Types)), ", "))
	}
	delete(in, fieldType)
	out, err := r.object(path, form, in)
	if err != nil {
		return nil, err
	}
	out[fieldType] = name
	return out, nil
}

// rows reads the buttons of a keyboard, row by row.
func (r *reader) rows(path string, rule rules.Param, v any) (any, error) {
	rows, ok := v.([]any)
	if !ok {
		return nil, wrongType(path, "an array")
	}
	out := make([]any, len(rows))
	for i, row := range rows {
		buttons, err := r.items(index(path, i), *rule.Items, row)
		if err != nil {
			return nil, err
		}
		out[i] = buttons
	}
	return out, nil
}
