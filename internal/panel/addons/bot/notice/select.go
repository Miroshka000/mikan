package notice

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
	"mikan/internal/panel/store/db"
)

const (
	// interactionTTL is how long the interaction of a notice opens the account (§7.5), and how long any
	// notice gives its calls.
	interactionTTL = 10 * time.Minute
	// reminderFor is how long a reminder is news; what the subscriber did is always told.
	reminderFor = 24 * time.Hour
)

// form is how a type of events is told.
type form struct {
	// body tells of c; false: there is nothing to say, now or later.
	body func(r *round, c candidate) (Body, bool)
	// acted: the subscriber did it, so it comes with an interaction.
	acted bool
	// reminder: it tells of the term or the traffic, and is of use only fresh and true.
	reminder bool
}

// forms are the types of events.yaml, notices.
var forms = map[string]form{
	events.PaymentPaid:       {body: (*round).paid, acted: true},
	events.PaymentRefunded:   {body: (*round).refunded, acted: true},
	events.TrialNotGiven:     {body: (*round).notGiven},
	events.BalanceTopup:      {body: (*round).topup, acted: true},
	events.TransferConfirmed: {body: (*round).confirmed, acted: true},
	events.TransferDeclined:  {body: (*round).declined, acted: true},
	events.UserExpiring:      {body: (*round).reminder, reminder: true},
	events.UserExpired:       {body: (*round).reminder, reminder: true},
	events.Traffic90:         {body: (*round).reminder, reminder: true},
	events.Traffic100:        {body: (*round).reminder, reminder: true},
}

// types are the keys of forms.
var types = slices.Sorted(maps.Keys(forms))

// round is one look of the holder: the panel's setup as the look began.
type round struct {
	d         Deps
	iid       string
	closed    int64 // the chat no holder is told of (holder.ClosedChat), 0 for none
	now       time.Time
	words     *bottext.WordTable
	notify    bottext.Notify
	available billing.Available
	// Read in Bodies.
	subscriptions map[int64]subscription
	offers        packages
	tariffs       map[int64]string // the names of those of the trials not given
}

// candidate is an event there may be a notice of.
type candidate struct {
	v3auth.FeedEvent
	form form
	// What its data say, by the type.
	payment  events.Payment
	notGiven events.NotGiven
	topup    events.Topup
	settled  events.Settled
	due      events.Notice
}

// subscription is one as it is now.
type subscription struct {
	user  db.User
	owner int64 // the account it is linked to; 0: none
	told  bottext.Subscription
}

// Types implements v3store.Notices.
func (r *round) Types() []string { return types }

