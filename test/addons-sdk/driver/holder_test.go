//go:build linux && addonssdk

package driver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/test/addons-net/panelapi"
	"mikan/test/addons-net/report"
)

const (
	holderRef  = "local/holder-bot"
	scopeChats = "bot:chats"

	// noticeWait: an event that failed comes again once its lease is over, a minute and a half later.
	noticeWait = 3 * time.Minute
)

// dialect is where the examples of the languages differ.
type dialect struct {
	welcome  string // the field of the settings with the greeting
	greeting string // without one
	// statusButton: the menu leads to the page of the settings.
	statusButton bool
}

var dialects = map[string]dialect{
	"go": {"welcome", "Здравствуйте! Это бот сервиса.", true},
	"ts": {"welcome_text", "Здравствуйте! Это ваш VPN-бот.", false},
	"py": {"welcome", "Здравствуйте! Это бот сервиса.", true},
}

func ours() dialect { return dialects[here.lang] }

// holderIID is the example, once it is installed.
var holderIID string

// holder is the example at work, which the admin has not given bot:chats at first.
func holder(t *testing.T) string {
	t.Helper()
	if holderIID == "" {
		holderIID = approve(t, panelapi.Approval{Manifest: built(t, "holder", holderRef), Denied: []string{scopeChats}, TakeHolder: true})
	}
	awaitRunning(t, holderIID)
	return holderIID
}

// staffed is holder with the chat of the staff.
func staffed(t *testing.T) string {
	t.Helper()
	iid := holder(t)
	before := cardOf(t, iid)
	if before.has(scopeChats) {
		return iid
	}
	here.call(t, http.MethodPatch, addonPath(iid, "/grant"), map[string]any{"rev": before.Grant.Rev,
		"scopes": map[string]any{scopeChats: map[string]any{}}, "password": here.panel.Password}, nil)
	var look struct {
		SHA256 string `json:"chat_sha256"`
	}
	chat := strconv.Itoa(staffChat)
	here.call(t, http.MethodPost, addonPath(iid, "/chats/check"), map[string]any{"chat": chat}, &look)
	here.call(t, http.MethodPost, addonPath(iid, "/chats"), map[string]any{"chat": chat, "chat_sha256": look.SHA256, "password": here.panel.Password}, nil)
	awaitSession(t, iid, before) // by which the addon knows of its new permission
	return iid
}

// linked is a subscriber whose code the bot has taken, and the menu he got.
func linked(t *testing.T) (subscriber, message) {
	t.Helper()
	s, start := newLink(t)
	s.says(t, start)
	s.next(t, "the word on the code", saying("Подписка привязана."))
	return s, s.next(t, "the menu", offering(s.data("link"), ""))
}

// data is how the callback_data of a button about his subscription begins.
func (s subscriber) data(action string) string { return fmt.Sprintf("%s:%d", action, s.user) }

// invoiced presses his way from the menu to an invoice in Stars, and gives the choice of ways to pay and the
// message of the invoice.
func (s subscriber) invoiced(t *testing.T, menu message) (choice, invoice message) {
	t.Helper()
	renew := menu.button(pressing(s.data("buy")+":", ""))
	if renew == nil {
		t.Fatalf("the menu does not offer to renew: %+v", menu)
	}
	s.presses(t, menu, renew)
	choice = s.next(t, "the choice of ways to pay", offering(s.data("pay")+":", ":stars"))
	return choice, s.orders(t, choice)
}

func (s subscriber) orders(t *testing.T, choice message) message {
	t.Helper()
	s.presses(t, choice, choice.button(pressing(s.data("pay")+":", ":stars")))
	return s.next(t, "the invoice", func(m message) bool { return m.button(isInvoice) != nil })
}

func isInvoice(b button) bool { return strings.HasPrefix(b.URL, "https://t.me/$") }

func (s subscriber) pays(t *testing.T, invoice message) {
	t.Helper()
	s.push(t, map[string]any{"pay": invoice.button(isInvoice).URL})
}

var (
	paidNotice = saying(fmt.Sprintf("Оплата %d XTR прошла", stars))
	staffPost  = saying(fmt.Sprintf("Оплата %d XTR: ", stars))
)

