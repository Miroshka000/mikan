package inbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
)

// eventVersion is v of the envelope: the version of the form of a type's data. Every type is of
// its first.
const eventVersion = 1

// envelope is an event as an addon gets it (§7.2): what the feed keeps, in the form of
// events.yaml and cut to the classes of fields the grant gives.
type envelope struct {
	ID      int64        `json:"id"`
	Type    string       `json:"type"`
	V       int          `json:"v"`
	At      string       `json:"at"`
	Subject eventSubject `json:"subject"`
	Data    eventData    `json:"data"`
	// personal: the addon gets personal data in it (v3auth.IsPersonal).
	personal bool
}

// eventSubject is whom an event is about; an event of no subscriber has it empty.
type eventSubject struct {
	User    int64  `json:"user,omitempty"`
	Account string `json:"account,omitempty"`
	TgID    int64  `json:"tg_id,omitempty"`
}

// gapBody is the body of a gap: the events after After and before Resume are gone.
type gapBody struct {
	After  int64 `json:"after"`
	Resume int64 `json:"resume"`
}

// envelopeOf is e as p gets it. The type of the event names its subject and the class of each
// field of its data (spec.EventTypes, from events.yaml), and the permission of its group's scope
// says which classes p sees: a field without a class, or of a class it does not see, is left
// out, and tg_id is pii. An error is what of the event did not read; the envelope holds the rest.
func envelopeOf(p v3auth.Principal, e v3auth.FeedEvent) (envelope, error) {
	event := spec.EventTypes[e.Type]
	out := envelope{ID: e.ID, Type: e.Type, V: eventVersion, At: timeText(e.At.Unix()), Data: eventData{}}
	open, err := v3auth.OpenClasses(p, event.Scope)
	if err != nil {
		return out, err
	}
	if slices.Contains(event.Subject, v3auth.ResourceUser) {
		out.Subject.User = e.UserID
	}
	if slices.Contains(event.Subject, v3auth.ResourceAccount) {
		out.Subject.Account = e.Account
		if slices.Contains(open, spec.FieldPii) {
			out.Subject.TgID, out.personal = e.TgID, e.TgID != 0
		}
	}
	data, err := dataOf(e)
	for name, value := range data {
		if class, classed := event.Data[name]; classed && slices.Contains(open, class) {
			out.Data[name] = value
			out.personal = out.personal || v3auth.IsPersonal(class)
		}
	}
	return out, err
}

// eventData are the fields of an event's data by the names of events.yaml.
type eventData map[string]any

// some sets a number that says something: an id, a count of what there is. 0 is none.
func (d eventData) some(name string, n int64) {
	if n != 0 {
		d[name] = n
	}
}

func (d eventData) text(name, s string) {
	if s != "" {
		d[name] = s
	}
}

func (d eventData) flag(name string, on bool) {
	if on {
		d[name] = true
	}
}

// at sets a time given in unix seconds; 0 is none.
func (d eventData) at(name string, sec int64) {
	if sec != 0 {
		d[name] = timeText(sec)
	}
}

// timeText is a time of events.yaml: RFC 3339, UTC.
func timeText(sec int64) string { return model.Time(sec).Format(time.RFC3339) }

// money is an amount of events.yaml: a whole number of the smallest units of the currency, of
// which 10^Exp make one of it.
type money struct {
	Minor    int64  `json:"minor"`
	Currency string `json:"currency"`
	Exp      int    `json:"exp"`
}

// The panel counts Telegram Stars whole and every other currency in hundredths, whatever the
// currency's own smallest unit is.
const (
	starsCurrency = "XTR"
	hundredths    = 2
)

func moneyOf(minor int64, currency string) money {
	m := money{Minor: minor, Currency: currency, Exp: hundredths}
	if currency == starsCurrency {
		m.Exp = 0
	}
	return m
}

// methodOf is how a payment was made: stars, balance or the adapter's own id.
func methodOf(provider string) string { return strings.TrimPrefix(provider, model.AddonPrefix) }

