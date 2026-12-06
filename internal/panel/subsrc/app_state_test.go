package subsrc

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"mikan/internal/sub/serve"
)

// The renew link goes to the first that sells: the web checkout on the subscription page, the
// bot with this subscription, the admin's support link.
func TestRenewOf(t *testing.T) {
	const root, token, bot, support = "https://sub.example/s3cr3t", "AbCdEfGhIjKlMnOpQrStUvWx", "https://t.me/shop_bot?start=c0de", "https://t.me/mikan_support"
	all := renewFacts{selling: true, website: true, shopBlock: true, webOffers: true, botOffers: true, botLink: bot, support: support, root: root, token: token}
	but := func(change func(*renewFacts)) renewFacts {
		f := all
		change(&f)
		return f
	}
	web := &AppRenew{Via: RenewWeb, URL: root + "/" + token + "#shop"}
	telegram := &AppRenew{Via: RenewTelegram, URL: bot}
	helpdesk := &AppRenew{Via: RenewSupport, URL: support}
	for _, c := range []struct {
		name string
		f    renewFacts
		want *AppRenew
	}{
		{"everything sells", all, web},
		{"the page without its shop block", but(func(f *renewFacts) { f.shopBlock = false }), telegram},
		{"no tariff for the web checkout", but(func(f *renewFacts) { f.webOffers = false }), telegram},
		{"no sales on the website", but(func(f *renewFacts) { f.website = false }), telegram},
		{"the bot has nothing on sale", but(func(f *renewFacts) { f.website, f.botOffers = false, false }), helpdesk},
		{"the bot is off", but(func(f *renewFacts) { f.website, f.botLink = false, "" }), helpdesk},
		{"selling off", but(func(f *renewFacts) { f.selling = false }), helpdesk},
		{"selling off and no support", but(func(f *renewFacts) { f.selling, f.support = false, "" }), nil},
		{"nothing at all", renewFacts{root: root, token: token}, nil},
	} {
		if got := renewOf(c.f); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// The renew link is on the subscriptions' own address; without one, on the address the app
// asked at, without the token and the endpoint.
func TestRenewRoot(t *testing.T) {
	const token = "AbCdEfGhIjKlMnOpQrStUvWx"
	r := httptest.NewRequest(http.MethodGet, "https://panel.example:2053/s3cr3t/"+token+"/app/state", nil)
	if got := renewRoot(r, serve.Config{SubBase: "https://sub.example/s3cr3t/"}, token); got != "https://sub.example/s3cr3t" {
		t.Errorf("with the subscriptions' address: %q", got)
	}
	if got := renewRoot(r, serve.Config{}, token); got != "https://panel.example:2053/s3cr3t" {
		t.Errorf("without it: %q", got)
	}
}
