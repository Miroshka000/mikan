package app

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/autotune"
	"mikan/internal/panel/devreport"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// reportUA is the mikan app as it fetches its profile and reports its servers.
const reportUA = "mikan/1.4.0 clash.meta/1.19.32"

// reportNode is a node that answers the panel and tells no activity of its devices, as one
// older than 0.3 does: the apps' reports alone tell the detector of it.
type reportNode struct{}

func (reportNode) Apply(_ context.Context, s nodeapi.DesiredState) (nodeapi.ApplyResult, error) {
	return nodeapi.ApplyResult{Revision: s.Revision}, nil
}
func (reportNode) SetPolicies(context.Context, string, []nodeapi.Policy) error { return nil }
func (reportNode) Counters(context.Context) (nodeapi.Counters, error) {
	return nodeapi.Counters{Epoch: "e", Idle: true}, nil
}
func (reportNode) Ack(context.Context, string, int64) error { return nil }
func (reportNode) Health(context.Context) (nodeapi.Health, error) {
	return nodeapi.Health{Version: "test"}, nil
}

// reportProxy is a server of the profile as the app reads it from the YAML.
type reportProxy struct {
	Name       string `yaml:"name"`
	Server     string `yaml:"server"`
	Port       int    `yaml:"port"`
	Network    string `yaml:"network"`
	ServerName string `yaml:"servername"`
	SNI        string `yaml:"sni"`
}

// reportDevice is a device with the mikan app on it: its subscription, its id, the network
// it is on as the app tells it, the profile it fetched last and when.
type reportDevice struct {
	token, hwid string
	network     map[string]any
	proxies     []reportProxy
	profileAt   int64
}

// reportAnswer is the panel's answer to a report.
type reportAnswer struct {
	Accepted int   `json:"accepted"`
	Stale    int   `json:"stale"`
	Ignored  int   `json:"ignored"`
	Counted  bool  `json:"counted"`
	Next     int64 `json:"next"`
}

