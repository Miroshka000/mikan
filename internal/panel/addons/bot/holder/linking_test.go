package holder

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tglink"
	"mikan/internal/tgapi"
)

const (
	other    = 556
	subHost  = "vpn.example.com"
	subURL   = "https://" + subHost + "/sub/"
	oldToken = "k3Lm9PqRs2TuVw4x"
)

// owners stands in for the part that asks the owner of a subscription.
type owners struct {
	answer LinkResult
	asked  int
}

func (o *owners) Ask(_ context.Context, user, owner, to int64) (LinkResult, error) {
	if user != 1042 || owner != account || to != other {
		return "", fmt.Errorf("asked about %d of %d for %d", user, owner, to)
	}
	o.asked++
	return o.answer, nil
}

type noChanges struct{}

func (noChanges) SlotsChanged()    {}
func (noChanges) PoliciesChanged() {}

// linking plugs the panel's own linker in, over codes signed with linkSecret.
func (w *world) linking(o Owners) {
	w.t.Helper()
	w.setting(settings.KeyPublicHost, subHost)
	w.setting(settings.KeySubPath, "sub")
	w.setting(settings.KeyLegacySubPath, "api/sub")
	w.setting(tgate.KeyBot, tgapi.User{ID: 1, Username: "Shop_bot"})
	w.exec(`INSERT INTO legacy_sub_tokens (token, user_id, source) VALUES ($1, 1042, 'remnawave')`, oldToken)
	for _, tg := range []int64{account, other} {
		w.exec(`INSERT INTO tg_chats (tg_id, created_at, updated_at) VALUES ($1, 1, 1)`, tg)
	}
	users := domain.NewUsers(w.st, domain.NewPool(w.st, w.clock), noChanges{}, w.clock)
	w.h.SetLinker(NewLinking(LinkingDeps{Q: w.st.Q, Settings: w.set, Owners: o, Now: w.clock,
		Links: tglink.New(tglink.Deps{Store: w.st, Settings: w.set, Users: users, Now: w.clock}),
		UserOfCode: func(_ context.Context, code string) (int64, error) {
			return tgate.ParseLinkCode(linkSecret, code, w.clock())
		}}))
}

// writes has tg send text and gives the update as the holder gets it, with its bytes.
func (w *world) writes(id, tg int64, text string) (given, string) {
	w.t.Helper()
	w.comes(message(id, tg, fmt.Sprintf(`,"text":%q,"link_preview_options":{"url":%q}`, text, text)))
	raw, err := w.h.Poll(w.ctx, principal("subs"), PollQuery{Offset: id})
	if err != nil || len(raw) != 1 {
		w.t.Fatalf("%d updates, %v", len(raw), err)
	}
	return w.read(raw)[0], string(raw[0])
}

func (w *world) owner() (tg int64) {
	w.t.Helper()
	return w.count(`SELECT COALESCE(max(tg_id), 0) FROM tg_links WHERE user_id = 1042`)
}

// What a message with a code or an address does and what is left of it for the holder.
func TestLinkingMessages(t *testing.T) {
	w := newWorld(t)
	w.linking(nil)
	code := tgate.LinkCode(linkSecret, 1042, w.clock())
	forged := strings.Repeat("a", 38)
	foreign := "https://shop.example.org/item/1"
	linked, invalid := &Link{Result: Linked, User: 1042}, &Link{Result: Invalid}
	for i, c := range []struct {
		text, want string // want "": as it was sent
		link       *Link
	}{
		{"/start " + code, "/start", linked},
		{"https://t.me/shop_bot?start=" + code, "/start", linked},
		{"t.me/Shop_bot?start=" + code, "/start", linked},
		{subURL + subToken, "/start", linked},
		{"<" + subURL + subToken + "/info>.", "/start", linked},
		{"https://old.example.com/api/sub/" + oldToken + "/mihomo", "/start", linked},
		{"не работает, помогите " + subURL + subToken + ", спасибо", "не работает, помогите {{mikan:sub_link}}, спасибо", linked},
		{foreign + " " + subURL + subToken, "/start", linked},
		{"/start " + forged, "/start", invalid},
		{"t.me/shop_bot?start=" + forged, "/start", invalid},
		{subURL + "Zz3dEf6hIj9kLm2nOp5qRs8t", "/start", invalid},
		{"/start c_x", "", nil},
		{"/start promo", "", nil},
		{"/start", "", nil},
		{"t.me/shop_bot?start=promo", "", nil},
		{"t.me/another_bot?start=" + forged, "", nil},
		{foreign, "", nil},
		{"https://shop.example.org/sub/Zz3dEf6hIj9kLm2nOp5qRs8t", "", nil},
		{"https://" + subHost + "/pay/1", "", nil},
		{"где моя подписка?", "", nil},
		// The fourth address is not looked at, and is cut out all the same.
		{strings.Repeat(foreign+" ", 3) + subURL + subToken, strings.Repeat(foreign+" ", 3) + "{{mikan:sub_link}}", nil},
	} {
		w.exec(`DELETE FROM tg_links`)
		got, raw := w.writes(int64(i+1), account, c.text)
		want := c.want
		if want == "" {
			want = c.text
		}
		if got.Message.Text != want {
			t.Errorf("%q came as %q, want %q", c.text, got.Message.Text, want)
		}
		if a, b := fmt.Sprint(got.Mikan.Link), fmt.Sprint(c.link); a != b {
			t.Errorf("%q: %s, want %s", c.text, a, b)
		}
		if w.owner() != 0 != (c.link != nil && c.link.Result == Linked) {
			t.Errorf("%q: the owner is %d", c.text, w.owner())
		}
		for _, secret := range []string{code, subToken, oldToken} {
			if strings.Contains(raw, secret) || strings.Contains(w.log.String(), secret) ||
				w.count(`SELECT count(*) FROM addon_updates WHERE position($1 IN body) > 0`, secret) != 0 {
				t.Errorf("%q: the secret is in the update, the buffer or the log", c.text)
			}
		}
	}
}

