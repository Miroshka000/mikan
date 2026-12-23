package main

import (
	"fmt"
	"strings"

	addonspec "mikan/spec/addons"
)

var windowNames = map[string]string{"1s": "секунда", "1m": "минута", "1h": "час", "1d": "сутки"}

var unitNames = map[string]string{
	"requests":          "запросы",
	"days":              "дни",
	"bytes":             "байты",
	"tariff_switches":   "смены тарифа",
	"subscriptions":     "подписки",
	"actions":           "действия",
	"changes":           "правки",
	"transfer_requests": "просьбы о переносе",
	"identity_links":    "привязки внешних личностей",
	"node_checks":       "проверки нод",
	"minor_currency":    "минимальные единицы валюты",
	"percent":           "проценты",
	"promocodes":        "коды",
	"messages":          "сообщения",
	"alerts":            "уведомления админу",
	"recipients":        "получатели",
	"events":            "события",
	"intents":           "запросы к админу",
	"job_runs":          "запуски задач",
	"MiB":               "МиБ",
	"tariff_ids":        "id тарифов",
	"activations":       "активации",
}

func budgetsPage(c *addonspec.Contract) string {
	p := newPage("Справочник: бюджеты",
		"Бюджеты аддонов v3: единица, окно, умолчание, предел и к каким областям они относятся.")
	p.para("Бюджет ограничивает, сколько аддон делает за окно. Умолчание действует, пока админ его не поменял; выше предела админ поднять бюджет не может. Бюджет в манифесте задаётся в `limits` права, например `{\"scope\": \"users:grant\", \"limits\": {\"days_per_day\": 30}}`. Бюджеты частоты, сети, хранилища, своих событий, запросов к админу и задач действуют на всю установку, а не на одну область.")
	p.para("Исчерпанный бюджет даёт 429 `budget_exhausted` с `Retry-After` до конца окна, а бюджет, которого админ не дал (ноль), — 403 `budget_exhausted` без `Retry-After`. Частота считается на установку, а не на токен: несколько сессий одного аддона делят одну частоту. Снизить бюджет админ может в любой момент.")
	rows := make([][]string, 0, len(c.Budgets.Budgets.Keys))
	for _, name := range c.Budgets.Budgets.Keys {
		rows = append(rows, budgetRow(name, c.Budgets.Budgets.Items[name]))
	}
	p.table([]string{"Бюджет", "Единица", "Окно", "Умолчание", "Предел", "К чему", "Фаза"}, rows)
	return p.String()
}

func budgetRow(name string, b addonspec.Budget) []string {
	unit, ok := unitNames[b.Unit]
	if !ok {
		unit = b.Unit
	}
	window := "без окна"
	if b.Window != nil {
		window = windowNames[*b.Window]
	}
	def := text(value(b.Default))
	if h := b.Holder; h != nil {
		def += fmt.Sprintf("; у держателя бота %d на взаимодействие, до %d на установку", h.PerInteraction, h.InstallationMax)
	}
	if b.HolderCounts == "initiative_only" {
		def += "; у держателя бота считаются только сообщения по инициативе аддона, не ответы в рамках апдейта"
	}
	if s := b.Note["ru"]; s != "" {
		def += "; " + ct(s)
	}
	applies := codes(b.Applies)
	if len(b.Applies) == 1 && b.Applies[0] == "all" {
		applies = "все аддоны"
	}
	if len(b.Tiers) > 0 {
		names := make([]string, len(b.Tiers))
		for i, t := range b.Tiers {
			names[i] = tierName(t)
		}
		applies += fmt.Sprintf(" (уровни: %s)", strings.Join(names, ", "))
	}
	phase := b.Phase
	if phase == "" {
		phase = "1"
	}
	return []string{code(name), text(unit), window, def, text(value(b.Max)), applies, phase}
}
