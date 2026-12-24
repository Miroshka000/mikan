//go:build load

package app

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

// The load of a service of thousands of subscribers (§16.12): the panel, the official bot, a payment
// adapter and an addon that follows the subscriptions, each by its own limits, before a Telegram that
// holds the bot to its own. It runs by its tag alone (addons-load.yml).

const (
	fromAdmin  = "The servers are updated tonight"
	fromHolder = "Tell a friend about us"

	// buyersAtOnce are the subscribers who go through the menu and buy while all is sent, a tap each
	// buyerLooks.
	buyersAtOnce = 50
	buyerLooks   = 10 * time.Second
	// answerWithin is how long 95 of 100 answers of the bot may take.
	answerWithin = 2 * time.Second

	// holderRate is how many messages a second the bot's holder sends by itself, a quarter of what an addon
	// may call (rps of budgets.yaml): each getUpdates counts there too, one for a tap of a buyer's, and so
	// do the polls of the inbox and the reads for the reminders. holderAtOnce is how many of the messages
	// wait for their answers.
	holderRate   = 5
	holderAtOnce = 32
	// listPause is between the pages of the list of subscriptions, which keeps the calls clear of rps.
	listPause = 200 * time.Millisecond

	// comesAgain is the lease of the events (inbox.yaml): so late the panel gives again what a bot that was
	// stopped had in hand.
	comesAgain = time.Minute

	// The memory the load may leave behind: twice the 2.5 KiB the fake Telegram keeps of each call, so that
	// as much lost of each message shows, and the rest.
	heldOfCall, heldAtAll = 5 << 10, 16 << 20
	// goroutinesMore may be there after the load, those of the connections that stay open: one lost for each
	// message or notice is thousands.
	goroutinesMore = 500
	// connectionWithin is how long a statement may wait for a connection of the panel's on average.
	connectionWithin = 50 * time.Millisecond
)

// All a service does in a morning at once: the admin writes to everybody, so does the bot's holder, a fifth
// of the subscribers are told that their term is over, the admin moves them all into a folder, 200 invoices
// are open, and people go through the menu and buy. Nobody is refused for a limit, everybody gets
// everything once, and the bot answers in time.
func TestBotLoadOfAMorning(t *testing.T) {
	n := *loadSubscribers
	w := newLoadWorld(t, n, withTill)
	idle := slices.DeleteFunc(slices.Clone(w.subscribers), func(s loadSubscriber) bool { return slices.Contains(w.late, s) })
	if len(idle) < buyersAtOnce+openAtTill {
		t.Fatalf("%d subscribers are too few", n)
	}
	buyers := idle[:buyersAtOnce]
	s := w.openTill(idle[buyersAtOnce : buyersAtOnce+openAtTill])
	w.follow()
	w.allow(officialBot, "bot:holder", `{"objects": ["bot_contacts"], "limits": {"messages_per_day": 100000}}`)
	if resp, _ := w.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("the admin does not sign in")
	}
	before, from, began := w.uses(), w.tg.Count(), time.Now()

	// The holder writes the longest, and the invoices are asked about once more after it.
	enough := time.Duration(n/holderRate)*time.Second*3/2 + 5*time.Minute
	ctx, stop := context.WithTimeout(w.ctx, enough)
	var sending, beside sync.WaitGroup
	defer func() { // after a failure too: they tell the test of theirs
		stop()
		sending.Wait()
		beside.Wait()
	}()
	sent, passes := make(chan struct{}), make(chan struct{})
	var answers answerTimes
	sending.Go(func() { w.holderWrites(ctx) })
	sending.Go(func() { w.reads(ctx, n) })
	for i, b := range buyers {
		beside.Go(func() { w.browses(ctx, s, b, i, sent, &answers) })
	}
	go func() {
		defer close(passes)
		w.p.Billing.Reconcile(ctx)
		w.p.Billing.Run(ctx)
	}()

	if got := w.admin(http.MethodPost, "/telegram/broadcast", map[string]any{"text": fromAdmin}); got.Status != http.StatusAccepted {
		t.Fatalf("the broadcast: %d %s", got.Status, got.Body)
	}
	told, err := w.p.notices.Round(ctx)
	w.must(err)
	if told < len(w.late) {
		t.Errorf("%d are told of their terms, want %d", told, len(w.late))
	}
	w.movesAll(n)

	sending.Wait()
	w.until(ctx, "the broadcast of the admin does not end", func() bool { return !w.p.Telegram.Progress().Active() })
	w.until(ctx, "not everybody is told of the end of the term", func() bool { return len(w.reminded(from)) == len(w.late) })
	close(sent)
	beside.Wait()
	w.until(ctx, "not all that is paid is applied", func() bool {
		return w.one(`SELECT count(*) FROM payments WHERE status = $1`, billing.PaymentApplied) == buyersAtOnce
	})
	w.until(ctx, "the bot is not done", func() bool { return w.bot.idle() && w.p.Gateway.Outbox().Idle() })
	t.Logf("%d subscribers: %v, %d calls of Telegram", n, time.Since(began).Round(time.Second), w.tg.Count()-from)

	stop()
	<-passes
	w.reached(from, buyers)
	w.unrefused(from, map[string]*gauge{"the holder of the bot": w.toBot, "the adapter": s.panel})
	answers.within(t, answerWithin)
	w.gaveBack(before, w.tg.Count()-from)
}

