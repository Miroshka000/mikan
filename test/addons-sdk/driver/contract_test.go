//go:build linux && addonssdk

package driver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/test/addons-net/panelapi"
)

// The contract of §13.6 as the SDK of the language and a real panel keep it together: the refusals here are
// the panel's own, and the SDK has to take them as it takes those of the scenarios in testdata. The addon
// is contractapp, a process of the admin's behind a wire (wire_test.go).

// pathBeat is the call of the scenario calls.
const pathBeat = "/api/v1/addon/kv/beat"

// contractPrograms start contractapp from the directory prepare.sh has made for it.
var contractPrograms = map[string][]string{"go": {"./app"}, "ts": {"node", "app.ts"}, "py": {"venv/bin/python", "app.py"}}

// told is a line contractapp says of its scenario.
type told struct {
	Can   map[string]bool `json:"can"`
	Alert string          `json:"alert"`
	Later string          `json:"later"`
	First string          `json:"first"`
	Again string          `json:"again"`
	Call  string          `json:"call"`
	Event int64           `json:"event"`
	User  int64           `json:"user"`
	Gap   *struct {
		After  int64 `json:"after"`
		Resume int64 `json:"resume"`
	} `json:"gap"`
}

// contracted is contractapp once it is installed, without the permission it can do without.
var contracted struct {
	iid string
	env map[string]string
}

func contractAddon(t *testing.T) string {
	t.Helper()
	if contracted.iid == "" {
		iid := approve(t, panelapi.Approval{Manifest: fileOf(t, "contract/mikan.addon.json"), Denied: []string{"alerts:send"}})
		contracted.env, contracted.iid = credentials(t, iid), iid
	}
	return contracted.iid
}

// contractApp is contractapp at one scenario.
type contractApp struct {
	*program
	wire *wire
}

// plays starts a scenario; user is what the scenario is about, 0 for none.
func plays(t *testing.T, scenario string, user int64) *contractApp {
	t.Helper()
	contractAddon(t)
	w := newWire(t, contracted.env["MIKAN_API"])
	return &contractApp{wire: w, program: playsBehind(t, w, scenario, user)}
}

func playsBehind(t *testing.T, w *wire, scenario string, user int64) *program {
	t.Helper()
	start := contractPrograms[here.lang]
	return begin(t, map[string]string{"MIKAN_API": w.server.URL, "MIKAN_BOOTSTRAP_FILE": contracted.env["MIKAN_BOOTSTRAP_FILE"],
		"CONTRACT_SCENARIO": scenario, "CONTRACT_USER": strconv.FormatInt(user, 10)}, "contract", start[0], start[1:]...)
}

// lines are what the program has told so far.
func (p *program) lines() (all []told) {
	for line := range strings.Lines(p.said.String()) {
		var one told
		// The journal is between them, and the last line may be half there.
		if strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &one) == nil {
			all = append(all, one)
		}
	}
	return all
}

// tells waits for a line ok takes.
func (p *program) tells(t *testing.T, what string, ok func(told) bool) (found told) {
	t.Helper()
	if !until(startWait, func() bool {
		for _, one := range p.lines() {
			if ok(one) {
				found = one
				return true
			}
		}
		return false
	}) {
		t.Fatalf("the program does not tell %s", what)
	}
	return found
}

// goesOn waits until calls made from now on succeed again, several in a row.
func (p *program) goesOn(t *testing.T) {
	t.Helper()
	const inARow = 5
	from := len(p.lines())
	if !until(startWait, func() bool {
		calls := p.lines()[from:]
		if len(calls) < inARow {
			return false
		}
		for _, one := range calls[len(calls)-inARow:] {
			if one.Call != "ok" {
				return false
			}
		}
		return true
	}) {
		t.Fatal("the calls of the program do not succeed")
	}
}

// Without the permission the admin has not given the addon is healthy and knows it. What the panel would
// refuse, and what this one is too old for, it is not even asked.
func TestContractGrant(t *testing.T) {
	app := plays(t, "grant", 0)
	got := app.tells(t, "its permissions", func(o told) bool { return o.Can != nil })
	if !got.Can["users:grant"] || got.Can["alerts:send"] {
		t.Errorf("Can says %v", got.Can)
	}
	if got.Alert != "scope" || got.Later != "unsupported" {
		t.Errorf("a call outside the grant is %q, one of a later minor %q", got.Alert, got.Later)
	}
	if asked := app.wire.since(time.Time{}, func(e exchange) bool { return e.path == "/api/v1/addon/alerts" || e.path == "/api/v1/of-3-9" }); len(asked) != 0 {
		t.Errorf("the panel is asked all the same: %+v", asked)
	}
	if c := awaitRunning(t, contractAddon(t)); !strings.HasPrefix(c.Health.SDK, here.lang+"/") {
		t.Errorf("the addon says it is %q", c.Health.SDK)
	}
	if journal := app.said.String(); !strings.Contains(journal, "the addon starts with ") || secret.MatchString(journal) {
		t.Error("the credential the author has put into the journal is there, or its line is not")
	}
}

