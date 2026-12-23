package botpanel

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/notices"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgbot"
	"mikan/internal/tgapi"
	"mikan/internal/tgtext"
	"mikan/test/fakes/telegram"
)

// The snapshots of what a subscriber sees in the bot: every screen, notice and refusal in both
// languages, as the calls of the Bot API that draw it. They are what the next bot is accepted
// by, and what holds the texts still while they move between packages. After a change that is
// meant, write them anew and read the diff:
//
//	go test ./internal/panel/botpanel/ -run TestScreens -update
var updateScreens = flag.Bool("update", false, "write the snapshots of the bot's screens (testdata/addons-v3/bot-golden) anew")

type (
	// scenario is a talk with the bot on a panel of its own, built from world.json.
	scenario struct {
		Name  string       `json:"-"` // the file's
		About string       `json:"about"`
		Steps []screenStep `json:"steps"`
	}
	// screenStep is one thing a person or the panel does and the calls the bot answers with.
	// They are sorted: calls to different chats, and a notice beside a menu, go in any order.
	screenStep struct {
		Name  string     `json:"name"`
		Given *given     `json:"given,omitempty"`
		In    input      `json:"in"`
		Told  []string   `json:"events,omitempty"` // the events the panel's feed told the bot of
		Calls []seenCall `json:"calls"`
	}
	// given is what changes on the panel before the step, and stays.
	given struct {
		Clock     string                      `json:"clock,omitempty"`      // passes, a time.Duration
		Bot       json.RawMessage             `json:"bot,omitempty"`        // over the world's bot, instead of an earlier one
		Billing   json.RawMessage             `json:"billing,omitempty"`    // over the world's billing, instead of an earlier one
		Settings  map[string]json.RawMessage  `json:"settings,omitempty"`   // by key, each whole
		State     map[int64]subscriptionState `json:"state,omitempty"`      // by subscription, each whole
		Online    []int64                     `json:"online,omitempty"`     // subscriptions whose limit counts the devices online
		Link      map[string][]int64          `json:"link,omitempty"`       // an account: the subscriptions it gets
		Channel   map[string]string           `json:"channel,omitempty"`    // an account: its status in the channel
		Blocked   map[string]bool             `json:"blocked,omitempty"`    // an account: whether it blocked the bot
		Balance   map[string]int64            `json:"balance,omitempty"`    // an account: what the admin adds or takes
		Describe  map[int64]string            `json:"describe,omitempty"`   // a tariff: its description
		OffSale   []int64                     `json:"off_sale,omitempty"`   // tariffs taken off sale
		NoPackage []int64                     `json:"no_package,omitempty"` // packages taken off sale
		// Refuse is an RPC method of the bot of 2.x and the code its next call gets, where the
		// panel would refuse for a change made between the button and the tap.
		Refuse map[string]string `json:"refuse,omitempty"`
	}
	// input is what happens: one of its fields besides From and Stale.
	input struct {
		From string `json:"from,omitempty"` // the account
		// Text is a message. {{link_code:<id>}} in it is the code of the subscription's page,
		// {{mikan:sub_link:<id>}} the subscription's address.
		Text string `json:"text,omitempty"`
		// Press is a button's data, under the newest message of the chat that has the button.
		// Stale is written by the runner: no message has it any more, and the tap comes from
		// under the menu, as from a message drawn before.
		Press string `json:"press,omitempty"`
		Stale bool   `json:"stale,omitempty"`
		Photo bool   `json:"photo,omitempty"` // a picture
		Pay   bool   `json:"pay,omitempty"`   // the newest invoice in Stars is paid
		// Refund is the account's last payment given back, by "telegram" or by the "admin".
		Refund    string    `json:"refund,omitempty"`
		Decide    *decision `json:"decide,omitempty"`    // the admin on the account's top-up
		Started   bool      `json:"started,omitempty"`   // the bot starts
		Notify    bool      `json:"notify,omitempty"`    // the panel's round of notices
		Reissued  int64     `json:"reissued,omitempty"`  // the admin gives the subscription a new link and tells its owner
		Broadcast string    `json:"broadcast,omitempty"` // the admin's text to everyone
		Event     *fedEvent `json:"event,omitempty"`     // written to the feed as it is
	}
	fedEvent struct {
		Type   string          `json:"type"`
		UserID int64           `json:"user_id,omitempty"`
		TgID   int64           `json:"tg_id,omitempty"`
		Data   json.RawMessage `json:"data"`
	}
	decision struct {
		Approve bool   `json:"approve"`
		Reason  string `json:"reason,omitempty"`
	}
	// seenCall is a call of the Bot API as the subscriber sees it.
	seenCall struct {
		Method string `json:"method"`
		Chat   string `json:"chat,omitempty"` // the account
		// Message is what the call is about: "pressed" (the message with the button), "incoming"
		// (the person's own) or "menu" (the menu there was before the step).
		Message string `json:"message,omitempty"`
		// Text is HTML. A subscription's link in it is {{mikan:sub_link:<id>}}, an invoice's
		// {{pay_url:<adapter>}}, or {{pay_url:stars}}.
		Text     string           `json:"text,omitempty"`
		Keyboard [][]screenButton `json:"keyboard,omitempty"`
		Silent   bool             `json:"silent,omitempty"`
		Other    map[string]any   `json:"other,omitempty"` // every other parameter
		Refused  string           `json:"refused,omitempty"`
	}
	screenButton = map[string]any
)

