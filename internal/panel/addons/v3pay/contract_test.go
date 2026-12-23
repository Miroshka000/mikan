package v3pay

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	addonspec "mikan/spec/addons"

	"mikan/internal/panel/addons/v3auth"
)

// The panel's own numbers and words are the contract's: addongen writes none of payment.provider.
func TestMatchesTheContract(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	point := c.Points.Points.Items[v3auth.PaymentPoint]

	var codes []string
	for _, code := range point.Errors.Keys {
		if e := point.Errors.Items[code]; e.By == addonspec.PaymentErrorByPanel {
			codes = append(codes, code)
			if e.Retry != (code != CodeCheckoutHost) {
				t.Errorf("%s: retry %t", code, e.Retry)
			}
		}
	}
	if want := []string{CodeUnavailable, CodeTimeout, CodeBadAnswer, CodeCheckoutHost}; !slices.Equal(codes, want) {
		t.Errorf("the panel's codes %q, the contract's %q", want, codes)
	}

	hook := point.Webhook
	kib := func(n int) string { return strconv.Itoa(n>>10) + "KiB" }
	if hook.BodyMax != kib(WebhookBodyMax) || hook.Headers.TotalMax != kib(webhookHeaderMax) || hook.Headers.NamesMax != webhookNamesMax ||
		time.Duration(hook.RetryAfterS)*time.Second != WebhookRetryAfter || hook.InHandMax != WebhooksMax || hook.PerSecondMax != WebhooksPerSecond {
		t.Errorf("the contract's bounds of a webhook: %+v", hook)
	}
	if one := (addonspec.PaymentWebhookAddress{InHandMax: WebhooksMaxOfAddress, PerSecondMax: WebhooksPerSecondOfAddress,
		RefusedPerSecondMax: WebhooksPerSecondOfRefused, RefusedForS: int(WebhookRefusedFor / time.Second)}); hook.PerAddress != one {
		t.Errorf("the contract's part of one address: %+v, the panel's %+v", hook.PerAddress, one)
	}
	if names, prefixes := lower(hook.Headers.Dropped), lower(hook.Headers.DroppedPrefixes); !slices.Equal(names, droppedHeaders) || !slices.Equal(prefixes, droppedPrefixes) {
		t.Errorf("the contract drops %q and %q", names, prefixes)
	}

	if !slices.Equal(point.Items, []string{kindCheck, kindInvoice, kindStatus, kindWebhook, kindRefund}) {
		t.Errorf("kinds %q", point.Items)
	}
	for _, capability := range []string{capReceiptEmail, capBrowserCheckout, capTelegramBuyer} {
		if !slices.Contains(point.Capabilities, capability) {
			t.Errorf("no capability %s", capability)
		}
	}

	common := point.ItemCommonFields.Keys
	for kind, body := range map[string]any{
		kindCheck:   itemBody{},
		kindInvoice: invoiceBody{ReceiptEmail: "a", BrowserCheckout: true, TgID: 1},
		kindStatus:  statusBody{},
		kindWebhook: webhookBody{},
		kindRefund:  refundBody{},
	} {
		want := slices.Clone(common)
		if kind == kindInvoice {
			want = append(want, point.InvoiceFields.Keys...)
		} else if own, ok := point.BodyFields.Get(kind); ok {
			want = append(want, own.Keys...)
		}
		slices.Sort(want)
		if got := fieldsOf(t, body); !slices.Equal(got, want) {
			t.Errorf("%s has %q, the contract %q", kind, got, want)
		}
	}
}

func lower(names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = strings.ToLower(name)
	}
	return out
}

func fieldsOf(t *testing.T, body any) []string {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(fields))
}

// The contract's own examples of results read.
func TestReadsTheExamples(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	example := func(kind string) json.RawMessage {
		k, ok := c.Inbox.Kinds.Get(kind)
		if !ok {
			t.Fatalf("no kind %s", kind)
		}
		var result any
		if err := k.Result.Decode(&result); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	invoice, invoiceErr := invoiceOf(example(kindInvoice), []string{"yoomoney.ru"})
	status, statusErr := statusOf(example(kindStatus))
	notice, noticeErr := noticeOf(example(kindWebhook))
	if invoiceErr != nil || statusErr != nil || noticeErr != nil || invoice.ExternalID == "" || notice == "" ||
		!reflect.DeepEqual(status, Status{StatusPaid, 19900, "RUB"}) {
		t.Errorf("%+v %v, %+v %v, %q %v", invoice, invoiceErr, status, statusErr, notice, noticeErr)
	}
}
