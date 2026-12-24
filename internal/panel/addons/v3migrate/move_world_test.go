package v3migrate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// moveWorld is a panel after the update to v3, before its addons went over: the settings and the grants of
// v1 and v2 are in its database, and the host has put a plan with the documents of a catalog beside it.
type moveWorld struct {
	*settingsWorld
	dir     string
	mover   *Mover
	install *v3install.Service
	grants  *v3store.Grants
	host    *movedHost
	catalog v3trusttest.Release
	// perms are what the bot of the catalog asks, manifests the fields other addons have otherwise.
	perms     []v3trusttest.Doc
	manifests map[string]v3trusttest.Doc
	// newer is the catalog the panel has read after that of the plan, nil for none.
	newer *v3trust.Index
	log   logBuffer
}

// logBuffer is what the panel has logged.
type logBuffer struct {
	mu    sync.Mutex
	lines bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lines.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lines.String()
}

// movedHost runs what an admin approves unless err.
type movedHost struct {
	v3auth.Host // the rest is not asked
	err         error
}

func (h *movedHost) Apply(context.Context, v3auth.HostApply) error { return h.err }

func (h *movedHost) Retract(context.Context, string) error { return nil }

var hostOfPlan = slices.Sorted(maps.Keys(spec.HostFeatures))

// rightsOfBot are those the official bot of v2 had.
var rightsOfBot = []string{"bot", "users:read", "users:write", "billing:invoice", "events", "kv"}

func newMoveWorld(t *testing.T) *moveWorld {
	t.Helper()
	w := moveWorldOn(newSettingsWorld(t))
	w.exec(`INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`)
	return w
}

// moveWorldOn is the panel over the database of s.
func moveWorldOn(s *settingsWorld) *moveWorld {
	t := s.t
	t.Helper()
	w := &moveWorld{settingsWorld: s, dir: t.TempDir(), host: &movedHost{}, manifests: map[string]v3trusttest.Doc{}}
	w.perms = botPermissions(t)
	log := slog.New(slog.NewTextHandler(&w.log, nil))
	w.grants = v3store.NewGrants(v3auth.Hooks{}, v3store.NewHostTable(), settingsNow)
	bot := holder.New(holder.Deps{Store: w.st, Settings: settings.New(w.st.Q), LinkCode: func(string) bool { return false }, Log: log, Now: settingsNow})
	w.install = v3install.New(v3install.Deps{Store: w.st, Grants: w.grants, Host: w.host, HostFeatures: func() []string { return hostOfPlan }, Seed: w.seed, Bot: bot, Log: log, Now: settingsNow})
	w.mover = NewMover(MoverDeps{Store: w.st, Installer: w.install, Scanner: NewScanner(w.st, settingsNow),
		Settings: NewAdapterSettings(w.secrets, settingsNow), Log: log, Now: settingsNow,
		Newer: func(context.Context, *v3trust.Root, string) *v3trust.Index { return w.newer }})
	key := v3trusttest.Key("getmikan")
	w.catalog = v3trusttest.Catalog(settingsNow())
	w.catalog.RevokedRefs, w.catalog.Edit = nil, w.edit
	w.catalog.Addons = nil
	for _, o := range officials {
		w.catalog.Addons = append(w.catalog.Addons, v3trusttest.Addon{Ref: officialRef(o.ID), IID: o.ID, Keys: []ed25519.PrivateKey{key},
			Versions: []v3trusttest.Version{{Version: "3.0.0"}}})
	}
	return w
}

// seed gives an adapter the admin installs what its v1 had saved, as the panel does.
func (w *moveWorld) seed(ctx context.Context, q *db.Queries, iid string) (v3install.Unseed, error) {
	moved, err := w.mover.d.Settings.Move(ctx, q, iid)
	return moved.PutBack, err
}

// botPermissions are those of the bot as the marketplace builds it.
func botPermissions(t *testing.T) []v3trusttest.Doc {
	t.Helper()
	var out []v3trusttest.Doc
	for _, p := range botRights {
		var doc v3trusttest.Doc
		if err := json.Unmarshal([]byte("{"+p+"}"), &doc); err != nil {
			t.Fatal(err)
		}
		doc["why"] = v3trusttest.Doc{"en": "It is needed"}
		out = append(out, doc)
	}
	return out
}

