package main

import (
	"fmt"
	"strings"

	addonspec "mikan/spec/addons"
)

var callNames = map[string]string{
	"local":  "отвечает панель",
	"direct": "сразу в Telegram",
	"queued": "через очередь панели",
}

var chatKindNames = map[string]string{"contacts": "личные чаты", "granted": "выданные чаты"}

func botMethodsPage(c *addonspec.Contract) string {
	bm := c.BotMethods
	p := newPage("Справочник: методы Bot API",
		"Методы и параметры Bot API, которые держатель бота вызывает через прокси панели в v3: куда можно писать, порядок проверок, правила параметров и закрытые методы.")
	p.para(fmt.Sprintf("Держатель бота с областью %s говорит с Telegram через прокси панели по адресу вида %s на слушателе аддонов. Токен бота и опрос Telegram остаются у панели. Список закрытый: метод или параметр, которого нет на этой странице, даёт 403 `bot_method_denied`. Как подключить фреймворк — на странице [свой бот](/mikan/addons-v3/own-bot/).", code(bm.Scope), code(bm.Endpoint)))
	botChats(p, bm)
	botChecks(p, bm, c.Errors.Errors)
	botMethodsTable(p, bm)
	botRules(p, bm)
	botDenied(p, bm)
	botLimits(p, bm)
	botUpdates(p, bm)
	return p.String()
}

func botChats(p *page, bm addonspec.BotMethodsFile) {
	p.heading("Куда можно писать")
	var rows [][]string
	for _, k := range bm.Chats.Keys {
		ch := bm.Chats.Items[k]
		note := ct(ch.Ru)
		if ch.Scope != "" {
			note += "; нужна область " + code(ch.Scope)
		}
		if ch.Error != "" {
			note += "; ответ 403 " + code(ch.Error)
		}
		rows = append(rows, []string{code(k), orDash(codes(ch.ChatTypes)), note})
	}
	p.table([]string{"Чаты", "Типы чатов", "Что это"}, rows)
}

func botChecks(p *page, bm addonspec.BotMethodsFile, errs addonspec.Ordered[addonspec.ErrorCode]) {
	p.heading("Порядок проверок")
	p.para("Прокси проверяет вызов по шагам. Первый отказ становится ответом, Telegram вызов не получает.")
	rows := make([][]string, 0, len(bm.Checks))
	for i, ch := range bm.Checks {
		status := "?"
		if e, ok := errs.Get(ch.Error); ok {
			status = fmt.Sprint(e.Status)
		}
		rows = append(rows, []string{fmt.Sprint(i + 1), ct(ch.Ru), status + " " + code(ch.Error)})
	}
	p.table([]string{"Шаг", "Отказ, если", "Ответ"}, rows)
	p.heading("Формат отказа")
	p.para(ct(bm.ErrorFormat.Ru) + ".")
	p.json(&bm.ErrorFormat.Example)
}

func botMethodsTable(p *page, bm addonspec.BotMethodsFile) {
	p.heading("Методы")
	p.para("«Как вызывается»: «отвечает панель» — Telegram вызов не получает; «сразу в Telegram» — прокси передаёт вызов после проверок; «через очередь панели» — вызов встаёт в очередь отправки, которая соблюдает лимиты Telegram. Параметры групп перечислены ниже, в «Группах параметров».")
	rows := make([][]string, 0, len(bm.Methods.Keys))
	for _, name := range bm.Methods.Keys {
		m := bm.Methods.Items[name]
		chats := make([]string, len(m.Chats))
		for i, ch := range m.Chats {
			chats[i] = chatKindNames[ch]
		}
		params := codes(m.Params.Keys)
		if len(m.Groups) > 0 {
			params = strings.TrimPrefix(params+"; группы "+codes(m.Groups), "; ")
		}
		rows = append(rows, []string{code(name), strings.Join(chats, ", "), callNames[m.Call], orDash(params), orDash(ct(m.Ru))})
	}
	p.table([]string{"Метод", "Куда", "Как вызывается", "Параметры", "Примечание"}, rows)
	p.heading("Группы параметров")
	rows = rows[:0]
	for _, g := range bm.ParamGroups.Keys {
		rows = append(rows, []string{code(g), codes(bm.ParamGroups.Items[g].Keys)})
	}
	p.table([]string{"Группа", "Параметры"}, rows)
}

func botRules(p *page, bm addonspec.BotMethodsFile) {
	p.heading("Правила параметров")
	p.para("Каждый параметр метода проверяется по своему правилу.")
	var rows [][]string
	for _, name := range bm.Rules.Keys {
		r := bm.Rules.Items[name]
		rows = append(rows, []string{code(name), orDash(code(scalar(&r, "type"))), orDash(describeRule(&r))})
	}
	p.table([]string{"Правило", "Тип", "Что проверяется"}, rows)
}

func botDenied(p *page, bm addonspec.BotMethodsFile) {
	p.heading("Закрытые параметры")
	p.para("Эти параметры запрещены у всех методов.")
	var rows [][]string
	for _, k := range bm.DeniedParams.Keys {
		rows = append(rows, []string{code(k), ct(bm.DeniedParams.Items[k])})
	}
	p.table([]string{"Параметр", "Почему"}, rows)
	p.heading("Закрыто в выданных чатах")
	p.para("В выданном чате держатель только отправляет, правит и удаляет свои сообщения. Методы с одними личными чатами дают там 403 `chat_denied`. Явно закрыты: " + codes(bm.GrantedDenied) + ".")
	p.heading("Закрытые методы")
	p.para("Эти методы не откроются в версиях 3.x без новой области и нового согласия админа.")
	rows = rows[:0]
	for _, k := range bm.Never.Keys {
		n := bm.Never.Items[k]
		rows = append(rows, []string{codes(n.Methods), ct(n.Reason)})
	}
	p.table([]string{"Методы", "Почему"}, rows)
}

func botLimits(p *page, bm addonspec.BotMethodsFile) {
	l := bm.Limits
	p.heading("Пределы")
	p.para(strings.Join([]string{
		fmt.Sprintf("- Вызовов на один апдейт или уведомление: %d.", l.CallsPerInteraction),
		fmt.Sprintf("- Вызовов в секунду на установку: до %d.", l.InstallationRPS),
		"- Бюджет `messages_per_day`: " + clean(l.MessagesPerDay) + ".",
		"- Отправка: " + clean(l.Outbox) + ".",
		fmt.Sprintf("- Текст сообщения — до %d знаков, подпись к медиа — до %d, текст кнопки копирования — до %d. Считается после подстановки плейсхолдеров.", l.TextMax, l.CaptionMax, l.CopyTextMax),
	}, "\n"))
}

func botUpdates(p *page, bm addonspec.BotMethodsFile) {
	u := bm.Updates
	p.heading("Апдейты")
	p.para("`getUpdates` отдаёт апдейты чатов типов " + codes(seq(child(&u, "chat_types"))) + ". Панель забирает себе:")
	var items []string
	for _, s := range seq(child(&u, "intercepted_by_panel")) {
		items = append(items, "- "+strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(clean(s))+".")
	}
	p.para(strings.Join(items, "\n"))
	mf := child(&u, "mikan_field")
	p.para("К личному апдейту панель добавляет поле `mikan`: " + clean(scalar(mf, "ru")) + ". Поля: " + codes(mapKeys(child(mf, "fields"))) + ".")
}
