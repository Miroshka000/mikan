package app

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/tgtext"
	"mikan/test/fakes/telegram"
)

// The scenarios of testdata/addons-v3/bot-golden, recorded of the bot of protocol 2, played again: what a
// person does reaches the bot of 3.x through the panel, and what the subscriber then has must be as it was
// but for what a test names. botpanel/screens_golden_test.go records them and tells of their fields.

type (
	goldenScenario struct {
		About string       `json:"about"`
		Steps []goldenStep `json:"steps"`
	}
	goldenStep struct {
		Name  string       `json:"name"`
		Given goldenGiven  `json:"given"`
		In    goldenInput  `json:"in"`
		Told  []string     `json:"events"` // what the bot of protocol 2 was told of
		Calls []goldenCall `json:"calls"`
	}
	goldenGiven struct {
		Clock     string                      `json:"clock"`
		Bot       json.RawMessage             `json:"bot"`
		Billing   json.RawMessage             `json:"billing"`
		Settings  map[string]json.RawMessage  `json:"settings"`
		State     map[int64]subscriptionState `json:"state"`
		Online    []int64                     `json:"online"`
		Link      map[string][]int64          `json:"link"`
		Channel   map[string]string           `json:"channel"`
		Blocked   map[string]bool             `json:"blocked"`
		Balance   map[string]int64            `json:"balance"`
		Describe  map[int64]string            `json:"describe"`
		OffSale   []int64                     `json:"off_sale"`
		NoPackage []int64                     `json:"no_package"`
		Refuse    map[string]string           `json:"refuse"`
	}
	goldenInput struct {
		From      string          `json:"from"`
		Text      string          `json:"text"`
		Press     string          `json:"press"`
		Stale     bool            `json:"stale"` // no message has the button any more; found out anew here
		Photo     bool            `json:"photo"`
		Pay       bool            `json:"pay"`
		Refund    string          `json:"refund"`
		Decide    *goldenDecision `json:"decide"`
		Started   bool            `json:"started"`
		Notify    bool            `json:"notify"`
		Reissued  int64           `json:"reissued"`
		Broadcast string          `json:"broadcast"`
		Event     *goldenEvent    `json:"event"`
	}
	goldenDecision struct {
		Approve bool   `json:"approve"`
		Reason  string `json:"reason"`
	}
	goldenEvent struct {
		Type   string          `json:"type"`
		UserID int64           `json:"user_id"`
		TgID   int64           `json:"tg_id"`
		Data   json.RawMessage `json:"data"`
	}
	// goldenCall is a call of the Bot API as the subscriber sees it.
	goldenCall struct {
		Method   string             `json:"method"`
		Chat     string             `json:"chat,omitempty"`
		Message  string             `json:"message,omitempty"` // pressed, incoming, menu
		Text     string             `json:"text,omitempty"`
		Keyboard [][]map[string]any `json:"keyboard,omitempty"`
		Silent   bool               `json:"silent,omitempty"`
		Other    map[string]any     `json:"other,omitempty"`
		Refused  string             `json:"refused,omitempty"`
	}
)

// The words of a refusal in a scenario, by the method of protocol 2 the bot of 3.x has an operation for.
var refusedOperations = map[string]string{"Unbind": "unbind", "Reissue": "reissue",
	"Shop.Invoice": "invoices", "Shop.PackageInvoice": "invoices", "Shop.DeviceInvoice": "invoices", "Shop.TrialInvoice": "invoices",
	"Shop.Trial": "trial", "Shop.FreePlan": "free-plan", "Shop.PackageOffers": "offers",
	"Shop.StartTopup": "topups", "Shop.SetTopupAmount": "topups/{id}", "Shop.SubmitTopup": "submit"}

// renamedReasons are the reasons the addon API has another word for.
var renamedReasons = map[string]string{"too_many": "too_many_invoices"}

const (
	// callsAtMost is how many calls of the API and the Bot API an update may cost.
	callsAtMost = 10
	// noticeAtMost is how many a notice may that comes with the menu.
	noticeAtMost = 12
	// freshMember is how soon the panel asks Telegram again whether an account is in the channel.
	freshMember = 3 * time.Second
)

