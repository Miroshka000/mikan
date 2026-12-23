package holder

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
	contract "mikan/spec/addons"
)

func hashOf(token string) string { return secure.SHA256Hex(token) }

type presses struct{ got []string }

func (p *presses) Press(_ context.Context, q *tgapi.CallbackQuery) error {
	p.got = append(p.got, q.Data)
	return nil
}

// What is the panel's, or no private chat's, does not come into the buffer.
func TestWhatTheHolderDoesNotGet(t *testing.T) {
	w := newWorld(t)
	p := &presses{}
	w.h.SetPresses(p)
	for name, raw := range map[string]string{
		"a payment":            message(1, account, `,"successful_payment":{"currency":"XTR"}`),
		"a refund":             message(2, account, `,"refunded_payment":{"currency":"XTR"}`),
		"a pre-checkout query": `{"update_id":3,"pre_checkout_query":{"id":"1","from":{"id":555}}}`,
		"a group":              `{"update_id":4,"message":{"message_id":1,"from":{"id":555},"chat":{"id":-5,"type":"supergroup"},"text":"a"}}`,
		"a channel":            `{"update_id":5,"channel_post":{"message_id":1,"chat":{"id":-6,"type":"channel"},"text":"a"}}`,
		"the panel's button":   press(6, 40, "~0:y:nonce"),
	} {
		w.comes(raw)
		if n := w.count(`SELECT count(*) FROM addon_updates`); n != 0 {
			t.Errorf("%s came to the holder", name)
		}
	}
	if !slices.Equal(p.got, []string{"~0:y:nonce"}) {
		t.Errorf("the panel got the presses %q", p.got)
	}
	if err := w.router.Update(w.ctx, w.parsed(message(7, adminTg, `,"text":"hi"`))); !errors.Is(err, tgate.ErrClosedChat) {
		t.Errorf("the admin's chat: %v", err)
	}
	if n := w.count(`SELECT (SELECT count(*) FROM addon_updates) + (SELECT count(*) FROM addon_bot_messages)`); n != 0 {
		t.Errorf("%d rows are left of them", n)
	}
}

// The ledger has what came, with the picture's two ids, the message a button is pressed under and
// the chat's menu; an incoming one is forgotten after 48 hours, and nothing is another's.
func TestLedger(t *testing.T) {
	w := newWorld(t)
	w.comes(said(1, "hi"))
	w.comes(message(2, account, `,"photo":[{"file_id":"s","file_unique_id":"us"},{"file_id":"l","file_unique_id":"ul"}]`))
	w.comes(press(3, 40, "m"))
	w.exec(`INSERT INTO tg_chats (tg_id, menu_msg_id, created_at, updated_at) VALUES ($1, 41, 1, 1)`, account)
	if err := w.h.Ledger().Record(w.ctx, "subs", -100, []int64{7, 7}, rules.Own); err != nil {
		t.Fatal(err)
	}
	text, picture, pressed, menu, sent := echo.Message{Chat: account, ID: 10}, echo.Message{Chat: account, ID: 20},
		echo.Message{Chat: account, ID: 40}, echo.Message{Chat: account, ID: 41}, echo.Message{Chat: -100, ID: 7}
	asked := []echo.Message{text, picture, pressed, menu, sent, {Chat: account, ID: 42}, {Chat: 556, ID: 10}, {Chat: account}}
	want := func(iid string, want map[echo.Message]rules.Source) {
		t.Helper()
		got, err := w.h.Ledger().Kept(w.ctx, iid, asked)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Errorf("%s: %v, want %v", iid, got, want)
		}
		for m, source := range want {
			if got[m].Source != source {
				t.Errorf("%s: %v is %q, want %q", iid, m, got[m].Source, source)
			}
		}
	}
	want("subs", map[echo.Message]rules.Source{text: rules.Incoming, picture: rules.Incoming, pressed: rules.Own, menu: rules.Own, sent: rules.Own})
	want("other", map[echo.Message]rules.Source{menu: rules.Own})
	if n := w.count(`SELECT count(*) FROM addon_bot_messages WHERE file_id = 'l' AND file_unique_id = 'ul' AND message_id = 20`); n != 1 {
		t.Error("the picture's ids are not kept")
	}
	if n := w.count(`SELECT count(*) FROM addon_bot_messages WHERE file_id IS NULL AND file_unique_id IS NULL`); n != 3 {
		t.Errorf("%d messages have no picture", n)
	}
	// A message quoted in the next update is told of, one nobody gave the holder is not.
	w.comes(message(4, account, `,"reply_to_message":{"message_id":10,"chat":{"id":555}},"text":"a"`))
	w.comes(message(5, account, `,"reply_to_message":{"message_id":99,"chat":{"id":555}},"text":"a"`))
	if n := w.count(`SELECT max(update_id) FROM addon_updates WHERE body LIKE '%reply_to_message%'`); n != 4 {
		t.Errorf("the quoted message is in the update %d", n)
	}
	w.pass(48 * time.Hour)
	want("subs", map[echo.Message]rules.Source{pressed: rules.Own, menu: rules.Own, sent: rules.Own})
}