// The admin has not given the chats, which the addon can do without: it is healthy and sells, and nobody
// but the subscriber hears of it.
func TestHolderWithoutChats(t *testing.T) {
	iid := holder(t)
	c := cardOf(t, iid)
	if !c.Holder || c.has(scopeChats) || !strings.HasPrefix(c.Health.SDK, here.lang+"/") {
		t.Fatalf("the card is %+v", c)
	}
	s, menu := linked(t)
	_, invoice := s.invoiced(t, menu)
	s.pays(t, invoice)
	s.next(t, "the notice of the payment", paidNotice)
	s.next(t, "the menu after it", offering(s.data("link"), ""))
	if posts := count((&chat{id: staffChat}).messages(t), staffPost); posts != 0 {
		t.Errorf("the staff has %d posts", posts)
	}
	if c := cardOf(t, iid); c.State != "running" {
		t.Errorf("the addon is %s (%s)", c.State, c.StateReason)
	}
}

func TestHolderGreets(t *testing.T) {
	holder(t)
	guest := newPerson()
	guest.says(t, "/start")
	if menu := guest.next(t, "the greeting", saying(ours().greeting)); !strings.Contains(menu.Text, "Подписок пока нет.") {
		t.Errorf("a stranger's menu is %q", menu.Text)
	}
	guest.says(t, "/start "+strings.Repeat("A", 8))
	guest.next(t, "a menu for a link of the bot's own", saying(ours().greeting))
	linked(t) // with a code of the panel's
}

// A payment moves the subscription once, and each hears of it in his own words: the subscriber by the
// notice, the staff without a word on who has paid.
func TestHolderSells(t *testing.T) {
	staffed(t)
	staff := &chat{id: staffChat}
	staff.catchUp(t)
	s, menu := linked(t)
	had := expiry(t, s.user)
	_, invoice := s.invoiced(t, menu)
	s.pays(t, invoice)
	s.next(t, "the notice of the payment", paidNotice)
	if got, want := expiry(t, s.user), had.AddDate(0, 0, termDays); !got.Equal(want) {
		t.Errorf("the subscription ends %v, want %v", got, want)
	}
	post := staff.next(t, "the post to the staff", staffPost)
	for _, own := range []string{strconv.FormatInt(s.id, 10), fmt.Sprintf("№%d", s.user), "stand-"} {
		if strings.Contains(post.Text, own) {
			t.Errorf("the staff reads who has paid: %q", post.Text)
		}
	}
}

// Every press is an order of its own. While an invoice is open the panel gives it again, so a second tap is
// no second charge; once it is paid the same button makes another one, and both terms are the subscriber's.
func TestHolderSellsAgain(t *testing.T) {
	holder(t)
	s, menu := linked(t)
	had := expiry(t, s.user)
	choice, first := s.invoiced(t, menu)
	if again := s.orders(t, choice); again.button(isInvoice).URL != first.button(isInvoice).URL {
		t.Error("a second tap has made a second invoice beside the open one")
	}
	s.pays(t, first)
	s.next(t, "the notice of the payment", paidNotice)
	second := s.orders(t, choice)
	if second.button(isInvoice).URL == first.button(isInvoice).URL {
		t.Fatal("the button gives the invoice that is paid")
	}
	s.pays(t, second)
	s.next(t, "the notice of the second payment", paidNotice)
	if got, want := expiry(t, s.user), had.AddDate(0, 0, 2*termDays); !got.Equal(want) {
		t.Errorf("the subscription ends %v, want %v", got, want)
	}
}

// The panel puts the address where the addon has written a placeholder, in the text and in the buttons.
func TestHolderSendsTheLink(t *testing.T) {
	holder(t)
	s, menu := linked(t)
	s.presses(t, menu, menu.button(pressing(s.data("link"), "")))
	got := s.next(t, "the address of the subscription", saying(s.url))
	if got.button(func(b button) bool { return b.Copy.Text == s.url }) == nil {
		t.Error("no button copies the address")
	}
	if strings.Contains(got.Text, "{{mikan:") {
		t.Error("a placeholder is left in the text")
	}
}

// form is what the admin sees of the settings.
type form struct {
	Rev    int64  `json:"rev"`
	Builds string `json:"builds"`
}