// costlier are the steps that take a call more. For a new link the panel refuses at the last moment for its
// limit the rules are read again, to tell when the next one is. A message to a top-up is looked at before
// the menu it brings back, and both ask of the balance.
var costlier = []string{"the panel says only that the limit is reached", "a tap that is late",
	"off: a picture is a message like any other", "less than the least", "the amount in a message"}

// play is a scenario being played.
type play struct {
	*botWorld
	bot     *runningBot
	front   *front
	members map[int64]string // who is in the channel; written between the steps
	links   map[string]int64 // every address a subscription has had, by its token
	// pictures is how many the subscribers have sent.
	pictures int
}

func readScenario(t *testing.T, lang, name string) goldenScenario {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(screensDir, lang, name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var s goldenScenario
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	for _, st := range s.Steps {
		for i := range st.Calls {
			st.Calls[i].Text = sameHTML(t, st.Calls[i].Text)
		}
	}
	return s
}

// newPlay is the world with the bot of 3.x running in it.
func newPlay(t *testing.T, lang string) *play {
	t.Helper()
	p := &play{botWorld: newBotWorld(t, lang, officialBot), links: map[string]int64{}}
	p.join(nil)
	p.front = newFront(t, p.addons[officialBot].url)
	p.bot = p.startBot(p.front)
	t.Cleanup(p.keepsToItself)
	return p
}

// join sets who is in the channel by the names of the accounts; the bot is an admin of it.
func (p *play) join(status map[string]string) {
	members := maps.Clone(p.members)
	if members == nil {
		members = map[int64]string{}
	}
	for name, s := range status {
		members[p.account(name).ID] = s
	}
	p.members = members
	p.tg.Answer("getChatMember", func(c telegram.Call) (any, *telegram.Refusal) {
		if c.Int("user_id") == telegram.DefaultBot.ID {
			return map[string]any{"status": "administrator"}, nil
		}
		return map[string]any{"status": cmp.Or(members[c.Int("user_id")], "left")}, nil
	})
}

func (p *play) given(g *goldenGiven) {
	p.t.Helper()
	if g.Clock != "" {
		d, err := time.ParseDuration(g.Clock)
		p.must(err)
		// The session ends with its time, and the SDK takes a new one no sooner than ten seconds after
		// the last, real ones: a new process does not wait.
		p.bot.end()
		p.advance(d)
		p.bot = p.startBot(p.front)
	}
	if g.Bot != nil {
		p.setBot(g.Bot)
	}
	if g.Billing != nil {
		p.setBilling(g.Billing)
	}
	for k, v := range g.Settings {
		p.must(settings.Set(p.ctx, p.p.Settings, k, v))
	}
	for id, state := range g.State {
		p.state(id, state)
	}
	for account, ids := range g.Link {
		for _, id := range ids {
			p.link(account, id)
		}
	}
	for _, id := range g.Online {
		p.exec("UPDATE users SET device_mode = 'online' WHERE id = $1", id)
	}
	for account, delta := range g.Balance {
		_, err := p.p.Billing.AdjustBalance(p.ctx, p.account(account).ID, delta, 1, "by <hand>")
		p.must(err)
	}
	for id, text := range g.Describe {
		p.exec("UPDATE tariffs SET description = $1 WHERE id = $2", text, id)
	}
	for _, id := range g.OffSale {
		p.exec("UPDATE tariffs SET on_sale = 0 WHERE id = $1", id)
	}
	for _, id := range g.NoPackage {
		p.exec("UPDATE traffic_packages SET on_sale = 0 WHERE id = $1", id)
	}
	for account, blocked := range g.Blocked {
		id := p.account(account).ID
		p.exec("UPDATE tg_chats SET blocked = $1 WHERE tg_id = $2", map[bool]int64{true: 1}[blocked], id)
		if blocked {
			p.tg.Block(id)
		} else {
			p.tg.Unblock(id)
		}
	}
	if g.Channel != nil {
		p.join(g.Channel)
	}
	for method, code := range g.Refuse {
		what, known := refusedOperations[method]
		if !known {
			p.t.Fatalf("no operation is known for %s", method)
		}
		p.front.refuse(what, cmp.Or(renamedReasons[code], code))
	}
}

// step does what st says and gives what the subscribers saw of it, once there are as many calls as st has
// and the bot is done. An answer to a question of the panel's own is none of the bot's.
func (p *play) step(st *goldenStep) []goldenCall {
	p.t.Helper()
	p.advance(time.Second) // the calls of a second and the flood of a chat are counted by the panel's clock
	if st.In.Press == "gc" || st.Given.Channel != nil {
		p.advance(freshMember)
	}
	p.given(&st.Given)
	p.remember()
	from, asked, taken := p.tg.Count(), p.front.count(), p.bot.taken.Load()
	labels := p.menus()
	ofBot := p.do(&st.In, labels)
	p.await(st.Name+": the bot does not get the update", func() bool { return p.tg.Idle(botPatience) && (!ofBot || p.bot.taken.Load() > taken) })
	visible := func(calls []telegram.Call) []telegram.Call {
		return slices.DeleteFunc(slices.Clone(calls), func(c telegram.Call) bool { return c.Method == "getChatMember" })
	}
	if calls, all := p.tg.Until(from, botPatience, func(calls []telegram.Call) bool { return len(visible(calls)) >= len(st.Calls) }); !all {
		p.t.Errorf("%s: %d calls of the Bot API, want %d", st.Name, len(visible(calls)), len(st.Calls))
	}
	p.await(st.Name+": the bot is not done", p.bot.idle)
	p.remember()
	if st.In.From != "" {
		p.cheap(st, asked)
	}
	if left := p.front.endRefusals(); len(left) > 0 {
		p.t.Errorf("%s: the bot did not ask for %v", st.Name, left)
	}

	var seen []goldenCall
	for _, c := range visible(p.tg.Calls(from)) {
		seen = append(seen, p.see(c, labels))
	}
	sortCalls(seen)
	return seen
}

func (p *play) await(what string, ok func() bool) {
	p.t.Helper()
	for deadline := time.Now().Add(botPatience); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			p.t.Fatal(what)
		}
	}
}

