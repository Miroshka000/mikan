package v3pay

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// A buyer is sent to a page of the adapter's checkout_hosts by https alone.
func TestCheckPayURL(t *testing.T) {
	hosts := []string{"yoomoney.ru"}
	pad := func(n int) string {
		const address = "https://yoomoney.ru/"
		return address + strings.Repeat("a", n-len(address))
	}
	for _, address := range []string{"https://yoomoney.ru/checkout?orderId=1", "https://YooMoney.RU/x", "https://yoomoney.ru./x", "https://yoomoney.ru:443/x", pad(payURLMax)} {
		if err := checkPayURL(address, hosts); err != nil {
			t.Errorf("%.60s: %v", address, err)
		}
	}
	for _, address := range []string{
		"http://yoomoney.ru/x", "https://evil.example/x", "https://pay.yoomoney.ru/x", "https://yoomoney.ru.evil.example/x", "https://yoomoney.ru@evil.example/",
		"https://evil@yoomoney.ru/", `https://yoomoney.ru\@evil.example/`, `https://evil.example\@yoomoney.ru/`, "https://yoomoney.ru:8443/x", "https://77.75.157.168/x",
		"https://[::1]/x", "javascript:alert(1)", "//yoomoney.ru/x", "https:yoomoney.ru/x", "https://yoomoney.ru/a b", " https://yoomoney.ru/", "https://yoomoney.ru/\n", pad(payURLMax + 1),
	} {
		wantError(t, checkPayURL(address, hosts), CodeCheckoutHost, false)
	}
}

// What an adapter answers is taken by the form of the contract alone; what is beside it is ignored.
func TestResults(t *testing.T) {
	invoice := func(r json.RawMessage) (any, error) { return invoiceOf(r, []string{"pay.example"}) }
	status := func(r json.RawMessage) (any, error) { return statusOf(r) }
	notice := func(r json.RawMessage) (any, error) { return noticeOf(r) }
	const paid = `"amount": {"minor": 100, "currency": "RUB", "exp": 2}`
	tests := []struct {
		read   func(json.RawMessage) (any, error)
		result string
		want   any // nil: not of the form
	}{
		{invoice, `{"external_id": "a", "pay_url": "https://pay.example/", "later": 1}`, Invoice{"a", "https://pay.example/"}},
		{invoice, `{"external_id": "", "pay_url": "https://pay.example/"}`, nil},
		{invoice, `{"external_id": "a b", "pay_url": "https://pay.example/"}`, nil},
		{invoice, `{"external_id": ` + strconv.Quote(strings.Repeat("a", 257)) + `, "pay_url": "https://pay.example/"}`, nil},
		{invoice, `{"external_id": 7, "pay_url": "https://pay.example/"}`, nil},
		{invoice, `{"external_id": "a"}`, nil},
		{invoice, ``, nil},
		{status, `{"status": "paid", "later": {}, ` + paid + `}`, Status{"paid", 100, "RUB"}},
		{status, `{"status": "pending", "amount": {"minor": 0, "currency": "RUB", "exp": 2}}`, Status{"pending", 0, "RUB"}},
		{status, `{"status": "done", ` + paid + `}`, nil},
		{status, `{"status": "paid"}`, nil},
		{status, `{"status": "paid", "amount": {"minor": 100, "currency": "RUB", "exp": 0}}`, nil},
		{status, `{"status": "paid", "amount": {"minor": 100, "currency": "RUB"}}`, nil},
		{status, `{"status": "paid", "amount": {"currency": "RUB", "exp": 2}}`, nil},
		{status, `{"status": "paid", "amount": {"minor": 100, "exp": 2}}`, nil},
		{status, `{"status": "paid", "amount": {"minor": -1, "currency": "RUB", "exp": 2}}`, nil},
		{status, `{"status": "paid", "amount": {"minor": 1.5, "currency": "RUB", "exp": 2}}`, nil},
		{status, `[]`, nil},
		{notice, `{"external_id": "a"}`, "a"},
		{notice, `{}`, ""},
		{notice, ``, ""},
		{notice, `{"external_id": ""}`, nil},
	}
	for _, tt := range tests {
		got, err := tt.read(json.RawMessage(tt.result))
		if tt.want == nil {
			if err == nil {
				t.Errorf("%.80s is taken as %+v", tt.result, got)
				continue
			}
			wantError(t, err, CodeBadAnswer, true)
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("%.80s: %+v, %v; want %+v", tt.result, got, err, tt.want)
		}
	}
}
