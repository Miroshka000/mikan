package notice_test

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/bot"

	"mikan/internal/bottext"
	"mikan/internal/panel/events"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tgate"
	contract "mikan/spec/addons"
)

// noticesFile is the part of events.yaml the bodies are held to.
type noticesFile struct {
	VarSets map[string]map[string]any `yaml:"var_sets"`
	Types   map[string]struct {
		Vars        []string `yaml:"vars"`
		Interaction bool     `yaml:"interaction"`
	} `yaml:"types"`
}

// Every type of the contract comes in its form in both languages: the variables of its sets and no
// other, an interaction with the types that have one, and never how it was paid, the number of the
// payment or a link.
func TestNoticesKeepToTheContract(t *testing.T) {
	c, err := contract.Load()
	must(t, err)
	var file noticesFile
	must(t, c.Events.Notices.Decode(&file))
	data := map[string]any{
		events.PaymentPaid: paidData(), events.PaymentRefunded: paidData(),
		events.TrialNotGiven: events.NotGiven{PaymentID: 987654, Provider: "addon:kassa", Amount: 100, Currency: "RUB", TariffID: 3, Refund: events.RefundedManually},
		events.UserExpiring:  events.Notice{Days: 3, ExpiresAt: 1_800_000_000 + 3*86400},
		events.UserExpired:   events.Notice{ExpiresAt: 1_800_000_000 - 60},
		events.Traffic90:     events.Notice{PeriodFrom: 7}, events.Traffic100: events.Notice{PeriodFrom: 7},
		events.BalanceTopup:      events.Topup{TopupID: 987654, Status: "rejected", Amount: 50000, Currency: "RUB", Balance: 65000, Reason: "нет перевода"},
		events.TransferConfirmed: struct{}{}, events.TransferDeclined: struct{}{},
	}
	if want := slices.Sorted(maps.Keys(file.Types)); !slices.Equal(slices.Sorted(maps.Keys(data)), want) {
		t.Fatalf("the types of the contract are %v", want)
	}
	for _, lang := range []string{"ru", "en"} {
		w := newWorld(t)
		w.setting(tgate.KeyConfig, bottext.Default(lang))
		for typ, says := range data {
			spent, ends := 95, 3*day
			switch typ {
			case events.Traffic100:
				spent = 100
			case events.UserExpired:
				ends = -time.Minute
			}
			w.exec(`UPDATE users SET used_down = $1, expires_at = $2 WHERE id = $3`, spent*gib, w.now.Add(ends).Unix(), phone)
			w.emit(typ, phone, buyer, says)
			raw := w.take(w.feed)
			if len(raw.Events) != 1 {
				t.Fatalf("%s: %d notices", typ, len(raw.Events))
			}
			_, err := w.feed.Ack(w.ctx, iid, raw.Events[0].ID, w.now)
			must(t, err)
			body := raw.Events[0].Notice
			n := w.read(body)
			if n.Type != typ || n.TgID != buyer {
				t.Errorf("%s: %s", typ, body)
			}
			if acts := file.Types[typ].Interaction; (n.Interaction != nil) != acts || (n.Account != nil) != acts {
				t.Errorf("%s has an interaction: %v: %s", typ, n.Interaction != nil, body)
			}
			known := map[string]bool{}
			for _, set := range file.Types[typ].Vars {
				for name := range file.VarSets[set] {
					known[name] = true
				}
			}
			for name := range n.Vars {
				if !known[name] {
					t.Errorf("%s has the variable %s", typ, name)
				}
			}
			for _, secret := range []string{"987654", "stars", "kassa", "token one", "http"} {
				if strings.Contains(string(body), secret) {
					t.Errorf("%s tells of %q: %s", typ, secret, body)
				}
			}
		}
		w.exec(`UPDATE users SET status = 'disabled', expires_at = $1`, w.now.Add(3*day).Unix())
		w.emit(events.PaymentPaid, phone, buyer, paidData())
		until := map[string]string{"ru": "18 января 2027", "en": "January 18, 2027"}[lang]
		if n := w.one(); n.Vars["tariff"].Text != "Месяц" || n.Vars["until"].Text != until || n.Vars["name"].Text != "Телефон" ||
			n.Vars["amount"].Money == nil || n.Vars["amount"].Money.Exp != 0 || *n.State != "off" || *n.TariffID != 3 || *n.User != phone {
			t.Errorf("%s: %+v", lang, n)
		}
	}
}

