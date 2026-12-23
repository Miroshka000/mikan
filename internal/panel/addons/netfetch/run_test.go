package netfetch

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/egresslog"
	"mikan/internal/panel/addons/spec"
)

// ledger is the journal with the budget in memory.
type ledger struct {
	mu      sync.Mutex
	spent   bool // the budget is used up
	claims  []egresslog.Claim
	settled []egresslog.Fetch
	refused []egresslog.Fetch
}

func (l *ledger) Reserve(ctx context.Context, c egresslog.Claim) (egresslog.Reservation, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.claims = append(l.claims, c)
	return egresslog.Reservation{}, !l.spent, ctx.Err()
}

func (l *ledger) Settle(ctx context.Context, _ egresslog.Reservation, f egresslog.Fetch) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.settled = append(l.settled, f)
	return ctx.Err()
}

func (l *ledger) RecordFetch(ctx context.Context, _ string, f egresslog.Fetch) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refused = append(l.refused, f)
	return ctx.Err()
}

const dayOfTests = 1 << 30

// newRunner lets crm and shop out to h by both names of the tests, one of them by a mask, at noon.
func newRunner(t *testing.T, h *host, l *ledger) *Runner {
	t.Helper()
	resolve(t, apiHost, otherHost)
	rules := []egress.Rule{{Host: apiHost, Ports: []int{int(h.port)}}, {Host: "*.example.com", Ports: []int{int(h.port)}}}
	policy, err := egress.NewPolicy(egress.Doc{Format: egress.PolicyFormat, Seq: 1, Closed: egress.Closed{Panel: []string{"panel.example.com"}},
		Installs: []egress.Installation{{IID: "crm", Rules: rules, Budget: egress.Budget{Limit: dayOfTests}}, {IID: "shop", Rules: rules}}}, netip.Prefix{})
	if err != nil {
		t.Fatal(err)
	}
	local := egress.NewLocal(egress.Options{Allowed: func(a netip.Addr) bool { return a.IsLoopback() }})
	return NewRunner(Options{Policy: func(context.Context, string) *egress.Policy { return policy }, Local: local, Names: egress.NewNames(egress.NamesOptions{}),
		Journal: l, Client: Client{Roots: h.roots}, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC) }})
}

// Each request is in the journal once: one that went out with what it carried, whatever the host said,
// and one that did not with why. The budget is asked for the most a request may cost.
func TestEachRequestIsWrittenDownOnce(t *testing.T) {
	h := newHost(t, answering(200, "", "hello"))
	secrets := vault{"key": ref("a-long-secret", manifest.Inject{Header: "X-Key"})}
	for _, c := range []struct {
		name    string
		iid     string
		request Request
		spent   bool
		code    addonauth.Code
		went    bool
		want    egresslog.Fetch // but for the bytes
	}{
		{name: "an answer", iid: "crm", request: Request{Method: "GET", URL: h.at(apiHost, "/"), Secrets: []string{"key"}}, went: true,
			want: egresslog.Fetch{Host: apiHost, WithSecret: true}},
		{name: "a host of a mask", iid: "crm", request: Request{Method: "GET", URL: h.at(otherHost, "/")}, went: true,
			want: egresslog.Fetch{Host: otherHost, Mask: "*.example.com"}},
		{name: "a host that is not there", iid: "crm", request: Request{Method: "GET", URL: h.at("gone.example.com", "/")}, went: true,
			code: addonauth.CodeFetchFailed, want: egresslog.Fetch{Host: "gone.example.com", Mask: "*.example.com", Result: egress.CodeDNS}},
		{name: "a host off the list", iid: "crm", request: Request{Method: "GET", URL: h.at("example.org", "/")},
			code: addonauth.CodeEgressDenied, want: egresslog.Fetch{Host: "example.org", Result: egress.CodeHost}},
		{name: "the panel", iid: "crm", request: Request{Method: "GET", URL: h.at("panel.example.com", "/")},
			code: addonauth.CodeEgressDenied, want: egresslog.Fetch{Host: "panel.example.com", Mask: "*.example.com", Result: egress.CodePanel}},
		{name: "nobody of the policy", iid: "gone", request: Request{Method: "GET", URL: h.at(apiHost, "/")},
			code: addonauth.CodeEgressDenied, want: egresslog.Fetch{Host: apiHost, Result: egress.CodeHost}},
		{name: "a used-up budget", iid: "crm", request: Request{Method: "GET", URL: h.at(apiHost, "/"), Secrets: []string{"key"}}, spent: true,
			code: addonauth.CodeBudgetExhausted, want: egresslog.Fetch{Host: apiHost, Result: egress.CodeBudget}},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := &ledger{spent: c.spent}
			_, err := newRunner(t, h, l).Fetch(t.Context(), c.iid, &c.request, secrets)
			if c.code == "" && err != nil || c.code != "" && refusal(t, err).Code != c.code {
				t.Fatalf("%v, want %q", err, c.code)
			}
			rows, none := l.refused, l.settled
			if c.went {
				rows, none = none, rows
			}
			if len(rows) != 1 || len(none) != 0 {
				t.Fatalf("settled %+v, refused %+v", l.settled, l.refused)
			}
			got := rows[0]
			if carried := got.Up > 0 && got.Down > 0; carried != (c.code == "") {
				t.Errorf("%d bytes up, %d down", got.Up, got.Down)
			}
			c.want.Port, got.Up, got.Down = int(h.port), 0, 0
			if got != c.want {
				t.Errorf("the row %+v, want %+v", got, c.want)
			}
			if (c.went || c.spent) && (len(l.claims) != 1 || l.claims[0].Limit != dayOfTests || l.claims[0].Bytes <= egress.FetchResponseMaxBytes) {
				t.Errorf("the budget was asked %+v", l.claims)
			}
			if e := (*Error)(nil); c.spent && (!errors.As(err, &e) || e.Value != spec.BudgetEgress || e.Wait != 12*time.Hour) {
				t.Errorf("the refusal %+v", err)
			}
		})
	}
}

