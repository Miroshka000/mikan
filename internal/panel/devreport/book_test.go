package devreport

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// bookEnv is a Book over a seeded panel, node 1 with its default inbounds (vless-xhttp
// 443/tcp, hysteria2 443/udp, tuic 8443/udp, vless-vision 8443/tcp), on a clock the test
// moves.
type bookEnv struct {
	ctx context.Context
	st  *store.Store
	b   *Book
	now time.Time
	in  map[string]db.Inbound // node 1's by name
}

// start is three minutes into a bucket.
var start = time.Date(2026, 12, 3, 12, 3, 0, 0, time.UTC)

// The networks the devices report from.
var (
	mts     = NormalizeNetwork(RawNetwork{MCC: "250", MNC: "01", Operator: "MTS RUS", Country: "ru", Region: "ru-mow"})
	beeline = NormalizeNetwork(RawNetwork{MCC: "250", MNC: "99", Operator: "Beeline", Country: "RU", Region: "RU-SPE"})
	nowhere = NormalizeNetwork(RawNetwork{Country: "RU"}) // the operator is unknown
)

func newBook(t *testing.T) *bookEnv {
	t.Helper()
	e := &bookEnv{ctx: context.Background(), now: start, in: map[string]db.Inbound{}}
	var err error
	if e.st, err = storetest.Open(e.ctx, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.st.Close() })
	if err := domain.Seed(e.ctx, e.st, e.now); err != nil {
		t.Fatal(err)
	}
	all, err := e.st.Q.ListInbounds(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range all {
		if in.NodeID == 1 {
			e.in[in.Name] = in
		}
	}
	e.b = New(e.st, func() time.Time { return e.now })
	return e
}

// result is a check of node 1's inbound name.
func (e *bookEnv) result(t *testing.T, name string, o Outcome, ms int) Result {
	t.Helper()
	in, ok := e.in[name]
	if !ok {
		t.Fatalf("no inbound %s", name)
	}
	return Result{Inbound: in.ID, Node: in.NodeID, Transport: domain.InboundNetwork(in), Outcome: o, Ms: ms}
}

// healthy is a report of user's device hwid from n: every inbound of node 1 got through.
func (e *bookEnv) healthy(t *testing.T, user int64, hwid string, n Network) Report {
	t.Helper()
	return Report{User: user, HWID: hwid, Network: n, Results: []Result{
		e.result(t, "vless-xhttp", OK, 120), e.result(t, "hysteria2", OK, 90),
		e.result(t, "tuic", OK, 95), e.result(t, "vless-vision", OK, 130),
	}}
}

