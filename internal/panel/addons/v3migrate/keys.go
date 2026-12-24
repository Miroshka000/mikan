package v3migrate

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"mikan/internal/netaddr"
	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/db"
)

// Where a credential was found: addon_found_credentials.source.
const (
	foundInKV       = "kv"
	foundInSettings = "settings"
	foundByAddress  = "address"
)

// scopeSubscription is of the keys mikan-sub works with (api_keys.scope): no addon was given one
// for its own requests.
const scopeSubscription = "subscription"

// noteFound adds what was taken out of the data of iid to addon_found_credentials, in the
// transaction that takes it out. A live key of the API waits there for the admin's decision.
func noteFound(ctx context.Context, q *db.Queries, iid, source string, removed []credscan.Removed, now int64) error {
	found := db.AddFoundCredentialsParams{Iid: iid, Source: source, Now: now}
	for _, r := range removed {
		found.Kinds = append(found.Kinds, string(r.Kind))
		found.Hashes = append(found.Hashes, r.APIKeyHash)
		found.Counts = append(found.Counts, int64(r.Count))
	}
	return q.AddFoundCredentials(ctx, found)
}

// journalFound writes the line of what was found in the data of iid, or by address with no iid:
// kinds and numbers alone.
func journalFound(ctx context.Context, q *db.Queries, now time.Time, iid, source string, kinds map[string]int64) error {
	line := audit.Entry{Action: "credential.found", Details: map[string]any{"source": source, "kinds": kinds}}
	if iid != "" {
		line.TargetType, line.TargetID = "addon", iid
	}
	return audit.Write(ctx, q, now, line)
}

// KeysByAddress lists the keys of the API that addons may have used, for the admin to look at: last
// used from this server itself, by its loopback or an address of its own, or from nets, the network
// the containers of v2 were in. Such a key may be of the admin's own script, so nothing has to be
// decided on it. Without an addon of a third party there is no list. Called again, it adds the new
// ones.
func (s *Scanner) KeysByAddress(ctx context.Context, nets []netip.Prefix, own []netip.Addr) error {
	if err := s.keysByAddress(ctx, nets, own); err != nil {
		return fmt.Errorf("v3migrate: list the keys used from this server: %w", err)
	}
	return nil
}

func (s *Scanner) keysByAddress(ctx context.Context, nets []netip.Prefix, own []netip.Addr) error {
	had, err := s.st.Q.HadThirdPartyAddon(ctx)
	if err != nil || !had {
		return err
	}
	keys, err := s.st.Q.ListAPIKeys(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	var ids []int64
	for _, k := range keys {
		expired := k.ExpiresAt.Valid && k.ExpiresAt.Int64 <= now.Unix()
		if k.Scope != scopeSubscription && !expired && usedHere(k.LastIp, nets, own) {
			ids = append(ids, k.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return s.st.TxRC(ctx, func(q *db.Queries) error {
		kind := string(credscan.KindAPIKey)
		n, err := q.AddKeysFoundByAddress(ctx, db.AddKeysFoundByAddressParams{Kind: kind, Now: now.Unix(), Ids: ids})
		if err != nil || n == 0 {
			return err
		}
		return journalFound(ctx, q, now, "", foundByAddress, map[string]int64{kind: n})
	})
}

// usedHere: the address a key was last used from, as api_keys keeps it, is the server's own or of
// nets. A key never used has none.
func usedHere(lastIP string, nets []netip.Prefix, own []netip.Addr) bool {
	addr, err := netip.ParseAddr(lastIP)
	if err != nil {
		return false
	}
	addr = netaddr.Unwrap(addr)
	return netaddr.Classify(addr) == netaddr.Loopback ||
		slices.ContainsFunc(nets, func(n netip.Prefix) bool { return n.Contains(addr) }) ||
		slices.ContainsFunc(own, func(a netip.Addr) bool { return netaddr.Unwrap(a) == addr })
}
