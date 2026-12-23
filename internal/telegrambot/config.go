package telegrambot

import "slices"

// The answers of get-bot-config and get-service, which the SDK's client has no types of.

// BotConfig is the admin's setup of the bot.
type BotConfig struct {
	Lang        string       `json:"lang"`
	Menu        []MenuButton `json:"menu"`
	Texts       Texts        `json:"texts"`
	Notify      Notify       `json:"notify"`
	MiniApp     bool         `json:"mini_app"`     // it works now
	PromoButton bool         `json:"promo_button"` // only with MiniApp
	CleanChat   bool         `json:"clean_chat"`
	QuietNight  *Night       `json:"quiet_night"`
	Channel     *Channel     `json:"channel"`
}

// MenuButton is a button of the main menu. Text is plain, Page HTML with {variables}.
type MenuButton struct {
	ID     string `json:"id"`
	Action string `json:"action"` // sub, devices, connect, renew, support, app, url, page
	Text   string `json:"text"`
	On     bool   `json:"on"`
	Row    bool   `json:"row"` // in the row of the button before it
	Icon   string `json:"icon"`
	URL    string `json:"url"`
	Page   string `json:"page"`
}

// Texts are HTML with {variables}, the built-in one where the admin wrote none; FreeButton is plain.
type Texts struct {
	Welcome    string `json:"welcome"`
	Main       string `json:"main"`
	Renew      string `json:"renew"`
	Expiring   string `json:"expiring"`
	Expired    string `json:"expired"`
	Traffic90  string `json:"traffic_90"`
	TrafficEnd string `json:"traffic_end"`
	Channel    string `json:"channel"`
	FreeButton string `json:"free_button"`
}

// Notify says which notices the admin keeps on.
type Notify struct {
	Expire3d   bool `json:"expire_3d"`
	Expire1d   bool `json:"expire_1d"`
	Expired    bool `json:"expired"`
	Traffic90  bool `json:"traffic_90"`
	Traffic100 bool `json:"traffic_100"`
}

// Night is when notices come without a sound: hours of the time zone TZ.
type Night struct {
	From int    `json:"from"`
	To   int    `json:"to"`
	TZ   string `json:"tz"`
}

// Channel is the channel of the service. Required: nobody sees the menu outside of it.
type Channel struct {
	Required bool   `json:"required"`
	ID       *int64 `json:"id"`
	URL      string `json:"url"`
}

// Service is what the service says of itself.
type Service struct {
	Brand            string  `json:"brand"`
	SupportURL       *string `json:"support_url"`
	DeviceBinding    bool    `json:"device_binding"`
	SubscriptionsMax int     `json:"subscriptions_max"`
}

// button is the menu's button of a built-in action, which other screens show alike: with the
// admin's label and icon.
func (c *BotConfig) button(action string) (MenuButton, bool) {
	i := slices.IndexFunc(c.Menu, func(b MenuButton) bool { return b.Action == action })
	if i < 0 {
		return MenuButton{}, false
	}
	return c.Menu[i], true
}