// counted records r and says whether it counted; an error fails t.
func (e *bookEnv) counted(t *testing.T, r Report) bool {
	t.Helper()
	tk, err := e.b.Record(e.ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	return tk.Counted
}

// rows are device_reports in the order of their key.
func (e *bookEnv) rows(t *testing.T) []db.DeviceReport {
	t.Helper()
	rows, err := e.st.Q.ListDeviceReportsSince(e.ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	sortRows(rows)
	return rows
}

func sortRows(rows []db.DeviceReport) {
	slices.SortFunc(rows, func(a, b db.DeviceReport) int {
		return cmp.Or(cmp.Compare(a.Bucket, b.Bucket), cmp.Compare(a.InboundID, b.InboundID),
			strings.Compare(a.Operator, b.Operator), strings.Compare(a.Country, b.Country),
			strings.Compare(a.Region, b.Region), strings.Compare(a.Outcome, b.Outcome))
	})
}

// deviceSum sums the devices of the rows of bucket: one for each inbound a counted report told of.
func deviceSum(rows []db.DeviceReport, bucket int64) int {
	n := 0
	for _, r := range rows {
		if r.Bucket == bucket {
			n += int(r.Devices)
		}
	}
	return n
}

// The rows of two devices' reports: one per inbound, network and outcome, the devices,
// the blocked ones and the latencies summed, the last report's time.
func TestRecordWritesRows(t *testing.T) {
	e := newBook(t)
	phone := Report{User: 7, HWID: "phone", Network: mts, Results: []Result{
		e.result(t, "vless-xhttp", OK, 143),
		e.result(t, "hysteria2", OK, 80),
		e.result(t, "vless-vision", Timeout, 0), // two others got through, xhttp over tcp: blocked
		e.result(t, "tuic", DNS, 0),             // a name that does not resolve: never blocked
	}}
	if !e.counted(t, phone) {
		t.Fatal("the first report did not count")
	}
	first := e.now.Unix()
	e.now = e.now.Add(time.Minute)
	laptop := Report{User: 7, HWID: "laptop", Network: mts, Results: []Result{
		e.result(t, "vless-xhttp", OK, 57),
		e.result(t, "hysteria2", Timeout, 0), // the others got through over tcp alone: not blocked
		e.result(t, "vless-vision", OK, 0),   // no latency told
		e.result(t, "tuic", DNS, 0),
	}}
	if !e.counted(t, laptop) {
		t.Fatal("another device's report did not count")
	}
	second := e.now.Unix()
	bucket := BucketOf(start)
	row := func(name, outcome string, devices, blocked int32, ms int64, told int32, at int64) db.DeviceReport {
		return db.DeviceReport{Bucket: bucket, InboundID: e.in[name].ID, NodeID: 1, Operator: "250-01",
			OperatorName: "MTS RUS", Country: "RU", Region: "RU-MOW", Outcome: outcome,
			Devices: devices, Blocked: blocked, MsSum: ms, MsCount: told, LastAt: at}
	}
	want := []db.DeviceReport{
		row("vless-xhttp", "ok", 2, 0, 200, 2, second),
		row("hysteria2", "ok", 1, 0, 80, 1, first),
		row("hysteria2", "timeout", 1, 0, 0, 0, second),
		row("vless-vision", "timeout", 1, 1, 0, 0, first),
		row("vless-vision", "ok", 1, 0, 0, 0, second),
		row("tuic", "dns", 2, 0, 0, 0, second),
	}
	sortRows(want)
	if got := e.rows(t); !slices.Equal(got, want) {
		t.Fatalf("rows:\n got %+v\nwant %+v", got, want)
	}
}

// An inbound reached at several addresses makes one row: ok if any check got through,
// with the shortest latency; else the first check's outcome.
func TestRecordCombinesAnInbound(t *testing.T) {
	e := newBook(t)
	if !e.counted(t, Report{User: 7, HWID: "phone", Network: mts, Results: []Result{
		e.result(t, "vless-xhttp", Timeout, 0),
		e.result(t, "vless-xhttp", OK, 200),
		e.result(t, "hysteria2", Reset, 0),
		e.result(t, "vless-xhttp", OK, 120),
		e.result(t, "hysteria2", Refused, 0),
	}}) {
		t.Fatal("the report did not count")
	}
	rows := e.rows(t)
	if len(rows) != 2 {
		t.Fatalf("rows: %+v", rows)
	}
	for _, r := range rows {
		switch r.InboundID {
		case e.in["vless-xhttp"].ID:
			if r.Outcome != "ok" || r.Devices != 1 || r.MsSum != 120 || r.MsCount != 1 {
				t.Errorf("xhttp: %+v, want ok in 120 ms", r)
			}
		case e.in["hysteria2"].ID:
			if r.Outcome != "reset" || r.Devices != 1 || r.Blocked != 0 {
				t.Errorf("hysteria2: %+v, want its first outcome, reset", r)
			}
		default:
			t.Errorf("a row of another inbound: %+v", r)
		}
	}
}

func TestCombine(t *testing.T) {
	got := combine([]Result{
		{Inbound: 1, Node: 1, Transport: "tcp", Outcome: Timeout, Ms: 5}, // a failure's latency is none
		{Inbound: 2, Node: 1, Transport: "udp", Outcome: Reset},
		{Inbound: 1, Node: 1, Transport: "tcp", Outcome: OK, Ms: 200},
		{Inbound: 2, Node: 1, Transport: "udp", Outcome: Refused},
		{Inbound: 1, Node: 1, Transport: "tcp", Outcome: OK, Ms: 120},
		{Inbound: 1, Node: 1, Transport: "tcp", Outcome: OK},
		{Inbound: 3, Node: 1, Transport: "udp", Outcome: ""}, // no outcome
		{Inbound: 4, Node: 1, Transport: "tcp", Outcome: "quic"},
		{Inbound: 5, Node: 1, Transport: "tcp", Outcome: OK, Ms: 40},
		{Inbound: 5, Node: 1, Transport: "tcp", Outcome: TLS},
	})
	want := []inboundResult{
		{inbound: 1, node: 1, transport: "tcp", outcome: OK, ms: 120},
		{inbound: 2, node: 1, transport: "udp", outcome: Reset},
		{inbound: 4, node: 1, transport: "tcp", outcome: Other},
		{inbound: 5, node: 1, transport: "tcp", outcome: OK, ms: 40},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("combine:\n got %+v\nwant %+v", got, want)
	}
}

// An inbound is cut off alone when it fails, not on its name, while two other inbounds of
// its node get through, one of them over its transport.
func TestClassify(t *testing.T) {
	// Node 1: 1 and 2 over tcp, 3 and 4 over udp; node 2: 5 over tcp, 6 over udp.
	r := func(inbound int64, o Outcome) Result {
		node, transport := int64(1), "tcp"
		if inbound >= 5 {
			node = 2
		}
		if inbound == 3 || inbound == 4 || inbound == 6 {
			transport = "udp"
		}
		return Result{Inbound: inbound, Node: node, Transport: transport, Outcome: o}
	}
	for _, c := range []struct {
		name    string
		results []Result
		blocked []int64
	}{
		{"two others, one over its transport", []Result{r(1, Timeout), r(2, OK), r(3, OK)}, []int64{1}},
		{"handshake", []Result{r(1, TLS), r(2, OK), r(3, OK)}, []int64{1}},
		{"several cut off", []Result{r(1, Reset), r(2, OK), r(3, Timeout), r(4, OK)}, []int64{1, 3}},
		{"the others over the other transport", []Result{r(1, Timeout), r(3, OK), r(4, OK)}, nil},
		{"one other", []Result{r(1, Timeout), r(2, OK)}, nil},
		{"dns", []Result{r(1, DNS), r(2, OK), r(3, OK)}, nil},
		{"all failing", []Result{r(1, Timeout), r(2, Reset), r(3, Refused), r(4, Other)}, nil},
		{"the others on another node", []Result{r(1, Timeout), r(5, OK), r(6, OK)}, nil},
		{"one check of it through", []Result{r(1, Timeout), r(1, OK), r(2, OK), r(3, OK)}, nil},
		{"no transport", []Result{{Inbound: 1, Node: 1, Outcome: Timeout}, {Inbound: 2, Node: 1, Outcome: OK}, {Inbound: 3, Node: 1, Outcome: OK}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var blocked []int64
			for _, row := range classify(combine(c.results)) {
				if row.blocked {
					blocked = append(blocked, row.inbound)
				}
			}
			if !slices.Equal(blocked, c.blocked) {
				t.Fatalf("blocked %v, want %v", blocked, c.blocked)
			}
		})
	}
}

// A device counts once per bucket: its second report changes nothing, the next bucket
// counts it again.
func TestRecordCountsADeviceOncePerBucket(t *testing.T) {
	e := newBook(t)
	report := e.healthy(t, 7, "phone", mts)
	if !e.counted(t, report) {
		t.Fatal("the first report did not count")
	}
	before := e.rows(t)
	e.now = e.now.Add(5 * time.Minute)
	if e.b.Check(7, "phone", mts).Counted || e.counted(t, report) {
		t.Fatal("the device counted twice in a bucket")
	}
	if after := e.rows(t); !slices.Equal(after, before) {
		t.Fatalf("the rows changed:\n%+v\n%+v", before, after)
	}
	e.now = e.now.Add(Bucket)
	if !e.counted(t, report) {
		t.Fatal("the device did not count in the next bucket")
	}
	if rows := e.rows(t); deviceSum(rows, BucketOf(e.now)) != 4 || deviceSum(rows, BucketOf(start)) != 4 {
		t.Fatalf("rows: %+v", rows)
	}
}

// At most PerSubscription devices of a subscription count in a bucket; another
// subscription's do.
func TestRecordCountsThreeDevicesOfASubscription(t *testing.T) {
	e := newBook(t)
	for _, hwid := range []string{"phone", "laptop", ""} { // "": an app that sends no hwid
		if !e.counted(t, e.healthy(t, 7, hwid, mts)) {
			t.Fatalf("device %q did not count", hwid)
		}
	}
	if e.b.Check(7, "tablet", mts).Counted || e.counted(t, e.healthy(t, 7, "tablet", mts)) {
		t.Fatal("a fourth device of the subscription counted")
	}
	if !e.counted(t, e.healthy(t, 8, "tablet", mts)) {
		t.Fatal("another subscription's device did not count")
	}
	e.now = e.now.Add(Bucket)
	if !e.counted(t, e.healthy(t, 7, "tablet", mts)) {
		t.Fatal("the fourth device did not count in the next bucket")
	}
}

// A subscription that counted from a network is held to it for Lock after its last such
// report; a report of an unknown operator counts and holds nothing.
func TestRecordHoldsASubscriptionToItsNetwork(t *testing.T) {
	e := newBook(t)
	at := func(d time.Duration) { e.now = start.Add(d) }
	steps := []struct {
		at     time.Duration
		user   int64
		hwid   string
		n      Network
		counts bool
	}{
		{0, 7, "phone", mts, true},
		{10 * time.Minute, 7, "phone", beeline, false},
		{20 * time.Minute, 7, "phone", mts, true}, // holds it on until 65 minutes
		{45 * time.Minute, 7, "laptop", beeline, false},
		{50 * time.Minute, 7, "tablet", nowhere, true},
		{65*time.Minute - time.Second, 7, "phone", beeline, false},
		{65 * time.Minute, 7, "phone", beeline, true}, // Lock after the last report from mts
		{65 * time.Minute, 8, "phone", mts, true},     // another subscription
		{70 * time.Minute, 7, "laptop", mts, false},   // now held to beeline
	}
	for i, s := range steps {
		at(s.at)
		if got := e.counted(t, e.healthy(t, s.user, s.hwid, s.n)); got != s.counts {
			t.Fatalf("step %d (%v, user %d, %s, %q): counted %v, want %v", i, s.at, s.user, s.hwid, s.n.Operator, got, s.counts)
		}
	}
}

// Check says what Record will do, and counts nothing itself.
func TestCheckAgreesWithRecord(t *testing.T) {
	e := newBook(t)
	steps := []struct {
		after  time.Duration
		user   int64
		hwid   string
		n      Network
		counts bool
	}{
		{0, 7, "phone", mts, true},
		{time.Minute, 7, "phone", mts, false},
		{0, 7, "laptop", mts, true},
		{0, 7, "", nowhere, true},
		{0, 7, "tablet", mts, false},
		{0, 8, "phone", beeline, true},
		{Bucket, 7, "phone", beeline, false},
		{0, 7, "tablet", nowhere, true},
		{Lock, 7, "phone", beeline, true},
	}
	for i, s := range steps {
		e.now = e.now.Add(s.after)
		first, again := e.b.Check(s.user, s.hwid, s.n), e.b.Check(s.user, s.hwid, s.n)
		if first != again {
			t.Fatalf("step %d: Check %+v, then %+v", i, first, again)
		}
		got, err := e.b.Record(e.ctx, e.healthy(t, s.user, s.hwid, s.n))
		if err != nil {
			t.Fatal(err)
		}
		if got != first || got.Counted != s.counts {
			t.Fatalf("step %d: Check %+v, Record %+v, want counted %v", i, first, got, s.counts)
		}
	}
}

// A report without results counts nothing and holds nothing.
func TestRecordWithoutResults(t *testing.T) {
	e := newBook(t)
	for _, results := range [][]Result{nil, {{Inbound: e.in["tuic"].ID, Node: 1, Transport: "udp"}}} {
		tk, err := e.b.Record(e.ctx, Report{User: 7, HWID: "phone", Network: mts, Results: results})
		if err != nil {
			t.Fatal(err)
		}
		if tk.Counted || tk.Next < Every {
			t.Fatalf("a report without results: %+v", tk)
		}
	}
	if rows := e.rows(t); len(rows) != 0 {
		t.Fatalf("rows: %+v", rows)
	}
	if !e.counted(t, e.healthy(t, 7, "phone", beeline)) {
		t.Fatal("the reports without results held the device or the network")
	}
}

// At midnight UTC the key changes and the tally forgets the day, but for the holds that last
// past it: a subscription held at 23:50 stays held at 00:10, and is free once that hold
// lapses. The day before's key and holds go with the last of them.
func TestRecordHoldsAcrossMidnight(t *testing.T) {
	e := newBook(t)
	at := func(day, hour, minute, second int) time.Time {
		return time.Date(2026, 12, day, hour, minute, second, 0, time.UTC)
	}
	e.now = at(3, 23, 50, 0)
	if !e.counted(t, e.healthy(t, 7, "phone", mts)) || !e.counted(t, e.healthy(t, 8, "phone", mts)) {
		t.Fatal("the reports before midnight did not count")
	}
	e.b.mu.Lock()
	gen := e.b.t.gen
	e.b.mu.Unlock()
	for i, s := range []struct {
		at     time.Time
		user   int64
		hwid   string
		n      Network
		counts bool
	}{
		{at(3, 23, 55, 0), 7, "laptop", beeline, false},
		{at(4, 0, 0, 30), 7, "phone", beeline, false}, // the hold of 23:50 lasts until 00:35
		{at(4, 0, 0, 30), 8, "phone", mts, true},      // its own network: held to it again, today
		{at(4, 0, 0, 30), 9, "phone", beeline, true},  // a subscription nobody held
		{at(4, 0, 34, 59), 7, "phone", beeline, false},
		{at(4, 0, 35, 0), 7, "phone", beeline, true},
		{at(4, 0, 40, 0), 8, "laptop", beeline, false}, // held since 00:00:30
	} {
		e.now = s.at
		if got := e.counted(t, e.healthy(t, s.user, s.hwid, s.n)); got != s.counts {
			t.Fatalf("step %d (%s, user %d, %s): counted %v, want %v", i, s.at.Format(time.TimeOnly), s.user, s.n.Operator, got, s.counts)
		}
	}
	e.b.mu.Lock()
	defer e.b.mu.Unlock()
	if e.b.t.gen != gen+1 || e.b.t.yesterday != nil {
		t.Fatalf("at 00:40: key %d (was %d), the day before's holds %+v", e.b.t.gen, gen, e.b.t.yesterday)
	}
}

// A subscription tells an inbound cut off once per bucket, however many of its devices tell
// it: the other devices' reports count with the failure alone. Another subscription, and the
// next bucket, tell it again; a report whose write failed told nothing.
func TestRecordCountsABlockOncePerSubscription(t *testing.T) {
	e := newBook(t)
	xhttp := e.in["vless-xhttp"].ID
	cut := func(user int64, hwid string) Report {
		return Report{User: user, HWID: hwid, Network: mts, Results: []Result{
			e.result(t, "vless-xhttp", Timeout, 0), e.result(t, "hysteria2", OK, 90),
			e.result(t, "tuic", OK, 95), e.result(t, "vless-vision", OK, 130),
		}}
	}
	sums := func() (devices, blocked int32) {
		t.Helper()
		for _, r := range e.rows(t) {
			if r.InboundID == xhttp && r.Bucket == BucketOf(e.now) {
				devices, blocked = devices+r.Devices, blocked+r.Blocked
			}
		}
		return devices, blocked
	}
	for _, hwid := range []string{"phone", "laptop", ""} {
		if !e.counted(t, cut(7, hwid)) {
			t.Fatalf("device %q did not count", hwid)
		}
	}
	if devices, blocked := sums(); devices != 3 || blocked != 1 {
		t.Fatalf("one subscription's three devices: %d reports, %d blocked", devices, blocked)
	}
	cancelled, cancel := context.WithCancel(e.ctx)
	cancel()
	if _, err := e.b.Record(cancelled, cut(8, "phone")); err == nil {
		t.Fatal("a cancelled write did not fail")
	}
	if !e.counted(t, cut(8, "phone")) {
		t.Fatal("another subscription's report did not count")
	}
	if devices, blocked := sums(); devices != 4 || blocked != 2 {
		t.Fatalf("with another subscription: %d reports, %d blocked", devices, blocked)
	}
	e.now = e.now.Add(Bucket)
	if !e.counted(t, cut(7, "phone")) {
		t.Fatal("the next bucket did not count")
	}
	if devices, blocked := sums(); devices != 1 || blocked != 1 {
		t.Fatalf("the next bucket: %d reports, %d blocked", devices, blocked)
	}
}

// A report whose write fails is not counted: the same report counts afterwards, and the
// lock it would have extended is the one before.
func TestRecordFailureCountsNothing(t *testing.T) {
	e := newBook(t)
	cancelled, cancel := context.WithCancel(e.ctx)
	cancel()
	report := e.healthy(t, 7, "phone", mts)
	tk, err := e.b.Record(cancelled, report)
	if !errors.Is(err, context.Canceled) || tk.Counted {
		t.Fatalf("a cancelled write: %+v, %v", tk, err)
	}
	if rows := e.rows(t); len(rows) != 0 {
		t.Fatalf("rows of a failed write: %+v", rows)
	}
	if !e.counted(t, report) {
		t.Fatal("the report did not count after its failed write")
	}
	if rows := e.rows(t); deviceSum(rows, BucketOf(e.now)) != 4 {
		t.Fatalf("rows: %+v", rows)
	}
	e.now = start.Add(40 * time.Minute)
	if _, err := e.b.Record(cancelled, report); err == nil {
		t.Fatal("a cancelled write did not fail")
	}
	e.now = start.Add(Lock)
	if !e.counted(t, e.healthy(t, 7, "laptop", beeline)) {
		t.Fatal("the failed report held the subscription to its network")
	}
}

// Of reports of one device at once, one counts.
func TestRecordCountsConcurrentReportsOnce(t *testing.T) {
	e := newBook(t)
	report := e.healthy(t, 7, "phone", mts)
	var counted, failed sync.Map
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			tk, err := e.b.Record(e.ctx, report)
			if err != nil {
				failed.Store(i, err)
			}
			if tk.Counted {
				counted.Store(i, true)
			}
		})
	}
	wg.Wait()
	failed.Range(func(_, err any) bool { t.Error(err); return true })
	n := 0
	counted.Range(func(any, any) bool { n++; return true })
	if n != 1 {
		t.Fatalf("%d of 32 reports counted", n)
	}
	for _, r := range e.rows(t) {
		if r.Devices != 1 {
			t.Fatalf("row %+v", r)
		}
	}
}