// A request that is of no host, a wrong field or a secret there is not, leaves no row.
func TestARefusalOfTheRequestHasNoRow(t *testing.T) {
	h, l := newHost(t, answering(200, "", "")), &ledger{}
	r := newRunner(t, h, l)
	for name, req := range map[string]Request{
		"a method":    {Method: "TRACE", URL: h.at(apiHost, "/")},
		"plain http":  {Method: "GET", URL: "http://" + apiHost + "/"},
		"no secret":   {Method: "GET", URL: h.at(apiHost, "/"), Secrets: []string{"none"}},
		"not entered": {Method: "GET", URL: h.at(apiHost, "/"), Secrets: []string{"reenter"}},
	} {
		if _, err := r.Fetch(t.Context(), "crm", &req, vault{"reenter": Secret{}}); err == nil {
			t.Errorf("%s: let through", name)
		}
	}
	h.gotNothing(t)
	if len(l.claims)+len(l.settled)+len(l.refused) != 0 {
		t.Errorf("the journal has %+v", l)
	}
}

// slowHost answers once the test ends or lets it.
func slowHost(t *testing.T) (h *host, release func()) {
	t.Helper()
	open := make(chan struct{})
	release = sync.OnceFunc(func() { close(open) })
	h = newHost(t, func(r string) string { <-open; return answering(200, "", "late")(r) })
	t.Cleanup(release)
	return h, release
}

// An installation that is suspended loses its requests on their way within a second, with
// grant_suspended; those of another go on, and the places are free again.
func TestSuspensionEndsTheRequestsOnTheirWay(t *testing.T) {
	h, release := slowHost(t)
	l := &ledger{}
	r := newRunner(t, h, l)
	fetch := func(iid string) chan error {
		ended := make(chan error, 1)
		go func() {
			_, err := r.Fetch(context.Background(), iid, &Request{Method: "GET", URL: h.at(apiHost, "/")}, vault{})
			ended <- err
		}()
		h.request(t)
		return ended
	}
	mine, other := fetch("crm"), fetch("shop")
	at := time.Now()
	r.Cancel("crm")
	select {
	case err := <-mine:
		if took := time.Since(at); refusal(t, err).Code != addonauth.CodeGrantSuspended || took > time.Second {
			t.Errorf("%v after %s", err, took)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request goes on")
	}
	release()
	if err := <-other; err != nil {
		t.Errorf("the request of another: %v", err)
	}
	if len(l.settled) != 2 || r.flights.total != 0 || len(r.flights.byIID) != 0 {
		t.Errorf("%d settled, %d on their way", len(l.settled), r.flights.total)
	}
}

// The ninth request of an installation at once and the sixty-fifth of the panel are refused, and each
// has a place again as soon as one is over.
func TestRequestsAtOnce(t *testing.T) {
	r := &Runner{}
	enter := func(iid string) func() {
		t.Helper()
		_, leave, ok := r.flights.enter(t.Context(), iid)
		if !ok {
			t.Fatalf("%s has no place, %d on their way", iid, r.flights.total)
		}
		return leave
	}
	full := func(iid string) {
		t.Helper()
		_, err := r.Fetch(t.Context(), iid, &Request{}, nil)
		if e := refusal(t, err); e.Code != addonauth.CodeRateLimited || e.Value != egress.FetchLimit || e.Wait <= 0 {
			t.Errorf("%+v", e)
		}
	}
	var leaves []func()
	for i := range egress.FetchesPerPanel {
		leaves = append(leaves, enter("i"+strconv.Itoa(i/egress.FetchesPerInstall)))
	}
	full("late")
	leaves[0]()
	enter("late")()
	leaves = slices.Delete(leaves, 0, 1)
	full("i1")
	for _, leave := range leaves {
		leave()
	}
	if r.flights.total != 0 || len(r.flights.byIID) != 0 {
		t.Errorf("%d are left", r.flights.total)
	}
}
