package v3pay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3pay/v3paytest"
)

// order has all an invoice may have; which of it goes out, the adapter's capabilities say.
var order = InvoiceRequest{PaymentID: 88123, Key: "mikan-88123", Amount: 19900, Currency: "RUB", Description: "Подписка, 30 дней",
	ReturnURL: "https://t.me/mikan_bot", WebhookURL: "https://panel.example.com/s/pay/addon/x/tok",
	ReceiptEmail: "buyer@example.com", BrowserCheckout: true, TgID: 100200300}

// The buyer's address and Telegram id go to an adapter with the capability for them alone, and no item
// has the value of a secret.
func TestItemsCarryWhatTheAdapterMayHave(t *testing.T) {
	const common = `"payment_id": 88123, "idempotency_key": "mikan-88123", "amount": {"minor": 19900, "currency": "RUB", "exp": 2},
		"description": "Подписка, 30 дней", "return_url": "https://t.me/mikan_bot", "webhook_url": "https://panel.example.com/s/pay/addon/x/tok"`
	tests := []struct {
		iid, key, payURL, want string
		install                func(w *world)
	}{
		{"yookassa", shopKey, "https://yoomoney.ru/pay", `{"settings": {"shop_id": "500100"}, "secrets": ["secret_key"], "receipt_email": "buyer@example.com", ` + common + `}`, (*world).yookassa},
		{"tribute", tributeKey, "https://t.me/tribute", `{"settings": {}, "secrets": ["api_key"], "tg_id": 100200300, ` + common + `}`, (*world).tribute},
		{"platega", merchantKey, "https://pay.platega.io/x", `{"settings": {"merchant_id": "5b0c6f0e-2d4a-4f7e-9c3b-8a1d2e3f4a5b"}, "secrets": ["secret"], ` + common + `}`, (*world).platega},
	}
	for _, tt := range tests {
		t.Run(tt.iid, func(t *testing.T) {
			w := newWorld(t)
			tt.install(w)
			// One answer that is of the form of every kind.
			adapter := w.run(tt.iid, fmt.Sprintf(`{"ok": true, "external_id": "inv-1", "pay_url": %q, "status": "paid", "amount": {"minor": 1, "currency": "RUB", "exp": 2}}`, tt.payURL))
			ctx := t.Context()
			_, invoiceErr := w.pay.Invoice(ctx, tt.iid, order)
			_, statusErr := w.pay.Status(ctx, tt.iid, "inv-1")
			_, webhookErr := w.pay.Webhook(ctx, tt.iid, Notification{Header: http.Header{"X-Key": {tt.key}}, Body: []byte("{}")})
			refundErr := w.pay.Refund(ctx, tt.iid, RefundRequest{PaymentID: 88123, ExternalID: "inv-1", Amount: 19900, Currency: "RUB", Key: "mikan-refund-88123"})
			_, checkErr := w.pay.Check(ctx, tt.iid, inbox.Proposal{ItemID: "item_1"})
			if err := errors.Join(invoiceErr, statusErr, webhookErr, refundErr, checkErr); err != nil {
				t.Fatal(err)
			}
			items := adapter.Items()
			if len(items) != 5 || !strings.HasPrefix(items[0].ID.String(), "pay_invoice_88123_") || items[4].ID.String() != "item_1" {
				t.Fatalf("items %+v", items)
			}
			if got, want := jsonOf(t, string(items[0].Body)), jsonOf(t, tt.want); !reflect.DeepEqual(got, want) {
				t.Errorf("invoice\n%v\nwant\n%v", got, want)
			}
			for _, item := range items {
				if strings.Contains(string(item.Body), tt.key) {
					t.Errorf("%s has the key: %s", item.Kind, item.Body)
				}
			}
		})
	}
}

func jsonOf(t *testing.T, text string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return v
}

// An item with a buyer's address, his Telegram id or what the provider wrote is a read of the adapter's once
// it has it (§6.9); one without them, or that no adapter took, is none.
func TestItemsWithPersonalDataAreCounted(t *testing.T) {
	const answer = `{"external_id": "inv-1", "pay_url": %q, "status": "paid", "amount": {"minor": 1, "currency": "RUB", "exp": 2}}`
	for _, tt := range []struct {
		iid, payURL string
		install     func(w *world)
		want        int
	}{
		{"yookassa", "https://yoomoney.ru/pay", (*world).yookassa, 2},
		{"tribute", "https://t.me/tribute", (*world).tribute, 2},
		{"platega", "https://pay.platega.io/x", (*world).platega, 1},
	} {
		t.Run(tt.iid, func(t *testing.T) {
			w := newWorld(t)
			tt.install(w)
			reads := activity.NewRecorder(w.st.Q, slog.New(slog.DiscardHandler), now)
			w.pay.d.Reads = reads
			if _, err := w.pay.Invoice(t.Context(), tt.iid, order); err == nil {
				t.Fatal("an invoice without an adapter")
			}
			w.run(tt.iid, fmt.Sprintf(answer, tt.payURL))
			_, invoiceErr := w.pay.Invoice(t.Context(), tt.iid, order)
			_, statusErr := w.pay.Status(t.Context(), tt.iid, "inv-1")
			_, webhookErr := w.pay.Webhook(t.Context(), tt.iid, Notification{Body: []byte("{}")})
			if err := errors.Join(invoiceErr, statusErr, webhookErr); err != nil {
				t.Fatal(err)
			}
			reads.Flush()
			var got int
			if err := w.st.DB.QueryRowContext(t.Context(), `SELECT COALESCE(sum(objects), 0) FROM addon_activity WHERE iid = $1 AND kind = 'read' AND what = 'payment.provider' AND detail = ''`, tt.iid).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("%d items are counted, want %d", got, tt.want)
			}
		})
	}
}