// patience is how long a step may take: a bot that hangs fails the test instead of holding it.
const patience = 20 * time.Second

func TestScreens(t *testing.T) {
	world := readWorld(t)
	for _, lang := range []string{"ru", "en"} {
		for _, sc := range scenarios() {
			t.Run(lang+"/"+sc.Name, func(t *testing.T) {
				t.Parallel()
				s := newStage(t, world, lang)
				for i := range sc.Steps {
					s.step(&sc.Steps[i])
				}
				if unknown := s.tg.Unknown(); len(unknown) > 0 {
					t.Fatalf("methods the fake Telegram does not know: %v", unknown)
				}
				compareScreens(t, filepath.Join(screensDir, lang, sc.Name+".json"), encodeScreens(t, sc))
			})
		}
	}
}

// flat is an object without objects in it, on lines of its own: a button. The strings of JSON
// have no line ends, so only the space between its tokens goes.
var flat = regexp.MustCompile(`\{\n[^{}\[\]]*\n\s*\}`)

var lineEnds = regexp.MustCompile(`\n\s*`)

// encodeScreens writes a scenario to read and to diff: a button on a line.
func encodeScreens(t *testing.T, sc scenario) []byte {
	t.Helper()
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(sc); err != nil {
		t.Fatal(err)
	}
	return flat.ReplaceAllFunc(b.Bytes(), func(object []byte) []byte {
		inner := bytes.TrimSpace(object[1 : len(object)-1])
		return slices.Concat([]byte("{"), lineEnds.ReplaceAll(inner, []byte(" ")), []byte("}"))
	})
}

