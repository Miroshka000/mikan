package autotune

import (
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/devreport"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// reportedAt: at at, devices on c reported inbound name of node 1 with outcome o, and blocked
// of them were cut off from it alone. Reports of one bucket add up, as the panel's do.
func (e *env) reportedAt(t *testing.T, at time.Time, name string, c carrier, o devreport.Outcome, devices, blocked int) {
	t.Helper()
	x := e.inbound(t, name)
	if _, err := e.st.DB.ExecContext(e.ctx, `INSERT INTO device_reports
  (bucket, inbound_id, node_id, operator, operator_name, country, region, outcome, devices, blocked, last_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (bucket, inbound_id, operator, country, region, outcome) DO UPDATE SET
  devices = device_reports.devices + excluded.devices, blocked = device_reports.blocked + excluded.blocked, last_at = excluded.last_at`,
		devreport.BucketOf(at), x.ID, x.NodeID, c.operator, c.name, c.country, c.region, string(o), devices, blocked, at.Unix()); err != nil {
		t.Fatal(err)
	}
}

// appsCut: now, the apps on three networks report name cut off with outcome o, two devices
// on one network and one on each of the others.
func (e *env) appsCut(t *testing.T, name string, o devreport.Outcome) {
	t.Helper()
	e.reportedAt(t, e.now, name, mts, o, 2, 2)
	e.reportedAt(t, e.now, name, megafon, o, 1, 1)
	e.reportedAt(t, e.now, name, beeline, o, 1, 1)
}

// appsTop is Top of what appsCut reports, n times over.
func appsTop(n int) []WhyNetwork {
	return []WhyNetwork{mts.why(2 * n), megafon.why(n), beeline.why(n)}
}

// appsStep: d later, the apps report vless-xhttp cut off with outcome o, and a round runs.
func (e *env) appsStep(t *testing.T, d time.Duration, o devreport.Outcome) {
	t.Helper()
	e.now = e.now.Add(d)
	e.appsCut(t, "vless-xhttp", o)
	e.step(t, 0)
}

// answers: node 1 answers the panel, yet tells no activity (a node older than 0.3).
func (e *env) answers() {
	if e.nodes.health == nil {
		e.nodes.health = map[int64]nodesync.HealthView{}
	}
	e.nodes.health[1] = nodesync.HealthView{OK: true}
}

// appsSetup is setup with node 1 answering and telling no activity: the apps' reports alone
// tell the detector.
func appsSetup(t *testing.T) *env {
	e := setup(t)
	e.answers()
	return e
}

// On a node that tells no activity the apps' reports alone cut XHTTP off: its port moves
// after Hold, and the event keeps that the apps said so. What they reported before the move
// is of the old port.
func TestAppsAloneMoveABlockedPort(t *testing.T) {
	e := appsSetup(t)
	hold := DefaultOptions().Hold
	x := e.inbound(t, "vless-xhttp")

	e.appsStep(t, time.Minute, devreport.Timeout)
	s, ok := e.tn.Status(x.ID)
	if want := (ReportVerdict{Blocked: 4, Networks: 3, Top: appsTop(1)}); !ok || !s.CutOff || s.Blocked != 0 || !reflect.DeepEqual(s.Reports, want) {
		t.Fatalf("cut off by the apps alone: %+v", s)
	}
	if s, _ := e.tn.Status(e.inbound(t, "hysteria2").ID); s.CutOff || !reflect.DeepEqual(s.Reports, ReportVerdict{}) {
		t.Fatalf("nothing was reported of Hysteria2: %+v", s)
	}
	e.appsStep(t, hold-time.Minute, devreport.Timeout)
	if e.inbound(t, "vless-xhttp").Port != "443" {
		t.Fatal("moved before the hold time")
	}
	e.appsStep(t, time.Minute, devreport.Timeout)
	if got := e.inbound(t, "vless-xhttp").Port; got != "2053" {
		t.Fatalf("moved to %s, want the first free pool port", got)
	}
	ev := e.events(t)
	if len(ev) != 1 || ev[0].Kind != "port" || ev[0].Reason != "blocked" || ev[0].Network != "tcp" {
		t.Fatalf("event: %+v", ev)
	}
	// The window of the round began at the minute of the first report: its bucket is out.
	want := Why{Reports: &WhyReports{Blocked: 8, Networks: 3, Top: appsTop(2)}}
	if got := ParseWhy(ev[0].Evidence); !reflect.DeepEqual(got, want) {
		t.Fatalf("why: %s", ev[0].Evidence)
	}
	e.step(t, time.Minute)
	if s, _ := e.tn.Status(x.ID); s.CutOff || !reflect.DeepEqual(s.Reports, ReportVerdict{}) {
		t.Fatalf("what the apps said of port 443 counted against 2053: %+v", s)
	}
}

// A node the panel does not reach tells no activity either: what the apps report of it is
// noted and moves nothing, as the node would not get the new port its clients would. Once it
// answers again, the cut-off that held all along moves the port.
func TestAppsDoNotChangeAnUnreachableNode(t *testing.T) {
	e := setup(t)
	x := e.inbound(t, "vless-xhttp")
	slots := e.ch.slots
	for _, d := range []time.Duration{time.Minute, DefaultOptions().Hold, DefaultOptions().Hold} {
		e.appsStep(t, d, devreport.Timeout)
	}
	if s, _ := e.tn.Status(x.ID); !s.CutOff || !s.Reports.CutOff() || e.inbound(t, "vless-xhttp").Port != "443" || len(e.events(t)) != 0 || e.ch.slots != slots {
		t.Fatalf("the node does not answer: %+v, port %s", s, e.inbound(t, "vless-xhttp").Port)
	}
	e.answers()
	e.appsStep(t, time.Minute, devreport.Timeout)
	if got := e.inbound(t, "vless-xhttp").Port; got != "2053" || len(e.events(t)) != 1 {
		t.Fatalf("the node answers again: port %s", got)
	}
}

// The devices the node sees get through to an inbound count against what the apps report of
// it: three networks of reports do not cut off what the node's own traffic shows working.
// Without the node's word, the same reports do.
func TestAppsDoNotOutweighTheNodesTraffic(t *testing.T) {
	e := appsSetup(t)
	x := e.inbound(t, "vless-xhttp")
	// Seventeen devices of the user take the profile and reach every inbound: 4 apps' reports
	// of a block against 17 devices that get through.
	var clients []nodeapi.ClientActivity
	for i := range 17 {
		ip := "203.0.113." + strconv.Itoa(100+i)
		if err := e.st.Q.RecordSubFetch(e.ctx, db.RecordSubFetchParams{UserID: e.user, Ip: ip, FetchedAt: e.now.Unix() + 1}); err != nil {
			t.Fatal(err)
		}
		clients = append(clients, nodeapi.ClientActivity{Slot: e.slot, IP: ip, Seen: map[string]int64{}})
	}
	e.nodes.activity[1] = nodeapi.Activity{Clients: clients}
	for _, d := range []time.Duration{2 * time.Minute, DefaultOptions().Hold} {
		e.now = e.now.Add(d)
		for _, c := range clients {
			for _, name := range []string{"vless-xhttp", "hysteria2", "tuic", "vless-vision"} {
				c.Seen[name] = e.now.Add(-time.Minute).Unix()
			}
		}
		e.appsCut(t, "vless-xhttp", devreport.Timeout)
		e.step(t, 0)
	}
	s, _ := e.tn.Status(x.ID)
	if want := (ReportVerdict{Blocked: 4, Networks: 3, Top: appsTop(1), Reached: 17}); s.CutOff || s.Reached != 17 || !reflect.DeepEqual(s.Reports, want) {
		t.Fatalf("the node's traffic: %+v", s)
	}
	if got := e.inbound(t, "vless-xhttp").Port; got != "443" || len(e.events(t)) != 0 {
		t.Fatalf("moved to %s", got)
	}
	delete(e.nodes.activity, 1)
	e.appsStep(t, time.Minute, devreport.Timeout)
	if s, _ := e.tn.Status(x.ID); !s.CutOff || s.Reports.Reached != 0 {
		t.Fatalf("without the node's word: %+v", s)
	}
}

// The apps' cut-off lasts as long as their reports do: a window without any ends it.
func TestAppsCutOffEndsWithTheirReports(t *testing.T) {
	e := appsSetup(t)
	x := e.inbound(t, "vless-xhttp")
	e.appsStep(t, time.Minute, devreport.Timeout)
	if s, _ := e.tn.Status(x.ID); !s.CutOff {
		t.Fatalf("cut off: %+v", s)
	}
	e.step(t, DefaultOptions().Window)
	if s, _ := e.tn.Status(x.ID); s.CutOff || !s.Since.IsZero() || !reflect.DeepEqual(s.Reports, ReportVerdict{}) {
		t.Fatalf("no reports in the window: %+v", s)
	}
}

// One network, however many devices on it, never moves a port for everyone: a second VPN, a
// router, an operator's trouble of its own.
func TestAppsOnOneNetworkMoveNothing(t *testing.T) {
	e := appsSetup(t)
	hold := DefaultOptions().Hold
	x := e.inbound(t, "vless-xhttp")
	for _, d := range []time.Duration{time.Minute, hold, hold} {
		e.now = e.now.Add(d)
		e.reportedAt(t, e.now, "vless-xhttp", mts, devreport.Timeout, 40, 40)
		e.step(t, 0)
	}
	if s, _ := e.tn.Status(x.ID); s.CutOff || s.Reports.Networks != 1 || s.Reports.Blocked != 40 {
		t.Fatalf("one network: %+v", s)
	}
	if got := e.inbound(t, "vless-xhttp").Port; got != "443" || len(e.events(t)) != 0 {
		t.Fatalf("moved to %s", got)
	}
}

// Switched off, the reports are not read: nothing moves on them, and no inbound shows any.
func TestAppsReportsSwitchedOff(t *testing.T) {
	e := appsSetup(t)
	if err := settings.Set(e.ctx, e.set, settings.KeyDeviceReports, false); err != nil {
		t.Fatal(err)
	}
	x := e.inbound(t, "vless-xhttp")
	e.appsStep(t, time.Minute, devreport.Timeout)
	e.appsStep(t, DefaultOptions().Hold, devreport.Timeout)
	if s, _ := e.tn.Status(x.ID); s.CutOff || !reflect.DeepEqual(s.Reports, ReportVerdict{}) {
		t.Fatalf("switched off: %+v", s)
	}
	if got := e.inbound(t, "vless-xhttp").Port; got != "443" || len(e.events(t)) != 0 {
		t.Fatalf("moved to %s", got)
	}
}

// The apps saw the TLS handshake fail: the DPI blocks the site's name, so a REALITY inbound
// gets another site first and keeps its port. With no site to move to, the port moves.
func TestHandshakeFailuresReplaceTheSiteFirst(t *testing.T) {
	for name, found := range map[string][]nodeapi.TargetResult{
		"a site nearby":  {good("203.0.113.44:443", "shop.example.org")},
		"no site nearby": nil,
	} {
		t.Run(name, func(t *testing.T) {
			e := appsSetup(t)
			// The first round looks for a site for the fresh inbounds and finds none; the next
			// such search is a day later.
			e.appsStep(t, time.Minute, devreport.TLS)
			e.nodes.found = found
			e.appsStep(t, DefaultOptions().Hold, devreport.TLS)
			x := e.inbound(t, "vless-xhttp")
			ev := e.events(t)
			if len(ev) != 1 || ev[0].Reason != "blocked" {
				t.Fatalf("events: %+v", ev)
			}
			if why := ParseWhy(ev[0].Evidence); why.Activity != nil || why.Reports == nil || why.Reports.Handshake != 4 || why.Reports.Blocked != 4 {
				t.Fatalf("why: %s", ev[0].Evidence)
			}
			if found == nil {
				if x.Port != "2053" || sniOf(t, x) != "www.microsoft.com" || ev[0].Kind != "port" {
					t.Fatalf("no site: the port moves, port %s sni %s", x.Port, sniOf(t, x))
				}
				return
			}
			if x.Port != "443" || sniOf(t, x) != "shop.example.org" || ev[0].Kind != "sni" || ev[0].NewValue != "shop.example.org" {
				t.Fatalf("the site first: port %s sni %s", x.Port, sniOf(t, x))
			}
		})
	}
}

// A change on the apps' word counts against the same budget as any: the cooldown of its kind,
// and MaxChanges within ChangesWindow.
func TestAppsDrivenChangesKeepTheBudget(t *testing.T) {
	t.Run("cooldown", func(t *testing.T) {
		e := appsSetup(t)
		hold := DefaultOptions().Hold
		e.appsStep(t, time.Minute, devreport.Timeout)
		e.appsStep(t, hold, devreport.Timeout)
		if e.inbound(t, "vless-xhttp").Port != "2053" {
			t.Fatal("first: the port")
		}
		// The new port is cut off too, as the reports of the buckets after the move tell.
		e.appsStep(t, 9*time.Minute, devreport.Timeout)
		e.appsStep(t, hold, devreport.Timeout)
		x := e.inbound(t, "vless-xhttp")
		if s, _ := e.tn.Status(x.ID); !s.CutOff || s.Stuck != "waiting" || x.Port != "2053" || len(e.events(t)) != 1 {
			t.Fatalf("within the cooldown it waits: %+v, port %s", s, x.Port)
		}
	})
	t.Run("max changes", func(t *testing.T) {
		e := appsSetup(t)
		x := e.inbound(t, "vless-xhttp")
		budget := DefaultOptions().MaxChanges
		for range budget {
			if err := e.st.Q.AddInboundEvent(e.ctx, db.AddInboundEventParams{InboundID: x.ID, NodeID: 1, Kind: "sni", OldValue: "a.example.org",
				NewValue: "b.example.org", Reason: "blocked", CreatedAt: e.now.Add(-10 * time.Hour).Unix()}); err != nil {
				t.Fatal(err)
			}
		}
		e.appsStep(t, time.Minute, devreport.Timeout)
		e.appsStep(t, DefaultOptions().Hold, devreport.Timeout)
		if s, _ := e.tn.Status(x.ID); s.Stuck != "exhausted" || e.inbound(t, "vless-xhttp").Port != "443" || len(e.events(t)) != budget {
			t.Fatalf("past MaxChanges: %+v", s)
		}
	})
}

// A change keeps what the detector saw: the activity's numbers, and the apps' as well when
// their reports cut the inbound off too.
func TestAChangeKeepsWhy(t *testing.T) {
	for name, apps := range map[string]bool{"the activity": false, "the activity and the apps": true} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			e.worked(t)
			for _, d := range []time.Duration{time.Minute, DefaultOptions().Hold} {
				e.now = e.now.Add(d)
				if apps {
					e.appsCut(t, "vless-xhttp", devreport.Timeout)
				}
				e.reaches("hysteria2", "tuic", "vless-vision")
				e.step(t, 0)
			}
			ev := e.events(t)
			if len(ev) != 1 || ev[0].Kind != "port" || ev[0].Reason != "blocked" {
				t.Fatalf("events: %+v", ev)
			}
			want := Why{Activity: &WhyActivity{Blocked: 2, Networks: 2}}
			if apps {
				want.Reports = &WhyReports{Blocked: 4, Networks: 3, Top: appsTop(1)}
			}
			if got := ParseWhy(ev[0].Evidence); !reflect.DeepEqual(got, want) {
				t.Fatalf("why: %s", ev[0].Evidence)
			}
		})
	}
}

