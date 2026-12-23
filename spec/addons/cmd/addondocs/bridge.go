package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	addonspec "mikan/spec/addons"
)

// bridgeOpen is the phase whose messages the reference tells of: the rest come with their points.
const bridgeOpen = 1

func bridgePage(c *addonspec.Contract) string {
	b := c.Bridge.Bridge
	p := newPage("Справочник: мост страниц",
		"Мост между страницей аддона v3 в админке и панелью: сообщения, поля, ответы, отказы, пределы и цвета темы.")
	p.para("Страница аддона живёт в кадре без сети и без доступа к админке. Всё, что ей нужно, она просит у панели сообщениями через порт `MessageChannel`. Как открывается кадр и как начать — в разделе [страницы админки](/mikan/addons-v3/runtime/#страницы-админки). Сообщений, которых здесь нет, панель не принимает.")
	bridgeEnvelope(p, b)
	p.heading("Сообщения страницы")
	p.para("«Жест» — сообщение проходит только сразу после нажатия в кадре. Поле без «да» в колонке «Нужно» можно не передавать.")
	for _, name := range bridgeNames(b, addonspec.BridgeToPanel) {
		bridgeMessage(p, name, b.Messages.Items[name])
	}
	p.heading("Сообщения панели")
	for _, name := range bridgeNames(b, addonspec.BridgeToFrame) {
		m := b.Messages.Items[name]
		p.b.WriteString("\n### " + code(name) + "\n")
		p.para(sentence(m.Note["ru"]))
		bridgeFields(p, fieldComes, m, m.Fields)
	}
	bridgeRefusals(p, b)
	bridgeLimits(p, b.Limits)
	bridgeTheme(p, b.Theme)
	return p.String()
}

// bridgeNames are the messages of a direction that are open, in the contract's order.
func bridgeNames(b addonspec.Bridge, direction string) []string {
	var names []string
	for _, name := range b.Messages.Keys {
		if m := b.Messages.Items[name]; m.Direction == direction && m.Phase <= bridgeOpen {
			names = append(names, name)
		}
	}
	return names
}

func bridgeEnvelope(p *page, b addonspec.Bridge) {
	p.heading("Как устроено сообщение")
	p.para(fmt.Sprintf("Сообщение — объект `{type, …}`. Если панель на него отвечает, в нём нужен `id`: целое число от 0 или строка до %d знаков. Ответ приходит один раз, с тем же `id`: `{\"type\": \"<type>.result\", \"id\", \"ok\": true, …}` или `{\"type\": \"<type>.result\", \"id\", \"ok\": false, \"error\"}`. Сообщение без нужного `id`, без `type` или не объект панель пропускает: ответить на него нельзя.", *b.Envelope.Items["id"].Max))
	p.para("Поля, которых в таблице нет, панель не читает: в 3.x поля добавляются. Неверное значение известного поля отклоняет всё сообщение.")
}

func bridgeMessage(p *page, name string, m addonspec.BridgeMessage) {
	p.b.WriteString("\n### " + code(name) + "\n")
	p.para("Жест: " + yesNo(m.Gesture) + ". Ответ: " + bridgeAnswer(m) + ".")
	bridgeFields(p, fieldNeeded, m, m.Fields)
	if len(m.OneOf) > 0 {
		p.para("Из полей " + codes(m.OneOf) + " нужно ровно одно.")
	}
	if len(m.Types.Keys) > 0 {
		rows := make([][]string, 0, len(m.Types.Keys))
		for _, t := range m.Types.Keys {
			rows = append(rows, []string{code(t), code("." + m.Types.Items[t])})
		}
		p.table([]string{"Тип", "Имя кончается на"}, rows)
	}
	if len(m.Screens.Keys) > 0 {
		screens := make([]string, 0, len(m.Screens.Keys))
		for _, s := range m.Screens.Keys {
			screens = append(screens, code(s)+" ("+text(m.Screens.Items[s]["ru"])+")")
		}
		p.para("Экраны: " + strings.Join(screens, ", ") + ".")
	}
	if len(m.Hosts) > 0 {
		p.para("Хосты, которые открыты каждому аддону: " + codes(m.Hosts) + ".")
	}
	for _, rule := range m.Rules {
		p.b.WriteString("\n- " + capital(sentence(rule)))
	}
	if len(m.Rules) > 0 {
		p.b.WriteString("\n")
	}
}

// bridgeAnswer says what an answer carries beside ok.
func bridgeAnswer(m addonspec.BridgeMessage) string {
	if m.Answer == nil {
		return "нет"
	}
	parts := make([]string, 0, len(m.Answer.Keys))
	for _, name := range m.Answer.Keys {
		parts = append(parts, code(name)+" — "+ct(m.Answer.Items[name].Note["ru"]))
	}
	return strings.Join(parts, "; ")
}

