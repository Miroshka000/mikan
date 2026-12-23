package inbox

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// eventReader is a principal that gets the payments it subscribes to.
func eventReader() v3auth.Principal {
	return v3auth.Principal{IID: testIID, Events: []string{"payment.paid"},
		Grant: addonauth.Grant{"events.payments:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}}}}
}

// An installation has the lanes something comes to it in: control always, interactive with the
// pages of its addon, payments as a payment adapter, which its grant's scopes say nothing of, and
// events when its subscription and its scopes give it any.
func TestGrantedLanes(t *testing.T) {
	bundle := "sha256:" + testIID
	deaf, everything := eventReader(), eventReader()
	deaf.Grant = addonauth.Grant{"billing.payments:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}}}
	everything.UIBundle, everything.PaymentProvider = bundle, true
	for _, c := range []struct {
		name string
		p    v3auth.Principal
		want []string
	}{
		{"nothing", v3auth.Principal{IID: testIID}, []string{laneControl}},
		{"pages", v3auth.Principal{IID: testIID, UIBundle: bundle}, []string{laneControl, laneInteractive}},
		{"a payment adapter", v3auth.Principal{IID: testIID, PaymentProvider: true}, []string{laneControl, lanePayments}},
		{"events", eventReader(), []string{laneControl, laneEvents}},
		{"a subscription without the scope of its group", deaf, []string{laneControl}},
		{"everything", everything, []string{laneControl, laneInteractive, lanePayments, laneEvents}},
	} {
		if got := GrantedLanes(c.p); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// The rule goes by the points that bring items to the lanes in the phase the panel has open: when
// a later phase opens, a kind of another point has nobody to poll for it until the rule takes the
// point in.
func TestGrantedLanesKnowEveryOpenPoint(t *testing.T) {
	points := map[string][]string{
		laneControl:     {"", "settings"},
		laneInteractive: {"ui.pages"},
		lanePayments:    {v3auth.PaymentPoint},
		// bot.notice comes with the scope bot:notices, which GivesEvents takes in with step 7.
		laneEvents: {"", "events", "bot.holder"},
	}
	for name, kind := range spec.InboxKinds {
		if kind.Phase <= spec.OpenPhase && !slices.Contains(points[kind.Lane], kind.Point) {
			t.Errorf("%s of %s comes from %q, which GrantedLanes gives no lane for", name, kind.Lane, kind.Point)
		}
	}
	all := eventReader()
	all.UIBundle, all.PaymentProvider = "sha256:"+testIID, true
	for name, lane := range spec.Lanes {
		if given := slices.Contains(GrantedLanes(all), name); given != (lane.Phase <= spec.OpenPhase) {
			t.Errorf("%s of phase %d is given: %t", name, lane.Phase, given)
		}
	}
}

// tokenReader answers one token by p or err, and notes the context it was asked with.
type tokenReader struct {
	p   v3auth.Principal
	err error
	ctx context.Context
}

func (r *tokenReader) Authenticate(ctx context.Context, token string, peer netip.Addr) (v3auth.Principal, error) {
	r.ctx = ctx
	if token != testToken || peer != testPeer {
		return v3auth.Principal{}, errors.New("another credential")
	}
	return r.p, r.err
}

// A poll's credential is read again by the token service with the poll's own context, and the
// lanes are those of what it reads now.
func TestTokenGranteesReadTheCredentialAnew(t *testing.T) {
	type key struct{}
	ctx := context.WithValue(t.Context(), key{}, "the poll's")
	reader := &tokenReader{p: eventReader()}
	grantees := TokenGrantees{Tokens: reader}
	got, err := grantees.Grantee(ctx, Credential{Token: testToken, Peer: testPeer})
	if err != nil || got.Principal.IID != testIID || !slices.Equal(got.Lanes, []string{laneControl, laneEvents}) {
		t.Fatalf("%+v, %v", got, err)
	}
	if reader.ctx.Value(key{}) != "the poll's" {
		t.Error("the token was read with another context: the end of the poll would not end the read")
	}
	reader.err = refuse(addonauth.CodeUnauthorized, "")
	if got, err := grantees.Grantee(ctx, Credential{Token: testToken, Peer: testPeer}); !errors.Is(err, reader.err) || got.Principal.IID != "" || got.Lanes != nil {
		t.Fatalf("refused: %+v, %v", got, err)
	}
}