// holderWrites has the program of the bot's holder write to every subscriber, holderRate a second.
func (w *loadWorld) holderWrites(ctx context.Context) {
	client := tgapi.NewClient(w.toBot.url, w.addons[officialBot].botToken, &http.Transport{MaxIdleConnsPerHost: holderAtOnce})
	free := make(chan struct{}, holderAtOnce)
	var under sync.WaitGroup
	defer under.Wait()
	next := time.NewTicker(time.Second / holderRate)
	defer next.Stop()
	for _, s := range w.subscribers {
		<-next.C
		free <- struct{}{}
		under.Go(func() {
			defer func() { <-free }()
			for ctx.Err() == nil {
				_, err := client.Send(ctx, s.chat, fromHolder, nil, false)
				var refused *tgapi.APIError
				if !errors.As(err, &refused) || refused.Code != http.StatusTooManyRequests {
					if err != nil {
						w.t.Errorf("the holder writes to %d: %v", s.chat, err)
					}
					return
				}
				pace.Sleep(ctx, refused.RetryAfter)
			}
		})
	}
}

// movesAll puts the n subscribers into a folder, a change every addon that reads them is told of.
func (w *loadWorld) movesAll(n int) {
	w.t.Helper()
	folder := answered[struct{ ID int64 }](w.t, "a folder", w.admin(http.MethodPost, "/folders", map[string]any{"name": "Load"}), http.StatusCreated)
	change := map[string]any{"action": domain.BulkMove, "folder_id": folder.ID, "filter": map[string]any{"q": "load-"}}
	change["expect"] = answered[struct{ Digest string }](w.t, "the preview", w.admin(http.MethodPost, "/users/bulk/preview", change), http.StatusOK).Digest
	began := time.Now()
	moved := answered[struct{ Affected int }](w.t, "the bulk action", w.admin(http.MethodPost, "/users/bulk", change), http.StatusOK).Affected
	w.t.Logf("%d subscriptions are moved in %v", moved, time.Since(began).Round(time.Millisecond))
	if moved != n {
		w.t.Errorf("%d subscriptions are moved, want %d", moved, n)
	}
}

// reads has the community addon take the changes of all n subscribers from its inbox, and read the list of
// its segment meanwhile.
func (w *loadWorld) reads(ctx context.Context, n int) {
	a, session := w.addons[communityBot], w.addons[communityBot].session()
	ask := func(method, path string, body, into any) bool {
		status, raw, err := a.try(method, "/api/v1"+path, map[string]string{"Authorization": session}, body)
		if err == nil && status == http.StatusOK {
			err = json.Unmarshal(raw, into)
		}
		if err != nil || status != http.StatusOK {
			w.t.Errorf("%s of the community addon: %d %.200s (%v)", path, status, raw, err)
			return false
		}
		return true
	}
	changed, longest := map[int64]bool{}, time.Duration(0)
	for len(changed) < n {
		if ctx.Err() != nil {
			w.t.Errorf("the community addon is told of %d changes, want %d", len(changed), n)
			return
		}
		var inbox struct {
			Items []struct {
				ID   json.RawMessage `json:"id"`
				Body struct {
					Type    string `json:"type"`
					Subject struct {
						User int64 `json:"user"`
					} `json:"subject"`
				} `json:"body"`
			} `json:"items"`
		}
		if !ask(http.MethodPost, "/addon/inbox/poll", map[string]any{"lanes": []string{"events"}, "max": 100, "wait_ms": 1000}, &inbox) {
			return
		}
		for _, it := range inbox.Items {
			changed[it.Body.Subject.User] = true
		}
		if last := len(inbox.Items) - 1; last >= 0 && !ask(http.MethodPost, "/addon/inbox/ack", map[string]any{"lane": "events", "upto": inbox.Items[last].ID}, &struct{}{}) {
			return
		}
		took, listed, ok := listAll(ask)
		if !ok {
			return
		}
		if longest = max(longest, took); listed < n {
			w.t.Errorf("the segment has %d subscriptions, want %d at least", listed, n)
		}
	}
	w.t.Logf("the community addon has read %d changes, a page of its segment in %v at most", len(changed), longest.Round(time.Millisecond))
}

