package v3migrate

import (
	"slices"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3consent"
)

// Line is what becomes of a right of protocol 2, for the window where the admin installs a version of
// v3 over a stopped addon (§16.7). It explains and decides nothing: the version gets what he approves
// in that window, and it asks for that itself.
type Line struct {
	// Right is the name it has in v2.
	Right string
	// Was is what it let the addon do, empty for a right that is none of v2's.
	Was spec.Text
	// Scopes are the permissions in its place, none where v3 has no scope for it.
	Scopes []spec.Permission
	// Changes is what is different for the admin, empty where nothing is.
	Changes spec.Text
}

// rightTexts are the words of each right.
var rightTexts = map[string]struct{ was, changes spec.Text }{
	"bot": {
		was: spec.Text{Ru: "Вести бота сервиса: получать сообщения и отвечать на них", En: "Run the service bot: receive messages and answer them"},
		changes: spec.Text{Ru: "Писать можно только тем, кто писал боту; ссылки в сообщениях проверяет панель",
			En: "It messages only those who wrote to the bot; the panel checks the links in messages"},
	},
	"users:read": {
		was: spec.Text{Ru: "Видеть подписки, устройства и трафик собеседников", En: "See the subscriptions, devices and traffic of those it talks to"},
		changes: spec.Text{Ru: "Заметку и контакт, которые вы записали о подписчике, аддон не видит; ссылку подписки в сообщение подставляет панель",
			En: "The add-on does not see the note and the contact you keep of a subscriber; the panel puts the subscription link into a message"},
	},
	"users:write": {
		was: spec.Text{Ru: "Менять подписки собеседников: привязывать, переносить, перевыпускать ссылку, отвязывать устройства",
			En: "Change the subscriptions of those it talks to: link and transfer them, reissue the link, unbind devices"},
		changes: spec.Text{Ru: "Перенос и отвязку подписки подтверждает её владелец", En: "The owner confirms the transfer and the unlink of a subscription"},
	},
	"users:all": {
		was:     spec.Text{Ru: "Видеть всех подписчиков: имя, тариф, срок, трафик и Telegram", En: "See every subscriber: name, tariff, expiry, traffic and Telegram"},
		changes: personalApart,
	},
	"users:grant": {
		was:     spec.Text{Ru: "Начислять дни и трафик любому подписчику", En: "Grant days and traffic to any subscriber"},
		changes: spec.Text{Ru: "Появился предел: сколько дней и трафика в сутки", En: "There is a limit now: how many days and how much traffic a day"},
	},
	"nodes:read":    {was: spec.Text{Ru: "Видеть ноды без адресов и ключей", En: "See nodes without addresses and keys"}},
	"inbounds:read": {was: spec.Text{Ru: "Видеть инбаунды без ключей", En: "See inbounds without keys"}},
	"inbounds:write": {
		was:     spec.Text{Ru: "Включать и выключать инбаунды, менять порт и SNI", En: "Enable and disable inbounds, change port and SNI"},
		changes: spec.Text{Ru: "Появился предел: сколько правок в сутки", En: "There is a limit now: how many changes a day"},
	},
	"billing:invoice": {was: spec.Text{Ru: "Выставлять собеседнику счёт, пробник и бесплатный тариф через кассу панели",
		En: "Issue invoices, trials and free plans to those it talks to via the panel checkout"}},
	"events": {
		was: spec.Text{Ru: "Получать события оплат, подписок, устройств и нод с Telegram ID",
			En: "Receive events of payments, subscriptions, devices and nodes with Telegram IDs"},
		changes: personalApart,
	},
	"kv": {
		was:     spec.Text{Ru: "Хранить свои данные в панели", En: "Keep its own data in the panel"},
		changes: spec.Text{Ru: "Отдельного права больше нет: хранилище есть у каждого аддона", En: "There is no scope for it: every add-on has storage"},
	},
	"ui": {
		was:     spec.Text{Ru: "Добавлять свои страницы в админку", En: "Add its own pages to the admin panel"},
		changes: spec.Text{Ru: "Отдельного права больше нет: страницы видны в этом окне среди вкладов", En: "There is no scope for it: this window lists the pages among the contributions"},
	},
}

var (
	personalApart = spec.Text{Ru: "Имена и Telegram ID аддон просит отдельно", En: "The add-on asks for names and Telegram IDs apart"}
	noSuchRight   = spec.Text{Ru: "В v3 такого права нет", En: "There is no such right in v3"}
)

// Explain tells of the rights approved in v2 one by one, in the order of the table, then of any that
// is none of v2's.
func Explain(v2 []string) []Line {
	var out []Line
	for _, r := range rights {
		if slices.Contains(v2, r.name) {
			words := rightTexts[r.name]
			out = append(out, Line{Right: r.name, Was: words.was, Scopes: slices.Clone(r.opens), Changes: words.changes})
		}
	}
	_, unknown := openedBy(v2)
	for _, name := range unknown {
		out = append(out, Line{Right: name, Changes: noSuchRight})
	}
	return out
}

// PreviousRights are the lines of Explain as the window of consent has them.
func PreviousRights(v2 []string) []v3consent.PreviousRight {
	lines := Explain(v2)
	out := make([]v3consent.PreviousRight, len(lines))
	for i, l := range lines {
		out[i] = v3consent.PreviousRight{Right: l.Right, Was: l.Was, Changes: l.Changes}
		for _, p := range l.Scopes {
			out[i].Scopes = append(out[i].Scopes, p.Scope)
		}
	}
	return out
}
