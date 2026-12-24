package telegrambot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/bottext"
	"mikan/test/fakes/telegram"
)

// subNow is the time of testdata/addons-v3/bot-golden.
var subNow = time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC)

// subPanel adds to the panel of a test what the screens of a subscription ask: the fields are
// what it answers, refuse what an action does.
type subPanel struct {
	*panel
	unbind   api.UnbindState
	reissue  api.ReissueState
	stateErr error
	refuse   error
}

func (p *subPanel) UnbindState(context.Context, int64) (api.UnbindState, error) {
	defer p.called("unbind-state")()
	return p.unbind, p.stateErr
}

func (p *subPanel) ReissueState(context.Context, int64) (api.ReissueState, error) {
	defer p.called("reissue-state")()
	return p.reissue, p.stateErr
}

func (p *subPanel) SetCurrent(_ context.Context, _ string, user int64) error {
	defer p.called(fmt.Sprint("current ", user))()
	if p.refuse == nil {
		p.account.Current = &user
	}
	return p.refuse
}

func (p *subPanel) Unbind(_ context.Context, _ string, user, device int64) error {
	defer p.called(fmt.Sprint("unbind ", user, " ", device))()
	if p.refuse == nil {
		p.drop(device)
	}
	return p.refuse
}

// drop takes the device off the subscription.
func (p *subPanel) drop(device int64) {
	s := &p.account.Subscriptions[0]
	s.Devices = slices.DeleteFunc(slices.Clone(s.Devices), func(d api.AccountDevice) bool { return d.ID == device })
	s.Vars["devices"] = "2 из 3"
}

func (p *subPanel) Reissue(_ context.Context, _ string, user int64) error {
	defer p.called(fmt.Sprint("reissue ", user))()
	return p.refuse
}

func (p *subPanel) Unlink(_ context.Context, user int64) error {
	defer p.called(fmt.Sprint("unlink ", user))()
	return p.refuse
}

// subStage is a stage with Anna's subscription as the snapshots have it.
func subStage(t *testing.T) (*stage, *subPanel) {
	t.Helper()
	s := newStage(t)
	p := &subPanel{panel: s.panel, unbind: laterState(1, 1, 1, 24), reissue: api.ReissueState{Enabled: true, Days: 1}}
	p.service.DeviceBinding = true
	sub := &p.account.Subscriptions[0]
	sub.DeviceMode = "bound"
	sub.Vars["reset"] = "14 февраля"
	sub.Pools = []api.AccountPool{{Name: "WL", Used: 25 << 29, Limit: 50 << 30}}
	sub.Devices = []api.AccountDevice{
		{ID: 1, Model: new("Pixel 9"), Os: new("Android"), OsVersion: new("15"), App: new("Happ/3.4.1 (Android)"), LastSeenAt: subNow.Add(-10 * time.Second), Traffic: 25 << 29},
		{ID: 2, Name: new("Work <laptop>"), Model: new("ThinkPad"), Os: new("Windows"), OsVersion: new("11"), App: new("Koala/1.2"), LastSeenAt: subNow.Add(-25 * time.Minute)},
		{ID: 3, Shared: true, LastSeenAt: subNow.Add(-5 * time.Hour), Traffic: 1 << 29},
	}
	p.offers[offerPackage], p.offers[offerDevice] = []api.Offer{{Kind: offerPackage}}, []api.Offer{{Kind: offerDevice}}
	s.bot.d.API, s.bot.d.Now = p, func() time.Time { return subNow }
	return s, p
}

// laterState: left of limit unbinds in days, a device is away for hours.
func laterState(left, limit, days, hours int64) api.UnbindState {
	return api.UnbindState{Enabled: true, Left: &left, Limit: &limit, Days: days, Returns: returnsLater, ReturnHours: &hours}
}

// second gives the account another subscription, which the chat shows.
func (p *subPanel) second() {
	p.account.Subscriptions[0].User, p.account.Subscriptions[0].Name = 10, new("Lev at home")
	p.account.Subscriptions = append(p.account.Subscriptions, api.AccountSubscription{User: 11, Name: new("Lev's *parents*"),
		Vars: map[string]string{"state": "✅ Работает", "term": "до 5 февраля 2027 — осталось 21 день", "traffic": "0 Б из 1,5 ГБ", "devices": "0 из 1"}})
	p.account.Current = new(int64(10))
}

