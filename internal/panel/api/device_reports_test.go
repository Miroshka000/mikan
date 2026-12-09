package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/autotune"
	"mikan/internal/panel/devreport"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/support"
)

// deviceReportsEnv is a panel with its own node's default inbounds and a second node with
// an inbound of its own.
func deviceReportsEnv(t *testing.T, now time.Time) (h *handlers, st *store.Store, own []db.Inbound, other db.Inbound) {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := domain.Seed(ctx, st, now); err != nil {
		t.Fatal(err)
	}
	own, err = st.Q.ListNodeInbounds(ctx, 1)
	if err != nil || len(own) < 3 {
		t.Fatalf("the own node's inbounds: %d %v", len(own), err)
	}
	nl, err := st.Q.CreateNode(ctx, db.CreateNodeParams{Name: "nl", Address: "198.51.100.8:1", CreatedAt: 1, UpdatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	other, err = st.Q.CreateInbound(ctx, db.CreateInboundParams{NodeID: nl.ID, Name: own[0].Name, Preset: own[0].Preset, Port: own[0].Port, Config: own[0].Config,
		CreatedAt: now.Unix(), UpdatedAt: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	h = &handlers{d: Deps{Store: st, Settings: settings.New(st.Q), Now: func() time.Time { return now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	return h, st, own, other
}

// checked is one server of a report as the store takes it.
type checked struct {
	inbound int64
	outcome devreport.Outcome
	blocked bool
	ms      int64
}

// A node's reports are summed by inbound and by network over the buckets of the range, the
// networks most blocked first; only the inbounds with reports are there, in the node's
// order, and the switch is said whether on or off.
func TestNodeDeviceReports(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0) // the start of a bucket
	h, st, own, other := deviceReportsEnv(t, now)
	a, b := own[0], own[1]
	ago := func(minutes int) time.Time { return now.Add(-time.Duration(minutes) * time.Minute) }
	at := func(minutes int) *time.Time { v := ago(minutes).UTC(); return &v }
	report := func(when time.Time, n devreport.Network, results ...checked) {
		t.Helper()
		p := db.UpsertDeviceReportsParams{Bucket: devreport.BucketOf(when), Operator: n.Operator, OperatorName: n.Name, Country: n.Country, Region: n.Region, At: when.Unix()}
		for _, r := range results {
			p.InboundIds, p.Outcomes = append(p.InboundIds, r.inbound), append(p.Outcomes, string(r.outcome))
			p.Blocked, p.Ms = append(p.Blocked, r.blocked), append(p.Ms, r.ms)
		}
		if err := st.Q.UpsertDeviceReports(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	mts := devreport.Network{Operator: "250-01", Name: "MTS RUS", Country: "RU", Region: "RU-MOW"}
	renamed := mts
	renamed.Name = "МТС"
	beeline := devreport.Network{Operator: "250-99", Name: "Beeline", Country: "RU", Region: "RU-SPE"}
	report(ago(8), mts, checked{a.ID, devreport.Timeout, false, 0})
	report(ago(5), mts, checked{a.ID, devreport.OK, false, 100}, checked{b.ID, devreport.Timeout, true, 0})
	report(ago(4), mts, checked{a.ID, devreport.OK, false, 200}, checked{b.ID, devreport.TLS, true, 0})
	report(ago(3), beeline, checked{a.ID, devreport.OK, false, 0}, checked{b.ID, devreport.OK, false, 50})
	report(ago(2), renamed, checked{a.ID, devreport.OK, false, 300})
	report(ago(120), beeline, checked{a.ID, devreport.Reset, false, 0}, checked{b.ID, devreport.OK, false, 70})
	report(ago(3*24*60), devreport.Network{}, checked{a.ID, devreport.DNS, false, 0}) // the operator unknown: the place too
	report(ago(8*24*60), mts, checked{a.ID, devreport.OK, false, 999})
	report(ago(5), mts, checked{other.ID, devreport.Timeout, true, 0})

	get := func(rng string) NodeDeviceReports {
		t.Helper()
		out, err := h.nodeDeviceReports(ctx, &nodeDeviceReportsInput{ID: 1, Range: rng})
		if err != nil {
			t.Fatal(err)
		}
		return out.Body
	}
	got, _ := json.Marshal(get("1h"))
	want, _ := json.Marshal(NodeDeviceReports{On: true, Since: now.Add(-time.Hour).UTC(), Inbounds: []InboundReports{
		{ID: a.ID, Name: a.Name, SubName: domain.ProxyName(a), Counts: ReportCounts{OK: 4, Failed: 1, Timeout: 1, AvgMs: 200, LastAt: at(2)}, Networks: []NetworkReports{
			// The name the apps gave last, whichever outcome it came with.
			{Operator: "250-01", Name: "МТС", Country: "RU", Region: "RU-MOW", Counts: ReportCounts{OK: 3, Failed: 1, Timeout: 1, AvgMs: 200, LastAt: at(2)}},
			{Operator: "250-99", Name: "Beeline", Country: "RU", Region: "RU-SPE", Counts: ReportCounts{OK: 1, LastAt: at(3)}},
		}},
		{ID: b.ID, Name: b.Name, SubName: domain.ProxyName(b), Counts: ReportCounts{OK: 1, Failed: 2, Blocked: 2, Timeout: 1, TLS: 1, AvgMs: 50, LastAt: at(3)}, Networks: []NetworkReports{
			{Operator: "250-01", Name: "MTS RUS", Country: "RU", Region: "RU-MOW", Counts: ReportCounts{Failed: 2, Blocked: 2, Timeout: 1, TLS: 1, LastAt: at(4)}},
			{Operator: "250-99", Name: "Beeline", Country: "RU", Region: "RU-SPE", Counts: ReportCounts{OK: 1, AvgMs: 50, LastAt: at(3)}},
		}},
	}})
	if string(got) != string(want) {
		t.Fatalf("the last hour:\n got %s\nwant %s", got, want)
	}

	// A day takes in the reports of two hours ago: the average of two latencies, a reset.
	day := get("24h")
	if day.Since != now.Add(-24*time.Hour).UTC() || len(day.Inbounds) != 2 {
		t.Fatalf("a day: %+v", day)
	}
	if c := day.Inbounds[0].Counts; c.OK != 4 || c.Failed != 2 || c.Timeout != 1 || c.Reset != 1 || c.AvgMs != 200 || !c.LastAt.Equal(*at(2)) {
		t.Fatalf("a day of %s: %+v", a.Name, c)
	}
	if n := day.Inbounds[1].Networks; len(n) != 2 || n[1].Operator != "250-99" || n[1].Counts.OK != 2 || n[1].Counts.AvgMs != 60 || !n[1].Counts.LastAt.Equal(*at(3)) {
		t.Fatalf("a day of %s by network: %+v", b.Name, n)
	}
	if fallback, _ := json.Marshal(get("")); string(fallback) != mustJSON(t, day) {
		t.Fatalf("no range is a day: %s", fallback)
	}
	// A week takes in a network with no operator; the report of eight days ago stays out.
	week := get("7d")
	nets := week.Inbounds[0].Networks
	if len(nets) != 3 || nets[2].Operator != "" || nets[2].Country != "" || nets[2].Counts.DNS != 1 || nets[2].Counts.Failed != 1 || week.Inbounds[0].More != 0 {
		t.Fatalf("a week by network: %+v", nets)
	}
	if c := week.Inbounds[0].Counts; c.OK != 4 || c.Failed != 3 || c.AvgMs != 200 {
		t.Fatalf("a week of %s: %+v", a.Name, c)
	}

	// Switched off, the stored sums are still shown, and the switch says so.
	if err := settings.Set(ctx, h.d.Settings, settings.KeyDeviceReports, false); err != nil {
		t.Fatal(err)
	}
	if off := get("1h"); off.On || len(off.Inbounds) != 2 {
		t.Fatalf("switched off: %+v", off)
	}

	// A node with reports of its own inbound alone; one with none says so with an empty list.
	nl, err := h.nodeDeviceReports(ctx, &nodeDeviceReportsInput{ID: other.NodeID, Range: "1h"})
	if err != nil || len(nl.Body.Inbounds) != 1 || nl.Body.Inbounds[0].ID != other.ID || nl.Body.Inbounds[0].Counts.Blocked != 1 {
		t.Fatalf("the other node: %+v %v", nl, err)
	}
	empty, err := st.Q.CreateNode(ctx, db.CreateNodeParams{Name: "de", Address: "198.51.100.9:1", CreatedAt: 1, UpdatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	none, err := h.nodeDeviceReports(ctx, &nodeDeviceReportsInput{ID: empty.ID, Range: "7d"})
	if err != nil {
		t.Fatal(err)
	}
	if body := mustJSON(t, none.Body); !strings.Contains(body, `"inbounds":[]`) {
		t.Fatalf("a node with no reports: %s", body)
	}
	if _, err := h.nodeDeviceReports(ctx, &nodeDeviceReportsInput{ID: 999, Range: "24h"}); err == nil {
		t.Fatal("the reports of a node that does not exist")
	} else if status, _, _ := refusalOf(err); status != http.StatusNotFound {
		t.Fatalf("a node that does not exist: %d", status)
	}
}

// An inbound lists its first nodeReportsNetworks networks in the view's order and counts the
// rest, whose reports stay in its sums: apps that name a new network each time do not make
// the view grow without end.
func TestNodeDeviceReportsCapsNetworks(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	h, st, own, _ := deviceReportsEnv(t, now)
	a := own[0]
	const extra = 3
	for i := range nodeReportsNetworks + extra {
		// The first networks report the most failures; the last ones one check that got through.
		outcomes := []string{string(devreport.OK)}
		if i < nodeReportsNetworks {
			outcomes = []string{string(devreport.Timeout)}
		}
		if err := st.Q.UpsertDeviceReports(ctx, db.UpsertDeviceReportsParams{Bucket: devreport.BucketOf(now), Operator: "as" + strconv.Itoa(1000+i), Country: "RU",
			At: now.Unix(), InboundIds: []int64{a.ID}, Outcomes: outcomes, Blocked: []bool{false}, Ms: []int64{0}}); err != nil {
			t.Fatal(err)
		}
	}
	out, err := h.nodeDeviceReports(ctx, &nodeDeviceReportsInput{ID: 1, Range: "1h"})
	if err != nil || len(out.Body.Inbounds) != 1 {
		t.Fatalf("%+v %v", out, err)
	}
	x := out.Body.Inbounds[0]
	if len(x.Networks) != nodeReportsNetworks || x.More != extra || x.Counts.Failed != nodeReportsNetworks || x.Counts.OK != extra {
		t.Fatalf("%d networks listed, %d more, counts %+v", len(x.Networks), x.More, x.Counts)
	}
	for _, n := range x.Networks {
		if n.Counts.Failed != 1 {
			t.Fatalf("a network of the fewest reports is listed: %+v", n)
		}
	}
}

// A node's automatic changes, the latest hundred, newest first, each with why the detector
// made it when it says; evidence that does not read is no why.
func TestNodeAutoEvents(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	h, st, own, other := deviceReportsEnv(t, now)
	why := autotune.Why{
		Activity: &autotune.WhyActivity{Blocked: 4, Reached: 10, Networks: 2},
		Reports: &autotune.WhyReports{OK: 20, Blocked: 6, Networks: 3, Handshake: 5, Top: []autotune.WhyNetwork{
			{Operator: "250-01", Name: "MTS RUS", Country: "RU", Region: "RU-MOW", Blocked: 4}, {Operator: "AS8359", Blocked: 2},
		}},
	}
	add := func(in db.Inbound, kind, network, old, new, reason, evidence string, at int64) {
		t.Helper()
		if err := st.Q.AddInboundEvent(ctx, db.AddInboundEventParams{InboundID: in.ID, NodeID: in.NodeID, Kind: kind, Network: network, OldValue: old, NewValue: new,
			Reason: reason, Evidence: evidence, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}

	list := func(node int64) []NodeAutoEvent {
		t.Helper()
		out, err := h.nodeAutoEvents(ctx, &nodeIDInput{ID: node})
		if err != nil {
			t.Fatal(err)
		}
		return out.Body.Items
	}
	if none := list(other.NodeID); none == nil || len(none) != 0 {
		t.Fatalf("a node with no changes: %#v", none)
	}

	for i := range 103 {
		add(own[1], "port", "udp", strconv.Itoa(20000+i), strconv.Itoa(20001+i), "busy", "", now.Unix()-int64(1000-i))
	}
	add(own[0], "sni", "", "a.example.com", "b.example.com", "target_down", "", now.Unix()-30)
	add(own[0], "port", "tcp", "443", "2053", "blocked", why.Encode(), now.Unix()-20)
	add(own[1], "port", "udp", "8443", "2083", "still_blocked", "{not json", now.Unix()-10)
	add(other, "port", "tcp", "443", "2096", "blocked", why.Encode(), now.Unix()-5)

	items := list(1)
	if len(items) != nodeAutoEventsLimit {
		t.Fatalf("%d changes, want the latest %d", len(items), nodeAutoEventsLimit)
	}
	for i := 1; i < len(items); i++ {
		if items[i].ID >= items[i-1].ID {
			t.Fatalf("not the newest first at %d: %d after %d", i, items[i].ID, items[i-1].ID)
		}
	}
	if e := items[0]; e.InboundID != own[1].ID || e.Reason != "still_blocked" || e.Why != nil || e.Network != "udp" {
		t.Fatalf("evidence that does not read: %+v", e)
	}
	got, _ := json.Marshal(items[1])
	want, _ := json.Marshal(NodeAutoEvent{ID: items[1].ID, InboundID: own[0].ID, Inbound: domain.ProxyName(own[0]), Kind: "port", Network: "tcp", Old: "443", New: "2053",
		Reason: "blocked", At: now.Add(-20 * time.Second).UTC(), Why: &AutoWhy{
			Activity: &AutoWhyActivity{Blocked: 4, Reached: 10, Networks: 2},
			Reports: &AutoWhyReports{OK: 20, Blocked: 6, Networks: 3, Handshake: 5, Top: []AutoWhyNetwork{
				{Operator: "250-01", Name: "MTS RUS", Country: "RU", Region: "RU-MOW", Blocked: 4}, {Operator: "AS8359", Blocked: 2},
			}},
		}})
	if string(got) != string(want) {
		t.Fatalf("a change the detector made:\n got %s\nwant %s", got, want)
	}
	if e := items[2]; e.Kind != "sni" || e.Why != nil || strings.Contains(mustJSON(t, e), `"why"`) || strings.Contains(mustJSON(t, e), `"network"`) {
		t.Fatalf("a change with nothing to say: %s", mustJSON(t, e))
	}
	if e := items[len(items)-1]; e.Old != "20006" {
		t.Fatalf("the oldest of the hundred: %+v", e)
	}
	// Only the reports half of a why.
	if w := autoWhy(autotune.Why{Reports: &autotune.WhyReports{OK: 1, Blocked: 1, Networks: 2}}); w == nil || w.Activity != nil || w.Reports.Top == nil {
		t.Fatalf("a why of reports alone: %+v", w)
	}

	if others := list(other.NodeID); len(others) != 1 || others[0].InboundID != other.ID || others[0].Why == nil {
		t.Fatalf("the other node's changes: %+v", others)
	}
	if _, err := h.nodeAutoEvents(ctx, &nodeIDInput{ID: 999}); err == nil {
		t.Fatal("the changes of a node that does not exist")
	} else if status, _, _ := refusalOf(err); status != http.StatusNotFound {
		t.Fatalf("a node that does not exist: %d", status)
	}
}

// Both only read: a view operator and a read key reach them under the nodes' tag.
func TestDeviceReportsOperations(t *testing.T) {
	ops := registeredOps(t)
	for id, path := range map[string]string{"node-device-reports": "/api/v1/nodes/{id}/device-reports", "node-auto-events": "/api/v1/nodes/{id}/auto-events"} {
		op := ops[id]
		if op == nil || op.Method != http.MethodGet || op.Path != path || len(op.Tags) != 1 || op.Tags[0] != "node" {
			t.Fatalf("%s: %+v", id, op)
		}
		if status, code := supportGate(op, false, db.SupportGrant{Level: support.LevelView}); status != 0 {
			t.Fatalf("%s at view: %d %s", id, status, code)
		}
	}
}

// fakeTuner is the detector's view of the inbounds, as a test sets it.
type fakeTuner map[int64]autotune.Status

func (f fakeTuner) Status(id int64) (autotune.Status, bool) {
	s, ok := f[id]
	return s, ok
}

// An inbound's card says what the apps reported of it, and its last change why it was made.
func TestInboundViewReportsAndWhy(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	h, st, own, _ := deviceReportsEnv(t, now)
	h.d.Tuner = fakeTuner{
		own[0].ID: {CutOff: true, Since: now.Add(-time.Hour), Reports: autotune.ReportVerdict{OK: 3, Blocked: 2, Networks: 3, Handshake: 2}},
		own[1].ID: {Blocked: 1, Reached: 9, Reports: autotune.ReportVerdict{OK: 8, Blocked: 1, Networks: 1}},
		own[2].ID: {},
	}
	why := autotune.Why{Reports: &autotune.WhyReports{OK: 3, Blocked: 2, Networks: 2, Handshake: 2, Top: []autotune.WhyNetwork{{Operator: "250-01", Blocked: 2}}}}
	for _, e := range []db.AddInboundEventParams{
		{InboundID: own[0].ID, NodeID: 1, Kind: "port", Network: "tcp", OldValue: "443", NewValue: "2053", Reason: "blocked", Evidence: why.Encode(), CreatedAt: now.Unix() - 60},
		{InboundID: own[1].ID, NodeID: 1, Kind: "port", Network: "udp", OldValue: "443", NewValue: "2083", Reason: "busy", CreatedAt: now.Unix() - 30},
	} {
		if err := st.Q.AddInboundEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	last, err := h.lastAuto(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cut := h.viewInbound(ctx, own[0], last)
	if r := cut.Auto.Reports; r == nil || *r != (AutoReports{OK: 3, Blocked: 2, Networks: 3, CutOff: true}) {
		t.Fatalf("cut off by the reports: %+v", r)
	}
	if w := cut.Auto.Last.Why; w == nil || w.Activity != nil || w.Reports == nil || w.Reports.Blocked != 2 || len(w.Reports.Top) != 1 || w.Reports.Top[0].Operator != "250-01" {
		t.Fatalf("the why of the last change: %s", mustJSON(t, cut.Auto.Last))
	}
	one := h.viewInbound(ctx, own[1], last)
	if r := one.Auto.Reports; r == nil || *r != (AutoReports{OK: 8, Blocked: 1, Networks: 1}) {
		t.Fatalf("one network: %+v", r)
	}
	if body := mustJSON(t, one.Auto); one.Auto.Last == nil || one.Auto.Last.Why != nil || strings.Contains(body, `"why"`) {
		t.Fatalf("a change the detector did not make: %s", body)
	}
	if body := mustJSON(t, h.viewInbound(ctx, own[2], last).Auto); strings.Contains(body, `"reports"`) || strings.Contains(body, `"last"`) {
		t.Fatalf("nothing reported, nothing changed: %s", body)
	}
}

// The switch is on until switched off, by the admin or a full key, as the other automatic
// fixes.
func TestDeviceReportsSetting(t *testing.T) {
	ctx := context.Background()
	h, _, _, _ := deviceReportsEnv(t, time.Unix(1_800_000_000, 0))
	read := func() bool {
		t.Helper()
		out, err := h.getSettings(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out.Body.DeviceReports
	}
	if !read() {
		t.Fatal("off before anyone switched it")
	}
	off, on := false, true
	out, err := h.updateSettings(ctx, &patchSettingsInput{Body: patchSettingsBody{DeviceReports: &off}})
	if err != nil || out.Body.DeviceReports {
		t.Fatalf("switched off: %v %v", out, err)
	}
	if stored, err := h.d.Settings.On(ctx, settings.DeviceReports); err != nil || stored || read() {
		t.Fatalf("stored: %v %v", stored, err)
	}
	if !strings.Contains(mustJSON(t, out.Body), `"device_reports":false`) {
		t.Fatalf("the JSON name: %s", mustJSON(t, out.Body))
	}
	key := context.WithValue(ctx, keyAPIKey, db.ApiKey{Scope: "full", Prefix: "mk_test"})
	if out, err := h.updateSettings(key, &patchSettingsInput{Body: patchSettingsBody{DeviceReports: &on}}); err != nil || !out.Body.DeviceReports || !read() {
		t.Fatalf("switched on by a key: %v %v", out, err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