// The mikan apps' reports from end to end (#304): the app fetches its profile, checks its
// servers and reports them; the panel sums the reports by network, and the block detector
// moves the port the apps on three networks cannot reach, with why. The admin sees the sums
// and the change, an app that reports from its old profile is told it is stale, and the
// switch turns the endpoint into an unknown path.
func TestDeviceReportsMoveABlockedPort(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, func(o *Options) {
		o.Connect = func(n db.Node) (nodesync.Target, error) {
			return nodesync.Target{Node: reportNode{}, Local: n.Address == "", TLS: func() (*nodeapi.TLSFiles, string, error) {
				return &nodeapi.TLSFiles{CertPEM: "c", KeyPEM: "k"}, "", nil
			}}, nil
		}
	})
	// A minute into a bucket: the buckets of the reports start after the inbounds' creation,
	// and the first one is out of the window by the round that moves the port.
	h.setNow(time.Unix(devreport.BucketOf(h.now), 0).Add(devreport.Bucket + time.Minute))
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyPanelPort: 21355} {
		if err := settings.Set(ctx, settings.New(h.st.Q), k, v); err != nil {
			t.Fatal(err)
		}
	}
	tariffs, err := h.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	inbound := func(name string) db.Inbound {
		t.Helper()
		all, err := h.st.Q.ListInbounds(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range all {
			if x.Name == name {
				return x
			}
		}
		t.Fatalf("no inbound %s", name)
		return db.Inbound{}
	}
	xhttp := inbound("vless-xhttp")

	// The node runs and answers; it tells no activity.
	run, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		h.p.Nodes.Run(run)
	}()
	t.Cleanup(func() {
		stop()
		<-stopped
	})
	waitFor(t, func() bool { hv, ok := h.p.Nodes.Health(xhttp.NodeID); return ok && hv.OK })

	device := func(name, hwid string, network map[string]any) *reportDevice {
		t.Helper()
		u, err := h.p.users.Create(ctx, domain.CreateInput{Name: name, TariffID: tariffs[1].ID})
		if err != nil {
			t.Fatal(err)
		}
		return &reportDevice{token: u.SubToken, hwid: hwid, network: network}
	}
	// Three subscriptions on three operators: one subscription counts from one network at a
	// time, and the reports alone need three.
	mts := device("mts", "mts-device-0001", map[string]any{"mcc": "250", "mnc": "01", "operator": "MTS RUS", "country": "RU", "region": "RU-MOW"})
	megafon := device("megafon", "megafon-dev-0003", map[string]any{"mcc": "250", "mnc": "02", "operator": "MegaFon", "country": "RU", "region": "RU-NVS"})
	beeline := device("beeline", "beeline-dev-0002", map[string]any{"mcc": "250", "mnc": "99", "operator": "Beeline", "country": "RU", "region": "RU-SPE"})
	devices := []*reportDevice{mts, megafon, beeline}
	fetch := func(d *reportDevice) {
		t.Helper()
		resp, body := h.do(http.MethodGet, "/"+subPath+"/"+d.token, nil, map[string]string{"User-Agent": reportUA, "X-Hwid": d.hwid})
		var profile struct {
			Proxies []reportProxy `yaml:"proxies"`
		}
		if resp.StatusCode != http.StatusOK || yaml.Unmarshal(body, &profile) != nil || len(profile.Proxies) != 4 {
			t.Fatalf("profile: %d %s", resp.StatusCode, body)
		}
		// The Date of the answer, on the panel's clock, which the test's stands for.
		d.proxies, d.profileAt = profile.Proxies, h.now.Unix()
	}
	post := func(d *reportDevice, app string) (*http.Response, []byte) {
		t.Helper()
		var results []map[string]any
		for _, p := range d.proxies {
			// XHTTP does not answer; the node's other servers get through.
			r := map[string]any{"proxy": p.Name, "server": p.Server, "port": p.Port, "result": "ok", "ms": 120}
			if p.Network == "xhttp" {
				r["result"], r["ms"] = "timeout", 0
			}
			if sni := cmp.Or(p.ServerName, p.SNI); sni != "" {
				r["sni"] = sni
			}
			results = append(results, r)
		}
		return h.do(http.MethodPost, "/"+subPath+"/"+d.token+"/app/reach", map[string]any{"network": d.network, "profile_at": d.profileAt, "results": results},
			map[string]string{"X-Mikan-App": app, "User-Agent": reportUA, "X-Hwid": d.hwid})
	}
	report := func(d *reportDevice, want reportAnswer) {
		t.Helper()
		resp, body := post(d, "mikan/1.4.0")
		var got reportAnswer
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" || json.Unmarshal(body, &got) != nil {
			t.Fatalf("report: %d %s", resp.StatusCode, body)
		}
		if got.Next < 900 || got.Next >= 960 {
			t.Fatalf("next %d, want 15 minutes and a jitter of up to one", got.Next)
		}
		if got.Next = 0; got != want {
			t.Fatalf("report: %s, want %+v", body, want)
		}
	}
	counted := reportAnswer{Accepted: 4, Counted: true}

	// The first round of reports, in the bucket after the inbounds were made.
	h.advance(devreport.Bucket)
	for _, d := range devices {
		fetch(d)
		report(d, counted)
	}
	report(mts, reportAnswer{}) // once per device and bucket: the profile is not even made
	rows, err := h.st.Q.ListDeviceReportsSince(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		inbound                   int64
		operator, region, outcome string
		devices, blocked, msCount int32
		msSum                     int64
	}
	got := map[row]bool{}
	for _, r := range rows {
		if r.NodeID != xhttp.NodeID || r.Country != "RU" || r.Bucket != devreport.BucketOf(h.now) || r.LastAt != h.now.Unix() {
			t.Fatalf("row %+v", r)
		}
		got[row{r.InboundID, r.Operator, r.Region, r.Outcome, r.Devices, r.Blocked, r.MsCount, r.MsSum}] = true
	}
	want := map[row]bool{}
	for _, n := range []struct{ operator, region string }{{"250-01", "RU-MOW"}, {"250-02", "RU-NVS"}, {"250-99", "RU-SPE"}} {
		want[row{xhttp.ID, n.operator, n.region, "timeout", 1, 1, 0, 0}] = true
		for _, name := range []string{"vless-vision", "hysteria2", "tuic"} {
			want[row{inbound(name).ID, n.operator, n.region, "ok", 1, 0, 1, 120}] = true
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("device_reports:\n got %v\nwant %v", got, want)
	}

	// Three networks report XHTTP alone cut off: it is, and stays so for Hold before it moves.
	h.p.Tuner.Step(ctx)
	if s, ok := h.p.Tuner.Status(xhttp.ID); !ok || !s.CutOff || s.Blocked != 0 || s.Reports.Blocked != 3 || s.Reports.Networks != 3 || !s.Reports.CutOff() {
		t.Fatalf("cut off by the reports: %+v", s)
	}
	if s, _ := h.p.Tuner.Status(inbound("vless-vision").ID); s.CutOff || s.Reports.OK != 3 {
		t.Fatalf("Vision works: %+v", s)
	}
	h.advance(autotune.DefaultOptions().Hold)
	for _, d := range devices {
		report(d, counted)
	}
	h.p.Tuner.Step(ctx)
	moved := inbound("vless-xhttp")
	if moved.Port == xhttp.Port {
		t.Fatalf("XHTTP stays on %s", moved.Port)
	}
	events, err := h.st.Q.ListNodeInboundEvents(ctx, db.ListNodeInboundEventsParams{NodeID: xhttp.NodeID, Limit: 10})
	if err != nil || len(events) != 1 {
		t.Fatalf("events %+v (%v)", events, err)
	}
	if e := events[0]; e.InboundID != xhttp.ID || e.Kind != "port" || e.Reason != "blocked" || e.OldValue != xhttp.Port || e.NewValue != moved.Port {
		t.Fatalf("event %+v", e)
	}
	// The window of the round holds the second bucket alone: the first started before it.
	why := autotune.Why{Reports: &autotune.WhyReports{Blocked: 3, Networks: 3, Top: []autotune.WhyNetwork{
		{Operator: "250-01", Name: "MTS RUS", Country: "RU", Region: "RU-MOW", Blocked: 1},
		{Operator: "250-02", Name: "MegaFon", Country: "RU", Region: "RU-NVS", Blocked: 1},
		{Operator: "250-99", Name: "Beeline", Country: "RU", Region: "RU-SPE", Blocked: 1},
	}}}
	if got := autotune.ParseWhy(events[0].Evidence); !reflect.DeepEqual(got, why) {
		t.Fatalf("evidence %s", events[0].Evidence)
	}

	// The next report from the profile before the move names XHTTP's old port: stale.
	h.advance(devreport.Bucket)
	report(mts, reportAnswer{Accepted: 3, Stale: 1, Counted: true})
	fetch(mts)
	if !slices.ContainsFunc(mts.proxies, func(p reportProxy) bool { return p.Network == "xhttp" && strconv.Itoa(p.Port) == moved.Port }) {
		t.Fatalf("the profile after the move: %+v", mts.proxies)
	}

	// The admin sees the change with why, and the sums by network.
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("login")
	}
	api := "/" + adminPath + "/api/v1"
	node := strconv.FormatInt(xhttp.NodeID, 10)
	resp, body := h.do(http.MethodGet, api+"/nodes/"+node+"/auto-events", nil, nil)
	var auto struct {
		Items []struct {
			InboundID int64  `json:"inbound_id"`
			Kind      string `json:"kind"`
			Old       string `json:"old"`
			New       string `json:"new"`
			Reason    string `json:"reason"`
			Why       *struct {
				Activity *struct{} `json:"activity"`
				Reports  *struct {
					Blocked  int `json:"blocked"`
					Networks int `json:"networks"`
					Top      []struct {
						Operator string `json:"operator"`
						Name     string `json:"name"`
					} `json:"top"`
				} `json:"reports"`
			} `json:"why"`
		} `json:"items"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &auto) != nil || len(auto.Items) != 1 {
		t.Fatalf("auto-events: %d %s", resp.StatusCode, body)
	}
	if e := auto.Items[0]; e.InboundID != xhttp.ID || e.Kind != "port" || e.New != moved.Port || e.Reason != "blocked" || e.Why == nil || e.Why.Activity != nil ||
		e.Why.Reports == nil || e.Why.Reports.Blocked != 3 || e.Why.Reports.Networks != 3 || len(e.Why.Reports.Top) != 3 || e.Why.Reports.Top[0].Name != "MTS RUS" {
		t.Fatalf("auto-events: %s", body)
	}
	resp, body = h.do(http.MethodGet, api+"/nodes/"+node+"/device-reports?range=1h", nil, nil)
	type counts struct {
		OK      int64 `json:"ok"`
		Failed  int64 `json:"failed"`
		Blocked int64 `json:"blocked"`
		Timeout int64 `json:"timeout"`
		AvgMs   int64 `json:"avg_ms"`
	}
	var view struct {
		On       bool `json:"on"`
		Inbounds []struct {
			ID       int64  `json:"id"`
			Counts   counts `json:"counts"`
			Networks []struct {
				Operator string `json:"operator"`
				Name     string `json:"name"`
				Region   string `json:"region"`
				Counts   counts `json:"counts"`
			} `json:"networks"`
		} `json:"inbounds"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &view) != nil || !view.On || len(view.Inbounds) != 4 {
		t.Fatalf("device-reports: %d %s", resp.StatusCode, body)
	}
	for _, x := range view.Inbounds {
		switch {
		case x.ID == xhttp.ID:
			if x.Counts != (counts{Failed: 6, Blocked: 6, Timeout: 6}) || len(x.Networks) != 3 || x.Networks[0].Name != "MTS RUS" || x.Networks[1].Name != "MegaFon" ||
				x.Networks[2].Region != "RU-SPE" || x.Networks[0].Counts.Blocked != 2 || x.Networks[2].Counts.Blocked != 2 {
				t.Fatalf("XHTTP: %s", body)
			}
		case x.Counts != (counts{OK: 7, AvgMs: 120}):
			// MTS reported three times, MegaFon and Beeline twice.
			t.Fatalf("inbound %d: %s", x.ID, body)
		}
	}
	resp, body = h.do(http.MethodGet, api+"/inbounds", nil, nil)
	var list []struct {
		ID   int64 `json:"id"`
		Auto struct {
			Last *struct {
				Why *struct {
					Reports *struct {
						Blocked int `json:"blocked"`
					} `json:"reports"`
				} `json:"why"`
			} `json:"last"`
		} `json:"auto"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &list) != nil {
		t.Fatalf("inbounds: %d %s", resp.StatusCode, body)
	}
	for _, x := range list {
		if x.ID == xhttp.ID && (x.Auto.Last == nil || x.Auto.Last.Why == nil || x.Auto.Last.Why.Reports == nil || x.Auto.Last.Why.Reports.Blocked != 3) {
			t.Fatalf("the protocol's last change: %s", body)
		}
	}

	// Switched off, the endpoint is an unknown path, as it is for whatever is not the app.
	if resp, body := post(beeline, "Mozilla/5.0"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("no app: %d %s", resp.StatusCode, body)
	}
	csrf := map[string]string{"X-CSRF-Token": h.csrf}
	if resp, body := h.do(http.MethodPatch, api+"/settings", map[string]any{"device_reports": false}, csrf); resp.StatusCode != http.StatusOK {
		t.Fatalf("switch off: %d %s", resp.StatusCode, body)
	}
	h.advance(devreport.Bucket)
	if resp, body := post(beeline, "mikan/1.4.0"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("switched off: %d %s", resp.StatusCode, body)
	}
	if resp, body := h.do(http.MethodGet, api+"/nodes/"+node+"/device-reports", nil, nil); resp.StatusCode != http.StatusOK || json.Unmarshal(body, &view) != nil || view.On {
		t.Fatalf("device-reports switched off: %d %s", resp.StatusCode, body)
	}
}