// Bodies implements v3store.Notices. The number of queries does not go by the number of events.
func (r *round) Bodies(ctx context.Context, q *db.Queries, feed []v3auth.FeedEvent, delivered int64) (map[int64]json.RawMessage, error) {
	candidates := r.candidates(feed)
	if len(candidates) == 0 {
		return nil, nil
	}
	if err := r.read(ctx, q, candidates); err != nil {
		return nil, err
	}
	bodies := map[int64]*Body{}
	var acted []int64
	var seeds, silent []holder.Seed
	for _, c := range candidates {
		b, ok := c.form.body(r, c)
		if !ok {
			continue
		}
		b.Type, b.TgID = c.Type, c.TgID
		bodies[c.ID] = &b
		seed := holder.Seed{ID: strconv.FormatInt(c.ID, 10), TgID: c.TgID}
		if c.ID <= delivered {
			// It comes again: a holder that never acks it does not keep the account open.
			seed.First = c.At
		}
		if !c.form.acted {
			silent = append(silent, seed)
			continue
		}
		acted, seeds = append(acted, c.ID), append(seeds, seed)
	}
	issued, err := r.d.Interactions.Issue(ctx, q, r.iid, v3auth.InteractionNotice, seeds, interactionTTL)
	if err != nil {
		return nil, err
	}
	r.d.Interactions.Notify(r.iid, silent, interactionTTL)
	for i, id := range acted {
		bodies[id].Interaction, bodies[id].Account = issued[i].Interaction, issued[i].Account
	}
	out := make(map[int64]json.RawMessage, len(bodies))
	for id, b := range bodies {
		if out[id], err = json.Marshal(b); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// candidates are those of feed the notices tell of whatever their subscriptions are now.
func (r *round) candidates(feed []v3auth.FeedEvent) []candidate {
	out := make([]candidate, 0, len(feed))
	for _, e := range feed {
		c := candidate{FeedEvent: e, form: forms[e.Type]}
		if c.form.body == nil || e.TgID == 0 || e.TgID == r.closed {
			continue
		}
		if err := c.read(); err != nil {
			// By its number and type alone: the data are about people.
			r.d.Log.Error("addons: no notice of an event whose data do not read", "event", e.ID, "type", e.Type)
			continue
		}
		if c.form.reminder && (!r.on(c) || r.now.Sub(e.At) >= reminderFor) {
			continue
		}
		if e.Type == events.TrialNotGiven && c.notGiven.Refund != events.RefundedManually {
			continue // the refund of the money tells of itself
		}
		out = append(out, c)
	}
	return out
}

// read reads the data of c by its type.
func (c *candidate) read() error {
	switch c.Type {
	case events.PaymentPaid, events.PaymentRefunded:
		return json.Unmarshal(c.Data, &c.payment)
	case events.TrialNotGiven:
		return json.Unmarshal(c.Data, &c.notGiven)
	case events.BalanceTopup:
		return json.Unmarshal(c.Data, &c.topup)
	case events.TransferConfirmed, events.TransferDeclined:
		return json.Unmarshal(c.Data, &c.settled)
	}
	return json.Unmarshal(c.Data, &c.due)
}

// on: the admin's switch of the reminder c is on.
func (r *round) on(c candidate) bool {
	switch c.Type {
	case events.UserExpired:
		return r.notify.Expired
	case events.Traffic90:
		return r.notify.Traffic90
	case events.Traffic100:
		return r.notify.Traffic100
	}
	if c.due.Days == 1 {
		return r.notify.Expire1d
	}
	return r.notify.Expire3d
}

// read reads what candidates tell of: their subscriptions, the packages on sale when one runs out of
// traffic, and the names of the tariffs whose trials were not given.
func (r *round) read(ctx context.Context, q *db.Queries, candidates []candidate) error {
	var ids, trials []int64
	traffic := false
	for _, c := range candidates {
		if c.UserID != 0 {
			ids = append(ids, c.UserID)
		}
		if c.notGiven.TariffID != 0 {
			trials = append(trials, c.notGiven.TariffID)
		}
		traffic = traffic || c.Type == events.Traffic90 || c.Type == events.Traffic100
	}
	var err error
	if r.subscriptions, err = readSubscriptions(ctx, q, ids, r.now); err != nil {
		return err
	}
	if traffic {
		if r.offers, err = readPackages(ctx, q, r.available); err != nil {
			return err
		}
	}
	r.tariffs = map[int64]string{}
	if len(trials) == 0 {
		return nil
	}
	names, err := q.ListTariffNames(ctx, trials)
	for _, t := range names {
		r.tariffs[t.ID] = t.Name
	}
	return err
}

// readSubscriptions reads the subscriptions ids; one that is gone is left out.
func readSubscriptions(ctx context.Context, q *db.Queries, ids []int64, now time.Time) (map[int64]subscription, error) {
	out := map[int64]subscription{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.ListNoticeSubscriptions(ctx, ids)
	if err != nil {
		return nil, err
	}
	told, err := account.Load(ctx, q, ids, now)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if s, there := told[row.User.ID]; there {
			out[row.User.ID] = subscription{user: row.User, owner: row.TgID, told: s}
		}
	}
	return out, nil
}

// packages are those of the main traffic a subscriber can pay for now, with the tariffs each is sold
// to: the reminders are of that traffic, and a package of a server group adds nothing to it.
type packages struct {
	onSale  []db.TrafficPackage
	tariffs map[int64][]int64
}

func readPackages(ctx context.Context, q *db.Queries, available billing.Available) (packages, error) {
	all, err := q.ListTrafficPackagesOnSale(ctx)
	if err != nil {
		return packages{}, err
	}
	var p packages
	for _, one := range all {
		if !one.PoolID.Valid && available.Sells(one) {
			p.onSale = append(p.onSale, one)
		}
	}
	p.tariffs, err = domain.PackageTariffs(ctx, q)
	return p, err
}

// fit: there is one for u.
func (p packages) fit(u db.User) bool {
	return slices.ContainsFunc(p.onSale, func(one db.TrafficPackage) bool {
		return domain.PackageFits(u, nil, one, p.tariffs[one.ID], nil)
	})
}