// listAll reads list-users to its last page, at a pace the rate of an addon has room for.
func listAll(ask func(method, path string, body, into any) bool) (longest time.Duration, listed int, ok bool) {
	for cursor := ""; ; {
		var page struct {
			Items []struct{} `json:"items"`
			Next  string     `json:"next_cursor"`
		}
		began := time.Now()
		if !ask(http.MethodGet, "/users?limit=500&cursor="+url.QueryEscape(cursor), nil, &page) {
			return longest, listed, false
		}
		longest, listed = max(longest, time.Since(began)), listed+len(page.Items)
		if cursor = page.Next; cursor == "" {
			return longest, listed, true
		}
		time.Sleep(listPause)
	}
}

// browses is the i-th buyer going through the menu until sent, a tap each buyerLooks, who buys once.
func (w *loadWorld) browses(ctx context.Context, s *till, who loadSubscriber, i int, sent <-chan struct{}, answers *answerTimes) {
	person := telegram.Person{ID: who.chat, FirstName: "Load"}
	if !pace.Sleep(ctx, buyerLooks*time.Duration(i)/buyersAtOnce) {
		return
	}
	// By the clock and not after an answer: the taps of all stay spread over the time.
	next := time.NewTicker(buyerLooks)
	defer next.Stop()
	method := []string{"s", "a-" + loadTill}[i%2]
	for buys := true; ; buys = false {
		for _, tap := range []string{"/start", "s", "m", "r", "t:2.30", "py:2.30:" + method} {
			if strings.HasPrefix(tap, "py:") && !buys {
				break
			}
			screen, ok := w.taps(ctx, person, tap, answers)
			if !ok {
				return
			}
			if strings.HasPrefix(tap, "py:") && !w.pays(s, person, screen) {
				return
			}
			select {
			case <-next.C:
			case <-ctx.Done():
				return
			}
		}
		select {
		case <-sent:
			return
		default:
		}
	}
}

// taps has person send a word or press a button of the last screen, and gives the screen that comes for it.
func (w *loadWorld) taps(ctx context.Context, person telegram.Person, tap string, answers *answerTimes) (telegram.Call, bool) {
	screens := w.tg.Messages(person.ID)
	from, began := w.tg.Count(), time.Now()
	if strings.HasPrefix(tap, "/") {
		w.tg.Say(person, tap)
	} else {
		var last int64
		for _, m := range screens {
			if len(keyboardOf(m)) > 0 {
				last = m["message_id"].(int64)
			}
		}
		if _, err := w.tg.Press(person, last, tap); err != nil {
			w.t.Errorf("%d presses %q: %v", person.ID, tap, err)
			return telegram.Call{}, false
		}
	}
	isScreen := func(c telegram.Call) bool {
		return c.Int("chat_id") == person.ID && (c.Refused == nil || shownAlready(c)) && len(keyboardOf(c.Body)) > 0
	}
	calls, shown := w.tg.Until(from, 3*botPatience, func(calls []telegram.Call) bool { return slices.ContainsFunc(calls, isScreen) })
	if ctx.Err() != nil {
		return telegram.Call{}, false
	}
	answers.add(time.Since(began))
	if !shown {
		w.t.Errorf("%d gets no answer to %q", person.ID, tap)
		return telegram.Call{}, false
	}
	return calls[slices.IndexFunc(calls, isScreen)], true
}

// shownAlready: the screen a press leads to is the one the message shows, as when a notice has brought the
// menu meanwhile.
func shownAlready(c telegram.Call) bool {
	return c.Refused != nil && strings.Contains(c.Refused.Description, "message is not modified")
}

