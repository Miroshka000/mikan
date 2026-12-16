package main

import (
	"fmt"
	"strings"

	addonspec "mikan/spec/addons"
)

// selectorTexts explain the object selectors of a permission.
var selectorTexts = [][2]string{
	{"subject", "подписчик текущего взаимодействия: его аккаунт и подписки, пока взаимодействие живо"},
	{"contacts", "аккаунты, которые сами обращались к аддону за окно, которое задаёт админ (по умолчанию 30 дней, не больше 365)"},
	{"own", "объекты, которые создал этот аддон"},
	{"segment", "подписки по условию: тарифы, группы, папки, теги, состояния, свои пометки аддона; условие задаёт админ при согласии"},
	{"all", "все объекты ресурса"},
	{"event", "объект события, которое аддон получил по своей области: одно действие на событие"},
	{"granted", "чаты и каналы, которые админ выдал аддону на его странице"},
	{"bot_contacts", "аккаунты, которые писали боту"},
	{"refs", "аддоны-издатели событий, которые админ выбрал при согласии"},
}

var classTexts = [][2]string{
	{"public", "обычные поля: состояние, тариф, срок, трафик"},
	{"pii", "персональные данные: имена, Telegram ID, метки устройств, IP; аддон просит их отдельно"},
	{"credential", "данные для подключения вместо подписчика, например ссылки подписок; только официальные и проверенные"},
	{"admin", "поля для админа, например его заметки; аддонам не выдаются"},
	{"secret", "не выдаются никогда"},
}

func scopesPage(c *addonspec.Contract) string {
	p := newPage("Справочник: области прав",
		"Все области прав аддонов v3: что даёт область, опасность, охват, классы полей, кому выдаётся, бюджеты и фаза.")
	p.para("Область — право на группу операций API, событий или точек расширения. Аддон перечисляет области в [манифесте](/mikan/addons-v3/manifest/), админ одобряет их в окне согласия. Без области операция отвечает 403 `scope_denied`.")
	p.para("Право в манифесте состоит из области, охвата `objects`, классов полей `fields` и бюджетов `limits`. Пример: `{\"scope\": \"users:read\", \"objects\": \"contacts\", \"fields\": [\"pii\"]}`.")
	p.heading("Охват")
	rows := make([][]string, 0, len(selectorTexts))
	for _, s := range selectorTexts {
		rows = append(rows, []string{code(s[0]), text(s[1])})
	}
	p.table([]string{"Селектор", "Что открывает"}, rows)
	p.heading("Классы полей")
	rows = rows[:0]
	for _, s := range classTexts {
		rows = append(rows, []string{code(s[0]), text(s[1])})
	}
	p.table([]string{"Класс", "Что это"}, rows)
	p.heading("Опасность")
	p.para("Уровень области: `low` — без персональных данных и денег; `sens` — персональные данные в узком охвате или изменения без денег; `crit` — деньги, учётные данные, массовые персональные данные и сообщения. Опасность растёт с охватом и классами полей: это видно в колонке «Опасность». Права с `crit` админ одобряет паролем и кодом 2FA, если она включена. Итог по всем правам считает панель.")
	p.heading("Области")
	p.para("Фаза 1 — релиз v3. Области фаз 2, 3 и 4 появятся позже, их можно учитывать в планах. «Кому» — уровни доверия аддона, которым область выдаётся. В скобках у бюджета — умолчание и предел, единицы и окна — в [справочнике бюджетов](/mikan/addons-v3/reference/budgets/).")
	rows = rows[:0]
	for _, name := range c.Scopes.Scopes.Keys {
		rows = append(rows, scopeRow(name, c.Scopes.Scopes.Items[name]))
	}
	p.table([]string{"Область", "Что даёт", "Опасность", "Охват", "Поля", "Кому", "Бюджеты", "Фаза", "Было в v2"}, rows)
	p.heading("Тексты окна согласия")
	p.para("Так панель описывает область админу. `{objects}` заменяется охватом, `{имя_бюджета}` — его значением, а часть в `{pii:…}` показывается, только если аддон просит `pii`.")
	rows = rows[:0]
	for _, name := range c.Scopes.Scopes.Keys {
		rows = append(rows, []string{code(name), ct(c.Scopes.Scopes.Items[name].Consent["ru"])})
	}
	p.table([]string{"Область", "Текст"}, rows)
	return p.String()
}