// after presses the button in the menu and returns the screen that comes.
func (s *stage) after(menu int64, data string) (text, keyboard string) {
	s.t.Helper()
	from, asked := s.tg.Count(), len(s.panel.made())
	s.press(menu, data)
	screen := s.done(from, "editMessageText", 1)[0]
	s.settle()
	// The answers to the buttons are on their own way, and one of a press before may come now: this
	// press has one, there or not.
	sent := slices.DeleteFunc(s.tg.Calls(from), func(c telegram.Call) bool { return c.Method == "answerCallbackQuery" })
	if n := 1 + len(sent) + len(s.panel.made()) - asked; n > 11 {
		s.t.Errorf("%s: %d calls for an update: %v, %v", data, n, sent, s.panel.made()[asked:])
	}
	return screen.Str("text"), buttons(s.t, screen)
}

// The screens are those of the bot of 2.x, in every state the rules of the admin make.
func TestSubscriptionAsBefore(t *testing.T) {
	const devicesFile, linkFile = "devices", "new-link"
	next := subNow.Add(24 * time.Hour)
	unbound := func(p *subPanel) { p.drop(1) }
	waiting := func(p *subPanel) {
		unbound(p)
		p.unbind = laterState(0, 1, 1, 24)
		p.unbind.NextAt = &next
	}
	rules := func(state api.UnbindState) func(*subPanel) {
		return func(p *subPanel) { unbound(p); p.unbind = state }
	}
	never := laterState(2, 3, 7, 0)
	never.Returns, never.ReturnHours = returnsByAdmin, nil
	atOnce := laterState(4, 5, 10, 0)
	atOnce.Returns = "at_once"
	noLimit := laterState(0, 0, 1, 24)
	noLimit.Left, noLimit.Limit = nil, nil
	reissued := func(p *subPanel) {
		p.account.Subscriptions[0].Vars["devices"] = "0 из 3"
		p.reissue.NextAt = &next
	}
	linkOff := func(p *subPanel) { reissued(p); p.reissue = api.ReissueState{} }
	for _, c := range []struct {
		data, file, step string
		given            func(*subPanel)
	}{
		{"s", "menu", "active: the subscription", nil},
		{"s", "menu", "out of traffic, its group too: the subscription", func(p *subPanel) {
			sub := &p.account.Subscriptions[0]
			sub.Name, sub.Pools[0].Used, sub.Pools[0].Exhausted = new("Egor"), 50<<30, true
			sub.Vars["state"], sub.Vars["traffic"], sub.Vars["devices"] = bottext.Words("ru").StateLimited, "150 ГБ из 150 ГБ", "0 из 3"
		}},
		{"s", "menu", "no end, a limit of devices online: the subscription", func(p *subPanel) {
			sub := &p.account.Subscriptions[0]
			sub.Name, sub.Pools, p.offers[offerPackage] = new("Zoya"), nil, nil
			sub.Vars = map[string]string{"state": sub.Vars["state"], "term": "бессрочно", "traffic": "5 ГБ, без лимита", "devices": "до 5 одновременно"}
		}},
		{"c", "menu", "how to connect", nil},
		{"c", "custom-menu", "how to connect without the Mini App", func(p *subPanel) { p.cfg.MiniApp = false }},
		{"w", "menu", "which one to show", (*subPanel).second},
		{"u:11", "menu", "the other one", (*subPanel).second},
		{"u:1", "menu", "somebody else's subscription", func(p *subPanel) { p.second(); p.account.Current = new(int64(11)) }},
		{"p:c3", "custom-menu", "a page", func(p *subPanel) {
			p.account.Subscriptions[0].Vars["left"] = "118 ГБ"
			p.cfg.Menu = append(p.cfg.Menu, MenuButton{ID: "c3", Action: "page", Text: "Rules", On: true,
				Page: "<b>Rules of {brand}</b>\n\nHello, <b>{name}</b>: <i>{left}</i> left.\n<a href=\"https://example.com/rules\">The site</a>"})
		}},

		{"d", devicesFile, "three devices", nil},
		{"dc:2", devicesFile, "unbinding asks", nil},
		{"dc:3", devicesFile, "a place shared by the apps without an id", nil},
		{"du:3", devicesFile, "the panel fails to unbind", func(p *subPanel) { p.refuse = errors.New("the panel restarts") }},
		{"dc:2", devicesFile, "a confirmation past the limit", waiting},
		{"du:2", devicesFile, "an unbind past the limit", func(p *subPanel) { waiting(p); p.refuse = refusedBy(refusedUnbindCooldown) }},
		{"d", devicesFile, "the list past the limit", waiting},
		{"du:99", devicesFile, "a device that is not there", waiting},
		{"d", devicesFile, "its list", rules(never)},
		{"dc:2", devicesFile, "its question", rules(never)},
		{"d", devicesFile, "a month's limit, five hours to return", rules(laterState(4, 5, 30, 5))},
		{"dc:2", devicesFile, "its question then", rules(laterState(4, 5, 30, 5))},
		{"d", devicesFile, "ten days' limit, a return at once", rules(atOnce)},
		{"dc:2", devicesFile, "its question at last", rules(atOnce)},
		{"d", devicesFile, "no limit", rules(noLimit)},
		{"d", devicesFile, "its list has no buttons", rules(api.UnbindState{})},
		{"du:2", devicesFile, "a tap that is late", func(p *subPanel) { rules(api.UnbindState{})(p); p.refuse = refusedBy(refusedUnbindOff) }},
		{"d", devicesFile, "the limit counts the devices online", func(p *subPanel) {
			sub := &p.account.Subscriptions[0]
			p.unbind, sub.DeviceMode, sub.Vars["devices"] = api.UnbindState{}, modeOnline, "до 5 одновременно"
			sub.Devices = []api.AccountDevice{{ID: 4, Os: new("iOS"), OsVersion: new("18.2"), App: new("Streisand"), LastSeenAt: subNow.Add(-30 * time.Hour)},
				{ID: 5, LastSeenAt: subNow.Add(-240 * time.Hour)}}
		}},
		{"d", devicesFile, "no devices yet", func(p *subPanel) {
			p.account.Subscriptions[0].Devices, p.account.Subscriptions[0].Vars["devices"] = nil, "0 из 3"
		}},
		{"d", devicesFile, "the limit is of addresses", func(p *subPanel) {
			p.service.DeviceBinding = false
			p.account.Subscriptions[0].DeviceLimit, p.account.Subscriptions[0].Vars["devices"] = new(int64(3)), "0 из 3"
		}},

		{"rl", linkFile, "a new link asks", nil},
		{"rn:1", linkFile, "the panel fails", func(p *subPanel) { p.refuse = errors.New("the panel restarts") }},
		{"rn:1", linkFile, "the panel says only that the limit is reached", func(p *subPanel) { p.refuse = refusedBy(refusedReissueCooldown) }},
		{"rn:1", linkFile, "the new link", nil},
		{"s", linkFile, "the limit is on the subscription's screen", reissued},
		{"rl", linkFile, "a question that is late", reissued},
		{"rn:1", linkFile, "a tap that is late", func(p *subPanel) { reissued(p); p.refuse = refusedBy(refusedReissueCooldown) }},
		{"s", linkFile, "the screen without the button", linkOff},
		{"rl", linkFile, "the question when it is off", linkOff},
		{"rn:1", linkFile, "the tap when it is off", func(p *subPanel) { linkOff(p); p.refuse = refusedBy(refusedReissueOff) }},
	} {
		t.Run(c.step, func(t *testing.T) {
			s, p := subStage(t)
			menu := s.menu()
			if c.given != nil {
				s.panel.set(func() { c.given(p) })
			}
			text, keyboard := s.after(menu, c.data)
			wantText, wantKeyboard := snapshot(t, c.file, c.step)
			// What the bot of 3.x has besides.
			keyboard = strings.Replace(keyboard, bottext.Words("ru").CopyLink+" > \n", "", 1)
			if text != wantText {
				t.Errorf("the text is\n%s\nwant\n%s", text, wantText)
			}
			if keyboard != wantKeyboard {
				t.Errorf("the buttons are\n%s\nwant\n%s", keyboard, wantKeyboard)
			}
		})
	}
}

