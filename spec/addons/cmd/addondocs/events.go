package main

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"

	addonspec "mikan/spec/addons"
)

func eventsPage(c *addonspec.Contract) string {
	ev := c.Events
	p := newPage("Справочник: события",
		"Типы событий аддонов v3 по группам: область чтения, поля данных с типами и классами, фаза. Конверт события и уведомления держателю бота.")
	p.para("Событие приходит аддону, если у него есть область чтения группы и объект события входит в охват права. Поля класса `pii` приходят, только если право просит `fields: [\"pii\"]`. Деньги — всегда объект `money`, не строка и не дробное число. Новые значения перечислений появляются в минорных версиях 3.x: незнакомое значение SDK пропускает.")
	eventTypes(p, ev)
	eventEnvelope(p, ev)
	eventGroups(p, ev)
	for _, name := range ev.Fieldsets.Keys {
		p.heading("Набор полей " + code(name))
		p.para("Его включают события с пометкой «+ " + code(name) + "»: так подписка выглядит сразу после события.")
		p.table([]string{"Поле", "Тип и класс"}, dataRows(ev.Fieldsets.Items[name]))
	}
	for _, g := range ev.Groups.Keys {
		eventsOfGroup(p, ev, g)
	}
	notices(p, ev.Notices)
	return p.String()
}

func eventTypes(p *page, ev addonspec.EventsFile) {
	p.heading("Типы полей")
	rows := make([][]string, 0, len(ev.Types.Keys))
	for _, name := range ev.Types.Keys {
		t := ev.Types.Items[name]
		var notes []string
		if t.Format != "" {
			notes = append(notes, "формат "+text(t.Format))
		}
		if t.Unit != "" {
			notes = append(notes, "в единицах: "+text(t.Unit))
		}
		if t.Pattern != "" {
			notes = append(notes, "шаблон "+code(t.Pattern))
		}
		if len(t.Shape) > 0 {
			notes = append(notes, "поля "+codes([]string{"minor", "currency", "exp"}))
		}
		if t.Open {
			notes = append(notes, "список значений пополняется")
		}
		rows = append(rows, []string{code(name), code(t.JSON), orDash(strings.Join(notes, "; "))})
	}
	p.table([]string{"Тип", "В JSON", "Примечание"}, rows)
}

func eventEnvelope(p *page, ev addonspec.EventsFile) {
	p.heading("Конверт")
	p.para("Каждое событие приходит в одном конверте. `id` растёт в порядке фиксации событий в базе панели.")
	p.table([]string{"Поле", "Тип и класс"}, nodeFieldRows(child(&ev.Envelope, "fields"), ""))
}

// nodeFieldRows lists {type, class} leaves of a mapping; nested mappings become a.b.
func nodeFieldRows(n *yaml.Node, prefix string) [][]string {
	var rows [][]string
	if n == nil {
		return rows
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, v := prefix+n.Content[i].Value, n.Content[i+1]
		if child(v, "type") == nil {
			rows = append(rows, nodeFieldRows(v, key+".")...)
			continue
		}
		rows = append(rows, []string{code(key), typeClass(scalar(v, "type"), scalar(v, "class"), scalar(v, "optional") == "true", nil)})
	}
	return rows
}

func typeClass(typ, class string, optional bool, values []any) string {
	out := code(typ)
	if class != "" {
		out += ", " + code(class)
	}
	if optional {
		out += ", может не быть"
	}
	if len(values) > 0 {
		vs := make([]string, len(values))
		for i, v := range values {
			vs[i] = fmt.Sprint(v)
		}
		out += "; значения: " + codes(vs)
	}
	return out
}

func eventGroups(p *page, ev addonspec.EventsFile) {
	p.heading("Группы")
	rows := make([][]string, 0, len(ev.Groups.Keys))
	for _, name := range ev.Groups.Keys {
		g := ev.Groups.Items[name]
		if g.Scope == nil {
			rows = append(rows, []string{code(name), ct(g.Title["ru"]), "без своей области: приходят всем, кто читает любую группу", "—", "—", "—", "—", fmt.Sprint(g.Phase)})
			continue
		}
		danger := code(g.Danger.Base)
		if g.Danger.Base == "by_field_class" {
			danger = "по классам полей"
		}
		rows = append(rows, []string{code(name), ct(g.Title["ru"]), code(*g.Scope), scopeObjects(g.Objects),
			scopeFields(g.Fields), danger, tiersText(g.Tiers, false), fmt.Sprint(g.Phase)})
	}
	p.table([]string{"Группа", "Что", "Область", "Охват", "Поля", "Опасность", "Кому", "Фаза"}, rows)
}