// cheap: an update costs the bot no more calls than it may, and no more does a notice.
func (p *play) cheap(st *goldenStep, asked int) {
	p.t.Helper()
	var made []string
	for _, e := range p.front.since(asked) {
		if e.ofScreens() {
			made = append(made, e.Method+" "+e.Path[strings.LastIndex(e.Path, "/")+1:])
		}
	}
	most := callsAtMost + noticeAtMost*len(st.Told)
	if slices.Contains(costlier, st.Name) {
		most++
	}
	if len(made) > most {
		p.t.Errorf("%s: %d calls, at most %d: %q", st.Name, len(made), most, made)
	}
}

// do has the bot start anew or a person write or press, and tells whether an update is for the bot.
func (p *play) do(in *goldenInput, labels map[int64]string) (ofBot bool) {
	p.t.Helper()
	if in.Started {
		p.bot.end()
		p.bot = p.startBot(p.front)
		return false
	}
	if in.From == "" {
		p.byPanel(in)
		return false
	}
	who := p.person(in.From)
	if in.Pay || in.Refund != "" || in.Decide != nil {
		p.money(who, in)
		return false
	}
	if in.Photo {
		p.pictures++ // each is another one: the panel takes a picture once
		labels[p.tg.SendPicture(who, fmt.Appendf(nil, "receipt %d", p.pictures), "").Message] = "incoming"
		return true
	}
	if in.Text != "" {
		labels[p.tg.Say(who, p.expand(in.Text)).Message] = "incoming"
		return true
	}
	data := in.Press
	message, its := p.withButton(who.ID, data)
	if message == 0 {
		message = p.menuOf(who.ID)
	} else {
		data = its
	}
	_, err := p.tg.Press(who, message, data)
	p.must(err)
	labels[message] = "pressed"
	return !strings.HasPrefix(data, "~")
}

// byPanel does what the panel or its admin does of itself.
func (p *play) byPanel(in *goldenInput) {
	p.t.Helper()
	switch {
	case in.Notify:
		_, err := p.p.notices.Round(p.ctx)
		p.must(err)
	case in.Reissued != 0:
		_, err := p.users.Reissue(p.ctx, in.Reissued)
		p.must(err)
		p.must(p.p.Telegram.SendReissued(p.ctx, in.Reissued))
	case in.Broadcast != "":
		_, err := p.p.Telegram.Broadcast(p.ctx, in.Broadcast)
		p.must(err)
	case in.Event != nil:
		e := in.Event
		p.must(p.st.Tx(p.ctx, func(q *db.Queries) error {
			return feed.Emit(p.ctx, q, p.clock(), e.Type, e.UserID, e.TgID, e.Data, "")
		}))
		p.p.AddonInbox.Wake("events")
	default:
		p.t.Fatal("a step without an input")
	}
}

