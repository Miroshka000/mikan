package account_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/botpanel"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/tgapi"
)

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	_, err := w.st.DB.ExecContext(w.ctx, query, args...)
	must(w.t, err)
}

func (w *world) account(expand ...string) account.Account {
	w.t.Helper()
	a, err := w.s.Account(w.ctx, buyer, expand)
	must(w.t, err)
	return a
}

// group is a server group of one server.
func (w *world) group(name string) int64 {
	w.t.Helper()
	p, err := w.st.Q.CreateTrafficPool(w.ctx, db.CreateTrafficPoolParams{Name: name, CreatedAt: 1})
	must(w.t, err)
	w.exec(`INSERT INTO inbounds (node_id, name, preset, port, pool_id, created_at, updated_at) SELECT min(id), $1, 'custom', '8443', $2, 1, 1 FROM nodes`, name, p.ID)
	return p.ID
}

// used gives u two devices, one of them the shared place, a group that ran out, one it has nothing
// to do with, and a package; what of it no addon may see is marked «private».
func (w *world) used(u db.User) {
	w.t.Helper()
	w.exec(`UPDATE users SET used_down = 7, contact = 'private-contact', note = 'private-note' WHERE id = $1`, u.ID)
	w.exec(`INSERT INTO bound_devices (user_id, hwid, slot_id, name, model, os, os_version, app, last_ip, created_at, last_seen)
		VALUES ($1, 'private-hwid', $2, 'Мой телефон', 'iPhone 15', 'iOS', '18.1', 'Happ', '198.51.100.7', 1, 50), ($1, '', $2, '', '', '', '', 'v2rayN', '198.51.100.8', 2, 60)`, u.ID, u.SlotID)
	w.exec(`INSERT INTO slot_traffic (slot_id, up, down) VALUES ($1, 3, 4) ON CONFLICT (slot_id) DO UPDATE SET up = 3, down = 4`, u.SlotID)
	own, main := w.group("own "+strconv.FormatInt(u.ID, 10)), w.group("main "+strconv.FormatInt(u.ID, 10))
	w.exec(`INSERT INTO user_pools (user_id, pool_id, mode, traffic_limit, used_up, used_down) VALUES ($1, $2, 'own', 10, 5, 6), ($1, $3, 'main', NULL, 1, 1)`, u.ID, own, main)
	must(w.t, w.st.Tx(w.ctx, func(q *db.Queries) error {
		_, err := domain.GrantTx(w.ctx, q, u, domain.GrantOf(w.pack, 0), w.now)
		return err
	}))
}