func eventsOfGroup(p *page, ev addonspec.EventsFile, group string) {
	g := ev.Groups.Items[group]
	p.heading("События: " + ct(g.Title["ru"]))
	var rows [][]string
	for _, name := range ev.Events.Keys {
		e := ev.Events.Items[name]
		if e.Group != group {
			continue
		}
		what := ct(e.Title["ru"])
		if e.NewInV3 {
			what += " (новое в v3)"
		}
		var notes []string
		if s := e.Note["ru"]; s != "" {
			notes = append(notes, ct(s))
		}
		for _, r := range e.Rules["ru"] {
			notes = append(notes, ct(r))
		}
		rows = append(rows, []string{code(name), what, orDash(codes(e.Subject)), dataCell(e.Data),
			fmt.Sprint(e.Phase), orDash(strings.Join(notes, "<br>"))})
	}
	if len(rows) == 0 {
		p.para("Типы событий этой группы задаёт аддон-издатель.")
		return
	}
	p.table([]string{"Тип", "Что", "Субъект", "Данные", "Фаза", "Примечание"}, rows)
}

func dataRows(d addonspec.EventData) [][]string {
	rows := make([][]string, 0, len(d.Fields.Keys))
	for _, k := range d.Fields.Keys {
		f := d.Fields.Items[k]
		rows = append(rows, []string{code(k), typeClass(f.Type, f.Class, f.Optional, f.Values)})
	}
	return rows
}

func dataCell(d addonspec.EventData) string {
	var parts []string
	for _, r := range dataRows(d) {
		parts = append(parts, r[0]+": "+r[1])
	}
	if d.Include != "" {
		parts = append(parts, "+ "+code(d.Include))
	}
	if d.Schema != "" {
		parts = append(parts, "схема "+code(d.Schema))
	}
	return orDash(strings.Join(parts, "<br>"))
}

func notices(p *page, n yaml.Node) {
	p.heading("Уведомления держателю бота")
	p.para(fmt.Sprintf("Область %s. Держатель бота получает тексты уведомлений для подписчиков, которые писали боту, без доступа к самой подписке. Панель присылает тип и переменные текста, держатель решает, как их показать. Подробнее — на странице [бот](/mikan/addons-v3/bot/).", code(scalar(&n, "scope"))))
	p.para("Поля тела уведомления:")
	p.table([]string{"Поле", "Тип и класс", "Примечание"}, noticeBodyRows(child(&n, "body")))
	p.para("Поля `vars` — только для текста: их формат и язык задают настройки бота. Фильтры и расчёты автоцепочек стройте по `tariff_id`, `expires_at` и `state`. С `interaction` и `account` держатель вызывает операции `/api/v1/accounts/{account}/*` в течение 10 минут: например, делает оплаченную подписку текущей и присылает свежее меню.")
	types := child(&n, "types")
	var rows [][]string
	for i := 0; types != nil && i+1 < len(types.Content); i += 2 {
		t := types.Content[i+1]
		itx := "нет"
		if scalar(t, "interaction") == "true" {
			itx = "да, с " + code("account")
		}
		rows = append(rows, []string{code(types.Content[i].Value), orDash(codes(seq(child(t, "vars")))), orDash(codes(append(seq(child(t, "flags")), seq(child(t, "offers"))...))), itx})
	}
	p.para("Типы уведомлений и наборы переменных их текстов:")
	p.table([]string{"Тип", "Наборы переменных", "Флаги тела", "Взаимодействие"}, rows)
	sets := child(&n, "var_sets")
	rows = nil
	for i := 0; sets != nil && i+1 < len(sets.Content); i += 2 {
		vars := sets.Content[i+1]
		for j := 0; j+1 < len(vars.Content); j += 2 {
			rows = append(rows, []string{code(sets.Content[i].Value), code(vars.Content[j].Value), ct(scalar(vars.Content[j+1], "ru"))})
		}
	}
	p.para("Переменные наборов:")
	p.table([]string{"Набор", "Переменная", "Что это"}, rows)
	if ex := child(&n, "example"); ex != nil {
		p.para("Пример тела:")
		p.json(ex)
	}
}

// noticeBodyRows lists the notice body's fields with their ru notes.
func noticeBodyRows(n *yaml.Node) [][]string {
	var rows [][]string
	for i := 0; n != nil && i+1 < len(n.Content); i += 2 {
		v := n.Content[i+1]
		var values []any
		for _, s := range seq(child(v, "values")) {
			values = append(values, s)
		}
		rows = append(rows, []string{code(n.Content[i].Value),
			typeClass(scalar(v, "type"), scalar(v, "class"), scalar(v, "optional") == "true", values),
			orDash(ct(scalar(v, "ru")))})
	}
	return rows
}
