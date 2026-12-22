package bottext

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"mikan/internal/textutil"
	"mikan/internal/tgapi"
)

// Config is what the admin sets up in the panel: the menu, the texts and which
// notifications go out. It is stored as one JSON setting.
type Config struct {
	Lang      string       `json:"lang" enum:"ru,en" doc:"Язык встроенных надписей бота"`
	Buttons   []MenuButton `json:"buttons" doc:"Кнопки главного меню по порядку"`
	Texts     Texts        `json:"texts"`
	Notify    Notify       `json:"notify"`
	MiniApp   bool         `json:"mini_app" doc:"Кнопка Mini App со страницей подписки"`
	CleanChat bool         `json:"clean_chat" doc:"Удалять сообщения пользователя, чтобы в чате было одно меню"`
	// QuietNight: the automatic notices from 22:00 to 9:00 Moscow time come without a sound.
	QuietNight bool `json:"quiet_night" doc:"Уведомления с 22:00 до 9:00 МСК приходят без звука"`
	// PromoButton: «Промокоды» under the menu, opening the Mini App at the promo code field.
	// It needs the Mini App. A bot saved before this option has it on.
	PromoButton bool `json:"promo_button" doc:"Кнопка «Промокоды» в главном меню (нужен Mini App)"`
	// Channel is the channel a subscriber must join before the bot shows its menu, and the
	// one the free plan may ask for (model.FreeChannel). Off by default.
	Channel tgapi.Channel `json:"channel"`
}

// MenuButton of the main menu. Built-in actions open screens; "url" opens a link, "page"
// a text of the admin's.
type MenuButton struct {
	ID     string `json:"id" doc:"Постоянный id кнопки"`
	Action string `json:"action" enum:"sub,devices,connect,renew,support,app,url,page"`
	Label  string `json:"label"`
	On     bool   `json:"on"`
	Row    bool   `json:"row" doc:"В одном ряду с предыдущей"`
	URL    string `json:"url,omitempty" doc:"Для action=url: https:// или tg://"`
	Text   string `json:"text,omitempty" doc:"Для action=page: текст страницы"`
	// Icon is a premium emoji before the label (Telegram's icon_custom_emoji_id), for a bot
	// whose owner has Telegram Premium: its id, or the code /emoji gives in the admin's chat,
	// kept as the id.
	Icon string `json:"icon,omitempty" doc:"Премиум-эмодзи перед надписью: id или код из команды /emoji в чате администратора. Видно, если у владельца бота Telegram Premium"`
}

// Texts the admin writes. Variables: {name} {brand} {until} {days} {used} {left} {limit}
// {devices} {reset} {link} (the subscription link); an empty text is the built-in one.
type Texts struct {
	Welcome    string `json:"welcome" doc:"Для тех, у кого ещё нет подписки в боте"`
	Main       string `json:"main" doc:"Шапка главного меню"`
	Renew      string `json:"renew" doc:"Экран «Продлить»"`
	Expiring   string `json:"expiring" doc:"Уведомление: подписка скоро закончится"`
	Expired    string `json:"expired" doc:"Уведомление: подписка закончилась"`
	Traffic90  string `json:"traffic_90" doc:"Уведомление: израсходовано 90% трафика"`
	TrafficEnd string `json:"traffic_end" doc:"Уведомление: трафик закончился"`
	// Reissued goes when the admin issues a subscription a new link and asks to tell its owner.
	Reissued   string `json:"reissued" doc:"Уведомление: администратор выпустил новую ссылку подписки; {link}: новая ссылка"`
	Channel    string `json:"channel" doc:"Экран обязательной подписки на канал, вместо меню; {brand}: название сервиса"`
	FreeButton string `json:"free_button" doc:"Надпись кнопки бесплатного тарифа, до 40 символов"`
}

type Notify struct {
	Expire3d   bool `json:"expire_3d"`
	Expire1d   bool `json:"expire_1d"`
	Expired    bool `json:"expired"`
	Traffic90  bool `json:"traffic_90"`
	Traffic100 bool `json:"traffic_100"`
}

// Built-in actions, each at most once in the menu.
var builtins = []string{"sub", "devices", "connect", "renew", "support", "app"}

// Default is the menu of a fresh bot in lang, "en" or else Russian.
func Default(lang string) Config {
	lang = textutil.ByLang(lang, "ru", "en")
	l := textutil.Lang(lang).Pick
	return Config{
		Lang: lang,
		Buttons: []MenuButton{
			{ID: "sub", Action: "sub", Label: l("📊 Подписка", "📊 Subscription"), On: true},
			{ID: "devices", Action: "devices", Label: l("📱 Устройства", "📱 Devices"), On: true, Row: true},
			{ID: "connect", Action: "connect", Label: l("🔌 Подключить устройство", "🔌 Connect a device"), On: true},
			{ID: "renew", Action: "renew", Label: l("💳 Продлить", "💳 Renew"), On: true},
			{ID: "support", Action: "support", Label: l("💬 Поддержка", "💬 Support"), On: true, Row: true},
			{ID: "app", Action: "app", Label: l("🌐 Открыть страницу подписки", "🌐 Open the subscription page"), On: true},
		},
		Notify:      Notify{Expire3d: true, Expire1d: true, Expired: true, Traffic90: true, Traffic100: true},
		MiniApp:     true,
		CleanChat:   true,
		QuietNight:  true,
		PromoButton: true,
	}
}

