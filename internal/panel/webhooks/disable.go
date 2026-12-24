package webhooks

import (
	"context"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"mikan/internal/netaddr"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/db"
)

// ReasonAddonStopped is why the panel turns an endpoint off itself (disabled_reason): it goes to an
// addon the update to v3 stopped, and any program of the server may listen there by now (spec §16.5).
const ReasonAddonStopped = "addon_stopped"

// lookupTimeout bounds the lookup of one name.
const lookupTimeout = 2 * time.Second

// Target is where a stopped addon answered: Net, the network the addons were in, whatever the port,
// or Addr, the address one was published at. IID is the addon, "" for a network of many.
type Target struct {
	Net  netip.Prefix
	Addr netip.AddrPort
	IID  string
}

// has says whether a delivery to a goes to the target. The server's loopback addresses are one: a
// name such as localhost leads to any of them.
func (t Target) has(a netip.AddrPort) bool {
	if t.Net.Contains(a.Addr()) {
		return true
	}
	at := netaddr.Unwrap(t.Addr.Addr())
	return t.Addr.Port() == a.Port() && (at == a.Addr() || at.IsLoopback() && a.Addr().IsLoopback())
}

// Disabled is what DisableTargets leaves for the admin to read. Off are the endpoints that are off
// because of a stopped addon, those of an earlier call among them: a caller that stopped halfway
// calls again and has them all. Unresolved are on as they were: the name did not resolve, so nobody
// knows where they go.
type Disabled struct {
	Off        []Named
	Unresolved []Named
}

// Named is an endpoint as the outcome names it: the host without the path, which may hold a token.
type Named struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Host string `json:"host"`
	IID  string `json:"iid,omitempty"`
}

func named(ep db.WebhookEndpoint) Named {
	return Named{ID: ep.ID, Name: ep.Name, Host: Host(ep.Url), IID: ep.DisabledIid}
}

// DisableTargets turns off the endpoints whose deliveries go to one of targets, says why in their
// rows and in the journal, and leaves their cursors where they are. One the admin had turned off
// himself is not touched, nor is one of before, which an earlier call has turned off: it is on by his word
// since. Names are looked up first, outside the transaction.
func (s *Service) DisableTargets(ctx context.Context, targets []Target, before []int64) (Disabled, error) {
	var out Disabled
	rows, err := s.d.Store.Q.ListWebhooks(ctx)
	if err != nil {
		return out, err
	}
	rows = slices.DeleteFunc(rows, func(ep db.WebhookEndpoint) bool { return slices.Contains(before, ep.ID) })
	hit := db.DisableWebhooksParams{Reason: ReasonAddonStopped}
	for i, w := range s.whereTo(ctx, rows) {
		if w.unknown {
			out.Unresolved = append(out.Unresolved, named(rows[i]))
		} else if t, ok := w.first(targets); ok {
			hit.Ids, hit.Urls, hit.Iids = append(hit.Ids, rows[i].ID), append(hit.Urls, rows[i].Url), append(hit.Iids, t.IID)
		}
	}
	if err := ctx.Err(); err != nil {
		return Disabled{}, err // names nobody waited for are not names that do not resolve
	}
	err = s.d.Store.Tx(ctx, func(q *db.Queries) error {
		out.Off = nil
		if err := s.disable(ctx, q, hit); err != nil {
			return err
		}
		rows, err := q.ListWebhooks(ctx)
		for _, ep := range rows {
			if ep.DisabledReason == ReasonAddonStopped {
				out.Off = append(out.Off, named(ep))
			}
		}
		return err
	})
	if err != nil {
		return Disabled{}, err
	}
	return out, nil
}

func (s *Service) disable(ctx context.Context, q *db.Queries, hit db.DisableWebhooksParams) error {
	if len(hit.Ids) == 0 {
		return nil
	}
	off, err := q.DisableWebhooks(ctx, hit)
	if err != nil {
		return err
	}
	lines := make(map[string]any, len(off))
	for _, ep := range off {
		lines[strconv.FormatInt(ep.ID, 10)] = map[string]any{"host": Host(ep.Url), "reason": ep.DisabledReason, "iid": ep.DisabledIid}
	}
	return audit.WriteTargets(ctx, q, s.d.Now(), audit.Entry{Action: "webhook.disabled", TargetType: "webhook"}, lines)
}

// destination is where the deliveries of an endpoint go. unknown: its name did not resolve.
type destination struct {
	addrs   []netip.AddrPort
	unknown bool
}

// first is the first of targets a delivery may go to: a name may lead to several addresses, and a
// delivery takes any of them.
func (d destination) first(targets []Target) (Target, bool) {
	for _, t := range targets {
		for _, a := range d.addrs {
			if t.has(a) {
				return t, true
			}
		}
	}
	return Target{}, false
}

// whereTo finds where each of the endpoints that are on goes, the names all at once: there are at
// most MaxEndpoints.
func (s *Service) whereTo(ctx context.Context, rows []db.WebhookEndpoint) []destination {
	out := make([]destination, len(rows))
	var wg sync.WaitGroup
	for i, ep := range rows {
		if ep.Enabled {
			wg.Go(func() { out[i] = s.destination(ctx, ep) })
		}
	}
	wg.Wait()
	return out
}

func (s *Service) destination(ctx context.Context, ep db.WebhookEndpoint) destination {
	u, err := url.Parse(ep.Url)
	if err != nil {
		return destination{} // no delivery is made to it either
	}
	port, host := portOf(u), u.Hostname()
	if a, err := netip.ParseAddr(host); err == nil {
		return destination{addrs: []netip.AddrPort{netip.AddrPortFrom(netaddr.Unwrap(a), port)}}
	}
	if !ep.AllowLocal {
		return destination{} // whatever it leads to, a delivery to a local address is refused
	}
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	addrs, err := s.resolve(ctx, host)
	if err != nil || len(addrs) == 0 {
		return destination{unknown: true}
	}
	d := destination{addrs: make([]netip.AddrPort, len(addrs))}
	for i, a := range addrs {
		d.addrs[i] = netip.AddrPortFrom(netaddr.Unwrap(a), port)
	}
	return d
}

// portOf is the port a request to u goes to.
func portOf(u *url.URL) uint16 {
	if n, err := strconv.ParseUint(u.Port(), 10, 16); err == nil {
		return uint16(n)
	}
	if u.Scheme == "https" {
		return 443
	}
	return 80
}