// The screen of an account holds what the bot of the panel shows on the same rows, and nothing of a
// subscription that is not the subscriber's to see.
func TestAccountTellsWhatTheBotDoes(t *testing.T) {
	w := newWorld(t)
	first, second := w.subscription(buyer, w.plan), w.subscription(buyer, w.other)
	w.subscription(stranger, w.plan)
	w.used(second)
	w.exec(`UPDATE users SET status = 'disabled', device_mode = 'online', traffic_limit = NULL WHERE id = $1`, first.ID)
	w.exec(`INSERT INTO tg_chats (tg_id, menu_msg_id, current, created_at, updated_at) VALUES ($1, 991, $2, 1, 1)`, buyer, second.ID)

	a := w.account(account.Sections...)
	if a.Lang != "ru" || a.Current == nil || *a.Current != second.ID || a.MenuMessageID == nil || *a.MenuMessageID != 991 || len(a.Subscriptions) != 2 {
		t.Fatalf("the account: %+v", a)
	}
	off := a.Subscriptions[0]
	if off.User != first.ID || off.State != "off" || off.DeviceMode != "online" || off.Traffic.Limit != nil || off.Traffic.Left != nil || off.Devices == nil || off.Pools == nil {
		t.Errorf("the one turned off: %+v", off)
	}
	local := &botpanel.Local{Store: w.st, Settings: w.set, Billing: w.billing, SubBase: func(context.Context) string { return "" }}
	words := bottext.Words("ru")
	for _, s := range a.Subscriptions {
		u, err := local.User(w.ctx, s.User)
		must(t, err)
		vars := w.botVars(local, words, u)
		delete(vars, "name")
		vars["tariff"] = s.Tariff
		if s.Tariff == "" || !maps.Equal(s.Vars, vars) {
			t.Errorf("subscription %d: %v, the bot has %v", s.User, s.Vars, vars)
		}
		bound, err := local.Devices(w.ctx, s.User)
		must(t, err)
		traffic, err := local.DeviceTraffic(w.ctx, s.User)
		must(t, err)
		want := []account.AccountDevice{}
		for _, d := range bound {
			want = append(want, account.AccountDevice{ID: d.ID, Name: d.Name, Model: d.Model, OS: d.Os, OSVersion: d.OsVersion, App: d.App, Shared: d.Hwid == "",
				Traffic: traffic[d.ID], LastSeenAt: model.Time(d.LastSeen)})
		}
		if !reflect.DeepEqual(s.Devices, want) || s.DeviceCount != int64(len(want)) {
			t.Errorf("the devices of %d: %+v, the bot has %+v", s.User, s.Devices, want)
		}
	}
	if pools := a.Subscriptions[1].Pools; len(pools) != 1 || pools[0].Used != 11 || pools[0].Limit != 10 || !pools[0].Exhausted {
		t.Errorf("the groups with a limit of their own: %+v", pools)
	}
	if got := a.Subscriptions[1].Traffic; got.Packages != w.pack.Bytes || got.Used != 7 || *got.Left != *got.Limit-7+got.Packages {
		t.Errorf("the traffic: %+v", got)
	}
	raw, err := json.Marshal(a)
	must(t, err)
	for _, private := range []string{first.SubToken, second.SubToken, "private", "198.51.100"} {
		if strings.Contains(string(raw), private) {
			t.Errorf("the account holds %q", private)
		}
	}
}

// Only the sections asked for are there; devices and pools bring the subscriptions they stand in.
func TestAccountSections(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct {
		expand string
		want   string
	}{
		{"", ""},
		{"subscriptions", `,"subscriptions":[]`},
		{"devices", `,"subscriptions":[]`},
		{"offers", `,"offers":[`},
		{"balance", `,"balance":{"enabled":true,"amount":{"minor":0,"currency":"USD","exp":2},"topup_min":null,"topup_max":null}`},
		{"membership", `,"membership":{"required":false,"member":null,"url":null}`},
	} {
		raw, err := json.Marshal(w.account(c.expand))
		must(t, err)
		if want := `{"account":"","lang":"ru","current":null,"menu_message_id":null` + c.want; !strings.HasPrefix(string(raw), want) {
			t.Errorf("%q: %.300s, want %s", c.expand, raw, want)
		}
	}
	u := w.subscription(buyer, w.plan)
	raw, err := json.Marshal(w.account("subscriptions"))
	must(t, err)
	if strings.Contains(string(raw), `"devices":[`) || strings.Contains(string(raw), `"pools"`) || !strings.Contains(string(raw), `"user":`+strconv.FormatInt(u.ID, 10)) {
		t.Errorf("subscriptions alone: %s", raw)
	}
}

// accountQueries is the most queries an account with every section but the offers takes, and
// offersQueries what the offers add: billing reads the shop anew for each of its answers, and the
// payment addons with it.
const (
	accountQueries = 15
	offersQueries  = 16
)

