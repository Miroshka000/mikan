package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
	"mikan/test/fakes/telegram"
)

// The sides of a botWorld a scenario is played by: the holder's program, the subscriber and the admin.

// holderBot is the installation that holds the bot, as its program works: it takes the updates one at a
// time and confirms each by the next getUpdates.
type holderBot struct {
	*botAddonProcess
	w      *botWorld
	offset int64
}

func (w *botWorld) holder(iid string) *holderBot {
	return &holderBot{botAddonProcess: w.addons[iid], w: w}
}

// heldUpdate is an update as the holder reads it, whole in raw.
type heldUpdate struct {
	ID      int64        `json:"update_id"`
	Message *heldMessage `json:"message"`
	Press   *struct {
		ID      string       `json:"id"`
		Data    string       `json:"data"`
		Message *heldMessage `json:"message"`
	} `json:"callback_query"`
	Mikan struct {
		Account     string `json:"account"`
		Interaction string `json:"interaction"`
		Link        *struct {
			Result string `json:"result"`
			User   int64  `json:"user"`
		} `json:"link"`
	} `json:"mikan"`
	raw string
}

type heldMessage struct {
	ID   int64  `json:"message_id"`
	Text string `json:"text"`
	Chat struct {
		ID int64 `json:"id"`
	} `json:"chat"`
}

func readHeld(t *testing.T, answer botAnswer) []heldUpdate {
	t.Helper()
	var raw []json.RawMessage
	if err := json.Unmarshal(answer.Result, &raw); err != nil || !answer.OK {
		t.Fatalf("getUpdates: %d %s (%v)", answer.Status, answer.Description, err)
	}
	updates := make([]heldUpdate, len(raw))
	for i, r := range raw {
		if err := json.Unmarshal(r, &updates[i]); err != nil {
			t.Fatalf("an update: %v: %s", err, r)
		}
		updates[i].raw = string(r)
	}
	return updates
}

// next is the update that comes after the last one, which it confirms.
func (h *holderBot) next() heldUpdate {
	h.t.Helper()
	got := readHeld(h.t, h.bot("getUpdates", map[string]any{"offset": h.offset, "limit": 1, "timeout": botPatience.Seconds()}))
	if len(got) != 1 {
		h.t.Fatalf("%s: no update came", h.iid)
	}
	h.offset = got[0].ID + 1
	return got[0]
}

// waiting are the updates past the last one, once the panel has taken in all there are.
func (h *holderBot) waiting() []heldUpdate {
	h.t.Helper()
	if !h.w.tg.Idle(botPatience) {
		h.t.Fatal("the panel does not take the updates")
	}
	return readHeld(h.t, h.bot("getUpdates", map[string]any{"offset": h.offset}))
}

// hears is the update of person writing text, a second after what was before: the limits of the listener
// are of a second, and the clock of the world stands.
func (h *holderBot) hears(person telegram.Person, text string) heldUpdate {
	h.t.Helper()
	h.w.advance(time.Second)
	h.w.tg.Say(person, text)
	got := h.next()
	if got.Message == nil || got.Message.Chat.ID != person.ID {
		h.t.Fatalf("%s: %q of %d came as %s", h.iid, text, person.ID, got.raw)
	}
	return got
}

// comes is the update of a message of person as a test writes it, a second after what was before.
func (h *holderBot) comes(person telegram.Person, message map[string]any) heldUpdate {
	h.t.Helper()
	h.w.advance(time.Second)
	message["chat"], message["from"] = map[string]any{"id": person.ID, "type": "private"}, map[string]any{"id": person.ID, "first_name": person.FirstName}
	_, err := h.w.tg.Push(map[string]any{"message": message})
	h.w.must(err)
	return h.next()
}

// does is a call of the Bot API that must succeed; it gives the id of the message, 0 without one.
func (h *holderBot) does(method string, params map[string]any) (message int64, answer botAnswer) {
	h.t.Helper()
	answer = h.bot(method, params)
	if !answer.OK {
		h.t.Fatalf("%s: %s: %d %s", h.iid, method, answer.Status, answer.Description)
	}
	var sent heldMessage
	_ = json.Unmarshal(answer.Result, &sent) // true, of some methods
	return sent.ID, answer
}

// apiAnswer is an answer of /api/v1.
type apiAnswer struct {
	Status int
	Body   []byte
}

// code is the panel's code of a refusal, "" of a success.
func (a apiAnswer) code() string {
	var problem struct {
		Detail string `json:"detail"`
	}
	if a.Status >= http.StatusBadRequest {
		_ = json.Unmarshal(a.Body, &problem)
	}
	return problem.Detail
}

