package webhooks

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mikan/internal/panel/events"
	"mikan/internal/panel/store/db"
)

// stopped are the addons the tests stop: one published at a port of the server, two at the ports an
// address without one means, and the network they were in.
var stopped = []Target{
	{Addr: netip.MustParseAddrPort("127.0.0.1:45618"), IID: "acme"},
	{Addr: netip.MustParseAddrPort("127.0.0.1:80"), IID: "plain"},
	{Addr: netip.MustParseAddrPort("127.0.0.1:443"), IID: "secure"},
	{Net: netip.MustParsePrefix("172.18.0.0/16")},
}

// names stands in for DNS: what it does not hold does not resolve.
func (w *world) names(m map[string]string) {
	w.s.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		var out []netip.Addr
		for a := range strings.FieldsSeq(m[host]) {
			out = append(out, netip.MustParseAddr(a))
		}
		if len(out) == 0 {
			return nil, errors.New("no such host")
		}
		return out, nil
	}
}

func (w *world) to(url string) db.WebhookEndpoint {
	w.t.Helper()
	return w.endpointIn(Input{Name: url, URL: url, Enabled: true, AllowLocal: true})
}

func (w *world) disable(before ...int64) Disabled {
	w.t.Helper()
	got, err := w.s.DisableTargets(context.Background(), stopped, before)
	if err != nil {
		w.t.Fatal(err)
	}
	return got
}

