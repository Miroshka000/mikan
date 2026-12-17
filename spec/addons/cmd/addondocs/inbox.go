package main

import (
	"fmt"
	"strconv"

	addonspec "mikan/spec/addons"
)

func inboxPage(c *addonspec.Contract) string {
	in := c.Inbox
	p := newPage("Справочник: очередь inbox",
		"Очередь inbox аддонов v3: опрос, полосы, виды элементов, пределы, сроки и формы ответов; правила бандла страниц.")
	p.para("Панель в аддон не ходит: работу аддон забирает сам длинным опросом со своим токеном и отвечает на каждый элемент. Операции очереди с примерами — в [справочнике операций](/mikan/addons-v3/reference/operations/), как устроена работа — на странице [рантайма](/mikan/addons-v3/runtime/). В конце страницы — правила бандла страниц, который аддон загружает после рукопожатия.")
	p.heading("Опрос")
	var order []string
	for _, lane := range in.Poll.Order {
		if l, ok := in.Lanes.Get(lane); ok && !internalPoint(c, l.Point) {
			order = append(order, lane)
		}
	}
	p.para(fmt.Sprintf("`POST /api/v1/addon/inbox/poll` с `{\"lanes\", \"max\", \"wait_ms\"}`, все три поля обязательны: `max` — от %d до %d элементов, `wait_ms` — от %d до %d. Ожидающих опросов у установки не больше %d. Ответ наполняется по полосам в порядке %s.",
		in.Poll.Max.Min, in.Poll.Max.Max, in.Poll.WaitMS.Min, in.Poll.WaitMS.Max, in.Poll.PendingMax, codes(order)))
	p.para(sentence(in.Poll.Note["ru"]))
	p.heading("Элемент")
	rows := make([][]string, 0, len(in.Item.Keys))
	for _, field := range in.Item.Keys {
		rows = append(rows, []string{code(field), ct(in.Item.Items[field]["ru"])})
	}
	p.table([]string{"Поле", "Что это"}, rows)
	inboxAnswer(p, in)
	inboxLanes(p, c)
	inboxKinds(p, c)
	if pt, ok := c.Points.Points.Get(bundlePoint); ok && pt.Bundle != nil {
		inboxBundle(p, pt.Bundle)
	}
	return p.String()
}

// internalPoint reports a point outside the author docs, such as payment.provider: its lane
// and kinds are left out of the reference.
func internalPoint(c *addonspec.Contract, name string) bool {
	pt, ok := c.Points.Points.Get(name)
	return ok && pt.Internal
}

func inboxAnswer(p *page, in addonspec.InboxFile) {
	p.heading("Ответ на элемент")
	p.para("`POST /api/v1/addon/inbox/{lease}`, тело до " + sizeText(in.Answer.BodyMax) + ". Успех:")
	p.json(&in.Answer.OK)
	p.para("Сбой:")
	p.json(&in.Answer.Error)
	p.para(sentence(in.Answer.Note["ru"]))
	p.heading("Тексты для админа")
	p.para(fmt.Sprintf("Проблемы `configure` и `check`, коды ошибок в ответах и отчёт о здоровье админ видит простым текстом, без управляющих символов. Пределы: проблем в ответе — до %d, текст сообщения — до %d знаков на язык, код — %s. Ответ сверх пределов панель не принимает.",
		in.Problems.Max, in.Problems.MessageMax, code(in.Problems.Code)))
}

func inboxLanes(p *page, c *addonspec.Contract) {
	in := c.Inbox
	p.heading("Полосы")
	p.para("«В работе» — сколько элементов полосы установка держит одновременно: выданных и ещё без ответа. «Фаза» — когда полоса открывается: фаза 1 — релиз v3.")
	rows := make([][]string, 0, len(in.Lanes.Keys))
	for _, name := range in.Lanes.Keys {
		l := in.Lanes.Items[name]
		if internalPoint(c, l.Point) {
			continue
		}
		rows = append(rows, []string{code(name), text(l.Title["ru"]), laneID(l), strconv.Itoa(l.InFlight), laneTerm(l), laneExtend(l),
			yesNo(l.Ack), strconv.Itoa(l.Phase), ct(l.Note["ru"])})
	}
	p.table([]string{"Полоса", "Что", "id", "В работе", "Срок", "Продление", "ack", "Фаза", "Как работает"}, rows)
}

func laneID(l addonspec.InboxLane) string {
	if l.ID == addonspec.InboxIDInteger {
		return "число"
	}
	return "строка"
}

func laneTerm(l addonspec.InboxLane) string {
	if l.LeaseMS > 0 {
		return "аренда пачки " + seconds(l.LeaseMS)
	}
	return "от " + seconds(l.DeadlineMS.Min) + " до " + seconds(l.DeadlineMS.Max)
}

func laneExtend(l addonspec.InboxLane) string {
	if !l.Extend {
		return "нет"
	}
	return "до " + seconds(l.ExtendMaxMS)
}

// seconds writes milliseconds as seconds, or as milliseconds below one second.
func seconds(ms int) string {
	if ms < 1000 || ms%1000 != 0 {
		return strconv.Itoa(ms) + " мс"
	}
	return strconv.Itoa(ms/1000) + " с"
}

func yesNo(b bool) string {
	if b {
		return "да"
	}
	return "нет"
}

func inboxKinds(p *page, c *addonspec.Contract) {
	in := c.Inbox
	p.heading("Виды элементов")
	p.para("«Откуда» — вклад манифеста, с которым вид приходит; вид без вклада получает каждая установка. Неизвестный вид SDK пропускает: в 3.x виды добавляются.")
	var kinds []string
	for _, name := range in.Kinds.Keys {
		if !internalPoint(c, in.Kinds.Items[name].Point) {
			kinds = append(kinds, name)
		}
	}
	rows := make([][]string, 0, len(kinds))
	for _, name := range kinds {
		k := in.Kinds.Items[name]
		what := text(k.Title["ru"])
		if s := k.Note["ru"]; s != "" {
			what += ". " + ct(s)
		}
		rows = append(rows, []string{code(name), code(k.Lane), strconv.Itoa(k.Phase), kindSource(c, k), what})
	}
	p.table([]string{"Вид", "Полоса", "Фаза", "Откуда", "Что это"}, rows)
	for _, name := range kinds {
		k := in.Kinds.Items[name]
		if k.Body.Kind == 0 && k.Result.Kind == 0 {
			continue
		}
		p.b.WriteString("\n### " + code(name) + "\n")
		if k.Body.Kind != 0 {
			p.para("Тело:")
			p.json(&k.Body)
		}
		if k.Result.Kind != 0 {
			p.para("Результат в ответе `{\"ok\": true, \"result\": …}`:")
			p.json(&k.Result)
		}
	}
}

// kindSource names what brings a kind: a contribution, the holder's notices or the protocol.
func kindSource(c *addonspec.Contract, k addonspec.InboxKind) string {
	switch {
	case k.Event == addonspec.NoticesEvent:
		return "`bot:notices`"
	case k.Point == "":
		return "протокол"
	}
	if path := pointPath(c, k.Point, k.Part); path != "" {
		return "`contributes." + path + "`"
	}
	return code(k.Point)
}

// pointPath is the manifest path of a point, or of its part when the part has its own.
func pointPath(c *addonspec.Contract, point, part string) string {
	pt, ok := c.Points.Points.Get(point)
	if !ok {
		return ""
	}
	if pp, ok := pt.Parts.Get(part); ok && pp.Contributes != nil {
		return *pp.Contributes
	}
	if pt.Contributes != nil {
		return *pt.Contributes
	}
	return ""
}