// Only the detector's changes keep a why: a fresh inbound leaving the stock site and a target
// replaced after its failed checks keep none. A dead target of an inbound the detector found
// cut off is the detector's change.
func TestWhyIsTheDetectorsAlone(t *testing.T) {
	dead := nodeapi.TargetResult{Dest: presets.DefaultDest, Error: "timeout"}
	near := []nodeapi.TargetResult{good("203.0.113.44:443", "shop.example.org")}
	t.Run("the stock site", func(t *testing.T) {
		e := setup(t)
		e.nodes.found = near
		e.step(t, 0)
		ev := e.events(t)
		if len(ev) != 2 {
			t.Fatalf("events: %+v", ev)
		}
		for _, x := range ev {
			if x.Reason != ReasonStock || x.Evidence != "" {
				t.Fatalf("event: %+v", x)
			}
		}
	})
	t.Run("failed checks", func(t *testing.T) {
		e := setup(t)
		every := DefaultOptions().CheckEvery
		e.nodes.targets[presets.DefaultDest] = dead
		e.nodes.found = near
		for _, d := range []time.Duration{0, every, every} {
			e.step(t, d)
		}
		ev := e.events(t)
		if len(ev) == 0 {
			t.Fatal("not replaced")
		}
		for _, x := range ev {
			if x.Reason != "target_down" || x.Evidence != "" {
				t.Fatalf("event: %+v", x)
			}
		}
	})
	t.Run("a dead target of a cut-off inbound", func(t *testing.T) {
		e := appsSetup(t)
		e.nodes.targets[presets.DefaultDest] = dead
		e.nodes.found = near
		e.appsStep(t, time.Minute, devreport.Timeout)
		e.appsStep(t, DefaultOptions().Hold, devreport.Timeout)
		ev := e.events(t)
		if len(ev) != 1 || ev[0].Reason != "target_down" || ev[0].Kind != "sni" || ParseWhy(ev[0].Evidence).Reports == nil {
			t.Fatalf("events: %+v", ev)
		}
	})
}