// The answer to a change is lost on its way: the SDK asks again under the same key and learns that it is
// done. Nor does the author's second call under that name do more.
func TestContractKeys(t *testing.T) {
	contractAddon(t)
	user, _ := newUser(t)
	had := expiry(t, user)
	extend := fmt.Sprintf("/api/v1/users/%d/extend", user)
	w := newWire(t, contracted.env["MIKAN_API"])
	w.has(first(1, func(e *exchange) bool { return e.path == extend && e.status < http.StatusMultipleChoices }), nil)
	app := playsBehind(t, w, "keys", user)
	if got := app.tells(t, "of its calls", func(o told) bool { return o.First != "" }); got.First != "ok" || got.Again != "ok" {
		t.Errorf("the calls are %q and %q", got.First, got.Again)
	}
	calls := w.since(time.Time{}, to(extend))
	if len(calls) != 3 {
		t.Fatalf("the panel is asked %d times, want the lost call, its repeat and the author's second", len(calls))
	}
	for _, e := range calls {
		if e.key == "" || e.key != calls[0].key || e.status/100 != 2 {
			t.Errorf("a call with the key %q is answered with %d, the first had %q", e.key, e.status, calls[0].key)
		}
	}
	if got, want := expiry(t, user), had.AddDate(0, 0, 1); !got.Equal(want) {
		t.Errorf("the subscription ends %v, want %v", got, want)
	}
}

// besides begins one more session of the addon by its own handshake, and gives the token. The panel keeps
// two for an installation.
func (a *contractApp) besides(t *testing.T) string {
	t.Helper()
	return handshake(t, contracted.env, string(a.wire.lastHello()))
}

// A program at work has the panel refuse it in every way that passes, and goes on by itself.
func TestContractSession(t *testing.T) {
	iid := contractAddon(t)
	app := plays(t, "calls", 0)
	app.goesOn(t)

	t.Run("429 of the panel", func(t *testing.T) {
		began := time.Now()
		limited := func(e exchange) bool { return e.path == pathBeat && e.status == http.StatusTooManyRequests }
		app.wire.flooded(t, app.besides(t), func() bool { return len(app.wire.since(began, limited)) > 0 })
		app.goesOn(t)
		wantPauses(t, app.wire.since(began, to(pathBeat)), http.StatusTooManyRequests)
	})
	t.Run("503", func(t *testing.T) {
		const times = 2
		began := time.Now()
		app.wire.has(nil, first(times, func(e *exchange) bool { return e.path == pathBeat }))
		app.goesOn(t)
		if n := wantPauses(t, app.wire.since(began, to(pathBeat)), http.StatusServiceUnavailable); n != times {
			t.Errorf("%d calls met a busy panel, want %d", n, times)
		}
	})
	t.Run("401", func(t *testing.T) {
		began := time.Now()
		app.besides(t)
		app.besides(t)
		app.wantOneSession(t, began, http.StatusUnauthorized)
	})
	t.Run("rotate", func(t *testing.T) {
		before, began := cardOf(t, iid), time.Now()
		run(t, "mikan", "addon", "rotate", iid)
		awaitSession(t, iid, before)
		app.wantOneSession(t, began, 0)
	})
	t.Run("the panel restarts", func(t *testing.T) {
		run(t, "docker", "compose", "--project-directory", here.root, "restart", "panel")
		if !until(startWait, func() bool { _, err := here.panel.Card(t.Context(), iid); return err == nil }) {
			t.Fatal("the panel does not come back")
		}
		app.goesOn(t)
		awaitRunning(t, iid)
	})
	t.Run("suspended", func(t *testing.T) { app.isSuspended(t, iid) })
}

// flooded asks the panel by token as fast as it answers until done, past the rate of the installation. Two
// at once: the panel lets three.
func (w *wire) flooded(t *testing.T, token string, done func() bool) {
	t.Helper()
	over := make(chan struct{})
	var askers sync.WaitGroup
	for range 2 {
		askers.Go(func() {
			for {
				select {
				case <-over:
					return
				default:
					w.asks(t, token)
				}
			}
		})
	}
	met := until(patience, done)
	close(over)
	askers.Wait()
	if !met {
		t.Fatal("the program does not meet the limit")
	}
}

// asks makes a call past the wire; what the panel says to it does not matter.
func (w *wire) asks(t *testing.T, token string) {
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, w.panel+pathBeat, nil)
	if err != nil {
		t.Error(err)
		return
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if response, err := http.DefaultClient.Do(request); err == nil {
		_ = response.Body.Close()
	}
}