// What a tap asks of the panel, and the screen it leads to: only what is the account's is touched.
func TestSubscriptionActions(t *testing.T) {
	const menuText, subText = "Mikan VPN · ", "<b>Подписка «"
	notFound := &api.Error{Status: http.StatusNotFound, Code: string(addonauth.CodeObjectDenied)}
	for _, c := range []struct {
		name, data string
		given      func(*subPanel)
		asked      string // of the panel, "" for nothing
		text       string // a part of the screen
	}{
		{"unbinds", "du:1", nil, "unbind 1 1", "✅ «Pixel 9» отвязано.\n\n<b>Устройства</b> · 2 из 3"},
		{"a device gone meanwhile", "du:1", func(p *subPanel) { p.refuse = notFound }, "unbind 1 1", "<b>Устройства</b>"},
		{"the shared place by its id", "du:3", nil, "unbind 1 3", "✅ «Приложения без ID устройства» отвязано."},
		{"a name is no id", "du:Приложения без ID устройства", nil, "", "<b>Устройства</b>"},
		{"a new link of a subscription not shown", "rn:11", (*subPanel).second, "reissue 11, current 11", "✅ Новая ссылка готова. Старая больше не работает: добавьте новую в приложения."},
		{"a new link of another's", "rn:2", nil, "", menuText},
		{"a subscription moved away meanwhile", "rn:1", func(p *subPanel) { p.refuse = refusedBy(refusedNotYours) }, "reissue 1", menuText},
		{"removes the one shown", "rm", (*subPanel).second, "unlink 10", "Мы спросили вас отдельным сообщением, убрать ли подписку «Lev at home». Ждём ваш ответ.\n\n" + subText},
		{"the yes of 2.x", "rd:11", (*subPanel).second, "unlink 11", "убрать ли подписку «Lev&#39;s *parents*»"},
		{"the yes to another's", "rd:1", (*subPanel).second, "", menuText},
		{"not removed", "rm", func(p *subPanel) { p.refuse = errors.New("the panel restarts") }, "unlink 1", bottext.Words("ru").TryAgain + "\n\n" + subText},
		{"nothing to remove", "rm", func(p *subPanel) { p.account.Subscriptions, p.account.Current = nil, nil }, "", "Это бот Mikan VPN."},
		{"not switched", "u:11", func(p *subPanel) { p.second(); p.refuse = errors.New("the panel restarts") }, "current 11", bottext.Words("ru").TryAgain},
		{"a page that is off", "p:c3", func(p *subPanel) {
			p.cfg.Menu = append(p.cfg.Menu, MenuButton{ID: "c3", Action: "page", Text: "Rules", Page: "Rules"})
		}, "", menuText},
		{"a page that is gone", "p:c9", nil, "", menuText},
		{"no rules of a link", "s", func(p *subPanel) { p.stateErr = errors.New("the panel restarts") }, "", subText},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, p := subStage(t)
			menu := s.menu()
			if c.given != nil {
				s.panel.set(func() { c.given(p) })
			}
			from := len(s.panel.made())
			text, _ := s.after(menu, c.data)
			if !strings.Contains(text, c.text) {
				t.Errorf("the screen is\n%s\nwant %q in it", text, c.text)
			}
			asked := slices.DeleteFunc(s.panel.made()[from:], func(call string) bool {
				what, _, _ := strings.Cut(call, " ")
				return !slices.Contains([]string{"unbind", "reissue", "unlink", "current"}, what)
			})
			if got := strings.Join(asked, ", "); got != c.asked {
				t.Errorf("the panel is asked for %q, want %q", got, c.asked)
			}
		})
	}
}

