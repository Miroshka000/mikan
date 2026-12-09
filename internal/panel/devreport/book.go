package devreport

import (
	"context"
	"fmt"
	"sync"
	"time"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// settingsTTL is how long the switch is kept between reads: what this process writes is
// seen at once (settings.Cached), what the CLI writes within this.
const settingsTTL = 15 * time.Second

// Book takes the apps' reports in: it tells a report that counts from one that does not
// (Check, Record) and writes the ones that do into device_reports. Safe for concurrent use.
//
// A report counts once per device and bucket, for at most PerSubscription devices of a
// subscription, and not while its subscription is held to another network (Lock); of a
// subscription's reports in a bucket, the first to tell an inbound cut off alone tells it.
// Who reported is never written, logged or returned: the book tells devices and
// subscriptions apart by keyed hashes in memory alone (tally).
type Book struct {
	st  *store.Store
	set *settings.Settings
	now func() time.Time

	mu sync.Mutex
	t  tally // under mu
}

func New(st *store.Store, now func() time.Time) *Book {
	return &Book{st: st, set: settings.Cached(st.Q, settingsTTL), now: now}
}

// On says whether the panel takes the apps' reports (settings.DeviceReports).
func (b *Book) On(ctx context.Context) (bool, error) {
	return b.set.On(ctx, settings.DeviceReports)
}

// Check says, counting nothing, whether a report of this device from n would count now,
// and when the app should report again: the endpoint asks it before it maps the report, so
// a report that will not count costs no profile. hwid "" is the subscription's shared
// device. Check may start the day's key and forget what lapsed, as any call does.
func (b *Book) Check(user int64, hwid string, n Network) Ticket {
	t, _, _ := b.decide(user, hwid, n.Key(), nil, false)
	return t
}

// Record counts r, if it counts (Ticket.Counted), and writes it into device_reports: one row
// per inbound, its results combined, with the inbounds the report shows cut off alone
// (classify), each once per subscription and bucket. r.Network is NormalizeNetwork's. A
// report without results counts nothing. When the write fails, the report is not counted,
// so the same report may count again.
func (b *Book) Record(ctx context.Context, r Report) (Ticket, error) {
	rows := classify(combine(r.Results))
	t, m, now := b.decide(r.User, r.HWID, r.Network.Key(), rows, len(rows) > 0)
	if len(rows) == 0 {
		return Ticket{Next: t.Next}, nil
	}
	if !t.Counted {
		return t, nil
	}
	if err := b.st.Q.UpsertDeviceReports(ctx, upsert(BucketOf(now), now, r.Network, rows)); err != nil {
		b.mu.Lock()
		b.t.undo(m)
		b.mu.Unlock()
		return Ticket{Next: t.Next}, fmt.Errorf("devreport: record: %w", err)
	}
	return t, nil
}

// decide tells, under the mutex, whether a report of the device from network
// (Network.Key) counts now, and counts it when mark is set and it does: rows are its
// inbounds, whose blocked the subscription's earlier reports of the bucket may clear (mark).
// The write comes after, without the mutex.
func (b *Book) decide(user int64, hwid, network string, rows []inboundResult, mark bool) (Ticket, marks, time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	b.t.advance(now)
	w := b.t.who(user, hwid)
	t := Ticket{Counted: b.t.counts(w, now, network), Next: w.next}
	var m marks
	if t.Counted && mark {
		m = b.t.mark(w, now, network, rows)
	}
	return t, m, now
}

// upsert is the write of one counted report: its inbounds' rows in one statement.
func upsert(bucket int64, at time.Time, n Network, rows []inboundResult) db.UpsertDeviceReportsParams {
	p := db.UpsertDeviceReportsParams{
		Bucket:       bucket,
		Operator:     n.Operator,
		OperatorName: n.Name,
		Country:      n.Country,
		Region:       n.Region,
		At:           at.Unix(),
		InboundIds:   make([]int64, len(rows)),
		Outcomes:     make([]string, len(rows)),
		Blocked:      make([]bool, len(rows)),
		Ms:           make([]int64, len(rows)),
	}
	for i, r := range rows {
		p.InboundIds[i], p.Outcomes[i], p.Blocked[i], p.Ms[i] = r.inbound, string(r.outcome), r.blocked, int64(r.ms)
	}
	return p
}