// A round in which the node does not tell its activity changes nothing of what the activity
// cut off: the hold goes on, and nothing moves on the old numbers.
func TestUnknownActivityKeepsItsCutOff(t *testing.T) {
	e := setup(t)
	hold := DefaultOptions().Hold
	x := e.inbound(t, "vless-xhttp")
	e.worked(t)
	e.reaches("hysteria2", "tuic", "vless-vision")
	e.step(t, time.Minute)
	before, _ := e.tn.Status(x.ID)
	if !before.CutOff {
		t.Fatalf("cut off: %+v", before)
	}
	e.reaching = nil
	delete(e.nodes.activity, 1)
	e.step(t, hold)
	if s, _ := e.tn.Status(x.ID); !s.CutOff || !s.Since.Equal(before.Since) || s.Blocked != 2 || e.inbound(t, "vless-xhttp").Port != "443" {
		t.Fatalf("the node told nothing: %+v", s)
	}
	e.reaches("hysteria2", "tuic", "vless-vision")
	e.step(t, time.Minute)
	if got := e.inbound(t, "vless-xhttp").Port; got != "2053" {
		t.Fatalf("still cut off once it tells again, past the hold: port %s", got)
	}
}

// The daily prune drops the sums older than devreport.Keep and keeps the newer ones.
func TestDailyPruneDropsOldReports(t *testing.T) {
	e := setup(t)
	keep := e.now.Add(-devreport.Keep)
	for _, at := range []time.Time{keep.Add(-devreport.Bucket), keep, keep.Add(devreport.Bucket)} {
		e.reportedAt(t, at, "vless-xhttp", mts, devreport.Timeout, 1, 1)
	}
	buckets := func() []int64 {
		t.Helper()
		rows, err := e.st.Q.ListDeviceReportsSince(e.ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, r := range rows {
			got = append(got, r.Bucket)
		}
		slices.Sort(got)
		return got
	}
	e.step(t, 0)
	if got, want := buckets(), []int64{keep.Unix(), keep.Add(devreport.Bucket).Unix()}; !reflect.DeepEqual(got, want) {
		t.Fatalf("buckets %v, want %v", got, want)
	}
	e.step(t, 24*time.Hour)
	if got := buckets(); len(got) != 0 {
		t.Fatalf("a day later: %v", got)
	}
}
