package inbox

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
	addonspec "mikan/spec/addons"
)

const testAccount = "acc_Q5TZ2M4K7W3C2R7B6N4D"

// reader is an installation whose grant reads the group of every type, its fields of classes.
func reader(classes ...addonauth.FieldClass) v3auth.Principal {
	grant := addonauth.Grant{}
	for _, event := range spec.EventTypes {
		grant[event.Scope] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorAll}, Fields: classes}
	}
	return v3auth.Principal{IID: testIID, Grant: grant}
}

// feedEvent is an event of the feed with data as its emitter writes them.
func feedEvent(t *testing.T, typ string, data any) v3auth.FeedEvent {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return v3auth.FeedEvent{ID: 81234, Type: typ, At: time.Unix(1_797_190_807, 0), UserID: 1042, TgID: 5550123, Account: testAccount, Data: raw}
}

// keeping is e with the state s of its subscription.
func keeping(t *testing.T, e v3auth.FeedEvent, s events.SubscriptionState) v3auth.FeedEvent {
	t.Helper()
	s.ID = e.UserID
	raw, err := json.Marshal(events.SubjectState{Subscriptions: []events.SubscriptionState{s}})
	if err != nil {
		t.Fatal(err)
	}
	e.Subject = raw
	return e
}

// movedFrom is e with the installation's handle of the account its data name.
func movedFrom(e v3auth.FeedEvent, account string) v3auth.FeedEvent {
	e.FromAccount = account
	return e
}

func projected(t *testing.T, p v3auth.Principal, e v3auth.FeedEvent) map[string]any {
	t.Helper()
	env, err := envelopeOf(p, e)
	if err != nil {
		t.Fatalf("%s: %v", e.Type, err)
	}
	return decoded(t, env)
}

