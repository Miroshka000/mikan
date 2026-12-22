package main

import (
	"fmt"

	addonspec "mikan/spec/addons"
)

var areaTitles = map[string]string{
	"users":    "Подписчики",
	"bot":      "Бот, Telegram и вебхуки",
	"catalog":  "Тарифы, пакеты, промокоды и оплаты",
	"network":  "Маршрутизация и сеть",
	"nodes":    "Ноды и инбаунды",
	"settings": "Настройки и система",

	"addon_devmode":  "Аддоны v3: режим разработчика и просьбы прав",
	"addon_pages":    "Аддоны v3: страницы в админке",
	"addon_settings": "Аддоны v3: настройки",
	"addon_installs": "Аддоны v3: установки, их права и состояния",
	"addon_local":    "Аддоны v3: установка своего аддона",
	"addon_market":   "Аддоны v3: каталог, окно согласия и установка",
}

//nolint:gosec // G101 reads the reason code admin_credentials as a secret; these are never.yaml codes and their titles.
var neverReasons = map[string]string{
	"admin_credentials": "вход и учётки админа",
	"support":           "поддержка",
	"server":            "обслуживание сервера и настройки админа",
	"data_dump":         "журналы и копии",
	"money":             "деньги",
	"node_keys":         "ключи и сертификаты нод и панели",
	"admin_paths":       "пути и домены админки",
	"platform":          "аддоны, бот и вебхуки",
	"egress_bypass":     "запрос панели по адресу из ввода",
}

var resourceNames = map[string]string{
	"user":       "подписка",
	"account":    "аккаунт",
	"node":       "нода",
	"app_report": "отчёт приложения",
	"campaign":   "кампания",
	"package":    "пакет",
	"promocode":  "промокод",
	"tariff":     "тариф",
}

var objectSources = map[string]string{"path": "пути", "query": "запроса"}

func operationsPage(c *addonspec.Contract) string {
	p := newPage("Справочник: операции API",
		"Каждая операция /api/v1 панели для аддонов v3: какая область её открывает или почему она закрыта для аддонов всегда. Операции аккаунта собеседника, держателя бота, сессии, очереди, запросов наружу и секретов с примерами ответов.")
	ops := c.AllOperations()
	never := 0
	for _, op := range ops {
		if op.Never != "" {
			never++
		}
	}
	p.para("Первая часть страницы — операции, которые появляются в v3 только для аддонов: аккаунт собеседника, бот, сессия, очередь, настройки, KV, алерты, запросы наружу и секреты. Вторая — операции панели, которые есть и у админки, с областью или причиной закрытия. Полную схему запросов и ответов по гранту своей установки отдаёт `GET /api/v1/addon/openapi.json`.")
	p.para("Колонка «Считается» — в какие пределы частоты входит вызов: `rps` — все запросы установки, `mutations` — изменяющие. Вызовы самого протокола (рукопожатие, очередь, настройки, отчёт о здоровье) и вызовы, которые ничего в панели не меняют (`net/fetch` и секреты), входят только в `rps`. Пределы — в [справочнике бюджетов](/mikan/addons-v3/reference/budgets/).")
	addonAPI(p, c.AddonAPI)
	p.heading("Операции панели")
	p.para(fmt.Sprintf("Всего операций: %d. Открыты по области: %d. Закрыты для любых аддонов, включая официальные: %d. Операция без области отвечает 403 `scope_denied`, закрытая — 403 `scope_never` с причиной.", len(ops), len(ops)-never, never))
	p.para("Колонки таблиц:")
	p.para("- **Область** — что нужно в манифесте; [справочник областей](/mikan/addons-v3/reference/scopes/).\n- **Объект** — откуда панель берёт объект операции. Его она сверяет с охватом права: чужая подписка вне охвата даёт 404, как несуществующая.\n- **Поля** — класс полей сверх базового, без которого эти поля в ответе не придут или запрос не пройдёт.\n- **Бюджет** — поля запроса, которые панель сверяет с бюджетом области, например с границами цены.\n- **Ключ** — обязателен заголовок `Idempotency-Key`; без него 428 `idempotency_required`.")
	for _, f := range c.Operations {
		title, ok := areaTitles[f.Area]
		if !ok {
			title = f.Area
		}
		p.heading(title)
		rows := make([][]string, 0, len(f.Operations))
		for _, op := range f.Operations {
			rows = append(rows, operationRow(op))
		}
		p.table([]string{"Операция", "Метод и путь", "Область", "Объект", "Поля", "Бюджет", "Ключ"}, rows)
	}
	return p.String()
}

func operationRow(op addonspec.Operation) []string {
	access := code(op.Scope)
	if op.Never != "" {
		access = "никогда: " + text(neverReasons[op.Never])
	}
	object := "—"
	if o := op.Object; o != nil {
		object = fmt.Sprintf("%s из %s: %s", code(o.Name), objectSources[o.From], text(resourceNames[o.Resource]))
	}
	key := "—"
	if op.Idempotency == "required" {
		key = "да"
	}
	return []string{code(op.Op), code(op.Method + " " + op.Path), access, object,
		orDash(codes(op.Fields)), orDash(codes(op.Budget)), key}
}

// addonAPI renders the addon-only operations: a table per area, then their example bodies.
func addonAPI(p *page, f addonspec.AddonAPIFile) {
	for _, a := range f.Areas {
		p.heading(text(a.Title["ru"]))
		if s := a.Intro["ru"]; s != "" {
			p.para(ct(s))
		}
		rows := make([][]string, 0, len(a.Operations))
		for _, op := range a.Operations {
			itx, key := "—", "—"
			if op.Interaction == "required" {
				itx = "да"
			}
			if op.Idempotency == "required" {
				key = "да"
			}
			rows = append(rows, []string{code(op.Method + " " + op.Path), orDash(code(op.Scope)), itx, key, counted(op), ct(op.Ru)})
		}
		p.table([]string{"Метод и путь", "Область", "Mikan-Interaction", "Ключ", "Считается", "Что делает"}, rows)
		for _, op := range a.Operations {
			addonAPIExample(p, op)
		}
	}
}

// counted names the rate limits a call counts in: every call counts in rps, a change also in
// mutations, but not a call of the protocol itself nor one that changes nothing in the panel.
func counted(op addonspec.AddonAPIOperation) string {
	if op.Method == "GET" || op.Rate != "" {
		return "`rps`"
	}
	return "`rps`, `mutations`"
}

func addonAPIExample(p *page, op addonspec.AddonAPIOperation) {
	if op.Request.Kind == 0 && op.Response.Kind == 0 && op.Status == 0 {
		return
	}
	target := op.Method + " " + op.Path
	if op.Query != "" {
		target += "?" + op.Query
	}
	p.b.WriteString("\n### " + code(target) + "\n")
	if op.Item == addonspec.ItemOptional {
		p.para("Необязательный заголовок `Mikan-Item` — id элемента `configure`, который аддон сейчас проверяет: с ним видны секреты, которые админ ввёл в форму и ещё не сохранил.")
	}
	if op.Request.Kind != 0 {
		p.para("Тело запроса:")
		p.json(&op.Request)
	}
	status := op.Status
	if status == 0 {
		status = 200
	}
	if op.Response.Kind == 0 {
		if status == 202 {
			p.para("Ответ: 202 `confirmation_pending`, действие ждёт подтверждения подписчика.")
		} else {
			p.para(fmt.Sprintf("Ответ: %d без тела.", status))
		}
		return
	}
	p.para(fmt.Sprintf("Ответ %d:", status))
	p.json(&op.Response)
}
