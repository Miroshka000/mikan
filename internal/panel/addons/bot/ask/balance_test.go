package ask

import (
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/tgapi"
)

// newBalanceWorld is the world whose installation sells: a month for 199 ₽ and a year, the subscription
// phone of owner on the month, and 500 ₽ on the balance of owner.
func newBalanceWorld(t *testing.T) (w *world, month, year int64) {
	t.Helper()
	w = newWorld(t)
	w.granted("bot:holder", "bot:notices", ScopeInvoice)
	w.must(domain.Seed(w.ctx, w.st, w.clock()))
	w.must(w.st.DB.QueryRowContext(w.ctx, `INSERT INTO tariffs (name, duration_days, price_rub, on_sale, created_at) VALUES ('Месяц https://evil.example', 30, 19900, 1, 1) RETURNING id`).Scan(&month))
	w.must(w.st.DB.QueryRowContext(w.ctx, `INSERT INTO tariffs (name, duration_days, price_rub, on_sale, created_at) VALUES ('Год', 365, 40000, 1, 1) RETURNING id`).Scan(&year))
	w.exec(`UPDATE users SET tariff_id = $1 WHERE id = 1042`, month)
	w.setting(billing.KeyConfig, billing.Config{Enabled: true, AllowNew: true, Balance: billing.BalanceConfig{Enabled: true, Currency: "RUB", Details: "card"}})
	users := domain.NewUsers(w.st, domain.NewPool(w.st, w.clock), noChanges{}, w.clock)
	w.s.d.Billing = billing.New(billing.Deps{Store: w.st, Settings: w.set, Users: users, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: w.clock, MaxLinks: model.MaxLinks})
	w.exec(`INSERT INTO balances (tg_id, amount, updated_at) VALUES ($1, 50000, 1)`, owner.ID)
	return w, month, year
}

func renewal(tariff, days int64) billing.Order {
	return billing.Order{Kind: billing.KindRenew, UserID: phone, TariffID: tariff, TermDays: days}
}

// buys has subs ask owner's balance for o.
func (w *world) buys(o billing.Order) v3store.Question {
	w.t.Helper()
	asked, _, err := w.s.Balance(w.ctx, iid, owner.ID, o)
	w.must(err)
	return asked
}

func (w *world) wantBalance(what string, want int64) {
	w.t.Helper()
	if got := w.count(`SELECT amount FROM balances WHERE tg_id = $1`, owner.ID); got != want {
		w.t.Errorf("%s: the balance is %d, want %d", what, got, want)
	}
}

// The balance pays with its owner's yes and once: he reads what for and how much, the holder of the bot
// is told of the payment, and the payment is of the installation that asked.
func TestBalanceTakesTheYes(t *testing.T) {
	w, month, _ := newBalanceWorld(t)
	w.buys(renewal(month, 30))
	q := w.question(owner)
	for _, want := range []string{"199 ₽", "Месяц", "30 дн.", "«Дом»"} {
		if !strings.Contains(q.Text, want) {
			t.Errorf("the question says nothing of %q: %q", want, q.Text)
		}
	}
	if strings.Contains(q.Text, "https://evil") {
		t.Errorf("the name of a tariff is a link: %q", q.Text)
	}
	w.wantBalance("before the answer", 50000)
	w.press(owner, q.ID, q.yes())
	if got := w.becomes(owner, q.ID); !strings.Contains(got, "Оплачено с баланса: 199 ₽") {
		t.Errorf("he reads %q", got)
	}
	w.press(owner, q.ID, q.yes())
	w.wantBalance("after two presses", 30100)
	if n := w.count(`SELECT count(*) FROM payments p JOIN addon_object_access a ON a.kind = 'payment' AND a.object_id = p.id::TEXT AND a.source = 'own' AND a.iid = $1
		WHERE p.status = 'applied' AND p.user_id = 1042 AND p.amount = 19900`, iid); n != 1 {
		t.Errorf("%d payments of the installation", n)
	}
	if n := w.count(`SELECT count(*) FROM addon_events WHERE type = 'payment.paid' AND tg_id = $1 AND user_id = 1042`, owner.ID); n != 1 {
		t.Errorf("%d events of the payment", n)
	}
}