// The whole screen takes as many queries for five subscriptions as for one, and for any number of
// payment addons.
func TestAccountReadsInConstantQueries(t *testing.T) {
	w := newWorld(t)
	traced, trace, err := storetest.WithTrace(w.ctx, w.st)
	must(t, err)
	t.Cleanup(func() { traced.Close() })
	v3 := w.adaptersV3()
	w.billing = billing.New(billing.Deps{Store: traced, Settings: settings.New(traced.Q), Users: w.users, Now: w.clock, MaxLinks: model.MaxLinks, Methods: v3})
	s := w.service(traced)
	count := func(sections ...string) int {
		t.Helper()
		a, err := s.Account(w.ctx, buyer, sections)
		must(t, err)
		for _, sub := range a.Subscriptions {
			if len(sub.Devices) != 2 || len(sub.Pools) != 1 {
				t.Fatalf("subscription %d: %d devices, %d groups", sub.User, len(sub.Devices), len(sub.Pools))
			}
		}
		_, queries := trace.Take()
		return len(queries) + v3.takeReads()
	}
	w.used(w.subscription(buyer, w.plan))
	one := count(account.Sections...)
	for range model.MaxLinks - 1 {
		w.used(w.subscription(buyer, w.plan))
	}
	many := count(account.Sections...)
	noOffers := count(account.SectionSubscriptions, account.SectionBalance, account.SectionMembership, account.SectionDevices, account.SectionPools)
	v3.methods = v3.methods[:1]
	if oneMethod := count(account.Sections...); oneMethod != many {
		t.Errorf("%d queries with one payment addon, %d with more", oneMethod, many)
	}
	if one != many || noOffers > accountQueries || many-noOffers > offersQueries {
		t.Errorf("%d queries for one subscription, %d for %d, %d without the offers", one, many, model.MaxLinks, noOffers)
	}
}

// A subscription transferred between two calls is no more the account's.
func TestTransferredSubscriptionIsGone(t *testing.T) {
	w := newWorld(t)
	u := w.subscription(buyer, w.plan)
	if got, err := w.s.Owned(w.ctx, buyer, u.ID); err != nil || got.ID != u.ID || len(w.account("subscriptions").Subscriptions) != 1 {
		t.Fatalf("before: %d %v", got.ID, err)
	}
	w.exec(`UPDATE tg_links SET tg_id = $1 WHERE user_id = $2`, stranger, u.ID)
	if a := w.account("subscriptions"); len(a.Subscriptions) != 0 || a.Current != nil {
		t.Errorf("after: %+v", a)
	}
	for _, id := range []int64{u.ID, 1 << 40} {
		if _, err := w.s.Owned(w.ctx, buyer, id); !errors.Is(err, account.ErrNotFound) {
			t.Errorf("subscription %d: %v", id, err)
		}
	}
}

func TestBalance(t *testing.T) {
	w := newWorld(t)
	w.configure(func(c *billing.Config) { c.Balance.Min = 100 })
	for i := range 5 {
		w.exec(`INSERT INTO balance_ops (tg_id, amount, kind, note, created_at) VALUES ($1, $2, 'spend', 'Месяц', $3), ($4, 1, 'topup', '', 1)`, buyer, -100-i, 10+i, stranger)
	}
	w.exec(`INSERT INTO balances (tg_id, amount, updated_at) VALUES ($1, 500, 1)`, buyer)
	b, err := w.s.Balance(w.ctx, buyer)
	must(t, err)
	if b.Amount.Minor != 500 || b.TopupMin == nil || b.TopupMin.Minor != 100 || b.TopupMax != nil {
		t.Errorf("the balance: %+v", b)
	}
	var seen []int64
	for before, pages := int64(0), 0; ; pages++ {
		page, next, err := w.s.History(w.ctx, buyer, before, 2)
		must(t, err)
		for _, e := range page {
			seen = append(seen, e.Amount.Minor)
			if e.Kind != "spend" || e.Note != "Месяц" || e.Amount.Currency != "USD" {
				t.Errorf("an entry: %+v", e)
			}
		}
		if next == 0 {
			if pages != 2 {
				t.Errorf("%d pages", pages+1)
			}
			break
		}
		before = next
	}
	if !reflect.DeepEqual(seen, []int64{-104, -103, -102, -101, -100}) {
		t.Errorf("the history: %v", seen)
	}

	if d, err := w.s.Draft(w.ctx, buyer); err != nil || d != nil {
		t.Errorf("no top-up: %+v %v", d, err)
	}
	_, err = w.billing.StartTopup(w.ctx, buyer, 0)
	must(t, err)
	if d, err := w.s.Draft(w.ctx, buyer); err != nil || d == nil || d.Amount != nil || d.Details != "card" || d.Status != "draft" {
		t.Errorf("a top-up without its amount: %+v %v", d, err)
	}
	if d, err := w.s.Draft(w.ctx, stranger); err != nil || d != nil {
		t.Errorf("another's top-up: %+v %v", d, err)
	}

	w.configure(func(c *billing.Config) { c.Balance.Enabled = false })
	b, err = w.s.Balance(w.ctx, buyer)
	must(t, err)
	raw, err := json.Marshal(b)
	must(t, err)
	page, next, err := w.s.History(w.ctx, buyer, 0, 2)
	must(t, err)
	d, err := w.s.Draft(w.ctx, buyer)
	must(t, err)
	if string(raw) != `{"enabled":false}` || len(page) != 0 || next != 0 || d != nil {
		t.Errorf("a balance that is off: %s, %v, %+v", raw, page, d)
	}
}