// value is the detail of the refusal's first error: the reason, where a code has some.
func (a apiAnswer) value() string {
	var problem struct {
		Errors []struct {
			Value any `json:"value"`
		} `json:"errors"`
	}
	if json.Unmarshal(a.Body, &problem) != nil || len(problem.Errors) == 0 {
		return ""
	}
	return fmt.Sprint(problem.Errors[0].Value)
}

func (a apiAnswer) want(t *testing.T, what string, status int, code string) {
	t.Helper()
	if a.Status != status || a.code() != code {
		t.Errorf("%s: %d %s, want %d %s", what, a.Status, a.Body, status, code)
	}
}

// calls is an operation of /api/v1 by the addon, within interaction unless it is "". A change has an
// Idempotency-Key of its own.
func (a *botAddonProcess) calls(interaction, method, path string, body any) apiAnswer {
	a.t.Helper()
	headers := map[string]string{"Authorization": a.session()}
	if interaction != "" {
		headers[v3auth.InteractionHeader] = interaction
	}
	if method != http.MethodGet {
		headers["Idempotency-Key"] = secure.Token(20)
	}
	status, raw := a.request(method, "/api/v1"+path, headers, body)
	return apiAnswer{Status: status, Body: raw}
}

// about is an operation of the account of u, within its interaction.
func (h *holderBot) about(u heldUpdate, method, path string, body any) apiAnswer {
	h.t.Helper()
	return h.calls(u.Mikan.Interaction, method, "/accounts/"+u.Mikan.Account+path, body)
}

// answered reads the body of a success of that status.
func answered[T any](t *testing.T, what string, a apiAnswer, status int) T {
	t.Helper()
	var out T
	if a.Status != status {
		t.Fatalf("%s: %d %s", what, a.Status, a.Body)
	}
	if err := json.Unmarshal(a.Body, &out); err != nil {
		t.Fatalf("%s: %v: %s", what, err, a.Body)
	}
	return out
}

// botNotice is a notice to the holder.
type botNotice struct {
	Type        string         `json:"type"`
	TgID        int64          `json:"tg_id"`
	User        int64          `json:"user"`
	Interaction string         `json:"interaction"`
	Account     string         `json:"account"`
	Vars        map[string]any `json:"vars"`
}

// noticed is the next notice of the holder's inbox, which it acknowledges.
func (h *holderBot) noticed() botNotice {
	h.t.Helper()
	status, raw := h.api("/api/v1/addon/inbox/poll", map[string]any{"lanes": []string{"events"}, "max": 1, "wait_ms": botPatience.Milliseconds()})
	type inboxItems struct {
		Items []struct {
			ID   json.RawMessage `json:"id"`
			Kind string          `json:"kind"`
			Body botNotice       `json:"body"`
		} `json:"items"`
	}
	got := answered[inboxItems](h.t, "the inbox", apiAnswer{status, raw}, http.StatusOK)
	if len(got.Items) != 1 || got.Items[0].Kind != "bot.notice" {
		h.t.Fatalf("%s: the inbox has %s", h.iid, raw)
	}
	status, raw = h.api("/api/v1/addon/inbox/ack", map[string]any{"lane": "events", "upto": got.Items[0].ID})
	if status != http.StatusOK {
		h.t.Fatalf("%s: the acknowledgement: %d %s", h.iid, status, raw)
	}
	return got.Items[0].Body
}

// panelQuestion is a message of the panel's own with the two buttons of a question.
type panelQuestion struct {
	person  telegram.Person
	Message int64  `json:"message_id"`
	Text    string `json:"text"`
	Markup  struct {
		Rows [][]struct {
			Data string `json:"callback_data"`
		} `json:"inline_keyboard"`
	} `json:"reply_markup"`
}

// asked is the question the panel asks person, the last there is.
func (w *botWorld) asked(person telegram.Person) panelQuestion {
	w.t.Helper()
	for deadline := time.Now().Add(botPatience); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if q, open := w.question(person); open {
			return q
		}
	}
	w.t.Fatalf("%d is asked nothing", person.ID)
	return panelQuestion{}
}

// question is the last message of person's chat with a question of the panel; false: there is none.
func (w *botWorld) question(person telegram.Person) (panelQuestion, bool) {
	w.t.Helper()
	for _, m := range slices.Backward(w.tg.Messages(person.ID)) {
		raw, err := json.Marshal(m)
		w.must(err)
		q := panelQuestion{person: person}
		w.must(json.Unmarshal(raw, &q))
		if len(q.Markup.Rows) > 0 && strings.HasPrefix(q.Markup.Rows[0][0].Data, "~0:") {
			return q, true
		}
	}
	return panelQuestion{}, false
}