// A holder that takes nothing has 2000 updates kept, and the log says it once a minute.
func TestFullBuffer(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO addon_updates (update_id, body, created_at, holder_iid, tg_id, kind) SELECT n, '{}', 1, 'subs', 1, 'message' FROM generate_series(1, 1999) n`)
	for i := int64(2000); i < 2004; i++ {
		w.comes(said(i, "hi"))
	}
	if n := w.count(`SELECT max(update_id) FROM addon_updates`); n != 2000 {
		t.Fatalf("the last kept is %d", n)
	}
	if n := strings.Count(w.log.String(), "new ones are dropped"); n != 1 {
		t.Fatalf("the log says it %d times", n)
	}
	w.pass(time.Minute)
	w.comes(said(2004, "hi"))
	if n := strings.Count(w.log.String(), "new ones are dropped"); n != 2 {
		t.Fatalf("a minute later the log has said it %d times", n)
	}
}

// linker stands in for the panel's part that links subscriptions (part 7.6a): it takes a code.
type linker struct {
	asked int
	err   error
}

func (l *linker) Intercept(_ context.Context, up tgapi.Update) (tgapi.Update, *Link, error) {
	code, ok := strings.CutPrefix(up.Message.Text, "/start ")
	if !ok {
		return up, nil, nil
	}
	l.asked++
	if l.err != nil {
		return up, nil, l.err
	}
	up.Raw = json.RawMessage(strings.Replace(string(up.Raw), " "+code, "", 1))
	return up, &Link{Result: Linked, User: 1042}, nil
}

// leaver gives the bot to another holder while an update of the one before is prepared.
type leaver struct{ w *world }

func (l leaver) Intercept(_ context.Context, up tgapi.Update) (tgapi.Update, *Link, error) {
	l.w.holds("other")
	return up, nil, nil
}

// An update that was on its way as the bot changed hands is for the new holder.
func TestUpdateOfAChangeOfTheHolder(t *testing.T) {
	w := newWorld(t)
	w.h.SetLinker(leaver{w})
	up := w.parsed(said(1, "hi"))
	if err := w.router.Update(w.ctx, up); err == nil {
		t.Error("it is taken, so Telegram does not send it again")
	}
	if n := w.count(`SELECT count(*) FROM addon_updates`); n != 0 {
		t.Errorf("%d updates are kept for the holder before", n)
	}
	if err := w.router.Update(w.ctx, up); err != nil {
		t.Fatal(err)
	}
	if got := idsOf(w.polled("other", PollQuery{})); !slices.Equal(got, []int64{1}) {
		t.Errorf("the new holder got %v", got)
	}
}

// The updates kept before a holder of protocol 3 came are as Telegram sent them: a code is acted on
// once, nothing of it or of an address comes out, and the admin's chat stays the panel's.
func TestUpdatesFromBefore(t *testing.T) {
	w := newWorld(t)
	l := &linker{}
	w.h.SetLinker(l)
	code := tgate.LinkCode(linkSecret, 1042, subToken, w.clock())
	for id, raw := range map[int64]string{
		1: said(1, "/start "+code),
		2: said(2, "see https://sub.example.com/"+subToken+" please"),
		3: message(3, adminTg, `,"text":"the admin"`),
		4: "not JSON",
		5: said(5, "t.me/bot?start="+code),
	} {
		w.exec(`INSERT INTO addon_updates (update_id, body, created_at) VALUES ($1, $2, 1)`, id, raw)
	}
	w.holds("telegram")
	l.err = errors.New("no database")
	if _, err := w.h.Poll(w.ctx, principal("telegram"), PollQuery{}); !errors.Is(err, l.err) {
		t.Fatalf("a link that failed: %v", err)
	}
	l.asked, l.err = 0, nil
	for range 2 {
		raw, err := w.h.Poll(w.ctx, principal("telegram"), PollQuery{})
		if err != nil {
			t.Fatal(err)
		}
		got := w.read(raw)
		if !slices.Equal(idsOf(got), []int64{1, 2, 5}) || got[0].Message.Text != "/start" {
			t.Fatalf("%s", raw)
		}
		if link := got[0].Mikan.Link; link == nil || *link != (Link{Result: Linked, User: 1042}) || got[1].Mikan.Link != nil {
			t.Fatalf("what came of the code: %s", raw)
		}
		for _, u := range raw {
			if s := string(u); strings.Contains(s, code) || strings.Contains(s, subToken) {
				t.Errorf("a secret came out: %s", s)
			}
		}
	}
	if l.asked != 1 {
		t.Errorf("the code was acted on %d times", l.asked)
	}
	if n := w.count(`SELECT count(*) FROM addon_updates WHERE position($1 IN body) > 0 OR position($2 IN body) > 0 OR holder_iid IS NULL`, code, subToken); n != 0 {
		t.Errorf("%d updates are kept as they came", n)
	}
	// One that cannot be taken over does not keep the holder from the others for good.
	w.exec(`INSERT INTO addon_updates (update_id, body, created_at) VALUES (6, $1, 1)`, said(6, "/start "+code))
	l.err = errors.New("never")
	for range takeTries - 1 {
		if _, err := w.h.Poll(w.ctx, principal("telegram"), PollQuery{}); err == nil {
			t.Fatal("the failure is not told")
		}
	}
	if got := idsOf(w.polled("telegram", PollQuery{})); !slices.Equal(got, []int64{1, 2, 5}) {
		t.Fatalf("after it was given up: %v", got)
	}
}

// The results of a link are those the contract tells the author of.
func TestLinkResults(t *testing.T) {
	c, err := contract.Load()
	if err != nil {
		t.Fatal(err)
	}
	want := c.BotMethods.Updates.MikanField.LinkResults.Items
	all := []LinkResult{Linked, Already, Expired, Invalid, Limit, Asked, Busy, Declined}
	if len(want) != len(all) {
		t.Fatalf("the contract has %d results", len(want))
	}
	for _, r := range all {
		if _, ok := want[string(r)]; !ok {
			t.Errorf("%s is not in the contract", r)
		}
	}
}
