package v3settings

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
)

// world is the settings of the installation subs over the panel's database, with the grants as the
// panel changes them and an addon that answers as a test has it. Admin 1 is the panel's owner.
type world struct {
	t        *testing.T
	secrets  *v3secrets.Service
	st       *store.Store
	addon    *scriptedAddon
	settings *Service
}

const (
	iid = "subs"
	// owner is the admin who saves.
	owner = 1
)

var start = time.Unix(1_800_000_000, 0)

// moderating are the permissions of a critical grant, reading those of one that is not.
const (
	reading    = `{"users:read": {"objects": ["subject"], "fields": []}}`
	moderating = `{"users:moderate": {"objects": ["contacts"], "fields": [], "limits": {"actions_per_day": 20}}}`
)

// panelStore is the one database of the tests, which run one after another: to migrate a schema for
// each would take most of their time.
var panelStore *store.Store

func TestMain(m *testing.M) {
	code, err := runWithStore(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, "v3settings tests:", err)
		code = 1
	}
	os.Exit(code)
}

func runWithStore(m *testing.M) (code int, err error) {
	dir, err := os.MkdirTemp("", "v3settings")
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

// newWorld is the installation of version 1.4.0 with the form of fields, members of its properties,
// in a database that has nothing else.
func newWorld(t *testing.T, fields string, required ...string) *world {
	t.Helper()
	st := panelStore
	w := &world{t: t, st: st, addon: &scriptedAddon{verdict: inbox.Verdict{OK: true}}}
	for _, table := range []string{"addon_installs", "addon_manifests", "addon_dev_mode", "admins", "audit_log", "tariffs", "user_folders", "nodes",
		"webhook_endpoints", "settings"} {
		w.exec(`DELETE FROM ` + table)
	}
	now := func() time.Time { return start }
	keys, err := v3secrets.NewKeyring(strings.Repeat("0a", 32))
	if err != nil {
		t.Fatal(err)
	}
	w.withKeys(keys)
	w.exec(`INSERT INTO admins (id, username, password_hash, created_at) VALUES ($1, 'owner', 'x', 1)`, owner)
	sum := w.manifest("1.4.0", formOf(fields, required...))
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		VALUES ($1, 'acme/subs', $2, 'community', 3, '1.4.0', 'sha256:1.4.0', $3, 'registry', 'running', 1, 1)`, iid, publisherFP, sum)
	w.slot(v3auth.SlotCurrent, "1.4.0", sum, 7)
	w.permissions(v3auth.SlotCurrent, reading)
	return w
}

// withKeys has the panel keep the secrets under keys, nil for one without its master key.
func (w *world) withKeys(keys *v3secrets.Keyring) {
	now := func() time.Time { return start }
	w.secrets = v3secrets.NewService(keys, v3store.NewSecrets(w.st.Q, now))
	w.settings = New(w.st, v3store.NewGrants(v3auth.Hooks{}, v3store.NewHostTable(), now), w.secrets, w.addon, now)
}

// publisherFP is the fingerprint of the key of the manifests.
const publisherFP = "SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ"

// formOf is settings of a manifest with fields, members of its properties.
func formOf(fields string, required ...string) string {
	names, _ := json.Marshal(required)
	if required == nil {
		names = []byte("[]")
	}
	return `, "settings": {"type": "object", "properties": {` + fields + `}, "required": ` + string(names) + `}`
}

// manifest stores the signed manifest of version with more members, and gives its hex sha256.
func (w *world) manifest(version, more string) string {
	w.t.Helper()
	body := []byte(`{"manifest": 3, "ref": "acme/subs", "version": "` + version + `", "name": {"en": "Subs"}, "description": {"en": "Subs"},
		"publisher": {"ns": "acme", "key": "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="},
		"engines": {"addon-api": ">=3.0 <4"}, "runtime": {"type": "container", "image": "ghcr.io/acme/subs", "digest": "sha256:` + strings.Repeat("ab", 32) + `"},
		"permissions": [{"scope": "users:read"}, {"scope": "users:moderate", "objects": "contacts", "optional": true,
			"limits": {"actions_per_day": 20}, "why": {"en": "Stop the abusers"}}]` + more + `}`)
	digest := sha256.Sum256(body)
	sum := hex.EncodeToString(digest[:])
	w.exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at) VALUES ($1, $2, $3, 'acme/subs', $4, $5, 1)`,
		sum, body, make([]byte, 64), version, publisherFP)
	return sum
}