// A device is asked again in Every and up to a minute more, the same within a day, the
// devices spread over the minute.
func TestNextSpreadsReports(t *testing.T) {
	e := newBook(t)
	seen := map[time.Duration]bool{}
	for i := range 40 {
		hwid := "device-" + strconv.Itoa(i)
		next := e.b.Check(7, hwid, mts).Next
		if next < Every || next >= Every+time.Minute {
			t.Fatalf("next %v", next)
		}
		tk, err := e.b.Record(e.ctx, e.healthy(t, 7, hwid, mts))
		if err != nil {
			t.Fatal(err)
		}
		e.now = start.Add(9 * time.Hour)
		if tk.Next != next || e.b.Check(7, hwid, mts).Next != next {
			t.Fatalf("device %d: next %v, then %v", i, next, tk.Next)
		}
		e.now = start
		seen[next] = true
	}
	if len(seen) < 2 {
		t.Fatalf("every device is asked at once: %v", seen)
	}
}

// On is the switch: on until the admin turns it off.
func TestOnFollowsTheSwitch(t *testing.T) {
	e := newBook(t)
	if on, err := e.b.On(e.ctx); err != nil || !on {
		t.Fatalf("On = %v, %v by default", on, err)
	}
	set := settings.New(e.st.Q)
	for _, want := range []bool{false, true} {
		if err := settings.Set(e.ctx, set, settings.KeyDeviceReports, want); err != nil {
			t.Fatal(err)
		}
		if on, err := e.b.On(e.ctx); err != nil || on != want {
			t.Fatalf("On = %v, %v; want %v", on, err, want)
		}
	}
}