// eventForm makes the data of an event in the form of events.yaml from what the feed keeps.
type eventForm func(e v3auth.FeedEvent) (eventData, error)

// eventForms are the forms of the types the panel emits (events.Docs). A type that comes later
// brings its own.
var eventForms = map[string]eventForm{
	events.PaymentCreated:  form(paymentData),
	events.PaymentPaid:     form(paymentData),
	events.PaymentFailed:   form(paymentData),
	events.PaymentExpired:  form(paymentData),
	events.PaymentRefunded: form(paymentData),
	events.BalanceTopup:    form(topupData),
	events.PromoRedeemed:   form(promoData),
	events.UserCreated:     withState(form(createdData)),
	events.UserGranted:     withState(form(grantedData)),
	events.UserStarted:     withState(form(startedData)),
	events.UserSwitched:    withState(form(switchedData)),
	events.UserExpiring:    form(noticeData),
	events.UserExpired:     form(noticeData),
	events.UserRemoved:     form(removedData),
	events.UserUpdated:     withState(form(updatedData)),
	events.UserReissued:    form(reissuedData),
	events.AccountLinked:   linkedData,
	events.Traffic90:       form(noticeData),
	events.Traffic100:      form(noticeData),
	events.TrialStarted:    form(trialData),
	events.TrialNotGiven:   form(notGivenData),
	events.DeviceBound:     form(deviceData),
	events.DeviceUnbound:   form(deviceData),
	events.NodeDown:        form(nodeData),
	events.NodeUp:          form(nodeData),
	events.InboundChanged:  form(inboundData),
}

// dataOf is the data of e before it is cut to the classes the grant gives.
func dataOf(e v3auth.FeedEvent) (eventData, error) {
	read, known := eventForms[e.Type]
	if !known {
		return nil, fmt.Errorf("no form of %s", e.Type)
	}
	return read(e)
}

// form reads what the feed keeps of an event as a T and makes its data by build.
func form[T any](build func(T) eventData) eventForm {
	return func(e v3auth.FeedEvent) (eventData, error) {
		var kept T
		if err := json.Unmarshal(e.Data, &kept); err != nil {
			return eventData{}, fmt.Errorf("data: %w", err)
		}
		return build(kept), nil
	}
}

// stateOff is what events.yaml calls a subscription that is turned off (model.StateDisabled).
const stateOff = "off"

// withState adds to the data read gives what the subscription looked like right after the event,
// the field set user_state. An event the feed kept no state of has what its own data say of it.
func withState(read eventForm) eventForm {
	return func(e v3auth.FeedEvent) (eventData, error) {
		data, err := read(e)
		if e.Subject == nil {
			return data, err
		}
		var kept events.SubjectState
		if serr := json.Unmarshal(e.Subject, &kept); serr != nil {
			return data, errors.Join(err, fmt.Errorf("subject: %w", serr))
		}
		s, there := kept.Subscription(e.UserID)
		if !there {
			return data, err
		}
		data["state"], data["name"] = s.State, s.Name
		if s.State == model.StateDisabled {
			data["state"] = stateOff
		}
		delete(data, "expires_at") // no end now, whatever the data said of it
		data.some("tariff", s.Tariff)
		data.at("expires_at", s.ExpiresAt)
		if s.TrafficLimit != nil {
			data["traffic_limit"] = *s.TrafficLimit
		}
		return data, err
	}
}

func paymentData(p events.Payment) eventData {
	d := eventData{"payment": p.PaymentID, "kind": p.Kind, "amount": moneyOf(p.Amount, p.Currency), "method": methodOf(p.Provider)}
	d.some("tariff", p.TariffID)
	d.some("package", p.PackageID)
	d.some("term_days", p.TermDays)
	d.text("offer", p.Offer)
	d.at("expires_at", p.ExpiresAt)
	d.text("reason", p.Reason)
	d.flag("created", p.Created)
	d.flag("disabled", p.Disabled)
	d.flag("by_hand", p.ByHand)
	return d
}