// edit makes the manifests those the marketplace has, but for their keys and builds.
func (w *moveWorld) edit(kind, id string, doc v3trusttest.Doc) {
	ref, _, _ := strings.Cut(id, "@")
	if kind != "manifest" {
		return
	}
	iid := strings.TrimPrefix(ref, "getmikan/")
	if iid == "telegram" {
		doc["contributes"], doc["permissions"] = v3trusttest.Doc{"bot": v3trusttest.Doc{"holder": true}}, w.perms
	} else {
		var real v3trusttest.Doc
		if err := json.Unmarshal(v3paytest.Manifest(w.t, iid), &real); err != nil {
			w.t.Fatal(err)
		}
		for _, field := range []string{"contributes", "secrets", "settings"} {
			doc[field] = real[field]
		}
	}
	maps.Copy(doc, w.manifests[iid])
}

// publish puts the documents of the catalog where the host does and gives their names in a plan.
func (w *moveWorld) publish() (PlanDocs, map[string][]byte) {
	w.t.Helper()
	files := w.catalog.Files()
	for _, body := range files {
		w.put(body)
	}
	sum := func(name string) string { return secure.SHA256Hex(string(files[name])) }
	return PlanDocs{Index: sum(v3trusttest.RootFile), IndexSig: sum(v3trusttest.RootFile + ".sig"),
		Timestamp: sum(v3trusttest.TimestampFile), TimestampSig: sum(v3trusttest.TimestampFile + ".sig")}, files
}

func (w *moveWorld) put(body []byte) string {
	w.t.Helper()
	sum := secure.SHA256Hex(string(body))
	path := at(w.dir, DocumentDir+"/"+sum)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o750), os.WriteFile(path, body, 0o600)); err != nil {
		w.t.Fatal(err)
	}
	return sum
}

// planOf is a plan of id: adopt go over from their entries of v2, install come new.
func (w *moveWorld) planOf(id byte, adopt, install []string, stop ...PlanStop) Plan {
	w.t.Helper()
	docs, files := w.publish()
	p := Plan{Format: 1, ID: strings.Repeat(string(id), 32), At: settingsNow().UnixMilli(), Release: "3.0.0", FromRelease: "0.5.3.1", Basis: BasisUpdate,
		Ack: AckTerminal, Holder: HolderKeep, HostFeatures: hostOfPlan, Docs: &docs, Adopt: []PlanItem{}, Install: []PlanItem{}, Stop: append([]PlanStop{}, stop...)}
	for _, iid := range adopt {
		item := w.item(files, iid)
		o := officials[slices.IndexFunc(officials, func(o Official) bool { return o.ID == iid })]
		item.From = &PlanFrom{Protocol: o.Protocol, Image: o.Image, Version: "2.0.2"}
		p.Adopt = append(p.Adopt, item)
	}
	for _, iid := range install {
		p.Install = append(p.Install, w.item(files, iid))
	}
	if err := p.check(); err != nil {
		w.t.Fatal(err)
	}
	return p
}

// item is the last version of the official addon iid, as the host names it in a plan.
func (w *moveWorld) item(files map[string][]byte, iid string) PlanItem {
	w.t.Helper()
	body := files["addon.getmikan."+iid+".json"]
	var doc struct {
		Versions []struct {
			Version, Digest string
			ManifestSHA256  string `json:"manifest_sha256"`
		}
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		w.t.Fatal(err)
	}
	v := doc.Versions[len(doc.Versions)-1]
	return PlanItem{IID: iid, Ref: officialRef(iid), Version: v.Version, Digest: v.Digest, ManifestSHA256: v.ManifestSHA256, DocSHA256: secure.SHA256Hex(string(body))}
}