// disabledLines are the journal's lines of endpoints the panel turned off: the details by the id.
func (w *world) disabledLines() map[string]string {
	w.t.Helper()
	rows, err := w.st.Q.ListAudit(context.Background(), db.ListAuditParams{BeforeID: 1 << 62, Lim: 100})
	if err != nil {
		w.t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range rows {
		if r.Action != "webhook.disabled" {
			continue
		}
		if _, twice := out[r.TargetID.String]; twice || r.TargetType.String != "webhook" || r.AdminID.Valid {
			w.t.Errorf("line %+v", r)
		}
		out[r.TargetID.String] = r.Details.String
	}
	return out
}

// An endpoint is turned off when a delivery to it would go where a stopped addon answered, by
// whatever name, and no other is.
func TestDisableTargets(t *testing.T) {
	w := newWorld(t)
	w.names(map[string]string{"localhost": "127.0.0.1 ::1", "bot.lan": "127.0.0.1", "two.lan": "192.168.1.5 172.18.0.9", "n8n.lan": "192.168.1.5"})
	const stays = "stays"
	want := map[int64]string{}
	for url, iid := range map[string]string{
		"http://127.0.0.1:45618/hook/TOKEN": "acme",
		"http://localhost:45618/x":          "acme",
		"http://[::1]:45618/x":              "acme",
		"http://[::ffff:127.0.0.1]:45618/x": "acme",
		"http://bot.lan:45618/x":            "acme",
		"http://127.0.0.1/x":                "plain",
		"https://localhost/x":               "secure",
		"http://172.18.0.7:9000/x":          "",
		"http://two.lan:9000/x":             "",
		"http://127.0.0.1:45619/x":          stays, // a program of the admin's own
		"http://bot.lan:45619/x":            stays,
		"http://192.168.1.5:45618/x":        stays,
		"http://n8n.lan:45618/x":            stays,
		"https://93.184.215.14:45618/x":     stays,
	} {
		want[w.to(url).ID] = iid
	}
	silent := w.to("http://silent.lan:45618/TOKEN")
	want[silent.ID] = stays

	got := w.disable()
	off := map[int64]string{}
	for _, n := range got.Off {
		off[n.ID] = n.IID
	}
	lines := w.disabledLines()
	for id, iid := range want {
		ep := w.get(id)
		line, written := lines[strconv.FormatInt(id, 10)]
		if iid == stays {
			if _, told := off[id]; told || written || !ep.Enabled || ep.DisabledReason != "" || ep.DisabledIid != "" {
				t.Errorf("%s: turned off", ep.Name)
			}
			continue
		}
		if ep.Enabled || ep.DisabledReason != ReasonAddonStopped || ep.DisabledIid != iid {
			t.Errorf("%s: enabled %v, %q of %q, want off because of %q", ep.Name, ep.Enabled, ep.DisabledReason, ep.DisabledIid, iid)
		}
		if told, ok := off[id]; !ok || told != iid {
			t.Errorf("%s: the outcome says %q, %v", ep.Name, told, ok)
		}
		if !strings.Contains(line, `"host": "`+Host(ep.Url)+`"`) && !strings.Contains(line, `"host":"`+Host(ep.Url)+`"`) || strings.Contains(line, "TOKEN") {
			t.Errorf("%s: the journal says %q", ep.Name, line)
		}
	}
	if len(got.Unresolved) != 1 || got.Unresolved[0] != (Named{ID: silent.ID, Name: silent.Name, Host: "silent.lan:45618"}) {
		t.Errorf("unresolved %+v", got.Unresolved)
	}

	// Again: nothing changes, and the outcome is whole.
	if again := w.disable(); !slices.Equal(again.Off, got.Off) || len(w.disabledLines()) != len(got.Off) {
		t.Errorf("again %+v, before %+v", again, got)
	}
}

// What the admin had turned off stays his, with no reason of the panel's; only names an endpoint may
// follow to a local address are looked up.
func TestDisableTargetsLeavesTheRest(t *testing.T) {
	w := newWorld(t)
	w.names(nil)
	his := w.endpointIn(Input{Name: "off", URL: "http://127.0.0.1:45618/x", AllowLocal: true})
	w.endpointIn(Input{Name: "public", URL: "https://hooks.example.com/x", Enabled: true})
	if got := w.disable(); len(got.Off)+len(got.Unresolved) != 0 {
		t.Errorf("got %+v", got)
	}
	if ep := w.get(his.ID); ep.DisabledReason != "" || ep.DisabledIid != "" {
		t.Errorf("the admin's own has a reason: %+v", ep)
	}
}

// An endpoint changed while its name was looked up is judged by nobody: it stays as the admin left it.
func TestDisableTargetsSparesOneSentElsewhere(t *testing.T) {
	w := newWorld(t)
	ep := w.to("http://bot.lan:45618/x")
	moved := "http://127.0.0.1:9000/x"
	w.s.resolve = func(ctx context.Context, _ string) ([]netip.Addr, error) {
		_, err := w.s.Update(ctx, ep.ID, Patch{URL: &moved})
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, err
	}
	if got := w.disable(); len(got.Off) != 0 || !w.get(ep.ID).Enabled {
		t.Errorf("turned off by an address it had: %+v", got)
	}
}

// A panel that stops during the lookups changes nothing and says so.
func TestDisableTargetsStops(t *testing.T) {
	w := newWorld(t)
	near, far := w.to("http://127.0.0.1:45618/x"), w.to("http://bot.lan:45618/x")
	ctx, cancel := context.WithCancel(context.Background())
	w.s.resolve = func(ctx context.Context, _ string) ([]netip.Addr, error) {
		cancel()
		return nil, ctx.Err()
	}
	if got, err := w.s.DisableTargets(ctx, stopped, nil); !errors.Is(err, context.Canceled) || len(got.Unresolved) != 0 {
		t.Errorf("got %+v, %v", got, err)
	}
	if !w.get(near.ID).Enabled || !w.get(far.ID).Enabled {
		t.Error("turned off halfway")
	}
}

// One the panel has turned off before is on again by the admin's word: another program answers him there. The
// panel does not argue with him, whatever it is asked to turn off since.
func TestDisableTargetsOnce(t *testing.T) {
	w := newWorld(t)
	w.names(nil)
	his, other := w.to("http://127.0.0.1:45618/his"), w.to("http://172.18.0.9:5678/other")
	w.disable()
	on := true
	if _, err := w.s.Update(context.Background(), his.ID, Patch{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	again := w.disable(his.ID, other.ID)
	if ep := w.get(his.ID); !ep.Enabled || ep.DisabledReason != "" {
		t.Errorf("the admin's own is off again: on %t, %q", ep.Enabled, ep.DisabledReason)
	}
	if len(again.Off) != 1 || again.Off[0].ID != other.ID {
		t.Errorf("off are %+v", again.Off)
	}
	if fresh := w.to("http://127.0.0.1:45618/fresh"); len(w.disable(his.ID, other.ID).Off) != 2 || w.get(fresh.ID).Enabled {
		t.Error("one the panel has not turned off yet is left on")
	}
}

// The reason stays through other changes and goes when the admin turns the endpoint on, which then
// is sent what waited for it.
func TestTurningOnTakesTheReasonAway(t *testing.T) {
	w := newWorld(t)
	ep := w.to("http://127.0.0.1:45618/x")
	w.emit(events.PaymentPaid, 1)
	w.disable()
	name, on := "renamed", true
	kept, err := w.s.Update(context.Background(), ep.ID, Patch{Name: &name})
	if err != nil || kept.Enabled || kept.DisabledReason != ReasonAddonStopped || kept.DisabledIid != "acme" {
		t.Errorf("renamed: %+v, %v", kept, err)
	}
	back, err := w.s.Update(context.Background(), ep.ID, Patch{Enabled: &on})
	if err != nil || !back.Enabled || back.DisabledReason != "" || back.DisabledIid != "" || back.LastID != ep.LastID {
		t.Errorf("turned on: %+v, %v; the cursor was %d", back, err, ep.LastID)
	}
}
