package v3migrate

import (
	"net/netip"
	"testing"
)

// The keys last used from the server itself or the network of the old containers are listed for the
// admin to look at, with nothing he must decide: never the key of mikan-sub, one that has expired, one
// already found in the data of an addon, or any at all on a server that ran mikan's own addons alone.
func TestKeysByAddress(t *testing.T) {
	nets := []netip.Prefix{netip.MustParsePrefix("172.30.0.0/24"), netip.MustParsePrefix("fd00:30::/64")}
	own := []netip.Addr{netip.MustParseAddr("203.0.113.9"), netip.MustParseAddr("::ffff:203.0.113.10")}
	w := newScanWorld(t)
	for name, lastIP := range map[string]string{
		"a loopback": "127.0.0.1", "b loopback v6": "::1", "c mapped": "::ffff:127.0.0.1", "d bridge": "172.30.0.5", "e bridge v6": "fd00:30::5",
		"f own": "203.0.113.9", "g own": "203.0.113.10",
		"x elsewhere": "198.51.100.7", "x next to the bridge": "172.30.1.5", "x never used": "", "x no address": "@",
	} {
		w.apiKey(name, "read", lastIP)
	}
	w.apiKey("x mikan-sub", "subscription", "127.0.0.1")
	w.apiKey("x expired", "full", "127.0.0.1")
	w.exec(`UPDATE api_keys SET expires_at = $1 WHERE name = 'x expired'`, w.now.Unix())
	w.exec(`INSERT INTO addon_found_credentials (iid, source, kind, key_prefix, key_name, api_key_id, count, decision, found_at)
		SELECT 'subs-bot', 'kv', 'api_key', prefix, name, id, 1, 'pending', 1 FROM api_keys WHERE name = 'g own'`)
	list := func() []string {
		t.Helper()
		if err := w.KeysByAddress(t.Context(), nets, own); err != nil {
			t.Fatal(err)
		}
		return w.lines(`SELECT concat_ws('|', iid, kind, key_name, key_scope, api_key_id IS NOT NULL, count, '"' || decision || '"')
			FROM addon_found_credentials WHERE source = 'address' ORDER BY key_name`)
	}

	w.moves("telegram")
	w.installed("telegram", "official", 2)
	w.want("the keys with mikan's own addons alone", list())
	w.moves("subs-bot")
	w.installed("subs-bot", "community", 2)
	want := []string{
		`|api_key|a loopback|read|t|1|""`, `|api_key|b loopback v6|read|t|1|""`, `|api_key|c mapped|read|t|1|""`,
		`|api_key|d bridge|read|t|1|""`, `|api_key|e bridge v6|read|t|1|""`, `|api_key|f own|read|t|1|""`,
	}
	w.want("the keys", list(), want...)
	w.want("the keys a second time", list(), want...)
	w.want("the journal", w.journal(), `credential.found|{"kinds":{"api_key":6},"source":"address"}`)
}