// data is what the button of the answer has.
func (q panelQuestion) data(answer string) string {
	for _, row := range q.Markup.Rows {
		for _, b := range row {
			if strings.HasPrefix(b.Data, "~0:"+answer+":") {
				return b.Data
			}
		}
	}
	return ""
}

// press has person press data under message, and waits for the panel to be done with it.
func (w *botWorld) press(person telegram.Person, message int64, data string) {
	w.t.Helper()
	from := w.tg.Count()
	if _, err := w.tg.Press(person, message, data); err != nil {
		w.t.Fatal(err)
	}
	if _, ok := w.tg.Until(from, botPatience, func(calls []telegram.Call) bool {
		return slices.ContainsFunc(calls, func(c telegram.Call) bool { return c.Method == "answerCallbackQuery" })
	}); !ok {
		w.t.Fatalf("the press %q is not answered", data)
	}
}

// answers has the one asked answer q, "y" or "n".
func (w *botWorld) answers(q panelQuestion, answer string) {
	w.t.Helper()
	w.press(q.person, q.Message, q.data(answer))
}

// one is the number a query gives.
func (w *botWorld) one(query string, args ...any) (n int64) {
	w.t.Helper()
	w.must(w.st.DB.QueryRowContext(w.ctx, query, args...).Scan(&n))
	return n
}

// ownerOf is the Telegram account of a subscription, 0 without one.
func (w *botWorld) ownerOf(user int64) int64 {
	w.t.Helper()
	return w.one(`SELECT COALESCE(max(tg_id), 0) FROM tg_links WHERE user_id = $1`, user)
}

// tokenOf is the secret in the address of a subscription.
func (w *botWorld) tokenOf(user int64) (token string) {
	w.t.Helper()
	w.must(w.st.DB.QueryRowContext(w.ctx, `SELECT sub_token FROM users WHERE id = $1`, user).Scan(&token))
	return token
}

// codeOf is a code that links a subscription, as its page gives it.
func (w *botWorld) codeOf(user int64) string {
	w.t.Helper()
	_, code, ok := strings.Cut(w.p.Gateway.LinkURL(w.ctx, user), "?start=")
	if !ok {
		w.t.Fatal("the panel gives no code")
	}
	return code
}

// admin is a request of the signed-in admin.
func (w *botWorld) admin(method, path string, body any) apiAnswer {
	w.t.Helper()
	if w.csrf == "" {
		if resp, out := w.login(password, ""); resp.StatusCode != http.StatusOK {
			w.t.Fatalf("the admin signs in: %d %s", resp.StatusCode, out)
		}
	}
	resp, out := w.do(method, "/"+adminPath+"/api/v1"+path, body, map[string]string{"X-CSRF-Token": w.csrf})
	return apiAnswer{resp.StatusCode, out}
}

// asksOwners is accounts:link with a budget: the admin alone gives an addon from the registry one.
const asksOwners = `{"objects": ["subject"], "limits": {"transfers_per_day": 20}}`

// allow sets a scope of the grant of iid.
func (w *botWorld) allow(iid, scope, permission string) {
	w.t.Helper()
	w.exec(`UPDATE addon_grants_v3 SET permissions = permissions || jsonb_build_object($1::TEXT, $2::JSONB) WHERE iid = $3`, scope, permission, iid)
}

// handOver gives the bot to iid by the admin's word, as POST /addon-installs/{iid}/holder does. That one
// takes the word against the manifest, and those of a botWorld are stubs.
func (w *botWorld) handOver(iid string) {
	w.t.Helper()
	contacts := addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorBotContacts}}
	var from string
	w.must(w.st.Tx(w.ctx, func(q *db.Queries) error {
		if err := q.LockAddonInstalling(w.ctx); err != nil {
			return err
		}
		card, err := w.p.AddonGrants.Card(w.ctx, q, iid)
		if err != nil {
			return err
		}
		from, err = w.p.BotHolder.Hand(w.ctx, q, w.p.AddonGrants, iid, v3auth.Change{BaseRev: card.Install.Grant.Rev,
			Permissions: addonauth.Grant{"bot:holder": contacts, "bot:notices": contacts}, ConsentSHA256: strings.Repeat("d", 64), Told: []string{"bot:holder", "bot:notices"}})
		return err
	}))
	w.must(w.p.BotHolder.Moved(w.ctx, from))
}

func userPath(id int64) string { return "/users/" + strconv.FormatInt(id, 10) }