// saves is the admin saving the settings of iid, more being the rest of the request.
func saves(t *testing.T, iid string, values, more map[string]any) (verified string, err error) {
	t.Helper()
	var now form
	here.call(t, http.MethodGet, addonPath(iid, "/settings"), nil, &now)
	body := map[string]any{"values": values, "rev": now.Rev, "builds": now.Builds}
	for name, value := range more {
		body[name] = value
	}
	var saved struct {
		Verified string `json:"verified"`
	}
	err = here.panel.Call(t.Context(), http.MethodPut, addonPath(iid, "/settings"), body, &saved)
	return saved.Verified, err
}

// wantField wants err to be the refusal of a field of the form with the code, and gives its value.
func wantField(t *testing.T, what string, err error, field, code string) (value any) {
	t.Helper()
	var refused *panelapi.StatusError
	if !errors.As(err, &refused) {
		t.Fatalf("%s: %v", what, err)
	}
	var body struct {
		Errors []struct {
			Location string `json:"location"`
			Message  string `json:"message"`
			Value    any    `json:"value"`
		} `json:"errors"`
	}
	if json.Unmarshal([]byte(refused.Body), &body) != nil || len(body.Errors) == 0 || body.Errors[0].Message != code || body.Errors[0].Location != "body.values."+field {
		t.Fatalf("%s: %v, want %s at %s", what, err, code, field)
	}
	return body.Errors[0].Value
}

// The addon judges what the admin enters, a key of his gets into no field, a new host waits for his yes, and
// the addon works by the values once they are saved. The page of the settings opens for it, by the proxy.
func TestHolderSettings(t *testing.T) {
	iid := staffed(t)
	field := ours().welcome
	_, err := saves(t, iid, map[string]any{field: strings.Repeat("я", 1001)}, nil)
	wantField(t, "a greeting too long", err, field, "addon_problem")

	var made struct {
		Key string `json:"key"`
	}
	here.call(t, http.MethodPost, "/api/v1/api-keys", map[string]string{"name": "stand", "scope": "read", "password": here.panel.Password}, &made)
	_, err = saves(t, iid, map[string]any{field: made.Key}, nil)
	var refused *panelapi.StatusError
	if !errors.As(err, &refused) || refused.Status != http.StatusForbidden || !strings.Contains(refused.Body, "admin_credential_refused") {
		t.Errorf("a key of the panel's API in a field: %v", err)
	}

	page := "https://allowed." + here.zone + "/"
	values := map[string]any{field: "Привет со стенда", "status_url": page}
	_, err = saves(t, iid, values, nil)
	host := wantField(t, "a host nobody has approved", err, "status_url", "host_not_approved")
	verified, err := saves(t, iid, values, map[string]any{"approve_hosts": []any{host}, "password": here.panel.Password})
	if err != nil || verified != "ok" {
		t.Fatalf("the settings are saved as %q, %v", verified, err)
	}

	guest := newPerson()
	var menu message
	if !until(patience, func() bool { // the addon hears of the change in its own time
		guest.says(t, "/menu")
		menu = guest.next(t, "the menu", saying("Подписок пока нет."))
		return strings.HasPrefix(menu.Text, "Привет со стенда")
	}) {
		t.Fatalf("the menu is still %q", menu.Text)
	}
	if there := menu.button(func(b button) bool { return b.URL == page }) != nil; there != ours().statusButton {
		t.Errorf("the menu leads to the page of the settings: %t", there)
	}
	awaitCheck(t, iid)
}

// awaitCheck presses Check until the addon finds nothing wrong: the proxy takes the new host in its own time.
func awaitCheck(t *testing.T, iid string) {
	t.Helper()
	var found struct {
		Status   string          `json:"status"`
		Problems json.RawMessage `json:"problems"`
	}
	if !until(patience, func() bool {
		here.call(t, http.MethodPost, addonPath(iid, "/check"), nil, &found)
		return found.Status == "ok"
	}) {
		t.Fatalf("Check says %s: %s", found.Status, found.Problems)
	}
}

// Past the proxy there is no way out: the page Check opens is out of reach for the container itself.
func TestHolderHasOneWayOut(t *testing.T) {
	iid := holder(t)
	pid := run(t, "docker", "inspect", "--format", "{{.State.Pid}}", containerOf(iid))
	probe := filepath.Join(here.programs, "probe")
	site := here.internet + ":443"
	reach := func(command ...string) report.Outcome {
		var found report.Report
		readJSON(t, []byte(run(t, command[0], append(command[1:], "-timeout", "3s", site)...)), &found)
		return found.Reach[0].Outcome
	}
	if got := reach(probe, "tcp"); got != report.Passed {
		t.Fatalf("the site is %s from the server: nothing would be known", got)
	}
	// The routes of the container lead to its bridge alone, and what never leaves it tells nothing of the
	// firewall: out of its interface the attempt goes whatever they say.
	if got := reach("nsenter", "-t", pid, "-n", probe, "tcp", "-device", "eth0"); !got.Blocked() {
		t.Errorf("the site is %s from the container", got)
	}
}