func scopeRow(name string, s addonspec.Scope) []string {
	what := ct(s.Title["ru"])
	if s.Exclusive {
		what += "; один держатель на панель"
	}
	if len(s.Requires) > 0 {
		what += "; нужна " + codes(s.Requires)
	}
	if len(s.RequiresInPhase1) > 0 {
		what += "; в фазе 1 нужна " + codes(s.RequiresInPhase1)
	}
	return []string{code(name), what, scopeDanger(s), scopeObjects(s.Objects), scopeFields(s.Fields),
		scopeTiers(s), scopeLimits(s.Limits), s.Phase, orDash(codes(s.V2))}
}

func scopeDanger(s addonspec.Scope) string {
	parts := []string{code(s.Danger.Base)}
	// One entry per level: "sens с охватом contacts, segment, all".
	var levels []string
	bySelector := map[string][]string{}
	for _, sel := range s.Objects.Allowed {
		if lvl, ok := s.Danger.Objects[sel]; ok {
			if _, seen := bySelector[lvl]; !seen {
				levels = append(levels, lvl)
			}
			bySelector[lvl] = append(bySelector[lvl], sel)
		}
	}
	for _, lvl := range levels {
		parts = append(parts, fmt.Sprintf("%s с охватом %s", code(lvl), codes(bySelector[lvl])))
	}
	for _, cl := range s.Fields.Optional {
		if lvl, ok := s.Danger.Fields[cl]; ok {
			parts = append(parts, fmt.Sprintf("%s с полями %s", code(lvl), code(cl)))
		}
	}
	for _, t := range []string{"core", "official", "verified", "community", "local"} {
		if lvl, ok := s.Danger.Tiers[t]; ok {
			parts = append(parts, fmt.Sprintf("%s у уровня «%s»", code(lvl), tierName(t)))
		}
	}
	return strings.Join(parts, "; ")
}

func scopeObjects(o addonspec.Objects) string {
	if len(o.Allowed) == 0 {
		return "—"
	}
	parts := make([]string, len(o.Allowed))
	for i, sel := range o.Allowed {
		parts[i] = code(sel)
		if o.Default != nil && *o.Default == sel {
			parts[i] += " (по умолчанию)"
		}
	}
	return strings.Join(parts, ", ")
}

func scopeFields(f addonspec.FieldsSpec) string {
	out := code(f.Base)
	if len(f.Optional) > 0 {
		out += "; по запросу " + codes(f.Optional)
	}
	return out
}

func scopeTiers(s addonspec.Scope) string {
	out := tiersText(s.Tiers, s.DevMode)
	for _, t := range []string{"community", "local"} {
		if tl, ok := s.TierLimits[t]; ok {
			note := "только " + codes(tl.Decisions)
			if tl.NoOutputChannels {
				note += " и без каналов вывода"
			}
			out += fmt.Sprintf("; %s: %s", tierName(t), note)
		}
	}
	return out
}

func scopeLimits(l addonspec.Ordered[addonspec.Limit]) string {
	if len(l.Keys) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(l.Keys))
	for _, k := range l.Keys {
		lim := l.Items[k]
		part := fmt.Sprintf("%s (%s, до %s)", code(k), text(value(lim.Default)), text(value(lim.Max)))
		if len(lim.Tiers) > 0 {
			names := make([]string, len(lim.Tiers))
			for i, t := range lim.Tiers {
				names[i] = tierName(t)
			}
			part += " у уровней: " + strings.Join(names, ", ")
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}