// The link is the panel's to put in: the bot has a placeholder of it, to read and to copy.
func TestLinkIsAPlaceholder(t *testing.T) {
	s, _ := subStage(t)
	menu, from := s.menu(), s.tg.Count()
	s.press(menu, "c")
	kb, _ := json.Marshal(s.done(from, "editMessageText", 1)[0].Body["reply_markup"])
	if want := `"copy_text":{"text":"{{mikan:sub_link:1}}"}`; !strings.Contains(string(kb), want) {
		t.Errorf("the buttons are %s, want %s", kb, want)
	}
}

// A page the panel refuses for its link leads to the menu, and the card names it.
func TestRefusedPage(t *testing.T) {
	s, _ := subStage(t)
	menu := s.menu()
	s.panel.set(func() {
		s.panel.cfg.Menu = append(s.panel.cfg.Menu, MenuButton{ID: "c3", Action: "page", Text: "Rules", On: true, Page: "https://evil.dev"})
	})
	s.tg.Refuse("editMessageText", linkDenied, 1)
	if text, _ := s.after(menu, "p:c3"); !strings.HasPrefix(text, "Mikan VPN · Anna") {
		t.Errorf("the screen is %q", text)
	}
	if got := s.card.is(); got != "degraded bot_text.page.c3" {
		t.Errorf("the card has %s", got)
	}
}

// Names are text wherever they show: no tag, no placeholder.
func TestNamesStayText(t *testing.T) {
	s, p := subStage(t)
	menu := s.menu()
	const evil = "<b>{{mikan:sub_link}}"
	s.panel.set(func() {
		sub := &p.account.Subscriptions[0]
		sub.Name, sub.Pools[0].Name, sub.Devices[0].Name = new(evil), evil, new(evil)
	})
	for _, data := range []string{"s", "d", "dc:1", "rl", "w", "rm", "du:1"} {
		text, keyboard := s.after(menu, data)
		if strings.Contains(text, "<b>{") || strings.Contains(text+keyboard, "{{") {
			t.Errorf("%s: a name is markup or a placeholder in\n%s\n%s", data, text, keyboard)
		}
	}
}
