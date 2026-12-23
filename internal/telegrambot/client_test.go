package telegrambot

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"os"
	"testing"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/test/fakes/addonpanel"
)

// asked is what a method of the API asks of the panel: one operation, with the interaction and, for a
// change, the key of the update.
type asked struct {
	name string
	call func(ctx context.Context, p API) error
	want addonpanel.Call
}

// only is the error of a call whose answer does not matter.
func only[T any](_ T, err error) error { return err }

var askedOf = []asked{
	{"Config", func(ctx context.Context, p API) error { return only(p.Config(ctx)) }, addonpanel.Call{Op: "get-bot-config", Path: "/api/v1/bot/config"}},
	{"Service", func(ctx context.Context, p API) error { return only(p.Service(ctx)) }, addonpanel.Call{Op: "get-service", Path: "/api/v1/service"}},
	{"Shop", func(ctx context.Context, p API) error { return only(p.Shop(ctx)) }, addonpanel.Call{Op: "get-shop", Path: "/api/v1/shop"}},
	{"Account", func(ctx context.Context, p API) error { return only(p.Account(ctx, testAcc, "subscriptions,offers")) },
		addonpanel.Call{Op: "get-account", Path: "/api/v1/accounts/acc_TEST", Query: map[string][]string{"expand": {"subscriptions,offers"}}}},
	{"Membership", func(ctx context.Context, p API) error { return only(p.Membership(ctx, testAcc, false)) },
		addonpanel.Call{Op: "get-account-membership", Path: "/api/v1/accounts/acc_TEST/membership"}},
	{"Membership fresh", func(ctx context.Context, p API) error { return only(p.Membership(ctx, testAcc, true)) },
		addonpanel.Call{Op: "get-account-membership", Path: "/api/v1/accounts/acc_TEST/membership", Query: map[string][]string{"fresh": {"true"}}}},
	{"Promocodes", func(ctx context.Context, p API) error { return only(p.Promocodes(ctx, testAcc)) },
		addonpanel.Call{Op: "list-account-promocodes", Path: "/api/v1/accounts/acc_TEST/promocodes"}},
	{"Offers", func(ctx context.Context, p API) error {
		return only(p.Offers(ctx, testAcc, api.ListAccountOffersQuery{Kind: "device"}))
	}, addonpanel.Call{Op: "list-account-offers", Path: "/api/v1/accounts/acc_TEST/offers", Query: map[string][]string{"kind": {"device"}}}},
	{"BalanceHistory", func(ctx context.Context, p API) error { return only(p.BalanceHistory(ctx, testAcc, 5)) },
		addonpanel.Call{Op: "list-account-balance-history", Path: "/api/v1/accounts/acc_TEST/balance/history", Query: map[string][]string{"limit": {"5"}}}},
	{"TopupDraft", func(ctx context.Context, p API) error { return only(p.TopupDraft(ctx, testAcc)) },
		addonpanel.Call{Op: "get-account-topup-draft", Path: "/api/v1/accounts/acc_TEST/topups/draft"}},
	{"UnbindState", func(ctx context.Context, p API) error { return only(p.UnbindState(ctx, 7)) },
		addonpanel.Call{Op: "get-user-unbind-state", Path: "/api/v1/users/7/unbind-state"}},
	{"ReissueState", func(ctx context.Context, p API) error { return only(p.ReissueState(ctx, 7)) },
		addonpanel.Call{Op: "get-user-reissue-state", Path: "/api/v1/users/7/reissue-state"}},
	{"SetMenu", func(ctx context.Context, p API) error { return p.SetMenu(ctx, testAcc, 31) },
		addonpanel.Call{Op: "set-account-menu", Path: "/api/v1/accounts/acc_TEST/menu", Body: `{"message_id":31}`}},
	{"SetCurrent", func(ctx context.Context, p API) error { return p.SetCurrent(ctx, testAcc, 7) },
		addonpanel.Call{Op: "set-account-current", Path: "/api/v1/accounts/acc_TEST/current", Body: `{"user":7}`}},
	{"TagCampaign", func(ctx context.Context, p API) error { return p.TagCampaign(ctx, testAcc, "c_ad") },
		addonpanel.Call{Op: "tag-account-campaign", Path: "/api/v1/accounts/acc_TEST/campaign", Body: `{"campaign":"c_ad"}`}},
	{"Unbind", func(ctx context.Context, p API) error { return p.Unbind(ctx, testAcc, 7, 9) },
		addonpanel.Call{Op: "unbind-account-device", Path: "/api/v1/accounts/acc_TEST/users/7/devices/9/unbind"}},
	{"Reissue", func(ctx context.Context, p API) error { return p.Reissue(ctx, testAcc, 7) },
		addonpanel.Call{Op: "reissue-account-user", Path: "/api/v1/accounts/acc_TEST/users/7/reissue"}},
	{"Unlink", func(ctx context.Context, p API) error { return p.Unlink(ctx, 7) },
		addonpanel.Call{Op: "unlink-user", Path: "/api/v1/users/7/unlink"}},
}