// Whatever else comes of the question, the balance is whole.
func TestBalanceKeptWithoutAYesToThatPrice(t *testing.T) {
	words := bottext.Words("ru")
	for name, c := range map[string]struct {
		before func(w *world, month int64)
		no     bool
		says   string
	}{
		"a no":                       {no: true, says: words.BalanceKept},
		"another price since":        {before: func(w *world, _ int64) { w.exec(`UPDATE tariffs SET price_rub = 19800`) }, says: words.BalancePriceChanged},
		"less for the same price":    {before: func(w *world, _ int64) { w.exec(`UPDATE tariffs SET traffic_limit = 1 << 30`) }, says: words.BalancePriceChanged},
		"spent since":                {before: func(w *world, _ int64) { w.exec(`UPDATE balances SET amount = 19899`) }, says: words.BalanceShort},
		"off sale since":             {before: func(w *world, _ int64) { w.exec(`UPDATE tariffs SET on_sale = 0`) }, says: words.BalanceRefused},
		"an answer after its hour":   {before: func(w *world, _ int64) { w.pass(answerTTL) }, says: words.TransferStale},
		"the scope taken away since": {before: func(w *world, _ int64) { w.granted("bot:holder", ScopeLink) }, says: words.TransferStale},
	} {
		w, month, _ := newBalanceWorld(t)
		w.buys(renewal(month, 30))
		q := w.question(owner)
		if c.before != nil {
			c.before(w, month)
		}
		had := w.count(`SELECT amount FROM balances WHERE tg_id = $1`, owner.ID)
		if c.no {
			w.press(owner, q.ID, q.no())
		} else {
			w.press(owner, q.ID, q.yes())
		}
		if got := w.becomes(owner, q.ID); got != c.says {
			t.Errorf("%s: he reads %q, want %q", name, got, c.says)
		}
		w.wantBalance(name, had)
		if n := w.count(`SELECT count(*) FROM payments`); n != 0 {
			t.Errorf("%s: %d payments", name, n)
		}
	}
}

// An account has one question about its balance: the same purchase waits for the answer to it, and
// another one, for a new subscription too, takes its place, so an old button pays for nothing.
func TestOneQuestionOfTheBalance(t *testing.T) {
	w, month, year := newBalanceWorld(t)
	first := w.buys(renewal(month, 30))
	q := w.question(owner)
	if again := w.buys(renewal(month, 30)); again.ID != first.ID {
		t.Errorf("asked again as %d, the first is %d", again.ID, first.ID)
	}
	for _, o := range []billing.Order{renewal(year, 365), {Kind: billing.KindNew, TariffID: month, TermDays: 30}, {Kind: billing.KindNew, TariffID: year, TermDays: 365}} {
		w.buys(o)
		w.question(owner)
		if n := w.count(`SELECT count(*) FROM addon_questions`); n != 1 {
			t.Errorf("%+v: %d questions are open", o, n)
		}
	}
	w.press(owner, q.ID, q.yes())
	w.wantBalance("the old button", 50000)
	last := w.question(owner)
	w.press(owner, last.ID, last.yes())
	w.wantBalance("the last one", 10000)
	if n := w.count(`SELECT count(*) FROM tg_links WHERE tg_id = $1`, owner.ID); n != 2 {
		t.Errorf("the account has %d subscriptions, want the new one too", n)
	}
}

// A yes to a new question is a new purchase, however soon after the same one, and the same bought in the
// Mini App while a question waits is paid once: he reads what that took.
func TestEachYesToTheBalanceIsAPurchase(t *testing.T) {
	w, month, _ := newBalanceWorld(t)
	order, ends := renewal(month, 30), func() int64 { return w.count(`SELECT expires_at FROM users WHERE id = 1042`) }
	w.exec(`UPDATE users SET expires_at = $1 WHERE id = 1042`, w.clock().Unix())
	var last int64
	for i := range int64(2) {
		w.buys(order)
		q := w.question(owner)
		w.press(owner, q.ID, q.yes())
		w.becomes(owner, q.ID)
		w.wantBalance("after a yes", 50000-19900*(i+1))
		if end := ends(); end <= last {
			t.Errorf("yes %d: the term ends at %d, it did at %d", i+1, end, last)
		} else {
			last = end
		}
		w.pass(30 * time.Second)
	}
	w.exec(`UPDATE balances SET amount = 50000`)
	w.pass(time.Hour)
	w.buys(order)
	q := w.question(owner)
	if _, err := w.s.d.Billing.OrderInvoice(w.ctx, owner.ID, order, billing.Balance); err != nil {
		t.Fatal(err)
	}
	w.press(owner, q.ID, q.yes())
	if got := w.becomes(owner, q.ID); !strings.Contains(got, "Оплачено с баланса: 199 ₽") {
		t.Errorf("he reads %q", got)
	}
	w.wantBalance("bought in the Mini App meanwhile", 30100)
}