func (w *moveWorld) verify(p Plan) Checked {
	w.t.Helper()
	c, err := p.Verify(w.dir, w.catalog.Origin(), settingsNow())
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

// carryOut carries p out from its start to its end, as the panel does.
func (w *moveWorld) carryOut(p Plan) {
	w.t.Helper()
	if err := w.tryOut(p); err != nil {
		w.t.Fatal(err)
	}
}

func (w *moveWorld) tryOut(p Plan) error {
	ctx := w.t.Context()
	run, err := w.mover.Begin(ctx, w.verify(p))
	if err != nil {
		return err
	}
	if err := w.mover.Items(ctx, run); err != nil {
		return err
	}
	_, err = w.mover.Finish(ctx, run)
	return errors.Join(w.mover.Holder(ctx, run), err)
}

// botOfV2 has the panel keep a bot of v2 as id: its grant of rights, approved at 100, and its KV.
func (w *moveWorld) botOfV2(id string, rights ...string) {
	w.t.Helper()
	perms, err := json.Marshal(rights)
	if err != nil {
		w.t.Fatal(err)
	}
	w.exec(`INSERT INTO addon_grants (addon_id, version, permissions, approved_by, approved_at) VALUES ($1, '2.0.2', $2, 1, 100)`, id, string(perms))
	w.exec(`INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ($1, 'menu', $2, 1, 1)`, id, []byte("of "+id))
}

// source adds a source of v2 at url signed with key and gives its id.
func (w *moveWorld) source(url, key string) string {
	return w.text(`INSERT INTO addon_sources (url, key, title, added_at) VALUES ($1, $2, 'a source', 1) RETURNING id::TEXT`, url, key)
}

// stood is the installation iid in one line, "none" for none.
func (w *moveWorld) stood(iid string) string {
	return w.text(`SELECT concat_ws(' ', i.protocol, i.ref, i.tier, i.source_kind, i.state, i.version, COALESCE(g.approval, 'no grant'))
		FROM addon_installs i LEFT JOIN addon_grants_v3 g ON g.iid = i.iid AND g.slot = 'current' WHERE i.iid = $1`, iid)
}

// outcome is what became of iid with its warnings, "none" without a row.
func (w *moveWorld) outcome(iid string) string {
	return w.text(`SELECT trim(concat_ws(' ', outcome, NULLIF(code, ''), (SELECT string_agg(concat_ws(' ', v->>'code', v->>'field'), ', ' ORDER BY n)
		FROM jsonb_array_elements(warnings) WITH ORDINALITY AS a(v, n)))) FROM addon_migrations WHERE iid = $1`, iid)
}

// scopes are those of the grant in force of iid, "none" without one.
func (w *moveWorld) scopes(iid string) string {
	return w.text(`SELECT COALESCE((SELECT string_agg(k, ' ' ORDER BY k) FROM jsonb_object_keys(permissions) k), '') FROM addon_grants_v3 WHERE iid = $1 AND slot = 'current'`, iid)
}

// snapshot is every row a move may touch.
func (w *moveWorld) snapshot() map[string]string {
	out := map[string]string{}
	for _, table := range []string{"addon_installs", "addon_grants_v3", "addon_manifests", "addon_settings_v3", "addon_secrets", "addon_event_cursors",
		"addon_runtime", "addon_migrations", "addon_migration_runs", "addon_found_credentials", "addon_kv", "addon_grants", "addon_origins", "settings", "audit_log"} {
		out[table] = w.text(fmt.Sprintf(`SELECT COALESCE(string_agg(t::TEXT, E'\n' ORDER BY t::TEXT), '') FROM %s t`, table))
	}
	return out
}

func (w *moveWorld) wantSame(before map[string]string, allowed ...string) {
	w.t.Helper()
	after := w.snapshot()
	for _, table := range slices.Sorted(maps.Keys(before)) {
		if before[table] != after[table] && !slices.Contains(allowed, table) {
			w.t.Errorf("%s changed from\n%s\nto\n%s", table, before[table], after[table])
		}
	}
}

func want(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

// keyV2 is a public key as protocol 2 writes one, and its fingerprint in v3.
func keyV2(name string) (key, fp string) {
	pub := v3trusttest.Public(v3trusttest.Key(name))
	return base64.StdEncoding.EncodeToString(pub), addontrust.Fingerprint(pub)
}

// approveWindow has the admin approve the newest version of the official addon id over the installation iid, "" for
// whichever it finds.
func (w *moveWorld) approveWindow(id, iid string) error {
	w.t.Helper()
	return w.approve(id, iid, v3install.KeptData{})
}

// approveKept is approveWindow with what the admin decides on the data of before.
func (w *moveWorld) approveKept(id string, kept v3install.KeptData) error {
	w.t.Helper()
	return w.approve(id, "", kept)
}

func (w *moveWorld) approve(id, iid string, kept v3install.KeptData) error {
	w.t.Helper()
	ctx := w.t.Context()
	x := w.catalog.Index(w.t, settingsNow())
	doc := x.Docs[officialRef(id)]
	version := doc.NewestFirst()[0]
	v, err := v3trust.Link(doc, version.Version, w.catalog.Files()[v3trust.ManifestFile(version.ManifestSHA256)])
	if err != nil {
		w.t.Fatal(err)
	}
	r := v3install.Request{Version: v, Indexes: []*v3trust.Index{x}, IID: iid, By: 1}
	window, err := w.install.Window(ctx, r, spec.LangEn)
	if err != nil {
		w.t.Fatal(err)
	}
	_, err = w.install.Install(ctx, v3install.Order{Request: r, ConsentSHA256: window.ConsentSHA256, Ack: true, Kept: kept, Confirm: func(context.Context, spec.Danger) error { return nil }})
	return err
}