func TestUserStates(t *testing.T) {
	w := newWorld(t)
	u := w.subscription(buyer, w.plan)
	w.used(u)
	left, err := w.s.GrantsLeft(w.ctx, u.ID)
	must(t, err)
	if left.Main != w.pack.Bytes || len(left.Pools) != 1 || left.Pools[0].Left != 0 {
		t.Errorf("the packages: %+v", left)
	}
	w.exec(`INSERT INTO device_unbinds (user_id, at) VALUES ($1, $2)`, u.ID, w.now.Unix()-60)
	next := w.now.Add(24*time.Hour - time.Minute).Format(time.RFC3339)
	for _, c := range []struct {
		rules *domain.UnbindRules
		want  string
	}{
		{nil, `{"enabled":true,"limit":1,"days":1,"left":0,"next_at":"` + next + `","returns":"later","return_hours":24}`},
		{&domain.UnbindRules{Days: 7}, `{"enabled":true,"limit":null,"days":7,"left":null,"next_at":null,"returns":"at_once","return_hours":null}`},
		{&domain.UnbindRules{Off: true, Limit: 2, Days: 7, ReturnHours: domain.ReturnNever}, `{"enabled":false,"limit":2,"days":7,"left":0,"next_at":null,"returns":"by_admin","return_hours":null}`},
	} {
		if c.rules != nil {
			w.save("device_unbind", c.rules)
		}
		st, err := w.s.UnbindState(w.ctx, u.ID)
		must(t, err)
		if raw, _ := json.Marshal(st); string(raw) != c.want {
			t.Errorf("unbinding: %s, want %s", raw, c.want)
		}
	}
	w.save("link_reissue", domain.ReissueRules{Limit: 2, Days: 7})
	w.exec(`INSERT INTO link_reissues (user_id, at) VALUES ($1, $2)`, u.ID, w.now.Unix()-60)
	st, err := w.s.ReissueState(w.ctx, u.ID)
	must(t, err)
	if raw, _ := json.Marshal(st); string(raw) != `{"enabled":true,"limit":2,"days":7,"left":1,"next_at":null}` {
		t.Errorf("a new link: %s", raw)
	}
	for name, ask := range map[string]func() error{
		"grants":  func() error { _, err := w.s.GrantsLeft(w.ctx, 1<<40); return err },
		"unbind":  func() error { _, err := w.s.UnbindState(w.ctx, 1<<40); return err },
		"reissue": func() error { _, err := w.s.ReissueState(w.ctx, 1<<40); return err },
	} {
		if err := ask(); !errors.Is(err, account.ErrNotFound) {
			t.Errorf("%s of no subscription: %v", name, err)
		}
	}
}