// pays pays the invoice of a screen, in Stars or at the provider of the adapter.
func (w *loadWorld) pays(s *till, person telegram.Person, screen telegram.Call) bool {
	for _, row := range keyboardOf(screen.Body) {
		for _, b := range row {
			link, _ := b["url"].(string)
			switch {
			case strings.HasPrefix(link, starsLink):
				if _, _, err := w.tg.Pay(person, link); err != nil {
					w.t.Errorf("%d pays: %v", person.ID, err)
					return false
				}
				return true
			case strings.HasPrefix(link, "https://cardlink.link/"):
				s.pay(link)
				return true
			}
		}
	}
	w.t.Errorf("%d has no invoice: %s", person.ID, screen)
	return false
}

// answerTimes are how long the answers of the bot took.
type answerTimes struct {
	mu    sync.Mutex
	times []time.Duration
}

func (a *answerTimes) add(d time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.times = append(a.times, d)
}

// within fails the test when 95 of 100 answers took longer than most.
func (a *answerTimes) within(t *testing.T, most time.Duration) {
	t.Helper()
	slices.Sort(a.times)
	at := a.times[len(a.times)*95/100]
	t.Logf("%d answers of the bot: 95 of 100 within %v, the longest %v", len(a.times), at.Round(time.Millisecond), a.times[len(a.times)-1].Round(time.Millisecond))
	if at > most {
		t.Errorf("95 of 100 answers of the bot take up to %v, want %v", at, most)
	}
}

// until waits for ok as long as the load may last.
func (w *loadWorld) until(ctx context.Context, what string, ok func() bool) {
	w.t.Helper()
	for !ok() {
		if !pace.Sleep(ctx, 100*time.Millisecond) {
			w.t.Fatal(what)
		}
	}
}

// written are the messages of the calls after the first from: how many times each chat has each text.
func (w *loadWorld) written(from int) map[int64]map[string]int {
	out := map[int64]map[string]int{}
	for _, c := range w.tg.Calls(from) {
		if c.Method != "sendMessage" || c.Refused != nil {
			continue
		}
		chat := c.Int("chat_id")
		if out[chat] == nil {
			out[chat] = map[string]int{}
		}
		out[chat][c.Str("text")]++
	}
	return out
}

// reminded are the subscribers told of the end of their term after the first from calls, and how many
// times each: those have no other message but the two of everybody.
func (w *loadWorld) reminded(from int) map[int64]int {
	out, written := map[int64]int{}, w.written(from)
	for _, s := range w.late {
		for text, times := range written[s.chat] {
			if text != fromAdmin && text != fromHolder {
				out[s.chat] += times
			}
		}
	}
	return out
}

// reached: every subscriber has each broadcast once, those whose term is over one reminder, and nobody
// but the buyers anything else.
func (w *loadWorld) reached(from int, buyers []loadSubscriber) {
	w.t.Helper()
	written, reminded := w.written(from), w.reminded(from)
	for _, s := range w.subscribers {
		if a, h := written[s.chat][fromAdmin], written[s.chat][fromHolder]; a != 1 || h != 1 {
			w.t.Errorf("%d has the message of the admin %d times and that of the holder %d times", s.chat, a, h)
		}
		if late := slices.Contains(w.late, s); late && reminded[s.chat] != 1 {
			w.t.Errorf("%d is told %d times that the term is over", s.chat, reminded[s.chat])
		} else if !late && len(written[s.chat]) > 2 && !slices.Contains(buyers, s) {
			w.t.Errorf("%d has got %v", s.chat, slices.Collect(maps.Keys(written[s.chat])))
		}
	}
}

// unrefused: the panel has refused none of its addons for a rate and has not failed, nor has Telegram
// refused the bot for one after the first from calls. What else it refuses is told alone: a tap may come as
// a notice takes the menu away, and the bot sends a new one then.
func (w *loadWorld) unrefused(from int, addons map[string]*gauge) {
	w.t.Helper()
	for who, g := range addons {
		all, refused := g.counts()
		w.t.Logf("%s has %d answers of the panel", who, all)
		if len(refused) > 0 {
			w.t.Errorf("%s is refused: %v", who, refused)
		}
	}
	floods, others := 0, map[string]int{}
	for _, c := range w.tg.Calls(from) {
		switch {
		case c.Refused == nil:
		case c.Refused.Code == http.StatusTooManyRequests:
			floods++
		default:
			others[c.Method+": "+c.Refused.Description]++
		}
	}
	w.t.Logf("Telegram refuses, not for the pace: %v", others)
	if floods > 0 {
		w.t.Errorf("Telegram refuses %d calls that come too fast", floods)
	}
}