// slot approves the build of version, by the manifest sum, in slot at rev.
func (w *world) slot(slot v3auth.GrantSlot, version, sum string, rev int) {
	w.t.Helper()
	w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, contacts_window_days, approved_at)
		VALUES ($1, $2, $3, 'active', 'sha256:' || $4::TEXT, $5, repeat('c', 64), $6, 30, 1)`, iid, string(slot), rev, version, sum, reading)
}

func (w *world) permissions(slot v3auth.GrantSlot, permissions string) {
	w.t.Helper()
	w.exec(`UPDATE addon_grants_v3 SET permissions = $2 WHERE slot = $1`, string(slot), permissions)
}

// takeOver makes the approved update the build in force, as its handshake does.
func (w *world) takeOver() {
	w.t.Helper()
	w.exec(`DELETE FROM addon_grants_v3 WHERE slot = 'current'`)
	w.exec(`UPDATE addon_grants_v3 SET slot = 'current', rev = rev + 1`)
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

func (w *world) count(query string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.st.DB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
	return n
}

// save sends values, a JSON object, as the change of what is saved now, with hosts approved.
func (w *world) save(values string, force bool, hosts ...string) (v3auth.SavedSettings, error) {
	w.t.Helper()
	c, err := w.propose(values, hosts...)
	if err != nil {
		return v3auth.SavedSettings{}, err
	}
	return w.settings.Save(w.t.Context(), c, owner, force)
}

func (w *world) propose(values string, hosts ...string) (*Change, error) {
	w.t.Helper()
	return w.settings.Propose(w.t.Context(), Proposal{IID: iid, Rev: w.read().Saved.Rev, Values: object(w.t, values), ApprovedHosts: hosts})
}

// mustSave is save of values nothing holds back.
func (w *world) mustSave(values string, hosts ...string) v3auth.SavedSettings {
	w.t.Helper()
	saved, err := w.save(values, false, hosts...)
	if err != nil {
		w.t.Fatalf("save %s: %v", values, err)
	}
	return saved
}

func (w *world) read() View {
	w.t.Helper()
	view, err := w.settings.Read(w.t.Context(), iid)
	if err != nil {
		w.t.Fatal(err)
	}
	return view
}

// grantRev is the rev of the grant in force.
func (w *world) grantRev() int {
	return w.count(`SELECT rev FROM addon_grants_v3 WHERE slot = 'current'`)
}

// object is a JSON object as the admin's API reads the values of a form.
func object(t *testing.T, text string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.UseNumber()
	var values map[string]any
	if err := dec.Decode(&values); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return values
}

// text is values as JSON, its members in order.
func text(t *testing.T, values map[string]any) string {
	t.Helper()
	b, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// scriptedAddon answers configure with verdict or err, after before ran, and keeps what it was
// asked.
type scriptedAddon struct {
	mu      sync.Mutex
	verdict inbox.Verdict
	err     error
	before  func()
	check   v3auth.CheckOutcome
	offered []string // the values of each configure
	last    inbox.Proposal
	wakes   int
}

func (a *scriptedAddon) Configure(_ context.Context, installation string, p inbox.Proposal) (inbox.Verdict, error) {
	values, err := json.Marshal(p.Values)
	if err != nil || installation != iid || p.ItemID == "" {
		return inbox.Verdict{}, errors.New("not what an addon is asked")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.offered, a.last = append(a.offered, string(values)), p
	if a.before != nil {
		a.before()
	}
	return a.verdict, a.err
}

func (a *scriptedAddon) Check(_ context.Context, installation string) (v3auth.CheckOutcome, error) {
	if installation != iid {
		return v3auth.CheckOutcome{}, errors.New("another installation")
	}
	return a.check, a.err
}

func (a *scriptedAddon) Wake() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.wakes++
}
