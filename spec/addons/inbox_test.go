package addonspec

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// specLane is a row of the lanes table of §12.3, which inbox.yaml must keep.
type specLane struct {
	inFlight                 int
	deadlineMin, deadlineMax int
	leaseMS                  int
	kinds                    []string
}

var specLanes = map[string]specLane{
	"interactive": {32, 300, 15000, 0, []string{"bot.command", "bot.callback", "bot.start", "bot.text", "bot.miniapp", "ui.rpc", "route.request", "hook"}},
	"events":      {100, 0, 0, 60000, []string{"event", "bot.notice", "gap"}},
	"jobs":        {4, 1000, 900000, 0, []string{"job", "notify"}},
	// settings.changed is the one kind inbox.yaml adds to the table.
	"control":  {1, 10000, 60000, 0, []string{"configure", "check", "settings.changed", "grant.changed", "lifecycle.migrate", "stop"}},
	"payments": {16, 1000, 40000, 0, []string{"payment.check", "payment.invoice", "payment.status", "payment.webhook", "payment.refund"}},
}

// The lanes, their limits, deadlines and kinds are those of §12.3; a change here is a change
// of the protocol and goes through the spec first.
func TestInboxLanesMatchSpec(t *testing.T) {
	in := load(t).Inbox
	if !slices.Equal(slices.Sorted(slices.Values(in.Lanes.Keys)), []string{"control", "events", "interactive", "jobs", "payments"}) {
		t.Fatalf("lanes %v", in.Lanes.Keys)
	}
	for _, name := range in.Lanes.Keys {
		l, want := in.Lanes.Items[name], specLanes[name]
		if l.InFlight != want.inFlight || l.DeadlineMS.Min != want.deadlineMin || l.DeadlineMS.Max != want.deadlineMax || l.LeaseMS != want.leaseMS {
			t.Errorf("lane %s: in_flight %d, deadline %v, lease %d; §12.3 has %+v", name, l.InFlight, l.DeadlineMS, l.LeaseMS, want)
		}
		var kinds []string
		for _, k := range in.Kinds.Keys {
			if in.Kinds.Items[k].Lane == name {
				kinds = append(kinds, k)
			}
		}
		if !slices.Equal(slices.Sorted(slices.Values(kinds)), slices.Sorted(slices.Values(want.kinds))) {
			t.Errorf("lane %s: kinds %v, want %v", name, kinds, want.kinds)
		}
		wantID := InboxIDString
		if name == "events" {
			wantID = InboxIDInteger
		}
		if l.ID != wantID || l.Ack != (name == "events") {
			t.Errorf("lane %s: id %s, ack %t: events has integer ids and ack, the other lanes string ids", name, l.ID, l.Ack)
		}
		if l.Extend != (l.ExtendMaxMS > 0) {
			t.Errorf("lane %s: extend %t with extend_max_ms %d", name, l.Extend, l.ExtendMaxMS)
		}
	}
}

// Each kind comes from a point of points.yaml or an entry of events.yaml, and opens in the
// phase of what brings it; a kind of neither is the protocol's own and goes in control.
func TestInboxKindsComeFromTheContract(t *testing.T) {
	c := load(t)
	for _, name := range c.Inbox.Kinds.Keys {
		k, w := c.Inbox.Kinds.Items[name], "inbox.yaml kinds."+name
		lane, ok := c.Inbox.Lanes.Get(k.Lane)
		if !ok {
			t.Errorf("%s: lane %q", w, k.Lane)
			continue
		}
		if k.Phase < lane.Phase || len(k.Title["ru"]) == 0 || len(k.Title["en"]) == 0 {
			t.Errorf("%s: phase %d below lane %s's %d, or no title", w, k.Phase, k.Lane, lane.Phase)
		}
		if k.DeadlineMS != nil && (k.DeadlineMS.Min < lane.DeadlineMS.Min || k.DeadlineMS.Max > lane.DeadlineMS.Max) {
			t.Errorf("%s: deadline %v outside lane's %v", w, *k.DeadlineMS, lane.DeadlineMS)
		}
		checkKindSource(t, c, w, k)
	}
}