// panelUses is what the process has taken: the memory, and how the statements waited for a connection.
type panelUses struct {
	heap       uint64
	goroutines int
	waits      int64
	waited     time.Duration
}

func (w *loadWorld) uses() panelUses {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	pool := w.st.DB.Stats()
	return panelUses{heap: m.HeapAlloc, goroutines: runtime.NumGoroutine(), waits: pool.WaitCount, waited: pool.WaitDuration}
}

// gaveBack: the memory of the load is free again but for what the fake keeps of its calls, and the panel had
// connections to the database for all it did.
func (w *loadWorld) gaveBack(before panelUses, calls int) {
	w.t.Helper()
	after := w.uses()
	grown, waits, waited := int64(after.heap)-int64(before.heap), after.waits-before.waits, after.waited-before.waited
	more := after.goroutines - before.goroutines
	w.t.Logf("the heap has grown by %d KiB in %d calls of Telegram, and there are %d goroutines more; %d waits for a connection took %v",
		grown>>10, calls, more, waits, waited.Round(time.Millisecond))
	if grown > heldAtAll+int64(calls)*heldOfCall {
		w.t.Errorf("%d MiB of memory are not given back", grown>>20)
	}
	if more > goroutinesMore {
		w.t.Errorf("%d goroutines go on after the load", more)
	}
	if waits > 0 && waited/time.Duration(waits) > connectionWithin {
		w.t.Errorf("%d statements waited %v for a connection", waits, waited)
	}
}

// A flood wait of Telegram in the middle of the reminders: the panel lets it pass without trying on, and
// everybody is told once all the same.
func TestBotLoadWaitsOutAFlood(t *testing.T) {
	const flood = 2
	w := newLoadWorld(t, 200)
	from := w.tg.Count()
	_, err := w.p.notices.Round(w.ctx)
	w.must(err)
	w.await("nobody is told", func() bool { return len(w.reminded(from)) >= 5 })
	w.tg.Refuse("sendMessage", telegram.TooMany(flood), 0)
	time.Sleep(2 * flood * time.Second)
	w.tg.Allow("sendMessage")
	w.allTold(from)
	refused := 0
	for _, c := range w.tg.Calls(from) {
		if c.Refused != nil {
			refused++
		}
	}
	// Those on their way at the start of each of the pauses, and as many for the one that begins last.
	if most := 3 * tgapi.DefaultLimits.Workers; refused == 0 || refused > most {
		t.Errorf("%d calls are made in a flood wait, want 1 to %d", refused, most)
	}
}

// The bot is started anew in the middle of the reminders: they go on after its handshake, each told once,
// those too whose answer was still on its way when the bot was told to stop.
func TestBotLoadOutlivesARestartOfTheBot(t *testing.T) {
	w := newLoadWorld(t, 200)
	w.toBot.late.Store(int64(200 * time.Millisecond)) // a few are on their way at any moment
	from := w.tg.Count()
	_, err := w.p.notices.Round(w.ctx)
	w.must(err)
	w.await("nobody is told", func() bool { return len(w.reminded(from)) >= 5 })
	w.restarts()
	if told := len(w.reminded(from)); told == len(w.late) {
		t.Fatal("the bot was started anew too late")
	}
	w.allTold(from)
}

// allTold waits for all reminders after the first from calls, and for a second one of any.
func (w *loadWorld) allTold(from int) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(w.ctx, comesAgain+time.Minute)
	defer cancel()
	w.until(ctx, "not everybody is told", func() bool { return len(w.reminded(from)) == len(w.late) })
	w.until(ctx, "the bot is not done", func() bool { return w.bot.idle() && w.p.Gateway.Outbox().Idle() })
	// Another round tells nothing anew, and what the bot has not confirmed would come again by then.
	if _, err := w.p.notices.Round(w.ctx); err != nil {
		w.t.Error(err)
	}
	time.Sleep(time.Second)
	for chat, times := range w.reminded(from) {
		if times != 1 {
			w.t.Errorf("%d is told %d times", chat, times)
		}
	}
}