// Who gets no notice, and what is told whatever became of it: the cursor goes on past the rest.
func TestNoticesAreForWhoCanHearThem(t *testing.T) {
	due := events.Notice{Days: 3, ExpiresAt: 1_800_000_000 + 3*86400}
	for _, c := range []struct {
		name string
		do   func(w *world)
		want bool
	}{
		{"a reminder", func(w *world) { w.emit(events.UserExpiring, phone, buyer, due) }, true},
		{"an account that never wrote to the bot", func(w *world) {
			w.exec(`DELETE FROM tg_chats WHERE tg_id = $1`, buyer)
			w.emit(events.PaymentPaid, phone, buyer, paidData())
		}, false},
		{"one that blocked the bot", func(w *world) {
			w.exec(`UPDATE tg_chats SET blocked = 1`)
			w.emit(events.PaymentPaid, phone, buyer, paidData())
		}, false},
		{"a subscription of nobody", func(w *world) {
			w.exec(`DELETE FROM tg_links`)
			w.emit(events.UserExpiring, phone, 0, due)
		}, false},
		{"a subscription somebody else has now", func(w *world) {
			w.emit(events.UserExpiring, phone, buyer, due)
			w.exec(`UPDATE tg_links SET tg_id = $1 WHERE user_id = $2`, stranger, phone)
		}, false},
		{"a switch that is off", func(w *world) {
			cfg := bottext.Default("ru")
			cfg.Notify.Expire3d = false
			w.setting(tgate.KeyConfig, cfg)
			w.emit(events.UserExpiring, phone, buyer, due)
		}, false},
		{"another switch that is off", func(w *world) {
			cfg := bottext.Default("ru")
			cfg.Notify.Expire1d = false
			w.setting(tgate.KeyConfig, cfg)
			w.emit(events.UserExpiring, phone, buyer, due)
		}, true},
		{"a subscription extended since", func(w *world) {
			w.emit(events.UserExpiring, phone, buyer, due)
			w.exec(`UPDATE users SET expires_at = expires_at + 86400`)
		}, false},
		{"traffic topped up since", func(w *world) {
			w.emit(events.Traffic90, phone, buyer, events.Notice{PeriodFrom: 7})
			w.exec(`UPDATE users SET used_down = 0`)
		}, false},
		{"a reminder a day old", func(w *world) {
			w.emit(events.Traffic90, phone, buyer, events.Notice{PeriodFrom: 7})
			w.now = w.now.Add(day)
		}, false},
		{"a payment three days old", func(w *world) {
			w.emit(events.PaymentPaid, phone, buyer, paidData())
			w.now = w.now.Add(3 * day)
		}, true},
		{"a trial whose money went back by itself", func(w *world) {
			w.emit(events.TrialNotGiven, 0, buyer, events.NotGiven{Refund: events.RefundedAuto})
		}, false},
		{"the transfer another installation asked for", func(w *world) {
			w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind, manifest_sha256, created_at, updated_at)
				SELECT 'else', 'acme/else', publisher_fp, tier, protocol, version, digest, state, source_kind, manifest_sha256, 1, 1 FROM addon_installs`)
			w.emitTo("else", events.TransferConfirmed, phone, buyer, struct{}{})
		}, false},
		{"the transfer it asked for", func(w *world) { w.emitTo(iid, events.TransferConfirmed, phone, buyer, struct{}{}) }, true},
		{"an installation that does not hold the bot", func(w *world) {
			w.setting("addons.bot", "telegram")
			w.emit(events.PaymentPaid, phone, buyer, paidData())
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			c.do(w)
			if c.want {
				w.one()
				return
			}
			w.none(c.name)
		})
	}
}

// A notice tells of a subscription only to the account that has it: a refund of one that is gone is of
// the money alone, and a transfer the owner refused and an unlink name it and no more.
func TestNoticesTellNothingOfAnothersSubscription(t *testing.T) {
	w := newWorld(t)
	refund := paidData()
	refund.Kind, refund.Disabled = "device", true
	w.emit(events.PaymentRefunded, phone, buyer, refund)
	if n := w.one(); n.User == nil || n.Disabled == nil || n.Vars["device_limit"].Text != "4" {
		t.Errorf("the refund of a place: %+v", n)
	}
	w.emit(events.PaymentRefunded, other, buyer, refund)
	if n := w.one(); n.User != nil || n.State != nil || n.Disabled != nil || !vars(n, "amount", "kind", "title") {
		t.Errorf("the refund of a subscription that is another's now: %+v", n)
	}
	w.emitTo(iid, events.TransferDeclined, other, buyer, struct{}{})
	if n := w.one(); n.State != nil || n.TariffID != nil || n.ExpiresAt != nil || !vars(n, "name") {
		t.Errorf("a transfer the owner refused: %+v", n)
	}
	w.emitTo(iid, events.TransferDeclined, phone, buyer, events.Settled{Unlink: true})
	if n := w.one(); n.State == nil || n.TariffID == nil {
		t.Errorf("a subscription the account kept: %+v", n)
	}
	w.exec(`DELETE FROM tg_links WHERE user_id = $1`, phone)
	w.emitTo(iid, events.TransferConfirmed, phone, buyer, events.Settled{Unlink: true})
	if n := w.one(); n.User == nil || n.State != nil || n.TariffID != nil || !vars(n, "name") {
		t.Errorf("a subscription taken off the account: %+v", n)
	}
}

// The infrastructure admin's own chat is closed to the holder: it hears of no payment of the account
// and gets nothing that opens it, whether the chat was connected before or after the event.
func TestNoNoticeOfTheAdminsOwnChat(t *testing.T) {
	w := newWorld(t)
	w.emit(events.PaymentPaid, phone, buyer, paidData())
	w.setting(tgate.KeyInfraAdminChat, int64(buyer))
	w.emit(events.UserExpiring, phone, buyer, events.Notice{Days: 3, ExpiresAt: w.now.Add(3 * day).Unix()})
	w.none("the admin's chat")
	var opened int64
	must(t, w.st.DB.QueryRowContext(w.ctx, `SELECT (SELECT count(*) FROM addon_interactions) + (SELECT count(*) FROM addon_object_access)`).Scan(&opened))
	if opened != 0 {
		t.Errorf("%d interactions and accesses to the admin's account", opened)
	}
	w.emit(events.PaymentPaid, other, stranger, paidData())
	if n := w.one(); n.TgID != stranger {
		t.Errorf("the notice of another account: %+v", n)
	}
}

func vars(n bot.Notice, names ...string) bool {
	return slices.Equal(slices.Sorted(maps.Keys(n.Vars)), names)
}

// The packages a subscriber may buy are told of when the traffic runs out, those of a server group,
// which add nothing to it, left out.
func TestNoticesOfferPackages(t *testing.T) {
	w := newWorld(t)
	w.emit(events.Traffic90, phone, buyer, events.Notice{PeriodFrom: 7})
	if n := w.one(); n.PackageOffers == nil || !*n.PackageOffers {
		t.Errorf("with a package on sale: %+v", n)
	}
	w.exec(`INSERT INTO traffic_pools (id, name, created_at) VALUES (1, 'video', 1)`)
	w.exec(`UPDATE traffic_packages SET pool_id = 1`)
	w.emit(events.Traffic90, phone, buyer, events.Notice{PeriodFrom: 7})
	if n := w.one(); n.PackageOffers != nil {
		t.Errorf("with a package of a server group alone: %+v", n)
	}
}

// What comes again has the same interaction, which lasts ten minutes from the time it went out and,
// given again and again, no longer than two hours from the event.
func TestNoticeInteractionIsTheSameAgain(t *testing.T) {
	w := newWorld(t)
	w.emit(events.PaymentPaid, phone, buyer, paidData())
	ends := func() (at time.Time) {
		var sec int64
		must(t, w.st.DB.QueryRowContext(w.ctx, `SELECT expires_at FROM addon_interactions WHERE tg_id = $1 AND source = 'notice'`, buyer).Scan(&sec))
		return time.Unix(sec, 0)
	}
	first := w.read(w.take(w.feed).Events[0].Notice)
	if got := ends(); !got.Equal(w.now.Add(10 * time.Minute)) {
		t.Errorf("the interaction lasts %v", got.Sub(w.now))
	}
	last := w.now.Add(2 * time.Hour)
	for range 3 {
		w.now = w.now.Add(55 * time.Minute)
		if again := w.read(w.take(w.feed).Events[0].Notice); *again.Interaction != *first.Interaction || *again.Account != *first.Account {
			t.Fatalf("again: %+v, first %+v", again, first)
		}
	}
	if got := ends(); got.After(last) {
		t.Errorf("the interaction lasts %v past two hours", got.Sub(last))
	}
}

// Neither a suspended grant nor one without the notices gets any, and what a suspended one did not
// get waits for it.
func TestNoticesStopWithTheGrant(t *testing.T) {
	w := newWorld(t)
	w.emit(events.PaymentPaid, phone, buyer, paidData())
	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1`)
	if n := len(w.take(w.feed).Events); n != 0 {
		t.Fatalf("a suspended installation gets %d notices", n)
	}
	w.exec(`UPDATE addon_grants_v3 SET state = 'active', suspend_reason = '', suspended_at = NULL, permissions = '{"bot:holder": {}}'`)
	if n := len(w.take(w.feed).Events); n != 0 {
		t.Fatalf("a grant without the notices gets %d", n)
	}
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"bot:holder": {}, "bot:notices": {}}'`)
	w.one()
}