// DefaultTexts are the built-in texts the admin's empty fields fall back to.
func DefaultTexts(lang string) Texts {
	w := Words(lang)
	return Texts{Welcome: w.Welcome, Main: w.Main, Renew: w.Renew, Expiring: w.Expiring, Expired: w.Expired, Traffic90: w.Traffic90, TrafficEnd: w.TrafficEnd,
		Reissued: w.Reissued, Channel: w.Channel, FreeButton: w.FreeButton}
}

// AllTexts are the texts as the bot says them: the admin's, and the built-in one for each the
// admin left empty.
func (c Config) AllTexts() Texts {
	t, builtin := c.Texts, DefaultTexts(c.Lang)
	for _, f := range []struct{ text, builtin *string }{
		{&t.Welcome, &builtin.Welcome}, {&t.Main, &builtin.Main}, {&t.Renew, &builtin.Renew}, {&t.Expiring, &builtin.Expiring}, {&t.Expired, &builtin.Expired},
		{&t.Traffic90, &builtin.Traffic90}, {&t.TrafficEnd, &builtin.TrafficEnd}, {&t.Reissued, &builtin.Reissued}, {&t.Channel, &builtin.Channel},
		{&t.FreeButton, &builtin.FreeButton},
	} {
		if strings.TrimSpace(*f.text) == "" {
			*f.text = *f.builtin
		}
	}
	return t
}

// LabelOf is what the admin named the menu's button of action, def without one.
func (c Config) LabelOf(action, def string) string {
	for _, btn := range c.Buttons {
		if btn.Action == action {
			return btn.Label
		}
	}
	return def
}

// IconOf is the premium emoji the admin put on the menu's button of action, "" for none: the
// same button elsewhere (a notice's) has it too.
func (c Config) IconOf(action string) string {
	for _, btn := range c.Buttons {
		if btn.Action == action {
			return btn.Icon
		}
	}
	return ""
}

// Limits keep the menu within Telegram's: 100 buttons, 64-byte callback data, 4096-char
// messages.
const (
	maxButtons = 20
	maxLabel   = 40
	maxText    = 3000
)

// Validation codes (the UI translates tg_<code>).
var (
	ErrButtons     = errors.New("tg_buttons")
	ErrButtonLabel = errors.New("tg_button_label")
	ErrButtonIcon  = errors.New("tg_button_icon")
	ErrButtonURL   = errors.New("tg_button_url")
	ErrButtonText  = errors.New("tg_button_text")
	ErrText        = errors.New("tg_text")
)

// iconID is the id of a button's premium emoji, from the id or from the code of a text
// (![👍](tg://emoji?id=…)); none stays none. false: neither.
func iconID(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if m := customEmojiRe.FindStringSubmatch(s); len(m) == 3 && len(m[0]) == len(s) {
		return m[2], true
	}
	if s == "" || len(s) <= 19 && strings.Trim(s, "0123456789") == "" {
		return s, true
	}
	return "", false
}

// Validate checks a config from the admin panel and fills in defaults.
func (c *Config) Validate() error {
	if c.Lang != "en" {
		c.Lang = "ru"
	}
	if len(c.Buttons) > maxButtons {
		return ErrButtons
	}
	seen := map[string]bool{}
	for i := range c.Buttons {
		b := &c.Buttons[i]
		b.Label = strings.TrimSpace(b.Label)
		if b.Label == "" || utf8.RuneCountInString(b.Label) > maxLabel {
			return ErrButtonLabel
		}
		icon, ok := iconID(b.Icon)
		if !ok {
			return ErrButtonIcon
		}
		b.Icon = icon
		switch b.Action {
		case "url":
			if !tgapi.SafeURL(b.URL) {
				return ErrButtonURL
			}
		case "page":
			if strings.TrimSpace(b.Text) == "" || utf8.RuneCountInString(b.Text) > maxText {
				return ErrButtonText
			}
		default:
			if !slices.Contains(builtins, b.Action) || seen[b.Action] {
				return ErrButtons
			}
			seen[b.Action] = true
			b.ID = b.Action
		}
		if b.Action == "url" || b.Action == "page" {
			// Custom buttons keep their id: the callback data points at it.
			if b.ID == "" || slices.Contains(builtins, b.ID) || len(b.ID) > 16 || strings.ContainsAny(b.ID, ": ") || seen["id:"+b.ID] {
				b.ID = "c" + strconv.Itoa(i+1)
			}
			seen["id:"+b.ID] = true
			if b.Action == "url" {
				b.Text = ""
			} else {
				b.URL = ""
			}
		}
	}
	for _, t := range []string{c.Texts.Welcome, c.Texts.Main, c.Texts.Renew, c.Texts.Expiring, c.Texts.Expired, c.Texts.Traffic90, c.Texts.TrafficEnd, c.Texts.Reissued, c.Texts.Channel} {
		if utf8.RuneCountInString(t) > maxText {
			return ErrText
		}
	}
	c.Texts.FreeButton = strings.TrimSpace(c.Texts.FreeButton)
	if utf8.RuneCountInString(c.Texts.FreeButton) > maxLabel {
		return ErrButtonLabel
	}
	return c.Channel.Validate()
}
