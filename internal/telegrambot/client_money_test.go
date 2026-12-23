package telegrambot

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/test/fakes/addonpanel"
)

// The method and the path tell the operations of a top-up apart: the fake finds the operation by both.
var moneyAskedOf = []asked{
	{"Invoice", func(ctx context.Context, p API) error {
		return only(p.Invoice(ctx, testAcc, InvoiceRequest{Kind: "renew", Offer: "t_2_30", User: 7, Method: "stars"}))
	}, addonpanel.Call{Op: "create-account-invoice", Path: "/api/v1/accounts/acc_TEST/invoices", Body: `{"kind":"renew","method":"stars","offer":"t_2_30","user":7}`}},
	{"Invoice of a new subscription", func(ctx context.Context, p API) error {
		return only(p.Invoice(ctx, testAcc, InvoiceRequest{Kind: "new", Offer: "t_2_30", Method: "stars"}))
	}, addonpanel.Call{Op: "create-account-invoice", Path: "/api/v1/accounts/acc_TEST/invoices", Body: `{"kind":"new","method":"stars","offer":"t_2_30"}`}},
	{"Trial", func(ctx context.Context, p API) error { return only(p.Trial(ctx, testAcc)) },
		addonpanel.Call{Op: "start-account-trial", Path: "/api/v1/accounts/acc_TEST/trial"}},
	{"FreePlan", func(ctx context.Context, p API) error { return only(p.FreePlan(ctx, testAcc)) },
		addonpanel.Call{Op: "take-account-free-plan", Path: "/api/v1/accounts/acc_TEST/free-plan"}},
	{"StartTopup", func(ctx context.Context, p API) error { return only(p.StartTopup(ctx, testAcc, nil)) },
		addonpanel.Call{Op: "create-account-topup", Path: "/api/v1/accounts/acc_TEST/topups", Body: `{}`}},
	{"StartTopup of an amount", func(ctx context.Context, p API) error { return only(p.StartTopup(ctx, testAcc, rub(50000))) },
		addonpanel.Call{Op: "create-account-topup", Path: "/api/v1/accounts/acc_TEST/topups", Body: `{"amount":{"currency":"RUB","exp":2,"minor":50000}}`}},
	{"SetTopupAmount", func(ctx context.Context, p API) error { return only(p.SetTopupAmount(ctx, testAcc, 58, *rub(30000))) },
		addonpanel.Call{Op: "update-account-topup", Path: "/api/v1/accounts/acc_TEST/topups/58", Body: `{"amount":{"currency":"RUB","exp":2,"minor":30000}}`}},
	{"CancelTopup", func(ctx context.Context, p API) error { return p.CancelTopup(ctx, testAcc, 58) },
		addonpanel.Call{Op: "cancel-account-topup", Path: "/api/v1/accounts/acc_TEST/topups/58"}},
	{"SubmitTopup", func(ctx context.Context, p API) error { return only(p.SubmitTopup(ctx, testAcc, 58, 777)) },
		addonpanel.Call{Op: "submit-account-topup", Path: "/api/v1/accounts/acc_TEST/topups/58/submit", Body: `{"message_id":777}`}},
}

func TestClientAsksForMoney(t *testing.T) { asksEach(t, moneyAskedOf) }

// An invoice may lack what it is paid by and where: the balance paid it, or the panel asks the subscriber.
func TestClientReadsInvoices(t *testing.T) {
	price := api.Money{Minor: 1500, Currency: "XTR"}
	for answer, want := range map[string]Invoice{
		`{"payment":9,"status":"pending","title":"Standard","amount":{"minor":1500,"currency":"XTR","exp":0},"pay_url":"https://t.me/$1"}`: {Payment: 9, Status: "pending", Title: "Standard", Amount: price, PayURL: "https://t.me/$1"},
		`{"payment":9,"status":"paid","title":"Standard","amount":{"minor":1500,"currency":"XTR","exp":0}}`:                                {Payment: 9, Status: invoicePaid, Title: "Standard", Amount: price},
		`{"status":"confirmation_pending","title":"Standard","amount":{"minor":1500,"currency":"XTR","exp":0}}`:                            {Status: "confirmation_pending", Title: "Standard", Amount: price},
	} {
		overSDK(t, func(ctx context.Context, p API, panel *addonpanel.Server) {
			panel.Answer("create-account-invoice", func(addonpanel.Call) addonpanel.Reply {
				return addonpanel.Reply{Status: 201, Body: json.RawMessage(answer)}
			})
			if got, err := p.Invoice(ctx, testAcc, InvoiceRequest{Kind: "new", Offer: "t_2_30", Method: "stars"}); err != nil || got != want {
				t.Errorf("%s reads as %+v, %v", answer, got, err)
			}
		})
	}
}