// What NormalizeNetwork makes of anything passes the checks of device_reports.
func TestRecordTakesAnyNormalizedNetwork(t *testing.T) {
	e := newBook(t)
	for i, raw := range []RawNetwork{
		{MCC: "250", MNC: "001", Operator: strings.Repeat("Ж", 60), Country: "ru", Region: "ru-mow"},
		{ASN: 4199999999, Operator: "  ‮MTS​ \n RUS\x00 ", Country: "RUS", Region: "ua-30"},
		{Operator: strings.Repeat("Абв-", 20), Region: "kz-ala"},
		{Operator: "📶🇷🇺", Country: "r1"},
	} {
		n := NormalizeNetwork(raw)
		if !e.counted(t, e.healthy(t, int64(100+i), "phone", n)) {
			t.Fatalf("%+v did not count", n)
		}
	}
}

// The tally holds maxTracked devices at most: past them a new device does not count, until
// the next bucket forgets them.
func TestTallyIsBounded(t *testing.T) {
	e := newBook(t)
	if !e.counted(t, e.healthy(t, 7, "phone", mts)) {
		t.Fatal("the first report did not count")
	}
	fill := func(add func(hashed)) {
		e.b.mu.Lock()
		defer e.b.mu.Unlock()
		for i := range maxTracked {
			var d hashed
			binary.BigEndian.PutUint64(d[8:], uint64(i)+1)
			add(d)
		}
	}
	bucket := BucketOf(e.now)
	fill(func(d hashed) { e.b.t.devices[d] = bucket })
	if e.b.Check(8, "phone", mts).Counted || e.counted(t, e.healthy(t, 8, "phone", mts)) {
		t.Fatal("a device past the bound counted")
	}
	e.now = e.now.Add(Bucket)
	if !e.counted(t, e.healthy(t, 8, "phone", mts)) {
		t.Fatal("the next bucket did not forget the devices")
	}
	fill(func(u hashed) {
		e.b.t.users[u] = userState{hold: hold{network: "x", until: e.now.Add(time.Hour).UnixNano()}}
	})
	if e.counted(t, e.healthy(t, 9, "phone", mts)) {
		t.Fatal("a subscription past the bound counted")
	}
	if !e.counted(t, e.healthy(t, 7, "phone", mts)) {
		t.Fatal("a subscription the tally holds did not count")
	}
}