// What a required field is called: the page has to give it, or the panel always does.
const (
	fieldNeeded = "Нужно"
	fieldComes  = "Есть всегда"
)

func bridgeFields(p *page, required string, m addonspec.BridgeMessage, fields addonspec.Ordered[addonspec.BridgeField]) {
	rows := make([][]string, 0, len(fields.Keys))
	for _, name := range fields.Keys {
		f := fields.Items[name]
		always := ""
		if f.Required {
			always = "да"
		}
		rows = append(rows, []string{code(name), bridgeType(m, f), always, ct(f.Note["ru"])})
	}
	p.table([]string{"Поле", "Значение", required, "Что это"}, rows)
}

// bridgeType says what a field may hold.
func bridgeType(m addonspec.BridgeMessage, f addonspec.BridgeField) string {
	var what string
	switch f.Type {
	case addonspec.BridgeString:
		what = "строка" + bridgeRange(f, " знаков", "")
	case addonspec.BridgeInteger:
		what = "целое число" + bridgeRange(f, "", "")
	case addonspec.BridgeBoolean:
		what = "`true` или `false`"
	case addonspec.BridgeEnum:
		what = codes(m.ValuesOf(f))
	case addonspec.BridgeJSON:
		what = "любой JSON" + bridgeRange(f, " байт", " текстом")
	case addonspec.BridgeBytes:
		what = "`ArrayBuffer`" + bridgeRange(f, " байт", "")
	case addonspec.BridgeList:
		what = "список строк"
	default: // an object, and the theme with a section of its own
		what = "объект"
	}
	if f.Pattern != "" {
		what += ", " + code(f.Pattern)
	}
	if f.Default != nil {
		what += fmt.Sprintf("; по умолчанию `%v`", f.Default)
	}
	return what
}

// bridgeRange is the bounds of a field with their unit; "" without a max.
func bridgeRange(f addonspec.BridgeField, unit, more string) string {
	switch {
	case f.Max == nil:
		return ""
	case f.Min != nil && f.Type == addonspec.BridgeInteger:
		return " от " + grouped(*f.Min) + " до " + grouped(*f.Max)
	}
	return " до " + grouped(*f.Max) + unit + more
}

// grouped is a number with its thousands apart: 10 000 000.
func grouped(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "\u00a0" + s[i:]
	}
	return s
}

// capital is a sentence with a capital at its start, unless it starts with code or a brace.
func capital(s string) string {
	first, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(first)) + s[size:]
}

func bridgeRefusals(p *page, b addonspec.Bridge) {
	p.heading("Отказы")
	p.para("`error` в ответе с `ok: false`:")
	bridgeFields(p, fieldComes, addonspec.BridgeMessage{}, b.Error)
	p.para("Коды самого моста. На `rpc` приходят и коды из [справочника ошибок](/mikan/addons-v3/reference/errors/): `addon_unavailable`, `addon_timeout`, `admin_credential_refused`, `support_denied` и другие.")
	rows := make([][]string, 0, len(b.Errors.Keys))
	for _, name := range b.Errors.Keys {
		r := b.Errors.Items[name]
		rows = append(rows, []string{code(name), strconv.Itoa(r.Status), yesNo(r.Retry), ct(r.Note["ru"])})
	}
	p.table([]string{"Код", "status", "retry", "Когда"}, rows)
}

func bridgeLimits(p *page, l addonspec.BridgeLimits) {
	p.heading("Пределы")
	p.table([]string{"Что", "Предел", "Сверх него"}, [][]string{
		{"вызовы `rpc` в работе", strconv.Itoa(l.RPCInFlight), "отказ `rate_limited`"},
		{"открытые диалоги страницы", strconv.Itoa(l.Dialogs), "отказ `busy`"},
		{"тосты", fmt.Sprintf("%d за %s", l.Toasts, seconds(l.ToastsWindowMS)), "тост не показывается"},
		{"все сообщения вместе", fmt.Sprintf("%d в секунду", l.MessagesPerSecond), "панель закрывает страницу"},
	})
}

func bridgeTheme(p *page, t addonspec.BridgeTheme) {
	p.heading("Тема")
	p.para("`theme` — `{\"scheme\": " + quoted(t.Schemes) + ", \"tokens\": {…}}`. В `tokens` — цвета нынешней темы админки, каждый — готовое значение цвета CSS. Список закрытый; новые цвета могут появиться, поэтому незнакомые пропускайте.")
	rows := make([][]string, 0, len(t.Tokens.Keys))
	for _, name := range t.Tokens.Keys {
		rows = append(rows, []string{code(name), text(t.Tokens.Items[name]["ru"])})
	}
	p.table([]string{"Цвет", "Для чего"}, rows)
}

// quoted are values as JSON strings, either of them.
func quoted(values []string) string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = strconv.Quote(v)
	}
	return strings.Join(out, " | ")
}