// wantOneSession wants the program to come back from tokens that are void by one handshake that succeeds,
// and no call after it to be refused. status is what the panel says of such a token, 0 for any refusal.
func (a *contractApp) wantOneSession(t *testing.T, began time.Time, status int) {
	t.Helper()
	fresh := func(e exchange) bool { return e.path == pathSession && e.status == http.StatusOK }
	if !until(startWait, func() bool { return len(a.wire.since(began, fresh)) > 0 }) {
		t.Fatal("the program begins no new session")
	}
	a.goesOn(t)
	sessions := a.wire.since(began, fresh)
	if len(sessions) != 1 {
		t.Errorf("the program has begun %d sessions, want one", len(sessions))
	}
	refused := func(e exchange) bool {
		return e.path != pathSession && (e.status == http.StatusUnauthorized || e.status == http.StatusConflict)
	}
	voided := a.wire.since(began, refused)
	if len(voided) == 0 || (status != 0 && voided[0].status != status) {
		t.Errorf("the panel has not refused the token as it should: %+v", voided)
	}
	if after := a.wire.since(sessions[0].answered, refused); len(after) != 0 {
		t.Errorf("the panel refuses the new token as well: %+v", after)
	}
}

// isSuspended: the program ends by the panel's word on why, without asking on and on, and so does one the
// admin's supervisor starts meanwhile, after one question. Once the admin resumes it, it works.
func (a *contractApp) isSuspended(t *testing.T, iid string) {
	const inFlight = 5 // a poll of each lane, the call, and what begins as they come back
	here.call(t, http.MethodPost, addonPath(iid, "/suspend"), map[string]string{"reason": "admin"}, nil)
	suspended := time.Now()
	wantRefused := func(p *program) {
		t.Helper()
		if code := p.ends(t); code != 1 || !strings.Contains(p.said.String(), "mikan: grant_suspended") {
			t.Errorf("the program ends with %d and does not say why", code)
		}
	}
	wantRefused(a.program)
	if asked := a.wire.since(suspended, func(exchange) bool { return true }); len(asked) > inFlight {
		t.Errorf("a suspended addon asks %d times", len(asked))
	}

	again := time.Now()
	wantRefused(playsBehind(t, a.wire, "calls", 0))
	if asked := a.wire.since(again, func(e exchange) bool { return e.status != http.StatusTooManyRequests }); len(asked) != 1 || asked[0].path != pathSession {
		t.Errorf("a program started while suspended asks %+v, want one handshake", asked)
	}
	here.call(t, http.MethodPost, addonPath(iid, "/resume"), map[string]string{"password": here.panel.Password}, nil)
	playsBehind(t, a.wire, "calls", 0).goesOn(t)
}

// The program dies with the day given and the event not acked. The next one gets the event again, by the
// same id, and the day stays one.
func TestContractEventAgain(t *testing.T) {
	contractAddon(t)
	user, _ := newUser(t)
	had := expiry(t, user)
	its := func(o told) bool { return o.User == user }
	dies := plays(t, "events", user)
	once := dies.tells(t, "the event", its)
	dies.ends(t)
	lives := playsBehind(t, dies.wire, "events", 0)
	if again := lives.tells(t, "the event once more", its); again.Event != once.Event {
		t.Errorf("the event comes as %d, and before as %d", again.Event, once.Event)
	}
	if got, want := expiry(t, user), had.AddDate(0, 0, 1); !got.Equal(want) {
		t.Errorf("the subscription ends %v, want %v", got, want)
	}
}

// pruneFeed is what the panel does with the events of more than a week ago (PruneAddonEvents), to all.
const pruneFeed = `WITH pruned AS (DELETE FROM addon_events RETURNING id)
UPDATE addon_feed_state SET pruned_upto = GREATEST(pruned_upto, (SELECT max(id) FROM pruned)) WHERE EXISTS (SELECT 1 FROM pruned)`

// The addon was away for longer than the feed keeps: it hears of the gap, and then of what came after it.
func TestContractGap(t *testing.T) {
	contractAddon(t)
	missed, _ := newUser(t)
	run(t, "docker", "compose", "--project-directory", here.root, "exec", "-T", "postgres",
		"psql", "-X", "-q", "-v", "ON_ERROR_STOP=1", "-h", "/run/postgresql", "-U", "mikan", "-d", "mikan", "-c", pruneFeed)
	came, _ := newUser(t)
	app := plays(t, "events", 0)
	gap := app.tells(t, "the gap", func(o told) bool { return o.Gap != nil }).Gap
	event := app.tells(t, "the event after it", func(o told) bool { return o.User == came })
	if gap.Resume <= gap.After || event.Event < gap.Resume {
		t.Errorf("the gap is %+v, and the event after it %d", *gap, event.Event)
	}
	for _, one := range app.lines() {
		if one.User == missed {
			t.Error("the event of the gap has come")
		}
	}
}