// money pays the newest invoice in Stars of a chat, gives its last payment back or decides on its oldest
// top-up.
func (p *play) money(who telegram.Person, in *goldenInput) {
	p.t.Helper()
	switch {
	case in.Pay:
		_, _, err := p.tg.Pay(who, p.starsInvoice(who.ID))
		p.must(err)
	case in.Refund != "":
		var id int64
		var charge string
		p.must(p.st.DB.QueryRowContext(p.ctx, "SELECT id, external_id FROM payments WHERE tg_id = $1 AND status = 'applied' ORDER BY id DESC LIMIT 1", who.ID).Scan(&id, &charge))
		var err error
		if in.Refund == "telegram" {
			_, err = p.tg.Refund(charge)
		} else {
			_, err = p.p.Billing.Refund(p.ctx, id)
		}
		p.must(err)
	default:
		var id int64
		p.must(p.st.DB.QueryRowContext(p.ctx, "SELECT id FROM topups WHERE tg_id = $1 AND status = 'pending' ORDER BY id LIMIT 1", who.ID).Scan(&id))
		_, _, err := p.p.Billing.DecideTopup(p.ctx, id, in.Decide.Approve, 1, in.Decide.Reason)
		p.must(err)
	}
}

const starsLink = "https://t.me/$invoice"

// starsInvoice is the link of the newest button of a chat that pays in Stars, "" without one.
func (p *play) starsInvoice(chat int64) string {
	for _, m := range slices.Backward(p.tg.Messages(chat)) {
		for _, row := range keyboardOf(m) {
			for _, b := range row {
				if url, _ := b["url"].(string); strings.HasPrefix(url, starsLink) {
					return url
				}
			}
		}
	}
	return ""
}

// withButton is the newest message of a chat with the button the bot of protocol 2 gave data to, 0 without
// one, and what the button carries now.
func (p *play) withButton(chat int64, data string) (message int64, its string) {
	for _, m := range slices.Backward(p.tg.Messages(chat)) {
		for _, row := range keyboardOf(m) {
			for _, b := range row {
				has, _ := b["callback_data"].(string)
				if asBefore(has) == data || panelAnswer(data) != "" && panelAnswer(has) == panelAnswer(data) {
					return m["message_id"].(int64), has
				}
			}
		}
	}
	return 0, ""
}

// namesOne is the data of a button of the shop that names the subscription it is for: one of an account
// with several, and that of a notice, which the bot of protocol 2 renewed the one shown by.
var namesOne = regexp.MustCompile(`^(?:ru|(?:t|xk|ep):[^:]+|(?:py|xp):[^:]+:[^:]+):\d+$`)

// asBefore is the data of a button as the bot of protocol 2 had it.
func asBefore(data string) string {
	switch {
	case !namesOne.MatchString(data):
		return data
	case strings.HasPrefix(data, "ru:"):
		return "r"
	}
	return data[:strings.LastIndex(data, ":")]
}

// panelAnswer is the answer a button gives to a question about a subscription that the bot of protocol 2
// asked by itself (ta, tx) and the panel asks now (~0:y, ~0:n), "" for any other button.
func panelAnswer(data string) string {
	switch {
	case strings.HasPrefix(data, "ta:"), strings.HasPrefix(data, "~0:y:"), data == panelYes:
		return panelYes
	case strings.HasPrefix(data, "tx:"), strings.HasPrefix(data, "~0:n:"), data == panelNo:
		return panelNo
	}
	return ""
}

// What a button of a question of the panel's reads as here: its nonce is another every time.
const panelYes, panelNo = "~yes", "~no"

var goldenPlaceholder = regexp.MustCompile(`\{\{(link_code|mikan:sub_link):(\d+)\}\}`)