// An account is asked about its balance so many times an hour; past them the last question stands, the
// same purchase is still that question, and another account has an hour of its own.
func TestQuestionsOfTheBalanceAnHour(t *testing.T) {
	w, month, year := newBalanceWorld(t)
	orders := []billing.Order{renewal(month, 30), renewal(year, 365)}
	var last v3store.Question
	for i := range balanceAsksPerHour {
		last = w.buys(orders[i%2])
	}
	w.until("the questions", func() bool { return w.bot.outbox.Idle() })
	sent := len(w.messages(owner))
	if _, _, err := w.s.Balance(w.ctx, iid, owner.ID, orders[balanceAsksPerHour%2]); !errors.Is(err, billing.ErrTooMany) {
		t.Errorf("past the hour's: %v", err)
	}
	if same := w.buys(orders[(balanceAsksPerHour-1)%2]); same.ID != last.ID {
		t.Errorf("the open question is %d, want %d", same.ID, last.ID)
	}
	w.until("the outbox", func() bool { return w.bot.outbox.Idle() })
	if n := len(w.messages(owner)); n != sent {
		t.Errorf("%d messages past the hour's", n-sent)
	}
	w.exec(`INSERT INTO balances (tg_id, amount, updated_at) VALUES ($1, 50000, 1)`, asker.ID)
	if _, _, err := w.s.Balance(w.ctx, iid, asker.ID, billing.Order{Kind: billing.KindNew, TariffID: month, TermDays: 30}); err != nil {
		t.Errorf("another account: %v", err)
	}
	w.pass(time.Hour)
	w.buys(orders[balanceAsksPerHour%2])
}

// A question another took the place of before Telegram got it is not sent.
func TestWithdrawnQuestionIsNotSent(t *testing.T) {
	w, month, year := newBalanceWorld(t)
	w.bot.outbox = tgapi.NewOutbox(w.bot.client, tgapi.Limits{Total: 1000, Bulk: 1000, PerChat: 1000, Burst: 1000, Workers: 1, MaxTries: 1}, time.Now, nil, nil)
	w.buys(renewal(month, 30))
	last := w.buys(renewal(year, 365))
	go w.bot.outbox.Run(t.Context())
	w.until("the outbox", w.bot.outbox.Idle)
	if q := w.question(owner); len(w.messages(owner)) != 1 || !strings.Contains(q.Text, "Год") || last.ID == 0 {
		t.Errorf("%d messages, the last is %q", len(w.messages(owner)), q.Text)
	}
}

// What cannot be bought is refused before anybody is asked.
func TestBalanceIsNotAskedInVain(t *testing.T) {
	w, month, _ := newBalanceWorld(t)
	refused := func(what string, o billing.Order, tgID int64, want error) {
		t.Helper()
		if _, _, err := w.s.Balance(w.ctx, iid, tgID, o); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", what, err, want)
		}
	}
	refused("another's subscription", renewal(month, 30), asker.ID, billing.ErrNotYours)
	refused("no such term", renewal(month, 31), owner.ID, billing.ErrNotForSale)
	refused("nothing on the balance", billing.Order{Kind: billing.KindNew, TariffID: month, TermDays: 30}, asker.ID, billing.ErrBalanceLow)
	if n := w.count(`SELECT count(*) FROM addon_questions`); n != 0 || len(w.messages(owner)) != 0 {
		t.Errorf("%d questions, %d messages", n, len(w.messages(owner)))
	}
}