func checkKindSource(t *testing.T, c *Contract, w string, k InboxKind) {
	t.Helper()
	if k.Point != "" {
		p, ok := c.Points.Points.Get(k.Point)
		if !ok {
			t.Errorf("%s: point %q is not in points.yaml", w, k.Point)
			return
		}
		if _, isPart := p.Parts.Get(k.Part); k.Part != "" && !isPart {
			t.Errorf("%s: part %q is not a part of %s", w, k.Part, k.Point)
		}
		if want := kindPhase(p, k.Part); k.Phase != want {
			t.Errorf("%s: phase %d, point %s opens in %d", w, k.Phase, k.Point, want)
		}
	}
	switch {
	case k.Event == NoticesEvent:
		var notices struct {
			ItemKind string `yaml:"item_kind"`
			Lane     string `yaml:"lane"`
		}
		if err := decodeNotices(c, &notices); err != nil || notices.Lane != k.Lane {
			t.Errorf("%s: events.yaml notices go to lane %q (%v)", w, notices.Lane, err)
		}
	case k.Event != "":
		if _, ok := c.Events.Events.Get(k.Event); !ok {
			t.Errorf("%s: event %q is not in events.yaml", w, k.Event)
		}
	case k.Point == "" && k.Lane != "control":
		t.Errorf("%s: a kind of no point and no event is the protocol's own and goes in control", w)
	}
}

// decodeNotices reads the fields of events.yaml notices the inbox relies on.
func decodeNotices(c *Contract, out any) error {
	raw, err := yaml.Marshal(&c.Events.Notices)
	if err != nil {
		return err
	}
	return yaml.Unmarshal(raw, out)
}

// kindPhase is when a kind first comes: the phase of the part that brings it, or, for a point
// that opens by tier, its earliest phase, as the kind comes once any tier has the point.
func kindPhase(p Point, part string) int {
	if v, ok := p.Phase.Of(part); ok {
		return v
	}
	return p.Phase.Values()[0]
}

// The payments lane is payment.provider's: its kinds are the point's items, its deadline the
// point's deadline_s.
func TestInboxPaymentsMatchPoint(t *testing.T) {
	c := load(t)
	lane, _ := c.Inbox.Lanes.Get("payments")
	p, ok := c.Points.Points.Get(lane.Point)
	if !ok || p.Lane != "payments" || p.DeadlineS*1000 != lane.DeadlineMS.Max {
		t.Fatalf("lane payments: point %q with lane %q and deadline_s %d", lane.Point, p.Lane, p.DeadlineS)
	}
	var kinds []string
	for _, name := range c.Inbox.Kinds.Keys {
		if c.Inbox.Kinds.Items[name].Lane == "payments" {
			kinds = append(kinds, name)
		}
	}
	if !slices.Equal(kinds, p.Items) {
		t.Errorf("payments kinds %v, payment.provider items %v", kinds, p.Items)
	}
}

// A poll's order names every lane once; the limits of a poll and of texts are sane.
func TestInboxPollAndTexts(t *testing.T) {
	in := load(t).Inbox
	if !slices.Equal(slices.Sorted(slices.Values(in.Poll.Order)), slices.Sorted(slices.Values(in.Lanes.Keys))) || in.Poll.Order[0] != "control" {
		t.Errorf("poll order %v: every lane once, control first", in.Poll.Order)
	}
	if in.Poll.Max.Min != 1 || in.Poll.Max.Max != 100 || in.Poll.WaitMS.Max != 25000 || in.Poll.PendingMax != 8 {
		t.Errorf("poll %+v", in.Poll)
	}
	if _, err := regexp.Compile(in.Problems.Code); err != nil || in.Problems.Max <= 0 || in.Problems.MessageMax <= 0 ||
		in.Problems.Note["ru"] == "" || in.Problems.Note["en"] == "" {
		t.Errorf("problems %+v (%v)", in.Problems, err)
	}
	if in.Lease.Prefix != "l_" || in.Lease.Bits < 128 {
		t.Errorf("lease %+v", in.Lease)
	}
	for _, field := range []string{"id", "lease", "lane", "kind", "deadline_ms", "ctx", "body"} {
		if _, ok := in.Item.Get(field); !ok {
			t.Errorf("item: no %s", field)
		}
	}
}

// The refusals of the inbox are codes of errors.yaml with the statuses the protocol's texts
// name, and problems_invalid gives the limits of problems: a limit changed in inbox.yaml alone
// would show authors the old number.
func TestInboxRefusals(t *testing.T) {
	c := load(t)
	for code, status := range map[string]int{"lease_unknown": 404, "lease_not_extendable": 409, "problems_invalid": 422, "addon_unavailable": 503} {
		if e, ok := c.Errors.Errors.Get(code); !ok || e.Status != status {
			t.Errorf("errors.yaml %s: status %d, want %d", code, e.Status, status)
		}
	}
	e, _ := c.Errors.Errors.Get("problems_invalid")
	for _, lang := range []string{"ru", "en"} {
		for _, n := range []int{c.Inbox.Problems.Max, c.Inbox.Problems.MessageMax} {
			if !strings.Contains(e.Hint[lang], strconv.Itoa(n)) {
				t.Errorf("problems_invalid %s hint %q has no %d", lang, e.Hint[lang], n)
			}
		}
	}
}