// A batch of a hundred takes as many queries as one of a few.
func TestNoticesQueriesDoNotGrow(t *testing.T) {
	w := newWorld(t)
	traced, trace, err := storetest.WithTrace(w.ctx, w.st)
	must(t, err)
	t.Cleanup(func() { traced.Close() })
	count := func(rounds int) int {
		for range rounds {
			w.emit(events.PaymentPaid, phone, buyer, paidData())
			w.emit(events.Traffic90, other, stranger, events.Notice{PeriodFrom: 7})
		}
		f := w.feedOver(traced)
		trace.Take()
		batch := w.take(f)
		_, queries := trace.Take()
		if len(batch.Events) != 2*rounds {
			t.Fatalf("%d notices of %d", len(batch.Events), 2*rounds)
		}
		_, err := w.feed.Ack(w.ctx, iid, batch.Events[len(batch.Events)-1].ID, w.now)
		must(t, err)
		return len(queries)
	}
	w.emit(events.PaymentPaid, phone, buyer, paidData())
	w.one() // the key of the handles is made with the first look
	if few, many := count(1), count(50); few != many {
		t.Errorf("%d queries for 2 notices and %d for 100", few, many)
	}
}

// An event whose data do not read has no notice, and holds up none behind it.
func TestNoticeOfBrokenData(t *testing.T) {
	w := newWorld(t)
	w.emit(events.PaymentPaid, phone, buyer, json.RawMessage(`"secret words"`))
	w.emit(events.PaymentPaid, phone, buyer, paidData())
	w.one()
}