// askedChannel is a channel that counts what is asked of it.
type askedChannel struct {
	tgapi.Channel
	in    bool
	seen  bool // the gateway remembers the account in it
	err   error
	asked int
	hold  chan struct{}
}

func (c *askedChannel) ChannelConfig(context.Context) tgapi.Channel { return c.Channel }

func (c *askedChannel) Seen(chat string, tgID int64) bool {
	return c.seen && chat == c.Chat && tgID == buyer
}

func (c *askedChannel) Member(ctx context.Context, chat string, tgID int64, fresh bool) (bool, error) {
	if _, bounded := ctx.Deadline(); !bounded || !fresh || chat != c.Chat || tgID != buyer {
		return false, errors.New("asked otherwise")
	}
	if c.hold != nil {
		<-c.hold
	}
	c.asked++
	return c.in, c.err
}

// Telegram is asked once in three seconds for an account, a trouble of its is no refusal, and two taps
// at once wait for one answer.
func TestMembership(t *testing.T) {
	w := newWorld(t)
	ch := &askedChannel{Channel: tgapi.Channel{Required: true, Chat: "@acme_news"}}
	s := w.serviceOf(w.st, ch)
	tell := func(fresh bool) string {
		t.Helper()
		raw, err := json.Marshal(s.Member(w.ctx, buyer, fresh))
		must(t, err)
		return string(raw)
	}
	const url = `"url":"https://t.me/acme_news"}`
	want := func(what, got, member string) {
		t.Helper()
		if got != `{"required":true,"member":`+member+`,`+url {
			t.Errorf("%s: %s", what, got)
		}
	}
	want("not in it", tell(true), "false")
	ch.in = true
	want("a tap at once", tell(true), "false")
	want("the screen at once", tell(false), "false")
	w.now = w.now.Add(3 * time.Second)
	want("three seconds later", tell(true), "true")
	if ch.asked != 2 {
		t.Errorf("asked %d times", ch.asked)
	}
	w.now, ch.seen, ch.in = w.now.Add(3*time.Second), true, false
	want("by what the gateway remembers", tell(false), "true")
	want("past it", tell(true), "false")
	if ch.asked != 3 {
		t.Errorf("asked %d times", ch.asked)
	}
	ch.seen = false
	w.now, ch.err = w.now.Add(time.Minute), errors.New("no answer")
	want("Telegram is silent", tell(true), "null")

	w.now, ch.err, ch.in, ch.hold, ch.asked = w.now.Add(time.Minute), nil, true, make(chan struct{}), 0
	told := make(chan string, 2)
	for range 2 {
		go func() { raw, _ := json.Marshal(s.Member(w.ctx, buyer, true)); told <- string(raw) }()
	}
	close(ch.hold)
	want("the first of two", <-told, "true")
	want("the second of two", <-told, "true")
	if ch.asked != 1 {
		t.Errorf("two taps at once asked %d times", ch.asked)
	}
	ch.Channel = tgapi.Channel{}
	if got := tell(false); got != `{"required":false,"member":null,"url":null}` {
		t.Errorf("no channel: %s", got)
	}
}

// However an addon asks of an account that is not in the channel, or that Telegram does not tell of,
// Telegram is asked once.
func TestTelegramIsNotAskedAtTheAddonsRate(t *testing.T) {
	for name, silence := range map[string]error{"not in it": nil, "no answer": errors.New("no answer")} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			ch := &askedChannel{Channel: tgapi.Channel{Required: true, Chat: "@acme_news"}, err: silence}
			s := w.serviceOf(w.st, ch)
			for range 20 {
				s.Member(w.ctx, buyer, false)
				_, err := s.Account(w.ctx, buyer, []string{account.SectionMembership})
				must(t, err)
				if _, err := s.FreePlan(w.ctx, buyer); err == nil && silence == nil {
					t.Fatal("the free plan is given outside the channel")
				}
			}
			if ch.asked != 1 {
				t.Errorf("Telegram was asked %d times", ch.asked)
			}
		})
	}
}