func compareScreens(t *testing.T, path string, got []byte) {
	t.Helper()
	if *updateScreens {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(got, want) {
		return
	}
	g, w := strings.Split(string(got), "\n"), strings.Split(string(want), "\n")
	for i := range max(len(g), len(w)) {
		if i >= len(g) || i >= len(w) || g[i] != w[i] {
			from := max(0, i-3)
			t.Fatalf("%s: the screens differ from line %d on\n got %s\nwant %s", path, i+1,
				strings.Join(g[min(from, len(g)):min(i+4, len(g))], "\n"), strings.Join(w[min(from, len(w)):min(i+4, len(w))], "\n"))
		}
	}
}

// step does st and writes into it what the bot answered.
func (s *stage) step(st *screenStep) {
	s.t.Helper()
	fail := func(format string, args ...any) {
		s.t.Helper()
		s.t.Fatalf("step %q: %s", st.Name, fmt.Sprintf(format, args...))
	}
	if st.Given != nil {
		s.given(st.Given)
	}
	from := s.tg.Count()
	labels := s.menus()
	if err := s.do(&st.In, labels); err != nil {
		fail("%v", err)
	}
	st.Told = s.settle()
	st.Calls = []seenCall{}
	links := s.links()
	for _, c := range s.tg.Calls(from) {
		if c.Method == "getChatMember" {
			continue // the panel's own question: nobody sees it
		}
		seen, err := s.see(c, labels, links)
		if err != nil {
			fail("%s: %v", c, err)
		}
		st.Calls = append(st.Calls, seen)
	}
	if len(st.Calls) == 0 {
		fail("the bot did nothing")
	}
	slices.SortStableFunc(st.Calls, func(a, b seenCall) int {
		return cmp.Or(cmp.Compare(a.Chat, b.Chat), cmp.Compare(a.Method, b.Method), cmp.Compare(a.Message, b.Message), cmp.Compare(a.Text, b.Text))
	})
	if len(s.refused) > 0 {
		fail("nobody asked for %v", s.refused)
	}
}

func (s *stage) given(g *given) {
	s.t.Helper()
	if g.Clock != "" {
		d, err := time.ParseDuration(g.Clock)
		s.must(err)
		s.mu.Lock()
		s.now = s.now.Add(d)
		s.mu.Unlock()
	}
	if g.Bot != nil {
		s.setBot(g.Bot)
	}
	if g.Billing != nil {
		s.setBilling(g.Billing)
	}
	for k, v := range g.Settings {
		s.must(s.st.Q.SetSetting(s.ctx, db.SetSettingParams{Key: k, Value: string(v)}))
	}
	for id, state := range g.State {
		s.state(id, state)
	}
	for _, id := range g.Online {
		s.exec("UPDATE users SET device_mode = 'online' WHERE id = $1", id)
	}
	for account, ids := range g.Link {
		for _, id := range ids {
			s.link(account, id)
		}
	}
	for account, delta := range g.Balance {
		_, err := s.billing.AdjustBalance(s.ctx, s.account(account).ID, delta, 1, "by <hand>")
		s.must(err)
	}
	for id, text := range g.Describe {
		s.exec("UPDATE tariffs SET description = $1 WHERE id = $2", text, id)
	}
	for _, id := range g.OffSale {
		s.exec("UPDATE tariffs SET on_sale = 0 WHERE id = $1", id)
	}
	for _, id := range g.NoPackage {
		s.exec("UPDATE traffic_packages SET on_sale = 0 WHERE id = $1", id)
	}
	for account, blocked := range g.Blocked {
		id := s.account(account).ID
		s.exec("UPDATE tg_chats SET blocked = $1 WHERE tg_id = $2", map[bool]int64{true: 1}[blocked], id)
		if blocked {
			s.tg.Block(id)
		} else {
			s.tg.Unblock(id)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for account, status := range g.Channel {
		s.members[s.account(account).ID] = status
	}
	for method, code := range g.Refuse {
		s.refused[method] = code
	}
}

// menus are the menu messages of all the chats. A message's id at the fake Telegram is one
// chat's alone.
func (s *stage) menus() map[int64]string {
	s.t.Helper()
	out := map[int64]string{}
	for _, a := range s.world.Accounts {
		if menu := s.menuOf(a.ID); menu != 0 {
			out[menu] = "menu"
		}
	}
	return out
}

// menuOf is the menu message of an account's chat, 0 without one.
func (s *stage) menuOf(account int64) int64 {
	s.t.Helper()
	c, err := s.st.Q.GetTgChat(s.ctx, account)
	s.must(err)
	return c.MenuMsgID
}

// do is what happens in a step; labels gets the messages it is about.
func (s *stage) do(in *input, labels map[int64]string) error {
	switch {
	case in.From != "":
		return s.person(in, labels)
	case in.Started:
		return s.bot.Started(s.ctx)
	case in.Notify:
		_, err := notices.New(s.st, nil, s.clock).Round(s.ctx)
		return err
	case in.Reissued != 0:
		if _, err := s.users.Reissue(s.ctx, in.Reissued); err != nil {
			return err
		}
		return s.panel.SendReissued(s.ctx, in.Reissued)
	case in.Broadcast != "":
		_, err := s.panel.Broadcast(s.ctx, in.Broadcast)
		return err
	case in.Event != nil:
		return s.emit(s.ctx, in.Event.Type, in.Event.UserID, in.Event.TgID, in.Event.Data, "")
	}
	return errors.New("a step without an input")
}

// person is what an account does in its chat, or what is done about its money.
func (s *stage) person(in *input, labels map[int64]string) error {
	a := s.account(in.From)
	who := telegram.Person{ID: a.ID, FirstName: a.FirstName, Username: a.Username}
	switch {
	case in.Text != "":
		sent := s.tg.Say(who, s.expand(in.Text))
		labels[sent.Message] = "incoming"
		return s.hand(sent)
	case in.Photo:
		sent := s.tg.SendPicture(who, []byte("a receipt"), "")
		labels[sent.Message] = "incoming"
		return s.hand(sent)
	case in.Press != "":
		return s.press(who, in, labels)
	case in.Pay:
		return s.pay(who)
	case in.Refund != "":
		return s.refund(a.ID, in.Refund)
	case in.Decide != nil:
		var id int64
		if err := s.st.DB.QueryRowContext(s.ctx, "SELECT id FROM topups WHERE tg_id = $1 AND status = 'pending' ORDER BY id LIMIT 1", a.ID).Scan(&id); err != nil {
			return fmt.Errorf("the top-up to decide: %w", err)
		}
		_, _, err := s.billing.DecideTopup(s.ctx, id, in.Decide.Approve, 1, in.Decide.Reason)
		return err
	}
	return errors.New("a step of an account without an input")
}

var placeholder = regexp.MustCompile(`\{\{(link_code|mikan:sub_link):(\d+)\}\}`)

// expand puts the values of its placeholders into a person's message.
func (s *stage) expand(text string) string {
	return placeholder.ReplaceAllStringFunc(text, func(p string) string {
		m := placeholder.FindStringSubmatch(p)
		id, _ := strconv.ParseInt(m[2], 10, 64)
		if m[1] == "link_code" {
			_, code, _ := strings.Cut(s.gate.LinkURL(s.ctx, id), "?start=")
			return code
		}
		u, err := s.st.Q.GetUser(s.ctx, id)
		s.must(err)
		return s.world.SubBase + "/" + u.SubToken
	})
}

// hand gives the bot an update once the gateway is done with it.
func (s *stage) hand(sent telegram.Sent) error {
	if !s.tg.Idle(patience) {
		return errors.New("the gateway did not take the update")
	}
	var up tgapi.Update
	if err := json.Unmarshal(sent.Raw, &up); err != nil {
		return err
	}
	s.bot.Update(s.ctx, up)
	return nil
}

func (s *stage) press(who telegram.Person, in *input, labels map[int64]string) error {
	message := s.withButton(who.ID, func(b screenButton) bool { return b["callback_data"] == in.Press })
	if message == 0 {
		in.Stale, message = true, s.menuOf(who.ID)
	}
	sent, err := s.tg.Press(who, message, in.Press)
	if err != nil {
		return err
	}
	labels[message] = "pressed"
	return s.hand(sent)
}

// withButton is the newest message of a chat with a button that is, 0 without one.
func (s *stage) withButton(chat int64, is func(screenButton) bool) int64 {
	messages := s.tg.Messages(chat)
	for _, m := range slices.Backward(messages) {
		for _, row := range rowsOf(m) {
			if slices.ContainsFunc(row, is) {
				return m["message_id"].(int64)
			}
		}
	}
	return 0
}

// rowsOf is the inline keyboard of a message or a call, without the rows that have no buttons:
// the list of tariffs for a renewal has a null one (shopList without a back button).
func rowsOf(m map[string]any) [][]screenButton {
	markup, _ := m["reply_markup"].(map[string]any)
	rows, _ := markup["inline_keyboard"].([]any)
	var out [][]screenButton
	for _, row := range rows {
		list, _ := row.([]any)
		var buttons []screenButton
		for _, b := range list {
			buttons = append(buttons, b.(map[string]any))
		}
		if len(buttons) > 0 {
			out = append(out, buttons)
		}
	}
	return out
}

// markupRest is what a call's reply_markup has besides the rows of rowsOf: another keyboard, a
// field Telegram would take, or a markup of another shape.
func markupRest(markup any) any {
	fields, ok := markup.(map[string]any)
	if !ok {
		return markup
	}
	rest := map[string]any{}
	for k, v := range fields {
		if _, rows := v.([]any); k != "inline_keyboard" || !rows {
			rest[k] = v
		}
	}
	if len(rest) == 0 {
		return nil
	}
	return rest
}

const starsLink = "https://t.me/$invoice"

// pay pays the newest invoice in Stars of the chat: the panel answers Telegram's question and
// then hears of the payment.
func (s *stage) pay(who telegram.Person) error {
	var link string
	s.withButton(who.ID, func(b screenButton) bool {
		url, _ := b["url"].(string)
		if strings.HasPrefix(url, starsLink) {
			link = url
		}
		return link != ""
	})
	from := s.tg.Count()
	if _, _, err := s.tg.Pay(who, link); err != nil {
		return err
	}
	if _, answered := s.tg.Until(from, patience, func(cs []telegram.Call) bool {
		return slices.ContainsFunc(cs, func(c telegram.Call) bool { return c.Method == "answerPreCheckoutQuery" })
	}); !answered || !s.tg.Idle(patience) {
		return errors.New("the payment was not taken")
	}
	return nil
}

func (s *stage) refund(account int64, by string) error {
	var id int64
	var charge string
	if err := s.st.DB.QueryRowContext(s.ctx, "SELECT id, external_id FROM payments WHERE tg_id = $1 AND status = 'applied' ORDER BY id DESC LIMIT 1", account).Scan(&id, &charge); err != nil {
		return fmt.Errorf("the payment to refund: %w", err)
	}
	if by == "telegram" {
		_, err := s.tg.Refund(charge)
		return err
	}
	_, err := s.billing.Refund(s.ctx, id)
	return err
}

// emit writes an event to the panel's feed.
func (s *stage) emit(ctx context.Context, typ string, userID, tgID int64, data any, dedupe string) error {
	return s.st.Tx(ctx, func(q *db.Queries) error { return feed.Emit(ctx, q, s.clock(), typ, userID, tgID, data, dedupe) })
}

// settle waits until everything the step set off is done, the events it wrote included, and
// says which events the bot was told of.
func (s *stage) settle() []string {
	s.t.Helper()
	var told []string
	for {
		if !s.tg.Idle(patience) {
			s.t.Fatal("the gateway does not take its updates")
		}
		s.drained()
		rows, err := s.st.Q.ListAddonEvents(s.ctx, db.ListAddonEventsParams{After: s.seen, Types: tgbot.EventTypes, Lim: 100})
		s.must(err)
		if len(rows) == 0 {
			return told
		}
		for _, r := range rows {
			s.seen = r.ID
			told = append(told, r.Type)
			s.must(s.bot.HandleEvent(s.ctx, events.Event{ID: r.ID, Type: r.Type, UserID: r.UserID.Int64, TgID: r.TgID.Int64, Data: json.RawMessage(r.Data)}))
		}
	}
}

// drained waits for the outbox to send all it has: one worker (fast) takes a broadcast's
// message only when no reply and no notice is left.
func (s *stage) drained() {
	s.t.Helper()
	s.calls.Wait()
	sent := make(chan struct{})
	s.gate.Outbox().Bulk(0, func(context.Context, *tgapi.Client) error { return nil }, func(error) { close(sent) })
	select {
	case <-sent:
	case <-time.After(patience):
		s.t.Fatal("the outbox does not send")
	}
}

// links are the subscriptions by their links' last part.
func (s *stage) links() map[string]int64 {
	s.t.Helper()
	rows, err := s.st.DB.QueryContext(s.ctx, "SELECT id, sub_token FROM users")
	s.must(err)
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id int64
		var token string
		s.must(rows.Scan(&id, &token))
		out[token] = id
	}
	s.must(rows.Err())
	return out
}

var (
	starsInvoice   = regexp.MustCompile(regexp.QuoteMeta(starsLink) + `\d+`)
	adapterInvoice = regexp.MustCompile(regexp.QuoteMeta(payHost) + `([a-z]+)-\d+`)
	// nativeSecret is what no snapshot may have: a subscription's token or an invoice's payload.
	nativeSecret = regexp.MustCompile(`\b[A-Za-z0-9_-]{24,}\b`)
)

// see is a call as the snapshot keeps it. What a subscriber does not see (ids, the payload) and
// what is the same in every call of the bot (HTML, no link preview) is left out; anything else
// stays, so that nothing changes unseen.
func (s *stage) see(c telegram.Call, labels map[int64]string, links map[string]int64) (seenCall, error) {
	hide := func(text string) string {
		for token, id := range links {
			text = strings.ReplaceAll(text, s.world.SubBase+"/"+token, "{{mikan:sub_link:"+strconv.FormatInt(id, 10)+"}}")
		}
		text = starsInvoice.ReplaceAllString(text, "{{pay_url:stars}}")
		return adapterInvoice.ReplaceAllString(text, "{{pay_url:$1}}")
	}
	// What keeps a name in it from being a link is not seen.
	seen := seenCall{Method: c.Method, Text: hide(tgtext.Undefuse(c.Str("text"))), Other: map[string]any{}}
	if c.Refused != nil {
		seen.Refused = c.Refused.Description
	}
	for _, row := range rowsOf(c.Body) {
		var buttons []screenButton
		for _, b := range row {
			shown := screenButton{}
			for k, v := range b {
				if text, ok := v.(string); ok {
					v = hide(text)
				}
				shown[k] = v
			}
			buttons = append(buttons, shown)
		}
		seen.Keyboard = append(seen.Keyboard, buttons)
	}
	for k, v := range c.Body {
		switch k {
		case "text", "callback_query_id", "pre_checkout_query_id", "payload", "telegram_payment_charge_id":
		case "chat_id", "user_id":
			if seen.Chat = s.accountOf(c.Int(k)); seen.Chat == "" {
				return seen, fmt.Errorf("a chat that is not in world.json: %v", v)
			}
		case "message_id":
			if seen.Message = labels[c.Int(k)]; seen.Message == "" {
				return seen, fmt.Errorf("message %v is neither the menu nor of this step", v)
			}
		case "disable_notification":
			if seen.Silent = v == true; !seen.Silent {
				seen.Other[k] = v
			}
		case "reply_markup":
			if rest := markupRest(v); rest != nil {
				seen.Other[k] = rest
			}
		case "parse_mode":
			if v != "HTML" {
				seen.Other[k] = v
			}
		case "link_preview_options":
			if o, _ := v.(map[string]any); len(o) != 1 || o["is_disabled"] != true {
				seen.Other[k] = v
			}
		default:
			seen.Other[k] = v
		}
	}
	if _, html := c.Body["parse_mode"]; !html && seen.Text != "" {
		seen.Other["parse_mode"] = nil
	}
	if _, told := c.Body["link_preview_options"]; !told && seen.Text != "" && (c.Method == "sendMessage" || c.Method == "editMessageText") {
		seen.Other["link_preview_options"] = nil // Telegram shows a preview unless told not to
	}
	raw, err := json.Marshal(seen)
	if err != nil {
		return seen, err
	}
	if found := nativeSecret.Find(raw); found != nil {
		return seen, fmt.Errorf("a token in the snapshot: %s", found)
	}
	return seen, nil
}

func (s *stage) accountOf(id int64) string {
	for name, a := range s.world.Accounts {
		if a.ID == id {
			return name
		}
	}
	return ""
}
