package main

import (
	"strconv"
	"strings"

	addonspec "mikan/spec/addons"
)

var whereNames = map[string]string{
	"addon_api": "API аддонов",
	"handshake": "рукопожатие",
	"bot_proxy": "прокси Bot API",
	"messages":  "сообщения бота",
	"install":   "установка",
	"admin":     "сессия админа",
	"ui_bundle": "бандл UI",
	"legacy":    "протоколы v1 и v2",
}

func errorsPage(c *addonspec.Contract) string {
	p := newPage("Справочник: ошибки",
		"Коды ошибок аддонов v3: статус HTTP, где встречается, можно ли повторить запрос и что делать.")
	p.para("Ошибка приходит в формате RFC 9457 (`application/problem+json`). В поле `detail` — код из таблицы, в `hint` — подсказка на языке запроса. Ветвитесь по `detail`: тексты могут меняться. Если у кода есть значение, оно в `errors[0].value`.")
	p.para("Исключение — прокси Bot API. Он отвечает в формате Bot API, чтобы фреймворк для Telegram разобрал отказ как обычную ошибку Telegram: `{\"ok\": false, \"error_code\": 403, \"description\": \"chat_denied: …\"}`. Код — первое слово `description`, при 429 есть `parameters.retry_after`. Подробнее — в [справочнике методов Bot API](/mikan/addons-v3/reference/bot-methods/).")
	p.para("«Повтор» — может ли тот же запрос пройти позже без правок со стороны автора или админа. SDK повторяет такие запросы сам с учётом `Retry-After`.")
	rows := make([][]string, 0, len(c.Errors.Errors.Keys))
	for _, code := range c.Errors.Errors.Keys {
		rows = append(rows, errorRow(code, c.Errors.Errors.Items[code]))
	}
	p.table([]string{"Код", "HTTP", "Где", "Повтор", "Что значит", "Что делать"}, rows)
	return p.String()
}

func errorRow(name string, e addonspec.ErrorCode) []string {
	where := make([]string, len(e.Where))
	for i, w := range e.Where {
		where[i] = whereNames[w]
	}
	retry := "нет"
	if e.Retry {
		retry = "да"
	}
	todo := ct(e.Hint["ru"])
	if e.Value != "" {
		todo += "<br>В `errors[0].value`: " + code(e.Value) + "."
	}
	for _, v := range e.Values.Keys {
		todo += "<br>" + code(v) + ": " + ct(e.Values.Items[v]["ru"])
	}
	if len(e.Headers) > 0 {
		todo += "<br>Заголовки: " + codes(e.Headers) + "."
	}
	if s := e.Note["ru"]; s != "" {
		todo += "<br>" + ct(s)
	}
	return []string{code(name), strconv.Itoa(e.Status), strings.Join(where, ", "), retry, ct(e.Text["ru"]), todo}
}
