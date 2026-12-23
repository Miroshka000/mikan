package main

import (
	"fmt"
	"strings"

	addonspec "mikan/spec/addons"
)

var acceptNames = map[string]string{
	"file_id":     "`file_id`",
	"url":         "адрес `https://`",
	"upload":      "файл в `multipart/form-data`",
	"placeholder": "плейсхолдер",
}

var ledgerNames = map[string]string{"own": "свои", "incoming": "входящие"}

// botRuleDocs tells the rules of the parameters of bot_methods.yaml.
type botRuleDocs struct {
	placeholders addonspec.Ordered[addonspec.BotPlaceholder]
}

// describe is the reference text of one rule: its own words first, then the limits and lists it
// carries.
func (d botRuleDocs) describe(r addonspec.BotRule) string {
	parts := []string{ct(r.Ru)}
	parts = append(parts, ruleBounds(r)...)
	if r.Items != "" {
		parts = append(parts, "элементы — по правилу "+code(r.Items))
	}
	if len(r.Enum) > 0 {
		parts = append(parts, "значения: "+codes(r.Enum))
	}
	if r.Pattern != "" {
		parts = append(parts, "шаблон "+code(r.Pattern))
	}
	parts = append(parts, ruleAccepts(r)...)
	if len(r.Placeholders) > 0 {
		parts = append(parts, "плейсхолдеры отдельным словом: "+d.forms(r.Placeholders))
	}
	if len(r.PlaceholdersWhole) > 0 {
		parts = append(parts, "плейсхолдер целиком: "+d.forms(r.PlaceholdersWhole))
	}
	parts = append(parts, ruleLedger(r)...)
	if len(r.Fields.Keys) > 0 {
		parts = append(parts, "поля "+d.fields(r.Fields))
	}
	for _, name := range r.Types.Keys {
		if fields := r.Types.Items[name].Fields; len(fields.Keys) > 0 {
			parts = append(parts, code(name)+": поля "+d.fields(fields))
		} else {
			parts = append(parts, code(name)+": без других полей")
		}
	}
	if len(r.Granted) > 0 {
		parts = append(parts, "в выданном чате остаётся "+codes(r.Granted))
	}
	if len(r.Denied.Keys) > 0 {
		reasons := make([]string, len(r.Denied.Keys))
		for i, k := range r.Denied.Keys {
			reasons[i] = code(k) + " — " + ct(r.Denied.Items[k])
		}
		parts = append(parts, "403 `bot_method_denied`: "+strings.Join(reasons, ", "))
	}
	return joinParts(parts)
}

// fields lists the fields of an object, each with the rule it is checked by: the name of one, or
// what the rule written in place says.
func (d botRuleDocs) fields(fields addonspec.Ordered[addonspec.BotRule]) string {
	out := make([]string, len(fields.Keys))
	for i, name := range fields.Keys {
		r := fields.Items[name]
		switch {
		case r.Name == name || r.Name == "flag" || r.Name == "plain" || r.Name == "integer":
			out[i] = code(name)
		case r.Name != "":
			out[i] = code(name) + " (" + code(r.Name) + ")"
		default:
			out[i] = code(name)
			if text := d.describe(r); text != "" {
				out[i] += " (" + text + ")"
			}
		}
	}
	return strings.Join(out, ", ")
}

// forms are the placeholders of names as an author writes them.
func (d botRuleDocs) forms(names []string) string {
	out := make([]string, len(names))
	for i, name := range names {
		p, _ := d.placeholders.Get(name)
		out[i] = code(p.Form(name))
	}
	return strings.Join(out, ", ")
}

func ruleBounds(r addonspec.BotRule) []string {
	var out []string
	switch {
	case r.Kind == addonspec.BotKindRows:
		out = append(out, fmt.Sprintf("до %d кнопок во всех рядах", r.Max))
	case r.Type == "array" && r.Max != 0 && r.Min != 0:
		out = append(out, fmt.Sprintf("от %d до %d элементов", r.Min, r.Max))
	case r.Type == "array" && r.Max != 0:
		out = append(out, fmt.Sprintf("до %d элементов", r.Max))
	case r.Min != 0 && r.Max != 0:
		out = append(out, fmt.Sprintf("от %d до %d", r.Min, r.Max))
	case r.Kind == addonspec.BotKindText:
		out = append(out, fmt.Sprintf("до %d знаков после подстановки", r.Max))
	case r.Max != 0:
		out = append(out, fmt.Sprintf("до %d знаков", r.Max))
	}
	if r.MaxBytes != 0 {
		out = append(out, fmt.Sprintf("до %d байт", r.MaxBytes))
	}
	return out
}

func ruleAccepts(r addonspec.BotRule) []string {
	if len(r.Accepts) == 0 {
		return nil
	}
	names := make([]string, len(r.Accepts))
	for i, v := range r.Accepts {
		names[i] = acceptNames[v]
	}
	return []string{"принимает " + strings.Join(names, ", ")}
}

// ruleLedger says which messages of the panel's ledger the rule accepts, per kind of chat.
func ruleLedger(r addonspec.BotRule) []string {
	var out []string
	for _, chat := range r.Ledger.Keys {
		kinds := r.Ledger.Items[chat]
		words := make([]string, len(kinds))
		for i, k := range kinds {
			words[i] = ledgerNames[k]
		}
		out = append(out, chatKindNames[chat]+": "+strings.Join(words, " и ")+" сообщения")
	}
	return out
}

func joinParts(parts []string) string {
	kept := parts[:0]
	for _, p := range parts {
		if p = strings.TrimRight(p, "."); p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "; ")
}

// megabytes is a size of whole mebibytes.
func megabytes(n int64) string { return fmt.Sprintf("%d МБ", n>>20) }
