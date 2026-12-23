package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/settings"
)

const (
	welcomeMax     = 1000
	statusTimeout  = 8 * time.Second
	defaultWelcome = "Здравствуйте! Это бот сервиса."
)

// form is the form of the settings in mikan.addon.json.
type form struct {
	Welcome    string `json:"welcome"`
	StaffPosts bool   `json:"staff_posts"`
	StatusURL  string `json:"status_url"`
}

// formOf is what the admin saved. A field he left empty has no value: the defaults are the addon's.
func formOf(c *addon.Ctx) form {
	f := form{Welcome: defaultWelcome, StaffPosts: true, StatusURL: c.Settings.String("status_url")}
	if c.Settings.Has("welcome") {
		f.Welcome = c.Settings.String("welcome")
	}
	if c.Settings.Has("staff_posts") {
		f.StaffPosts = c.Settings.Bool("staff_posts")
	}
	return f
}

// checkForm looks at what the admin is about to save, after the panel has checked it by the manifest.
func checkForm(_ *addon.Ctx, f form) []settings.Problem {
	var problems []settings.Problem
	if utf8.RuneCountInString(f.Welcome) > welcomeMax {
		limit := strconv.Itoa(welcomeMax)
		problems = append(problems, settings.Problem{Field: "welcome", Code: "too_long",
			Message: map[string]string{"ru": "Не длиннее " + limit + " знаков", "en": "At most " + limit + " characters"}})
	}
	if u, err := url.Parse(f.StatusURL); f.StatusURL != "" && (err != nil || u.Scheme != "https") {
		problems = append(problems, settings.Problem{Field: "status_url", Code: "not_https",
			Message: map[string]string{"ru": "Нужен адрес https://", "en": "An https:// address is needed"}})
	}
	return problems
}

// check answers the button Check: the status page opens, and there is a chat to post to.
func (h *holder) check(c *addon.Ctx) settings.Status {
	f := formOf(c)
	var problems []settings.Problem
	if f.StatusURL != "" {
		if err := opens(c, c.Net, f.StatusURL); err != nil {
			c.Log.Warn("the status page does not open", "reason", err)
			problems = append(problems, settings.Problem{Field: "status_url", Code: "unreachable",
				Message: map[string]string{"ru": "Страница статуса не открылась", "en": "The status page does not open"}})
		}
	}
	if f.StaffPosts && c.Can(scopeChats) {
		chats, err := c.API.Bot.ListBotChats(c)
		if err != nil {
			c.Log.Warn("the granted chats are not known", "reason", err)
		} else if len(chats.Items) == 0 {
			problems = append(problems, settings.Problem{Field: "staff_posts", Code: "no_chat",
				Message: map[string]string{"ru": "Выдайте аддону чат персонала на его странице", "en": "Grant the addon a staff chat on its page"}})
		}
	}
	if len(problems) > 0 {
		return settings.Status{State: settings.Warn, Problems: problems} // the bot works all the same
	}
	return settings.Status{}
}

// opens asks for a page by Ctx.Net, which goes through the proxy of the container.
func opens(ctx context.Context, network *http.Client, page string) error {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, page, nil)
	if err != nil {
		return err
	}
	resp, err := network.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
