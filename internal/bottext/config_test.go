package bottext

import "testing"

func TestConfigValidate(t *testing.T) {
	c := Default("ru")
	c.Buttons = append(c.Buttons, MenuButton{Action: "url", Label: "Канал", URL: "https://t.me/mikan", On: true},
		MenuButton{Action: "page", Label: "Правила", Text: "Не делитесь ссылкой", On: true})
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Buttons[6].ID == "" || c.Buttons[7].ID == "" || c.Buttons[6].ID == c.Buttons[7].ID {
		t.Fatalf("custom buttons get ids: %+v", c.Buttons[6:])
	}
	// A premium emoji on a button is kept by its id, typed or pasted as a text's code.
	c.Buttons[0].Icon = " 5368324170671202286 "
	c.Buttons[6].Icon = "![🔥](tg://emoji?id=5379748062124056162)"
	if err := c.Validate(); err != nil || c.Buttons[0].Icon != "5368324170671202286" || c.Buttons[6].Icon != "5379748062124056162" || c.Buttons[7].Icon != "" {
		t.Fatalf("icons: %v %+v", err, c.Buttons)
	}
	for name, bad := range map[string]MenuButton{
		"javascript link": {Action: "url", Label: "x", URL: "javascript:alert(1)"},
		"icon a word":     {Action: "page", Label: "x", Text: "x", Icon: "fire"},
		"icon too long":   {Action: "page", Label: "x", Text: "x", Icon: "12345678901234567890"},
		"icon and more":   {Action: "page", Label: "x", Text: "x", Icon: "![🔥](tg://emoji?id=1) x"},
		"http link":       {Action: "url", Label: "x", URL: "http://example.com"},
		"empty page":      {Action: "page", Label: "x", Text: " "},
		"empty label":     {Action: "page", Label: " ", Text: "x"},
		"twice sub":       {Action: "sub", Label: "x"},
		"unknown action":  {Action: "pay", Label: "x"},
	} {
		c := Default("ru")
		c.Buttons = append(c.Buttons, bad)
		if err := c.Validate(); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}
