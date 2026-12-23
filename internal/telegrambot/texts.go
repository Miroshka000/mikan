package telegrambot

import (
	"html"
	"maps"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/bottext"
)

// TextName is a text the admin writes for the bot (Texts).
type TextName string

const (
	TextWelcome    TextName = "welcome"
	TextMain       TextName = "main"
	TextRenew      TextName = "renew"
	TextExpiring   TextName = "expiring"
	TextExpired    TextName = "expired"
	TextTraffic90  TextName = "traffic_90"
	TextTrafficEnd TextName = "traffic_end"
	TextChannel    TextName = "channel"
)

// Words of the admin's that are no text of the bot (Turn.Words). Each may be told apart by an id.
const (
	WordsDescription = "description" // of a tariff, by its id
	WordsDetails     = "details"     // where to send the money of a top-up
	WordsReason      = "reason"      // why a top-up was refused
	wordsPage        = "page"        // of the menu, by the button's id
	wordsButton      = "button"      // a link of the menu, by the button's id
)

// titles name the admin's words on the addon's card.
var titles = map[string][2]string{
	string(TextWelcome):    {"Приветствие", "Welcome"},
	string(TextMain):       {"Главное меню", "Main menu"},
	string(TextRenew):      {"Продление", "Renewal"},
	string(TextExpiring):   {"Скоро закончится", "Ends soon"},
	string(TextExpired):    {"Подписка закончилась", "Subscription ended"},
	string(TextTraffic90):  {"Израсходовано 90% трафика", "90% of the traffic used"},
	string(TextTrafficEnd): {"Трафик закончился", "Out of traffic"},
	string(TextChannel):    {"Обязательный канал", "Required channel"},
	WordsDescription:       {"Описание тарифа", "Description of a tariff"},
	WordsDetails:           {"Реквизиты пополнения", "Details of a top-up"},
	WordsReason:            {"Причина отказа в пополнении", "Reason a top-up was refused"},
	wordsPage:              {"Страница меню", "Page of the menu"},
	wordsButton:            {"Кнопка-ссылка в меню", "Link button of the menu"},
}

// pick is the text name of the admin's texts.
func (t Texts) pick(name TextName) string {
	switch name {
	case TextWelcome:
		return t.Welcome
	case TextMain:
		return t.Main
	case TextRenew:
		return t.Renew
	case TextExpiring:
		return t.Expiring
	case TextExpired:
		return t.Expired
	case TextTraffic90:
		return t.Traffic90
	case TextTrafficEnd:
		return t.TrafficEnd
	case TextChannel:
		return t.Channel
	}
	return ""
}

// builtin is the text name in the words of the bot itself.
func builtin(w *bottext.WordTable, name TextName) string {
	return bottext.Template(Texts{Welcome: w.Welcome, Main: w.Main, Renew: w.Renew, Expiring: w.Expiring, Expired: w.Expired,
		Traffic90: w.Traffic90, TrafficEnd: w.TrafficEnd, Channel: w.Channel}.pick(name))
}

// own is the text name the admin wrote himself, "" while the bot has its built-in one.
func (c *BotConfig) own(name TextName) string {
	text := c.Texts.pick(name)
	if text == builtin(bottext.Words(c.Lang), name) {
		return ""
	}
	return text
}

// Text is a text of the admin's as HTML, vars in place of its {variables} and the panel's
// placeholder in place of {link}, the link of the subscription user (0: the text is about none).
// On a turn without the admin's words it is the built-in one.
func (t *Turn) Text(name TextName, user int64, vars map[string]string) string {
	text := builtin(t.W, name)
	if own := t.Cfg.own(name); own != "" && !t.bare {
		t.uses(string(name), own)
		text = own
	}
	return t.render(text, user, vars)
}

// Page is the text of a page of the menu, "" on a turn without the admin's words.
func (t *Turn) Page(b MenuButton, user int64, vars map[string]string) string {
	if t.bare {
		return ""
	}
	t.uses(wordsPage+"."+b.ID, b.Page)
	return t.render(b.Page, user, vars)
}

func (t *Turn) render(text string, user int64, vars map[string]string) string {
	if user != 0 {
		// Before the values: one that reads {link} must not become a link.
		text = bottext.LinkPlaceholder(text, user)
	}
	return fill(text, vars)
}

// Words are plain words of the admin's as HTML, "" on a turn without them. name is one of the
// constants Words…, with a dot and an id where there are many. An address in them stays: the panel
// knows those of the admin's own.
func (t *Turn) Words(name, words string) string {
	if t.bare || words == "" {
		return ""
	}
	t.uses(name, words)
	return html.EscapeString(noPlaceholder(words))
}

// uses remembers that the screen has the admin's words name, as he wrote them.
func (t *Turn) uses(name, words string) { t.used[name] = words }

// has tells whether the screen has the admin's words name.
func (t *Turn) has(name string) bool {
	_, used := t.used[name]
	return used
}

// Vars are the {variables} of the texts about subscription s.
func (t *Turn) Vars(s *api.AccountSubscription) map[string]string {
	vars := make(map[string]string, len(s.Vars)+2)
	maps.Copy(vars, s.Vars)
	vars["name"], vars["brand"] = t.NameOf(s), t.Service.Brand
	return vars
}

// inButton tells the admin's words that are a button from those in the text.
func inButton(name string) bool { return strings.HasPrefix(name, wordsButton+".") }
