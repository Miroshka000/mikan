package main

import (
	"fmt"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

var acceptNames = map[string]string{
	"file_id":     "`file_id`",
	"url":         "адрес `https://`",
	"upload":      "файл в `multipart/form-data`",
	"placeholder": "плейсхолдер",
}

var ledgerNames = map[string]string{"own": "свои", "incoming": "входящие"}

// markupKinds are the keyboards of the markup rule, each with its own fields and denials.
var markupKinds = []string{"inline_keyboard", "keyboard", "remove_keyboard", "force_reply"}

// describeRule is the reference text of one parameter rule of bot_methods.yaml: its own
// words first, then the limits and lists the rule's tree carries.
func describeRule(r *yaml.Node) string {
	parts := []string{ct(scalar(r, "ru"))}
	parts = append(parts, ruleBounds(r)...)
	if items := scalar(r, "items"); items != "" {
		parts = append(parts, "элементы — по правилу "+code(items))
	}
	if vs := seq(child(r, "enum")); len(vs) > 0 {
		parts = append(parts, "значения: "+codes(vs))
	}
	if vs := seq(child(r, "enum_type")); len(vs) > 0 {
		parts = append(parts, "type: "+codes(vs))
	}
	if t := child(r, "types"); t != nil {
		parts = append(parts, "виды: "+codes(append(seq(t), mapKeys(t)...)))
	}
	parts = append(parts, ruleAccepts(r)...)
	parts = append(parts, rulePlaceholders(r)...)
	parts = append(parts, ruleLedger(r)...)
	parts = append(parts, ruleFields("", r)...)
	for _, kind := range markupKinds {
		parts = append(parts, ruleFields(code(kind)+": ", child(r, kind))...)
	}
	return joinParts(parts)
}

func ruleBounds(r *yaml.Node) []string {
	lo, hi := scalar(r, "min"), scalar(r, "max")
	var out []string
	switch {
	case lo != "" && hi != "" && scalar(r, "type") == "array":
		out = append(out, fmt.Sprintf("от %s до %s элементов", lo, hi))
	case lo != "" && hi != "":
		out = append(out, fmt.Sprintf("от %s до %s", lo, hi))
	case hi != "":
		out = append(out, "до "+hi+" знаков после подстановки")
	}
	if b := scalar(r, "max_bytes"); b != "" {
		out = append(out, "до "+bytesText(b))
	}
	if b := scalar(r, "photo_max_bytes"); b != "" {
		out = append(out, "фото до "+bytesText(b))
	}
	return out
}

func ruleAccepts(r *yaml.Node) []string {
	vs := seq(child(r, "accepts"))
	if len(vs) == 0 {
		return nil
	}
	names := make([]string, len(vs))
	for i, v := range vs {
		names[i] = acceptNames[v]
	}
	return []string{"принимает " + strings.Join(names, ", ")}
}

func rulePlaceholders(r *yaml.Node) []string {
	var out []string
	if vs := seq(child(r, "placeholders")); len(vs) > 0 {
		out = append(out, "плейсхолдеры отдельным словом: "+placeholderList(vs))
	}
	if vs := seq(child(r, "placeholders_whole")); len(vs) > 0 {
		out = append(out, "плейсхолдер целиком: "+placeholderList(vs))
	}
	return out
}

func placeholderList(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = "`{{mikan:" + n + "}}`"
	}
	return strings.Join(out, ", ")
}

// ruleLedger says which messages of the panel's ledger the rule accepts, per kind of chat.
func ruleLedger(r *yaml.Node) []string {
	l := child(r, "ledger")
	var out []string
	for _, chat := range mapKeys(l) {
		kinds := seq(child(l, chat))
		words := make([]string, len(kinds))
		for i, k := range kinds {
			words[i] = ledgerNames[k]
		}
		out = append(out, chatKindNames[chat]+": "+strings.Join(words, " и ")+" сообщения")
	}
	return out
}

// ruleFields lists the allowed fields and the denied ones with their reasons.
func ruleFields(prefix string, n *yaml.Node) []string {
	if n == nil {
		return nil
	}
	var out []string
	fields := append(mapKeys(child(n, "fields")), seq(child(n, "fields"))...)
	fields = append(fields, seq(child(n, "options"))...)
	if len(fields) > 0 {
		out = append(out, prefix+"поля "+codes(fields))
	}
	denied := child(n, "denied")
	var reasons []string
	for _, k := range mapKeys(denied) {
		reasons = append(reasons, code(k)+" — "+ct(scalar(denied, k)))
	}
	if len(reasons) > 0 {
		out = append(out, prefix+"403 `bot_method_denied`: "+strings.Join(reasons, ", "))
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

func bytesText(s string) string {
	n, err := strconv.Atoi(s)
	if err != nil || n%(1<<20) != 0 {
		return s + " байт"
	}
	return fmt.Sprintf("%d МБ", n>>20)
}
