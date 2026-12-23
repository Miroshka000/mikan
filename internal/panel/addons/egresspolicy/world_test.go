package egresspolicy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
)

// world is a panel with the host beside it, whose table the tests fill, and the policy of egress in a
// directory of its own.
type world struct {
	t     *testing.T
	st    *store.Store
	host  *v3store.HostTable
	dir   string
	now   time.Time
	names map[string]string // where the names of the nodes lead
	asked []string          // of DNS, one name after another
	log   *bytes.Buffer
	keep  *Keeper
}

var (
	noon   = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	subnet = netip.MustParsePrefix("172.30.0.0/24")
)

const (
	bridgeAddr = "172.30.0.7"
	external   = "127.0.0.1"
	epoch      = 4
)

// panelStore is the one database of the tests, which run one after another.
var panelStore *store.Store

func TestMain(m *testing.M) {
	code, err := runWithStore(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, "egresspolicy tests:", err)
		code = 1
	}
	os.Exit(code)
}

func runWithStore(m *testing.M) (code int, err error) {
	dir, err := os.MkdirTemp("", "egresspolicy")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	if panelStore, err = storetest.Open(context.Background(), dir); err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, panelStore.Close()) }()
	return m.Run(), nil
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, st: panelStore, host: v3store.NewHostTable(), dir: t.TempDir(), now: noon, names: map[string]string{}, log: &bytes.Buffer{}}
	for _, table := range []string{"addon_installs", "addon_manifests", "nodes", "settings"} {
		w.exec(`DELETE FROM ` + table)
	}
	w.restart()
	return w
}

// restart is a new panel by the same database and directory.
func (w *world) restart() {
	w.keep = New(Options{Store: w.st, Host: w.host, Settings: settings.New(w.st.Q), Subnet: subnet, Dir: w.dir, Lookup: w.lookup,
		Log: slog.New(slog.NewTextHandler(w.log, nil)), Now: func() time.Time { return w.now }})
}

func (w *world) lookup(_ context.Context, name string) ([]netip.Addr, error) {
	w.asked = append(w.asked, name)
	addr, ok := w.names[name]
	if !ok {
		return nil, errors.New("no such host")
	}
	return []netip.Addr{netip.MustParseAddr(addr)}, nil
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

// manifest stores the manifest of version of iid, which goes to api.acme.dev and whose form has the
// field crm, with a host of version's own, and gives its hex sha256.
func (w *world) manifest(iid, version string) string {
	w.t.Helper()
	body := []byte(`{"manifest": 3, "ref": "acme/` + iid + `", "version": "` + version + `", "name": {"en": "Subs"}, "description": {"en": "Subs"},
		"publisher": {"ns": "acme", "key": "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="},
		"engines": {"addon-api": ">=3.0 <4"}, "runtime": {"type": "container", "image": "ghcr.io/acme/subs", "digest": "sha256:` + strings.Repeat("ab", 32) + `"},
		"permissions": [{"scope": "users:read"}],
		"egress": [{"host": "api.acme.dev"}, {"host": "v` + version[:1] + `.acme.dev", "ports": [8443]}],
		"settings": {"type": "object", "properties": {"crm": {"type": "string", "format": "host", "x-mikan-egress": true, "title": {"en": "CRM"}}}, "required": []}}`)
	digest := sha256.Sum256(body)
	sum := hex.EncodeToString(digest[:])
	w.exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at) VALUES ($1, $2, $3, $4, $5, $6, 1)`,
		sum, body, make([]byte, 64), "acme/"+iid, version, publisherFP)
	return sum
}

const publisherFP = "SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ"

// install puts iid in state with version 1.0.0 approved, which the host runs at addr.
func (w *world) install(iid, state, addr string) {
	w.t.Helper()
	sum := w.manifest(iid, "1.0.0")
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, removed_at, created_at, updated_at)
		VALUES ($1, 'acme/' || $1::TEXT, $2, 'community', 3, '1.0.0', 'sha256:1.0.0', $3, 'registry', $4, CASE WHEN $4::TEXT = 'removed' THEN 1 END, 1, 1)`,
		iid, publisherFP, sum, state)
	w.slot(iid, "current", "1.0.0", sum)
	w.runs(iid, "1.0.0", sum, addr)
}

func (w *world) slot(iid, slot, version, sum string) {
	w.t.Helper()
	w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_epoch, approved_at)
		VALUES ($1, $2, 1, 'active', 'sha256:' || $3::TEXT, $4, repeat('c', 64), $5, 1)`, iid, slot, version, sum, epoch)
}

func (w *world) runs(iid, version, sum, addr string) {
	w.host.Run(iid, v3store.HostRuntime{Epoch: epoch, RunningDigest: "sha256:" + version, ManifestSHA256: sum, Addr: netip.MustParseAddr(addr)}, "", "")
	w.host.Sync(w.report())
}

// report is what the table has, as the host reports it.
func (w *world) report() map[string]v3store.HostEntry {
	report := map[string]v3store.HostEntry{}
	for iid, rt := range w.host.Snapshot() {
		report[iid] = v3store.HostEntry{HostRuntime: rt}
	}
	return report
}

func (w *world) save(iid, host string) {
	w.t.Helper()
	w.exec(`INSERT INTO addon_settings_v3 (iid, rev, values, grant_rev, verified, updated_at) VALUES ($1, 1, jsonb_build_object('crm', $2::TEXT), 1, 'ok', 1)
		ON CONFLICT (iid) DO UPDATE SET values = EXCLUDED.values`, iid, host)
}

func (w *world) round() { w.keep.round(context.Background()) }

// file is the policy as the proxy reads it, nil when there is none.
func (w *world) file() *egress.Policy {
	w.t.Helper()
	p, err := egress.Load(filepath.Join(w.dir, egress.PolicyFile), subnet)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		w.t.Fatal(err)
	}
	return p
}

// lets are the installations of p with their hosts, a line each.
func lets(p *egress.Policy) []string {
	var out []string
	for _, in := range p.Installs() {
		line := in.IID
		for _, r := range in.Rules {
			line += fmt.Sprintf(" %s%v", r.Host, r.Ports)
		}
		out = append(out, line)
	}
	return out
}

func (w *world) wantFile(want ...string) {
	w.t.Helper()
	if got := lets(w.file()); !slices.Equal(got, want) {
		w.t.Errorf("the file lets out\n%q\nwant\n%q\nlog: %s", got, want, w.log)
	}
}