// Telegram fails as the subscriber is to hear of his payment: the notice comes again, and he reads it once.
func TestHolderNoticeSurvivesAFailure(t *testing.T) {
	holder(t)
	s, menu := linked(t)
	_, invoice := s.invoiced(t, menu)
	earlier, _ := madeCalls(t, 0)
	if err := toTelegram(t.Context(), "fail", map[string]any{"method": "sendMessage", "code": 500, "times": 1}, nil); err != nil {
		t.Fatal(err)
	}
	s.pays(t, invoice)
	s.within(t, noticeWait, "the notice of the payment", paidNotice)
	s.next(t, "the menu after it", offering(s.data("link"), ""))
	if n := count(s.messages(t), paidNotice); n != 1 {
		t.Errorf("the notice came %d times", n)
	}
	failed := 0
	calls, _ := madeCalls(t, len(earlier))
	for _, call := range calls {
		if to, _ := call.Body["chat_id"].(float64); call.Refused != nil && int64(to) == s.id {
			failed++
		}
	}
	if failed == 0 {
		t.Error("Telegram has refused him nothing: the failure went to somebody else")
	}
}

// The admin suspends the addon, and it ends by the panel's word on why; once he resumes it, it goes on.
func TestHolderIsSuspended(t *testing.T) {
	iid := holder(t)
	journal := exec.Command("docker", "logs", "--follow", containerOf(iid))
	var said bytes.Buffer
	journal.Stdout, journal.Stderr = &said, &said
	if err := journal.Start(); err != nil {
		t.Fatal(err)
	}
	here.call(t, http.MethodPost, addonPath(iid, "/suspend"), map[string]string{"reason": "admin"}, nil)
	over := time.AfterFunc(patience, func() { _ = journal.Process.Kill() })
	defer over.Stop()
	if err := journal.Wait(); err != nil { // it ends with the container
		t.Fatalf("the container goes on: %v", err)
	}
	here.journals = append(here.journals, said.String())
	if !strings.Contains(said.String(), "mikan: grant_suspended") {
		t.Errorf("the addon does not say why it has ended:\n%s", said.String())
	}
	if c := cardOf(t, iid); c.State != "suspended" {
		t.Errorf("the addon is %s (%s)", c.State, c.StateReason)
	}
	here.call(t, http.MethodPost, addonPath(iid, "/resume"), map[string]string{"password": here.panel.Password}, nil)
	awaitRunning(t, iid)
	answers(t)
}

// answers: the bot answers somebody new.
func answers(t *testing.T) {
	t.Helper()
	guest := newPerson()
	guest.says(t, "/menu")
	guest.within(t, startWait, "the menu", saying("Подписок пока нет."))
}

func TestHolderHasNewTokens(t *testing.T) {
	iid := holder(t)
	before := cardOf(t, iid)
	keepJournal(t, iid)
	run(t, "mikan", "addon", "rotate", iid)
	awaitSession(t, iid, before)
	answers(t)
}

// The panel restarts under the polls of the addon. What a subscriber writes meanwhile is answered, and maybe
// twice: an update handled as the panel went down, and not confirmed, comes again.
func TestHolderOutlivesThePanel(t *testing.T) {
	iid := holder(t)
	guest := newPerson()
	restarted := make(chan error, 1)
	go func() {
		_, err := command("docker", "compose", "--project-directory", here.root, "restart", "panel")
		restarted <- err
	}()
	guest.says(t, "/menu")
	if err := <-restarted; err != nil {
		t.Fatal(err)
	}
	if !until(startWait, func() bool { _, err := here.panel.Card(t.Context(), iid); return err == nil }) {
		t.Fatal("the panel does not come back")
	}
	guest.within(t, startWait, "the menu", saying("Подписок пока нет."))
	awaitRunning(t, iid)
	answers(t)
}