// An item waits no longer than its caller, and 40 seconds when nobody hurries it.
func TestItemWaitsAsLongAsItsCaller(t *testing.T) {
	w := newWorld(t)
	w.yookassa()
	adapter := w.run("yookassa", `{"status": "pending", "amount": {"minor": 1, "currency": "RUB", "exp": 2}}`)
	hurried, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for i, ctx := range []context.Context{hurried, t.Context()} {
		if _, err := w.pay.Status(ctx, "yookassa", "inv-1"); err != nil {
			t.Fatal(err)
		}
		most := []int64{30_000, 40_000}[i]
		if left := adapter.Items()[i].DeadlineMS; left > most || left < most-9_000 {
			t.Errorf("item %d has %d ms, want about %d", i, left, most)
		}
	}
}

// Billing tells a refusal from a method that does not answer now, and the card shows the last failure.
func TestFailures(t *testing.T) {
	refuse := func(code string, retry bool) v3paytest.Answer {
		return func(string, json.RawMessage) (inbox.Answer, bool) { return v3paytest.Fail(code, retry), true }
	}
	tests := []struct {
		name   string
		answer v3paytest.Answer // nil: nobody polls
		wait   time.Duration
		code   string
		retry  bool
	}{
		{name: "the provider refused", answer: refuse("yookassa_invalid_credentials", false), code: "yookassa_invalid_credentials"},
		{name: "the provider is down", answer: refuse("provider_unavailable", true), code: "provider_unavailable", retry: true},
		{name: "silent", answer: func(string, json.RawMessage) (inbox.Answer, bool) { return inbox.Answer{}, false }, wait: 100 * time.Millisecond, code: CodeTimeout, retry: true},
		{name: "nobody polls", code: CodeUnavailable, retry: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.yookassa()
			if tt.answer != nil {
				v3paytest.Run(t, w.inbox, "yookassa", tt.answer)
			}
			ctx := t.Context()
			if tt.wait > 0 {
				// The kind of the item lets it wait a second at least, so the caller gives up first.
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tt.wait)
				defer cancel()
			}
			_, err := w.pay.Status(ctx, "yookassa", "inv-1")
			wantError(t, err, tt.code, tt.retry)
			if m, _ := w.method("yookassa"); m.LastError == nil || *m.LastError != (LastError{Code: tt.code, At: start}) {
				t.Errorf("last error %+v", m.LastError)
			}
		})
	}
	t.Run("the caller left", func(t *testing.T) {
		w := newWorld(t)
		w.yookassa()
		ctx, leave := context.WithCancel(t.Context())
		v3paytest.Run(t, w.inbox, "yookassa", func(string, json.RawMessage) (inbox.Answer, bool) { leave(); return inbox.Answer{}, false })
		_, err := w.pay.Status(ctx, "yookassa", "inv-1")
		if m, _ := w.method("yookassa"); !errors.Is(err, context.Canceled) || m.LastError != nil {
			t.Errorf("%v, last error %+v: the adapter is not to blame", err, m.LastError)
		}
	})
	t.Run("a page of another host", func(t *testing.T) {
		w := newWorld(t)
		w.yookassa()
		w.run("yookassa", `{"external_id": "inv-1", "pay_url": "https://evil.example/pay?order=1"}`)
		_, err := w.pay.Invoice(t.Context(), "yookassa", order)
		wantError(t, err, CodeCheckoutHost, false)
		if m, _ := w.method("yookassa"); m.LastError == nil || m.LastError.Host != "evil.example" || !strings.Contains(err.Error(), "evil.example") || strings.Contains(err.Error(), "order=1") {
			t.Errorf("%v, last error %+v", err, m.LastError)
		}
	})
	t.Run("no method", func(t *testing.T) {
		if _, err := newWorld(t).pay.Status(t.Context(), "yookassa", "inv-1"); !errors.Is(err, ErrNoMethod) {
			t.Error(err)
		}
	})
}

// A verdict that is no yes is never taken for one, whatever is wrong with it.
func TestCheck(t *testing.T) {
	tests := []struct {
		result string
		ok     bool
		fields []string
		bad    bool
	}{
		{result: `{"ok": true, "problems": [{"field": "shop_id", "code": "x"}]}`, ok: true},
		{result: `{"ok": false, "problems": [{"field": "secret_key", "code": "bad_credentials", "message": {"en": "No"}}]}`, fields: []string{"secret_key"}},
		{result: `{"ok": false}`},
		{result: `{}`, bad: true},
		{result: `{"ok": "yes"}`, bad: true},
	}
	for _, tt := range tests {
		t.Run(tt.result, func(t *testing.T) {
			w := newWorld(t)
			adapter := w.run("yookassa", tt.result)
			verdict, err := w.pay.Check(t.Context(), "yookassa", inbox.Proposal{ItemID: "item_7", Values: map[string]any{"shop_id": "1"}, SecretsSet: []string{"secret_key"}})
			if tt.bad {
				wantError(t, err, CodeBadAnswer, true)
				return
			}
			var fields []string
			for _, p := range verdict.Problems {
				fields = append(fields, p.Field)
			}
			if err != nil || verdict.OK != tt.ok || !reflect.DeepEqual(fields, tt.fields) {
				t.Errorf("%+v, %v", verdict, err)
			}
			item := adapter.Items()[0]
			if item.ID.String() != "item_7" || !reflect.DeepEqual(jsonOf(t, string(item.Body)), jsonOf(t, `{"settings": {"shop_id": "1"}, "secrets": ["secret_key"]}`)) {
				t.Errorf("item %s: %s", item.ID, item.Body)
			}
		})
	}
}