func promoData(p events.Promo) eventData {
	d := eventData{"promo": p.PromoID, "code": p.Code}
	d.some("discount_pct", p.DiscountPct)
	if p.Discount != 0 {
		d["discount"] = moneyOf(p.Discount, p.Currency)
	}
	d.some("payment", p.PaymentID)
	return d
}

func topupData(t events.Topup) eventData {
	d := eventData{"topup": t.TopupID, "status": t.Status, "amount": moneyOf(t.Amount, t.Currency), "balance": moneyOf(t.Balance, t.Currency)}
	d.text("reason", t.Reason)
	return d
}

// The panel's own name of a subscription bought on its site, and what events.yaml calls it.
const (
	sourceWeb  = "web"
	sourceSite = "site"
)

func createdData(u events.User) eventData {
	d := eventData{"source": u.Source}
	if u.Source == sourceWeb {
		d["source"] = sourceSite
	}
	d.some("tariff", u.TariffID)
	return d
}

func grantedData(g events.Granted) eventData {
	d := eventData{"addon": g.Addon}
	d.some("days", g.Days)
	d.some("bytes", g.Bytes)
	d.some("pool", g.PoolID)
	return d
}

func startedData(s events.Started) eventData {
	d := eventData{"by": s.By}
	d.at("expires_at", s.ExpiresAt)
	return d
}

func switchedData(s events.Switched) eventData {
	d := eventData{"tariff": s.TariffID}
	d.some("from_tariff", s.FromTariffID)
	d.some("carried", s.Carried)
	d.at("expires_at", s.ExpiresAt)
	return d
}

func noticeData(n events.Notice) eventData {
	d := eventData{}
	d.some("days", int64(n.Days))
	d.at("expires_at", n.ExpiresAt)
	d.at("period_from", n.PeriodFrom)
	return d
}

func removedData(r events.Removed) eventData {
	d := eventData{"by": r.By, "days": r.Days}
	d.at("expired_at", r.ExpiredAt)
	d.at("online_at", r.OnlineAt)
	return d
}

func updatedData(u events.Updated) eventData {
	return eventData{"changed": names(u.Changed), "by": u.By}
}

func reissuedData(r events.Reissued) eventData { return eventData{"by": r.By} }

// linkedData names the account a subscription was linked to before by its handle, as the
// envelope names the one it is linked to now.
func linkedData(e v3auth.FeedEvent) (eventData, error) {
	return form(func(l events.Linked) eventData {
		d := eventData{"via": l.Via}
		d.text("from_account", e.FromAccount)
		return d
	})(e)
}

func inboundData(i events.Inbound) eventData {
	d := eventData{"inbound": i.InboundID, "changed": names(i.Changed), "by": i.By}
	d.some("node", i.NodeID)
	return d
}

// names is a list on the wire: empty, never null.
func names(list []string) []string { return append([]string{}, list...) }

func trialData(t events.Trial) eventData {
	d := eventData{"tariff": t.TariffID}
	d.flag("paid", t.Paid)
	d.some("payment", t.PaymentID)
	return d
}

func notGivenData(n events.NotGiven) eventData {
	d := eventData{"payment": n.PaymentID, "amount": moneyOf(n.Amount, n.Currency), "method": methodOf(n.Provider), "reason": n.Reason, "refund": n.Refund}
	d.some("tariff", n.TariffID)
	d.some("term_days", n.TermDays)
	return d
}

func deviceData(v events.Device) eventData {
	d := eventData{"device": v.DeviceID}
	d.text("label", v.Label)
	d.flag("shared", v.Shared)
	d.text("by", v.By)
	return d
}

func nodeData(n events.Node) eventData {
	d := eventData{"node": n.NodeID, "name": n.Name}
	d.text("code", n.Code)
	d.at("since", n.Since)
	d.at("down_since", n.DownAt)
	return d
}
