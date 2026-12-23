package main

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/test/fakes/addonpanel"
	"mikan/test/fakes/telegram"
)

// A payment addon that hangs keeps to the calls that ask it: who does not pay gets their menu
// meanwhile. The panel has asked it, so its refusal is the answer and not a reason to ask again.
func TestSilentKassaHoldsNobodyElse(t *testing.T) {
	w := newWorld(t)
	silent, entered := make(chan struct{}), make(chan struct{}, 100)
	answer := sync.OnceFunc(func() { close(silent) })
	defer answer()
	var mu sync.Mutex
	atOnce, most, asked := 0, 0, map[string]int{}
	w.panel.Answer("create-account-invoice", func(c addonpanel.Call) addonpanel.Reply {
		mu.Lock()
		atOnce++
		most = max(most, atOnce)
		asked[c.Path]++
		mu.Unlock()
		entered <- struct{}{}
		<-silent
		mu.Lock()
		atOnce--
		mu.Unlock()
		return addonpanel.Reply{Status: http.StatusServiceUnavailable, Body: "payment_unavailable"}
	})
	w.panel.Answer("list-account-offers", func(c addonpanel.Call) addonpanel.Reply {
		if c.Query.Get("kind") != "device" {
			return addonpanel.Reply{Body: map[string]any{"items": []any{}}}
		}
		return addonpanel.Reply{Body: map[string]any{"items": []any{map[string]any{"kind": "device", "id": "d", "title": "+1", "device": map[string]any{"bought": 0, "max": 5}}}}}
	})
	w.panel.Grant(append(slices.Clone(scopes), "billing:invoice")...)
	const buyers = 5
	for i := range int64(buyers) {
		w.press(telegram.Person{ID: 1001 + i}, 70001, "ep:y")
	}
	w.say(boris, "/start")

	p := w.start(nil)
	for range kassaCallsWanted {
		select {
		case <-entered:
		case <-time.After(patience):
			t.Fatal("the payment addon is not asked")
		}
	}
	w.awaitSent(boris, 1)
	answer()
	for i := range int64(buyers) {
		if got := w.awaitSent(telegram.Person{ID: 1001 + i}, 1); !strings.Contains(got[0], "недоступна") {
			t.Errorf("a buyer has got %q", got)
		}
	}
	p.end()
	if most != kassaCallsWanted || len(asked) != buyers {
		t.Errorf("%d calls at once for %d buyers, want %d for %d", most, len(asked), kassaCallsWanted, buyers)
	}
	for path, n := range asked {
		if n != 1 {
			t.Errorf("%s is asked %d times", path, n)
		}
	}
}

// kassaCallsWanted leaves one of the three calls the panel works on at once (calls_at_once) to the rest.
const kassaCallsWanted = 2

// The account of a notice does not open: what it says comes alone, once, and is acked, without a word of
// a failure after it.
func TestNoticeWithoutItsAccount(t *testing.T) {
	money := map[string]any{"minor": 50000, "currency": "RUB", "exp": 2}
	for name, c := range map[string]struct {
		notice map[string]any
		begins string
	}{
		"topup": {map[string]any{"type": "balance.topup", "vars": map[string]any{"status": "approved", "amount": money, "balance": money}}, "✅"},
		"moved": {map[string]any{"type": "account.transfer.confirmed", "user": 1, "state": "active", "vars": map[string]any{"name": "Sub"}}, "Подписка"},
		"paid":  {map[string]any{"type": "payment.paid", "user": 1, "vars": map[string]any{"kind": "renew", "name": "Sub", "until": "5 мая"}}, "✅"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.panel.Answer("get-account", func(addonpanel.Call) addonpanel.Reply {
				return addonpanel.Reply{Status: http.StatusForbidden, Body: "interaction_expired"}
			})
			c.notice["tg_id"], c.notice["account"], c.notice["interaction"] = anna.ID, "acc_555", "itx_555"
			id := w.panel.Notify(c.notice)
			p := w.start(nil)
			if !w.panel.Acked(id, patience) {
				t.Fatal("the notice is not acked")
			}
			p.end()
			if got := w.sent(anna); len(got) != 1 || !strings.HasPrefix(got[0], c.begins) || strings.Contains(got[0], "\n\n") {
				t.Errorf("Anna has got %q, want the notice alone", got)
			}
		})
	}
}