// expand puts the values of its placeholders into a person's message.
func (p *play) expand(text string) string {
	return goldenPlaceholder.ReplaceAllStringFunc(text, func(found string) string {
		m := goldenPlaceholder.FindStringSubmatch(found)
		id, err := strconv.ParseInt(m[2], 10, 64)
		p.must(err)
		if m[1] == "link_code" {
			_, code, _ := strings.Cut(p.p.Gateway.LinkURL(p.ctx, id), "?start=")
			return code
		}
		return p.address(id)
	})
}

// address is the subscription's own.
func (p *play) address(id int64) string {
	u, err := p.st.Q.GetUser(p.ctx, id)
	p.must(err)
	return p.world.SubBase + "/" + u.SubToken
}

func (p *play) menuOf(account int64) int64 {
	p.t.Helper()
	c, err := p.st.Q.GetTgChat(p.ctx, account)
	p.must(err)
	return c.MenuMsgID
}

// menus are the menu messages of all the chats as the panel remembers them.
func (p *play) menus() map[int64]string {
	out := map[int64]string{}
	for _, a := range p.world.Accounts {
		if menu := p.menuOf(a.ID); menu != 0 {
			out[menu] = "menu"
		}
	}
	return out
}

// remember notes the addresses the subscriptions have now.
func (p *play) remember() {
	p.t.Helper()
	rows, err := p.st.DB.QueryContext(p.ctx, "SELECT id, sub_token FROM users")
	p.must(err)
	defer rows.Close()
	for rows.Next() {
		var id int64
		var token string
		p.must(rows.Scan(&id, &token))
		p.links[token] = id
	}
	p.must(rows.Err())
}

func keyboardOf(m map[string]any) [][]map[string]any {
	markup, _ := m["reply_markup"].(map[string]any)
	rows, _ := markup["inline_keyboard"].([]any)
	var out [][]map[string]any
	for _, row := range rows {
		list, _ := row.([]any)
		var buttons []map[string]any
		for _, b := range list {
			buttons = append(buttons, b.(map[string]any))
		}
		out = append(out, buttons)
	}
	return out
}

// see is a call as the snapshots keep it.
func (p *play) see(c telegram.Call, labels map[int64]string) goldenCall {
	p.t.Helper()
	seen := goldenCall{Method: c.Method, Text: p.hide(p.htmlOf(c)), Other: map[string]any{}}
	if c.Refused != nil {
		seen.Refused = c.Refused.Description
	}
	for _, row := range keyboardOf(c.Body) {
		var buttons []map[string]any
		for _, b := range row {
			buttons = append(buttons, p.hidden(b).(map[string]any))
		}
		seen.Keyboard = append(seen.Keyboard, buttons)
	}
	for k, v := range c.Body {
		switch k {
		case "text", "entities", "parse_mode", "callback_query_id", "pre_checkout_query_id", "payload", "telegram_payment_charge_id":
		case "chat_id", "user_id":
			seen.Chat = p.nameOf(c.Int(k))
		case "message_id":
			seen.Message = cmp.Or(labels[c.Int(k)], fmt.Sprint("unknown message ", v))
		case "disable_notification":
			if seen.Silent = v == true; !seen.Silent {
				seen.Other[k] = v
			}
		case "reply_markup":
			if rest := markupRest(v); rest != nil {
				seen.Other[k] = rest
			}
		case "link_preview_options":
			if o, _ := v.(map[string]any); len(o) != 1 || o["is_disabled"] != true {
				seen.Other[k] = v
			}
		default:
			seen.Other[k] = v
		}
	}
	if _, told := c.Body["link_preview_options"]; !told && seen.Text != "" && (c.Method == "sendMessage" || c.Method == "editMessageText") {
		seen.Other["link_preview_options"] = nil // Telegram shows a preview unless told not to
	}
	return seen
}

// markupRest is what a call's reply_markup has besides the rows of keyboardOf: another keyboard, a field
// Telegram would take, or a markup of another shape.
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

// htmlOf is the text of a call as HTML: the panel sends a text apart from its entities.
func (p *play) htmlOf(c telegram.Call) string {
	p.t.Helper()
	if c.Body["parse_mode"] != nil {
		return sameHTML(p.t, c.Str("text"))
	}
	raw, err := json.Marshal(c.Body["entities"])
	p.must(err)
	var entities []tgtext.Entity
	p.must(json.Unmarshal(raw, &entities))
	text, err := tgtext.FromEntities(c.Str("text"), entities)
	p.must(err)
	return text.HTML()
}