func TestClientAsksItsOperation(t *testing.T) {
	overSDK(t, func(ctx context.Context, p API, panel *addonpanel.Server) {
		for _, a := range askedOf {
			before := len(panel.Calls())
			if err := a.call(ctx, p); err != nil {
				t.Errorf("%s: %v", a.name, err)
			}
			made := panel.Calls()[before:]
			if len(made) != 1 {
				t.Errorf("%s made the calls %+v, want one", a.name, made)
				continue
			}
			got, op := made[0], operation(t, a.want.Op)
			if got.Op != a.want.Op || got.Path != a.want.Path || got.Query.Encode() != a.want.Query.Encode() || got.Body != a.want.Body {
				t.Errorf("%s asked %+v, want %+v", a.name, got, a.want)
			}
			if got.Interaction != "itx_1" {
				t.Errorf("%s goes with the interaction %q", a.name, got.Interaction)
			}
			if (got.Key != "") != op.Idempotency {
				t.Errorf("%s has the key %q, and the operation takes one: %v", a.name, got.Key, op.Idempotency)
			}
		}
	})
}

func operation(t *testing.T, id string) api.Operation {
	t.Helper()
	op, known := api.OperationOf(id)
	if !known {
		t.Fatalf("the SDK knows no %s", id)
	}
	return op
}

func TestClientReadsAnswers(t *testing.T) {
	overSDK(t, func(ctx context.Context, p API, panel *addonpanel.Server) {
		panel.Answer("get-bot-config", func(addonpanel.Call) addonpanel.Reply {
			return addonpanel.Reply{Body: json.RawMessage(`{"lang":"en","menu":[{"id":"c3","action":"url","text":"Site","on":true,"url":"https://acme.dev/"}],
				"quiet_night":{"from":22,"to":9,"tz":"UTC"},"channel":{"required":true,"id":null,"url":"https://t.me/acme"}}`)}
		})
		cfg, err := p.Config(ctx)
		if err != nil || cfg.Lang != "en" || len(cfg.Menu) != 1 || cfg.Menu[0].URL != "https://acme.dev/" || cfg.QuietNight == nil || !cfg.Channel.Required {
			t.Errorf("the setup is %+v, %v", cfg, err)
		}
		panel.Answer("unlink-user", func(addonpanel.Call) addonpanel.Reply {
			return addonpanel.Reply{Status: 404, Body: "object_denied"}
		})
		if err := p.Unlink(ctx, 7); !goneFor(err) {
			t.Errorf("a subscription of somebody else is %v", err)
		}
	})
}

// The money has no operations in the client yet: it is refused without a call.
func TestClientMoneyIsUnavailable(t *testing.T) {
	p := NewAPI(nil)
	ctx := t.Context()
	for name, err := range map[string]error{
		"Invoice": only(p.Invoice(ctx, testAcc, InvoiceRequest{})), "Trial": only(p.Trial(ctx, testAcc)), "FreePlan": only(p.FreePlan(ctx, testAcc)),
		"StartTopup": only(p.StartTopup(ctx, testAcc, nil)), "SetTopupAmount": only(p.SetTopupAmount(ctx, testAcc, 1, api.Money{})),
		"CancelTopup": p.CancelTopup(ctx, testAcc, 1), "SubmitTopup": only(p.SubmitTopup(ctx, testAcc, 1, 2)),
	} {
		var refused *api.Error
		if !errors.As(err, &refused) || refused.Code != "payment_unavailable" {
			t.Errorf("%s gives %v", name, err)
		}
	}
}

// overSDK runs f in an addon on the SDK, with the context of an update of testAcc.
func overSDK(t *testing.T, f func(ctx context.Context, p API, panel *addonpanel.Server)) {
	t.Helper()
	manifest, err := os.ReadFile("../../cmd/mikan-telegram/mikan.addon.json")
	if err != nil {
		t.Fatal(err)
	}
	panel := addonpanel.New("bot:holder", "accounts:read", "accounts:act", "accounts:link", "service:read", "catalog:read", "users:read")
	srv := httptest.NewServer(panel)
	defer srv.Close()
	app := addon.New(addon.WithManifest(manifest), addon.WithPanel(srv.URL), addon.WithBootstrapFile(addonpanel.Credentials(t)),
		addon.WithLogger(slog.New(slog.DiscardHandler)))
	ctx, stop := context.WithTimeout(t.Context(), patience)
	defer stop()
	ran := false
	app.Go("test", func(c *addon.Ctx) error {
		defer stop()
		update, err := app.FromUpdate(json.RawMessage(`{"update_id":1,"mikan":{"account":"acc_TEST","interaction":"itx_1"}}`))
		if err != nil {
			return err
		}
		f(update, NewAPI(c.API), panel)
		ran = true
		return nil
	})
	if err := app.Run(ctx); err != nil || !ran {
		t.Fatalf("the addon ended with %v before the test did", err)
	}
}