// A code is good for the account that came with it first, however it is written, until its term.
func TestLinkCodeIsOneAccounts(t *testing.T) {
	w := newWorld(t)
	o := &owners{answer: Asked}
	w.linking(o)
	code := tgate.LinkCode(linkSecret, 1042, w.clock())
	raw, err := base64.RawURLEncoding.DecodeString(code)
	if err != nil {
		t.Fatal(err)
	}
	// The same bytes in another form: the spare bits of the last letter are set.
	last := strings.IndexByte("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_", code[37])
	twin := code[:37] + string("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"[last|1])
	if b, err := base64.RawURLEncoding.DecodeString(twin); err != nil || twin == code || !bytes.Equal(b, raw) {
		t.Fatalf("%q is no other form of the code: %v", twin, err)
	}
	for i, c := range []struct {
		tg   int64
		code string
		want LinkResult
	}{{account, code, Linked}, {account, code, Already}, {other, code, Expired}, {other, twin, Expired}} {
		if got, _ := w.writes(int64(i+1), c.tg, "/start "+c.code); got.Mikan.Link == nil || got.Mikan.Link.Result != c.want {
			t.Errorf("%d: %d came with the code: %v, want %s", i, c.tg, got.Mikan.Link, c.want)
		}
	}
	if w.owner() != account || o.asked != 0 {
		t.Errorf("the owner is %d and was asked %d times", w.owner(), o.asked)
	}
	w.pass(tgate.LinkTTL + 1e9)
	if got, _ := w.writes(9, account, "/start "+code); got.Mikan.Link.Result != Expired {
		t.Errorf("past its term: %v", got.Mikan.Link)
	}
	if err := w.st.Q.PruneTgLinkUses(w.ctx, w.clock().Unix()); err != nil || w.count(`SELECT count(*) FROM tg_link_uses`) != 0 {
		t.Errorf("a code past its term is kept: %v", err)
	}
}

// Of two accounts with one code at once one gets the subscription, the other is told that it expired.
func TestLinkCodeAtOnce(t *testing.T) {
	w := newWorld(t)
	w.linking(nil)
	code := tgate.LinkCode(linkSecret, 1042, w.clock())
	var wg sync.WaitGroup
	for i, tg := range []int64{account, other} {
		up := w.parsed(message(int64(i+1), tg, fmt.Sprintf(`,"text":%q`, "/start "+code)))
		wg.Go(func() {
			if err := w.router.Update(w.ctx, up); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	results := map[LinkResult]int{}
	for _, u := range w.polled("subs", PollQuery{}) {
		results[u.Mikan.Link.Result]++
	}
	if results[Linked] != 1 || results[Expired] != 1 {
		t.Errorf("%v", results)
	}
}

// What comes of a subscription somebody owns, and past the limit of an account.
func TestLinkingOwned(t *testing.T) {
	w := newWorld(t)
	o := &owners{}
	w.linking(o)
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES (1042, $1, 1)`, account)
	id := int64(0)
	sent := func(want LinkResult, owner int64) {
		t.Helper()
		id++
		got, _ := w.writes(id, other, subURL+subToken)
		if l := got.Mikan.Link; l == nil || *l != (Link{Result: want, User: 1042}) || w.owner() != owner {
			t.Errorf("%v of the owner %d, want %s of %d", l, w.owner(), want, owner)
		}
	}
	for _, o.answer = range []LinkResult{Asked, Busy, Declined} {
		sent(o.answer, account)
	}
	w.exec(`INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) SELECT n, 'u', 'token' || n, 0, 0, 0 FROM generate_series(1, 5) n`)
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) SELECT n, $1, 1 FROM generate_series(1, 5) n`, other)
	sent(Limit, account)
	w.exec(`DELETE FROM tg_links WHERE tg_id = $1`, other)
	w.exec(`UPDATE tg_chats SET blocked = 1 WHERE tg_id = $1`, account)
	sent(Linked, other)
	if o.asked != 3 {
		t.Errorf("the owner was asked %d times", o.asked)
	}
}

// The rest of an update stays as it came, its numbers too.
func TestStartedKeepsTheRest(t *testing.T) {
	const raw = `{"update_id":1,"message":{"message_id":2,"date":12345678901234567890,"chat":{"id":555,"type":"private"},"from":{"id":555},"text":"x","entities":[{"type":"url","offset":0,"length":1}]}}`
	var up tgapi.Update
	if err := json.Unmarshal([]byte(raw), &up); err != nil {
		t.Fatal(err)
	}
	got, _, err := started(up, &Link{Result: Linked}, nil)
	if err != nil || got.Message.Text != bareStart || !strings.Contains(string(got.Raw), `"date":12345678901234567890`) ||
		len(got.Message.Entities) != 1 || got.Message.Entities[0].Type != "bot_command" {
		t.Errorf("%s, %v", got.Raw, err)
	}
}