func decoded(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// What an addon gets of each kind of event, field by field.
func TestEnvelope(t *testing.T) {
	limit := int64(107_374_182_400)
	subscription := events.SubscriptionState{Name: "Phone", State: "expiring", Tariff: 3, ExpiresAt: 1_797_500_000, TrafficLimit: &limit, Tags: []string{"vip"}, Group: 7}
	for _, c := range []struct {
		name  string
		event v3auth.FeedEvent
		want  string // of an addon without pii
		pii   string // what pii adds to the subject and the data
	}{
		{"payment.paid", feedEvent(t, events.PaymentPaid, events.Payment{PaymentID: 7, Kind: "new", Provider: "addon:yookassa", Amount: 19900, Currency: "RUB",
			TariffID: 2, TariffName: "Month", TermDays: 30, Created: true, Disabled: true}), // disabled is no field of a payment that went through
			`{"id": 81234, "type": "payment.paid", "v": 1, "at": "2026-12-13T19:40:07Z", "subject": {"user": 1042, "account": "` + testAccount + `"},
			  "data": {"payment": 7, "kind": "new", "amount": {"minor": 19900, "currency": "RUB", "exp": 2}, "method": "yookassa", "tariff": 2, "term_days": 30, "created": true}}`,
			`{"subject": {"tg_id": 5550123}}`},
		{"payment.refunded in stars", feedEvent(t, events.PaymentRefunded, events.Payment{PaymentID: 7, Kind: "package", Provider: "stars", Amount: 100, Currency: "XTR",
			PackageID: 4, Disabled: true}),
			`{"id": 81234, "type": "payment.refunded", "v": 1, "at": "2026-12-13T19:40:07Z", "subject": {"user": 1042, "account": "` + testAccount + `"},
			  "data": {"payment": 7, "kind": "package", "amount": {"minor": 100, "currency": "XTR", "exp": 0}, "method": "stars", "package": 4, "disabled": true}}`,
			`{"subject": {"tg_id": 5550123}}`},
		{"payment.created", feedEvent(t, events.PaymentCreated, events.Payment{PaymentID: 7, Kind: "renew", Provider: "stars", Amount: 100, Currency: "XTR",
			TariffID: 2, TermDays: 30, Offer: "t_2_30", ExpiresAt: 1_797_500_000}),
			`{"id": 81234, "type": "payment.created", "v": 1, "at": "2026-12-13T19:40:07Z", "subject": {"user": 1042, "account": "` + testAccount + `"},
			  "data": {"payment": 7, "kind": "renew", "amount": {"minor": 100, "currency": "XTR", "exp": 0}, "method": "stars", "offer": "t_2_30", "expires_at": "2026-12-17T09:33:20Z"}}`,
			`{"subject": {"tg_id": 5550123}}`},
		{"promo.redeemed of a discount", feedEvent(t, events.PromoRedeemed, events.Promo{PromoID: 9, Code: "SPRING", DiscountPct: 20, Discount: 3980, Currency: "RUB", PaymentID: 7}),
			`{"id": 81234, "type": "promo.redeemed", "v": 1, "at": "2026-12-13T19:40:07Z", "subject": {"user": 1042, "account": "` + testAccount + `"},
			  "data": {"promo": 9, "code": "SPRING", "discount_pct": 20, "discount": {"minor": 3980, "currency": "RUB", "exp": 2}, "payment": 7}}`,
			`{"subject": {"tg_id": 5550123}}`},
		{"account.linked names the account before by its handle", movedFrom(feedEvent(t, events.AccountLinked, events.Linked{Via: "transfer", FromTgID: 987654321}), "acc_BEFORE"),
			`{"id": 81234, "type": "account.linked", "v": 1, "at": "2026-12-13T19:40:07Z", "subject": {"user": 1042, "account": "` + testAccount + `"},
			  "data": {"via": "transfer", "from_account": "acc_BEFORE"}}`,
			`{"subject": {"tg_id": 5550123}}`},
		{"user.created with the state it was in", keeping(t, feedEvent(t, events.UserCreated, events.User{Source: "web", TariffID: 2}), subscription),
			`{"id": 81234, "type": "user.created", "v": 1, "at": "2026-12-13T19:40:07Z", "subject": {"user": 1042, "account": "` + testAccount + `"},
			  "data": {"source": "site", "state": "expiring", "tariff": 3, "expires_at": "2026-12-17T09:33:20Z", "traffic_limit": 107374182400}}`,
			`{"subject": {"tg_id": 5550123}, "data": {"name": "Phone"}}`},
		{"user.switched of a subscription turned off that never ends", keeping(t, feedEvent(t, events.UserSwitched, events.Switched{TariffID: 3, FromTariffID: 2,
			ExpiresAt: 1_797_500_000, Carried: 5}), events.SubscriptionState{Name: "Phone", State: "disabled", Tariff: 3}),
			`{"id": 81234, "type": "user.switched", "v": 1, "at": "2026-12-13T19:40:07Z", "subject": {"user": 1042, "account": "` + testAccount + `"},
			  "data": {"from_tariff": 2, "carried": 5, "state": "off", "tariff": 3}}`,
			`{"subject": {"tg_id": 5550123}, "data": {"name": "Phone"}}`},
		{"user.started the feed kept no state of", feedEvent(t, events.UserStarted, events.Started{ExpiresAt: 1_797_500_000, By: "connection"}),
			`{"id": 81234, "type": "user.started", "v": 1, "at": "2026-12-13T19:40:07Z", "subject": {"user": 1042, "account": "` + testAccount + `"},
			  "data": {"by": "connection", "expires_at": "2026-12-17T09:33:20Z"}}`,
			`{"subject": {"tg_id": 5550123}}`},
		{"device.unbound", feedEvent(t, events.DeviceUnbound, events.Device{DeviceID: 41, Label: "iPhone 15", By: "subscriber"}),
			`{"id": 81234, "type": "device.unbound", "v": 1, "at": "2026-12-13T19:40:07Z", "subject": {"user": 1042}, "data": {"device": 41, "by": "subscriber"}}`,
			`{"data": {"label": "iPhone 15"}}`},
		{"balance.topup", feedEvent(t, events.BalanceTopup, events.Topup{TopupID: 5, Status: "rejected", Amount: 50000, Currency: "USDT", Balance: 0, Reason: "no transfer"}),
			`{"id": 81234, "type": "balance.topup", "v": 1, "at": "2026-12-13T19:40:07Z", "subject": {"account": "` + testAccount + `"},
			  "data": {"topup": 5, "status": "rejected", "amount": {"minor": 50000, "currency": "USDT", "exp": 2}, "balance": {"minor": 0, "currency": "USDT", "exp": 2}, "reason": "no transfer"}}`,
			`{"subject": {"tg_id": 5550123}}`},
		{"node.down", v3auth.FeedEvent{ID: 81234, Type: events.NodeDown, At: time.Unix(1_797_190_807, 0),
			Data: json.RawMessage(`{"node_id": 2, "name": "de-1", "code": "timeout", "since": 1797190800}`)},
			`{"id": 81234, "type": "node.down", "v": 1, "at": "2026-12-13T19:40:07Z", "subject": {},
			  "data": {"node": 2, "name": "de-1", "code": "timeout", "since": "2026-12-13T19:40:00Z"}}`,
			`{}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			want, pii := decodedText(t, c.want), decodedText(t, c.pii)
			if got := projected(t, reader(), c.event); !reflect.DeepEqual(got, want) {
				t.Errorf("without pii\ngot  %v\nwant %v", got, want)
			}
			for part, fields := range pii {
				maps.Copy(want[part].(map[string]any), fields.(map[string]any))
			}
			if got := projected(t, reader(addonauth.ClassPII), c.event); !reflect.DeepEqual(got, want) {
				t.Errorf("with pii\ngot  %v\nwant %v", got, want)
			}
		})
	}
}

func decodedText(t *testing.T, s string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return out
}

// Every type the panel emits reaches an addon in the form of events.yaml: the fields it promises
// are there and of their type, nothing else is, and only pii opens the fields of pii.
func TestEnvelopeIsOfTheContract(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	limit := int64(1 << 30)
	state := events.SubscriptionState{Name: "Phone", State: "active", Tariff: 3, ExpiresAt: 1_797_500_000, TrafficLimit: &limit}
	for _, doc := range events.Docs {
		t.Run(doc.Type, func(t *testing.T) {
			event := c.Events.Events.Items[doc.Type]
			fields := maps.Clone(event.Data.Fields.Items)
			if event.Data.Include != "" {
				maps.Copy(fields, c.Events.Fieldsets.Items[event.Data.Include].Fields.Items)
			}
			e := keeping(t, feedEvent(t, doc.Type, doc.Data), state)
			full := projected(t, reader(addonauth.ClassPII), e)
			data := full["data"].(map[string]any)
			for name, f := range fields {
				if _, given := data[name]; !given && !f.Optional {
					t.Errorf("%s is missing", name)
				}
			}
			for name, value := range data {
				f, promised := fields[name]
				if !promised {
					t.Errorf("%s is no field of the type", name)
					continue
				}
				if msg := misfit(c, f, value); msg != "" {
					t.Errorf("%s is %v: %s", name, value, msg)
				}
			}
			for _, who := range []string{"user", "account"} {
				if _, given := full["subject"].(map[string]any)[who]; given != slices.Contains(event.Subject, who) {
					t.Errorf("the subject is %v, and events.yaml names %q", full["subject"], event.Subject)
				}
			}
			open := projected(t, reader(), e)
			for name := range open["data"].(map[string]any) {
				if fields[name].Class != "public" {
					t.Errorf("%s of the class %s reaches an addon without it", name, fields[name].Class)
				}
			}
			if _, given := open["subject"].(map[string]any)["tg_id"]; given {
				t.Error("tg_id reaches an addon without pii")
			}
		})
	}
}

// misfit is how value is not of f's type in events.yaml; "" when it is.
func misfit(c *addonspec.Contract, f addonspec.EventField, value any) string {
	if len(f.Values) > 0 && !slices.ContainsFunc(f.Values, func(v any) bool { return fmt.Sprint(v) == fmt.Sprint(value) }) {
		return fmt.Sprintf("not one of %v", f.Values)
	}
	if f.Type == "list<string>" {
		list, ok := value.([]any)
		if !ok || slices.ContainsFunc(list, func(v any) bool { _, text := v.(string); return !text }) {
			return "not a list of strings"
		}
		return ""
	}
	typ := c.Events.Types.Items[f.Type]
	switch typ.JSON {
	case "integer":
		if n, ok := value.(float64); !ok || n != float64(int64(n)) {
			return "not an integer"
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return "not a boolean"
		}
	case "string":
		s, ok := value.(string)
		if !ok {
			return "not a string"
		}
		if _, err := time.Parse("2006-01-02T15:04:05Z", s); f.Type == "time" && err != nil {
			return "not a time in UTC"
		}
		if typ.Pattern != "" && !regexp.MustCompile(typ.Pattern).MatchString(s) {
			return "not of " + typ.Pattern
		}
	case "object":
		o, ok := value.(map[string]any)
		if !ok || len(o) != len(typ.Shape) {
			return fmt.Sprintf("not of the shape %v", typ.Shape)
		}
		for name := range typ.Shape {
			if _, given := o[name]; !given {
				return "without " + name
			}
		}
	default:
		return "of a type events.yaml lacks"
	}
	return ""
}

// An event whose data do not read still reaches its addon, with what is known of it: held back it
// would hold the lane for good. The state that does not read takes nothing from the rest.
func TestEnvelopeOfWhatDoesNotRead(t *testing.T) {
	broken := feedEvent(t, events.PaymentPaid, "no object")
	got, err := envelopeOf(reader(), broken)
	if err == nil || got.ID != broken.ID || got.Subject.User != broken.UserID || len(got.Data) != 0 || got.Data == nil {
		t.Errorf("broken data: %+v, %v", got, err)
	}
	e := feedEvent(t, events.UserStarted, events.Started{By: "admin"})
	e.Subject = json.RawMessage(`{"subscriptions": "none"}`)
	if got, err := envelopeOf(reader(), e); err == nil || got.Data["by"] != "admin" {
		t.Errorf("a broken state: %+v, %v", got, err)
	}
	later := feedEvent(t, "user.later", map[string]any{"by": "admin"})
	if got, err := envelopeOf(reader(), later); err == nil || len(got.Data) != 0 || !strings.Contains(err.Error(), "user.later") {
		t.Errorf("a type without a form: %+v, %v", got, err)
	}
}

// The handle of the account is the account itself to no one: with no pii nothing of an envelope
// tells the Telegram id, and an event of no account has no handle.
func TestEnvelopeTellsNoAccount(t *testing.T) {
	for _, doc := range events.Docs {
		raw, err := json.Marshal(projected(t, reader(), feedEvent(t, doc.Type, doc.Data)))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "5550123") || strings.Contains(string(raw), "987654321") {
			t.Errorf("%s tells the Telegram id: %s", doc.Type, raw)
		}
	}
	alone := feedEvent(t, events.UserExpired, events.Notice{ExpiresAt: 1_797_500_000})
	alone.TgID, alone.Account = 0, ""
	if subject := projected(t, reader(addonauth.ClassPII), alone)["subject"]; !reflect.DeepEqual(subject, map[string]any{"user": 1042.0}) {
		t.Errorf("the subject of a subscription no account has: %v", subject)
	}
}