// sameHTML writes HTML the one way tgtext does.
func sameHTML(t *testing.T, html string) string {
	t.Helper()
	text, err := tgtext.Parse(tgtext.HTML, html)
	if err != nil {
		t.Fatalf("%v: %s", err, html)
	}
	return text.HTML()
}

// hidden is a value of a call without what is another in every run.
func (p *play) hidden(v any) any {
	switch v := v.(type) {
	case string:
		return cmp.Or(panelAnswer(v), p.hide(asBefore(v)))
	case map[string]any:
		out := map[string]any{}
		for k, inner := range v {
			out[k] = p.hidden(inner)
		}
		return out
	}
	return v
}

func (p *play) hide(text string) string {
	text = strings.ReplaceAll(text, unseen, "")
	for token, id := range p.links {
		text = strings.ReplaceAll(text, p.world.SubBase+"/"+token, "{{mikan:sub_link:"+strconv.FormatInt(id, 10)+"}}")
	}
	text = starsInvoices.ReplaceAllString(text, "{{pay_url:stars}}")
	return adapterInvoices.ReplaceAllString(text, "{{pay_url:$1}}")
}

// unseen parts a name that would read as a link, such as the @guest of a new subscription: the panel puts
// it in, and nobody sees it.
const unseen = "\u2060"

var (
	starsInvoices   = regexp.MustCompile(regexp.QuoteMeta(starsLink) + `\d+`)
	adapterInvoices = regexp.MustCompile(regexp.QuoteMeta(payHost) + `([a-z]+)-\d+`)
)

func (p *play) nameOf(id int64) string {
	for name, a := range p.world.Accounts {
		if a.ID == id {
			return name
		}
	}
	return fmt.Sprint("unknown chat ", id)
}

func sortCalls(calls []goldenCall) {
	slices.SortStableFunc(calls, func(a, b goldenCall) int {
		return cmp.Or(cmp.Compare(a.Chat, b.Chat), cmp.Compare(a.Method, b.Method), cmp.Compare(a.Message, b.Message), cmp.Compare(a.Text, b.Text))
	})
}

// sameCalls fails the test when got is not want.
func sameCalls(t *testing.T, step string, got, want []goldenCall) {
	t.Helper()
	line := func(c goldenCall) string {
		var b strings.Builder
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		if err := e.Encode(c); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(b.String())
	}
	for i := range max(len(got), len(want)) {
		g, w := "nothing", "nothing"
		if i < len(got) {
			g = line(got[i])
		}
		if i < len(want) {
			w = line(want[i])
		}
		if g != w {
			t.Errorf("%s: call %d\n got %s\nwant %s", step, i+1, g, w)
		}
	}
}

// keepsToItself: in all it was given and all it asked the bot has seen no address of a subscription, and no
// path of its calls names an account of Telegram. What Telegram asks and tells of a payment in Stars is the
// panel's alone.
func (p *play) keepsToItself() {
	accounts := map[string]bool{}
	for _, a := range p.world.Accounts {
		accounts[strconv.FormatInt(a.ID, 10)] = true
	}
	calls := p.front.since(0)
	named := func(e *exchange) bool {
		_, out := e.bodies()
		return strings.Contains(out, `"account":"acc_`)
	}
	if !slices.ContainsFunc(calls, named) {
		p.t.Error("the calls of the bot are not kept: nothing to look through")
	}
	for _, e := range calls {
		in, out := e.bodies()
		for _, money := range []string{"pre_checkout_query", "successful_payment", "refunded_payment"} {
			if strings.Contains(out, money) {
				p.t.Errorf("%s %s: the bot is given a %s", e.Method, e.Path, money)
			}
		}
		for token, id := range p.links {
			for where, text := range map[string]string{"path": e.Path, "body": in, "answer": out} {
				if strings.Contains(text, token) {
					p.t.Errorf("%s %s: the address of subscription %d is in the %s", e.Method, e.Path, id, where)
				}
			}
		}
		for part := range strings.FieldsFuncSeq(e.Path, func(r rune) bool { return strings.ContainsRune("/?&=", r) }) {
			if accounts[part] {
				p.t.Errorf("%s %s names an account of Telegram", e.Method, e.Path)
			}
		}
	}
}
