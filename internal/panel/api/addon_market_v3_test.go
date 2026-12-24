package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
)

const (
	notes, tools, bot = v3trusttest.Notes, v3trusttest.Tools, v3trusttest.Telegram
	notesNew          = "2.0.0" // the version of notes nothing speaks against
)

func marketPath(ref, what string) string { return "/api/v1/marketplace/" + ref + "/" + what }

// asks makes a release whose manifests of ref ask permissions.
func asks(r v3trusttest.Release, ref string, permissions ...v3trusttest.Doc) v3trusttest.Release {
	before := r.Edit
	r.Edit = func(kind, id string, doc v3trusttest.Doc) {
		if before != nil {
			before(kind, id, doc)
		}
		if kind == "manifest" && strings.HasPrefix(id, ref+"@") {
			doc["permissions"] = permissions
		}
	}
	return r
}

var (
	asksUsers  = v3trusttest.Doc{"scope": "users:read", "objects": "all", "why": v3trusttest.Doc{"en": "Count them"}}
	asksHolder = v3trusttest.Doc{"scope": "bot:holder", "why": v3trusttest.Doc{"en": "Hold the bot"}}
)

// newMarketWorld is newOwnerWorld with the fixtures published, the source of the admin among them.
func newMarketWorld(t *testing.T) *v3World {
	t.Helper()
	w := newOwnerWorld(t)
	w.shelf.put(shelfCatalog, v3trusttest.Catalog(w.now()))
	w.shelf.put(shelfRegistry, v3trusttest.Registry(w.now()))
	w.shelf.put(shelfSource, v3trusttest.Source(w.now()))
	w.addShelfSource()
	return w
}

func (w *v3World) consent(ref, version, more string) addonAnswer {
	return w.admin(http.MethodGet, marketPath(ref, "consent")+"?version="+url.QueryEscape(version)+more, "")
}

// window is the window of consent of a version, which must open.
func (w *v3World) window(ref, version string) v3consent.ConsentWindow {
	w.t.Helper()
	got := w.consent(ref, version, "")
	expect(w.t, "the window of "+ref+" "+version, got, http.StatusOK, "")
	return decoded[v3consent.ConsentWindow](w.t, got)
}

// approve approves version of ref by the window of now, with the members more.
func (w *v3World) approve(ref, version, more string) addonAnswer {
	w.t.Helper()
	return w.approveHash(ref, version, w.window(ref, version).ConsentSHA256, more)
}

func (w *v3World) approveHash(ref, version, hash, more string) addonAnswer {
	body, err := json.Marshal(map[string]string{"version": version, "consent_sha256": hash})
	if err != nil {
		w.t.Fatal(err)
	}
	return w.admin(http.MethodPost, marketPath(ref, "install"), strings.TrimSuffix(string(body), "}")+more+"}")
}

// installed approves a version and gives the installation, which must stand.
func (w *v3World) installed(ref, version string) AddonInstallView {
	w.t.Helper()
	got := w.approve(ref, version, `, "ack": true`)
	expect(w.t, "install "+ref+" "+version, got, http.StatusOK, "")
	return decoded[AddonInstallView](w.t, got)
}

// runs has the host start the build of the slot of iid in epoch, and the addon make its handshake.
func (w *v3World) runs(iid, slot string, epoch int) {
	w.t.Helper()
	g, ok := w.grantSlot(iid, slot)
	if !ok {
		w.t.Fatalf("%s has no %s", iid, slot)
	}
	bootstrap := v3Bootstrap(epoch + 10) // of an installation besides inst1
	w.host.Run(iid, v3store.HostRuntime{Epoch: int64(epoch), RunningDigest: g.Digest, ManifestSHA256: g.ManifestSha256,
		Addr: netip.MustParseAddrPort(v3Other).Addr()}, secure.SHA256Hex(bootstrap), "")
	w.session(v3Other, bootstrap)
}

// left is how much there is of installations besides inst1.
func (w *v3World) left() int64 {
	return w.count(`SELECT (SELECT count(*) FROM addon_installs WHERE iid <> $1) + (SELECT count(*) FROM addon_grants_v3 WHERE iid <> $1)`, v3IID)
}

// A refusal quotes no password, whatever is wrong with it.
func TestARefusalQuotesNoPassword(t *testing.T) {
	w := newMarketWorld(t)
	password := strings.Repeat("hunter2-", 40) // longer than any may be
	for what, got := range map[string]addonAnswer{
		"an approval": w.approve(notes, notesNew, `, "ack": true, "password": "`+password+`"`),
		"a login":     w.admin(http.MethodPost, "/api/v1/auth/login", `{"username": "owner", "password": "`+password+`"}`),
	} {
		if got.status != http.StatusUnprocessableEntity || !strings.Contains(got.body, "body.password") || strings.Contains(got.body, "hunter2") {
			t.Errorf("%s: %d %.300s", what, got.status, got.body)
		}
	}
}

// registryRepo are the numbers the registry's docs of the fixtures have of an author's repository and
// its owner (v3trusttest), which repo gives of an installation, "-" for none.
const registryRepo = "812345678 91234567"

func (w *v3World) repo(iid string) string {
	w.t.Helper()
	var numbers string
	if err := w.st.DB.QueryRow(`SELECT COALESCE(repo_id::TEXT, '-') || ' ' || COALESCE(owner_id::TEXT, '-') FROM addon_installs WHERE iid = $1`, iid).Scan(&numbers); err != nil {
		w.t.Fatal(err)
	}
	return numbers
}

func (w *v3World) lines(action string) int64 {
	return w.count(`SELECT count(*) FROM audit_log WHERE action = $1`, action)
}

// A version is installed by the window the admin saw (§4.8, §11.4): the installation, its grant and the
// journal come in one transaction, and then the host is asked. The host's start makes it run.
func TestInstallAddonVersion(t *testing.T) {
	w := newMarketWorld(t)
	card := w.installed(notes, notesNew)
	if card.IID != "notes" || card.State != "installing" || card.Version != notesNew || card.Tier != "community" || card.SourceKind != "registry" ||
		card.PublisherFP != v3trusttest.Fingerprint(v3trusttest.Key("beta")) || card.Grant == nil {
		t.Fatalf("card %+v", card)
	}
	if w.repo("notes") != registryRepo {
		t.Errorf("its repository is %q, the registry says %q", w.repo("notes"), registryRepo)
	}
	if calls := w.outside.asked(); !slices.Contains(calls, "host.Apply notes "+notesNew) {
		t.Errorf("asked %q", calls)
	}
	if w.lines("addon.installed") != 1 || w.lines("addon.approved") != 1 {
		t.Error("the journal does not have it")
	}
	w.runs("notes", "current", 1)
	if state := w.count(`SELECT count(*) FROM addon_installs WHERE iid = 'notes' AND state = 'running'`); state != 1 {
		t.Error("it does not run after its handshake")
	}
}

// An update waits in next for its handshake and moves the data from the version before (§11.5), and so
// does a rollback, which is an update to an older version. A version signed by the next key of the
// publisher updates the installation of the key before (§2.6).
func TestUpdateAndRollBackAddon(t *testing.T) {
	w := newMarketWorld(t)
	w.installed(tools, "0.2.0")
	w.runs("tools", "current", 1)
	if win := w.window(tools, "0.1.0"); win.InstalledVersion != "0.2.0" {
		t.Errorf("the window compares with %q", win.InstalledVersion)
	}
	if card := w.installed(tools, "0.1.0"); card.Version != "0.2.0" || card.Update == nil || card.Update.Version != "0.1.0" {
		t.Fatalf("card %+v", card.AddonInstallBrief)
	}
	if n := w.count(`SELECT count(*) FROM addon_runtime WHERE iid = 'tools' AND migrate_from = '0.2.0'`); n != 1 {
		t.Error("the data are not to be moved")
	}
	expect(t, "the build in force again while the rollback waits", w.approve(tools, "0.2.0", `, "ack": true`), http.StatusConflict, "update_waiting")
	// One that is revoked takes over no more and holds nothing back.
	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'revoked', suspended_at = 1 WHERE iid = 'tools' AND slot = 'next'`)
	if card := w.installed(tools, "0.2.0"); card.Version != "0.2.0" {
		t.Errorf("the build in force beside a revoked rollback: %+v", card.AddonInstallBrief)
	}
	w.exec(`UPDATE addon_grants_v3 SET state = 'active', suspend_reason = '', suspended_at = NULL WHERE iid = 'tools' AND slot = 'next'`)
	w.runs("tools", "next", 2)
	if n := w.count(`SELECT count(*) FROM addon_installs WHERE iid = 'tools' AND version = '0.1.0' AND state = 'running'`); n != 1 {
		t.Error("the rollback has not taken over")
	}

	w.installed(v3trusttest.Referrals, "1.3.0") // by the second of three keys
	if card := w.installed(v3trusttest.Referrals, "1.4.0"); card.IID != "referrals" || card.Update == nil || card.Update.Version != "1.4.0" {
		t.Errorf("by the next key: %+v", card.AddonInstallBrief)
	}
	// Back to a version of a key before: the installation has never belonged to it until its publisher
	// leads it on from there (app.addonTrust).
	expect(t, "a version of a key it never had", w.consent(v3trusttest.Referrals, "1.2.0", "&iid=referrals"), http.StatusConflict, "publisher_mismatch")
	w.exec(`UPDATE addon_installs SET former_fps = array[publisher_fp, $1], publisher_fp = $2 WHERE iid = 'referrals'`,
		v3trusttest.Fingerprint(v3trusttest.Key("acme")), v3trusttest.Fingerprint(v3trusttest.Key("acme 3")))
	if win := w.window(v3trusttest.Referrals, "1.2.0"); win.InstalledVersion != "1.3.0" {
		t.Errorf("a rollback to a former key's version is a new installation: %q", win.InstalledVersion)
	}
	expect(t, "the version of another place", w.consent(v3trusttest.Referrals, "1.4.1", "&from=source&source_id=7"), http.StatusConflict, "addon_installed")
	expect(t, "for an installation of another addon", w.consent(tools, "0.2.0", "&iid=referrals"), http.StatusNotFound, "not_found")
}

// What the documents of trust speak against is refused before the window and at the install as well
// (Р34, §2.7), and leaves nothing.
func TestRevokedVersionIsNotInstalled(t *testing.T) {
	revoked := func(edit func(r *v3trusttest.Release)) func(w *v3World) {
		return func(w *v3World) {
			r := v3trusttest.Registry(w.now())
			edit(&r)
			w.shelf.put(shelfRegistry, r)
		}
	}
	for name, c := range map[string]struct {
		version, code string
		publish       func(w *v3World)
	}{
		"the version": {"2.0.0-rc.2", "addon_revoked", func(*v3World) {}},
		"the addon": {notesNew, "addon_revoked", revoked(func(r *v3trusttest.Release) {
			r.RevokedRefs = []v3trusttest.Revoked{{What: notes, Reason: "steals"}}
		})},
		"the key": {notesNew, "publisher_revoked", revoked(func(r *v3trusttest.Release) {
			r.RevokedKeys = []v3trusttest.Revoked{{What: v3trusttest.Fingerprint(v3trusttest.Key("beta")), Reason: "leaked"}}
		})},
		"below the safe one": {"1.9.0", "version_unsafe", func(*v3World) {}},
	} {
		w := newMarketWorld(t)
		c.publish(w)
		expect(t, name+": the window", w.consent(notes, c.version, ""), http.StatusConflict, c.code)
		expect(t, name+": the install", w.approveHash(notes, c.version, strings.Repeat("a", 64), `, "ack": true`), http.StatusConflict, c.code)
		if w.left() != 0 || slices.ContainsFunc(w.outside.asked(), func(s string) bool { return strings.HasPrefix(s, "host.") }) {
			t.Errorf("%s: something is left of it", name)
		}
	}
}

// An approval is of the window the admin saw, with his word on unofficial code and his password for
// crit (§4.8, Р10, Р33). Whatever is missing, nothing is written and the host is not asked.
func TestApprovalIsRefusedWhole(t *testing.T) {
	w := newMarketWorld(t)
	w.shelf.put(shelfRegistry, asks(v3trusttest.Registry(w.now()), notes, asksUsers, asksHolder))
	w.shelf.put(shelfSource, asks(v3trusttest.Source(w.now()), tools, asksHolder))
	win := w.window(notes, notesNew)
	if !win.RequiresAck || !win.RequiresReauth {
		t.Fatalf("the window asks ack %v, password %v", win.RequiresAck, win.RequiresReauth)
	}
	hash := win.ConsentSHA256
	refused := func(name string, got addonAnswer, status int, code string) {
		t.Helper()
		expect(t, name, got, status, code)
		if w.left() != 0 {
			t.Errorf("%s left an installation", name)
		}
	}
	refused("another window", w.approveHash(notes, notesNew, strings.Repeat("a", 64), `, "ack": true`), http.StatusConflict, "permissions_changed")
	refused("another choice", w.approveHash(notes, notesNew, hash, `, "ack": true, "choices": {"scopes": {"users:read": {"objects": "contacts"}}}`), http.StatusConflict, "permissions_changed")
	refused("a choice the addon does not ask", w.approveHash(notes, notesNew, hash, `, "ack": true, "choices": {"denied": ["users:read"]}`), http.StatusUnprocessableEntity, "validation")
	refused("no word on the code", w.approveHash(notes, notesNew, hash, ""), http.StatusUnprocessableEntity, "validation")
	refused("no password", w.approveHash(notes, notesNew, hash, `, "ack": true`), http.StatusUnprocessableEntity, "validation")
	refused("a wrong code", w.approveHash(notes, notesNew, hash, `, "ack": true, "password": "`+ownerPassword+`", "totp": "000000"`), http.StatusUnprocessableEntity, "validation")
	refused("a version nobody lists", w.approveHash(notes, "9.9.9", hash, `, "ack": true`), http.StatusNotFound, "addon_unknown")

	credentials := func() string { return `, "ack": true, ` + strings.Trim(w.credentials(""), "{}") }
	w.shelf.registries["ghcr.io"] = netip.MustParseAddr("10.0.0.5")
	refused("a registry inside the network", w.approveHash(notes, notesNew, hash, credentials()), http.StatusBadGateway, "source_address_refused")
	delete(w.shelf.registries, "ghcr.io")
	features := w.shelf.features
	w.shelf.features = nil
	refused("a host without addons v3", w.approveHash(notes, notesNew, hash, credentials()), http.StatusConflict, "host_outdated")
	w.shelf.features = features
	if calls := w.outside.asked(); len(calls) != 0 {
		t.Errorf("the host was asked %q", calls)
	}
	expect(t, "all of it", w.approveHash(notes, notesNew, hash, credentials()), http.StatusOK, "")

	// The bot has one holder (Р37).
	got := w.approveHash(tools, "0.2.0", w.window(tools, "0.2.0").ConsentSHA256, credentials())
	expect(t, "a second holder", got, http.StatusConflict, "holder_taken")
	if got.value != "notes" || w.count(`SELECT count(*) FROM addon_installs WHERE iid = 'tools'`) != 0 {
		t.Errorf("a second holder: %+v", got)
	}
}

// An official addon takes the iid the catalog names and no word of the admin on its code (§2.2, Р33),
// but not while an addon of v2 has that iid.
func TestInstallOfficialAddon(t *testing.T) {
	w := newMarketWorld(t)
	w.shelf.hostIDs = []string{"telegram"}
	expect(t, "v2 runs under the iid", w.approve(bot, "3.0.2", ""), http.StatusConflict, "addon_id_taken")
	w.shelf.hostIDs = nil
	got := w.approve(bot, "3.0.2", "")
	expect(t, "the bot", got, http.StatusOK, "")
	if card := decoded[AddonInstallView](t, got); card.IID != "telegram" || card.Tier != "official" {
		t.Errorf("card %+v", card.AddonInstallBrief)
	}
	if got := w.repo("telegram"); got != "- -" {
		t.Errorf("the catalog tells of no repository, the installation has %q", got)
	}
}

// What the host does not take is undone (Р27): a new installation leaves neither a row nor a grant, one
// taken back in its 30 days is removed again with its KV, and an update gives its place back to the one
// approved before it. The journal has both.
func TestApprovalTheHostRefusesIsUndone(t *testing.T) {
	w := newMarketWorld(t)
	refuse := func(ref, version string) {
		t.Helper()
		w.outside.asked()
		w.outside.applyErr = errors.New("the disk is full")
		defer func() { w.outside.applyErr = nil }()
		expect(t, ref+" "+version, w.approve(ref, version, `, "ack": true`), http.StatusInternalServerError, "host_failed")
		if calls := w.outside.asked(); !slices.ContainsFunc(calls, func(s string) bool { return strings.HasPrefix(s, "host.Retract") }) {
			t.Errorf("%s: the host is not told: %q", ref, calls)
		}
	}
	refuse(notes, notesNew)
	if w.left() != 0 || w.lines("addon.installed") != 1 || w.lines("addon.install_undone") != 1 {
		t.Errorf("left %d of a new installation", w.left())
	}

	w.installed(notes, notesNew)
	w.exec(`INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ('notes', 'k', '"v"', 1, 1)`)
	expect(t, "remove", w.admin(http.MethodPost, addonInstallsPath+"/notes/remove", ""), http.StatusOK, "")
	w.exec(`UPDATE addon_installs SET repo_id = 7, owner_id = NULL WHERE iid = 'notes'`) // from before the author moved
	removedAt := w.count(`SELECT removed_at FROM addon_installs WHERE iid = 'notes'`)
	refuse(notes, notesNew)
	if got := w.repo("notes"); got != "7 -" {
		t.Errorf("removed again it is of the repository %q", got)
	}
	if got := w.count(`SELECT removed_at FROM addon_installs WHERE iid = 'notes' AND state = 'removed'`); got != removedAt {
		t.Errorf("removed at %d, was at %d", got, removedAt)
	}
	if n := w.count(`SELECT (SELECT count(*) FROM addon_kv WHERE addon_id = 'notes') * 10 + (SELECT count(*) FROM addon_grants_v3 WHERE iid = 'notes')`); n != 10 {
		t.Errorf("its KV and grants: %d", n)
	}
	if card := w.installed(notes, notesNew); card.IID != "notes" || w.repo("notes") != registryRepo {
		t.Errorf("taken back as %s of the repository %q", card.IID, w.repo("notes"))
	}

	r := v3trusttest.Source(w.now())
	r.Addons[0].Versions = append(r.Addons[0].Versions, v3trusttest.Version{Version: "0.3.0"})
	w.shelf.put(shelfSource, r)
	w.installed(tools, "0.1.0")
	w.runs("tools", "current", 1)
	refuse(tools, "0.2.0")
	if _, waits := w.grantSlot("tools", "next"); waits || w.count(`SELECT count(*) FROM addon_runtime WHERE iid = 'tools' AND migrate_from <> ''`) != 0 {
		t.Error("the update refused is still there")
	}
	w.installed(tools, "0.2.0")
	w.exec(`UPDATE addon_grants_v3 SET payment_provider = TRUE, approval = 'migrated' WHERE iid = 'tools' AND slot = 'next'`)
	before, _ := w.grantSlot("tools", "next")
	refuse(tools, "0.3.0")
	after, _ := w.grantSlot("tools", "next")
	if after.ManifestSha256 != before.ManifestSha256 || after.State != "active" || after.ConsentSha256 != before.ConsentSha256 || !after.PaymentProvider ||
		after.Approval != before.Approval || after.Rev <= before.Rev {
		t.Errorf("next is %+v, was %+v", after, before)
	}

	// Stopped by the admin before the undoing: the update approved before does not come back past him.
	w.outside.onApply = func() {
		w.outside.onApply = nil
		if err := w.st.Tx(context.Background(), func(q *db.Queries) error {
			_, err := w.grants.Suspend(context.Background(), q, "tools", v3auth.SuspendEmergencyStop, 1)
			return err
		}); err != nil {
			t.Error(err)
		}
	}
	refuse(tools, "0.3.0")
	if _, waits := w.grantSlot("tools", "next"); waits {
		t.Error("an update waits to run past the stop")
	}
}

// An adapter that takes the place of one of v1 is not installed without its keys: the admin hears that the
// panel cannot keep them, or that the version has no place for one.
func TestApprovalWithoutAPlaceForTheKeysOfV1(t *testing.T) {
	h := &handlers{}
	for want, err := range map[string]error{
		"503 secrets_unavailable": fmt.Errorf("secret %q of %q: %w", "token", "cryptobot", v3secrets.ErrUnavailable),
		"422 manifest_invalid":    fmt.Errorf("the settings of %q: %w", "cryptobot", &v3migrate.SecretNotDeclaredError{Name: "token"}),
	} {
		var refused huma.StatusError
		if got := h.approvalErr(err); !errors.As(got, &refused) || fmt.Sprintf("%d %s", refused.GetStatus(), refused.Error()) != want {
			t.Errorf("%v, want %s", got, want)
		}
	}
}

// The catalog tells what each place offers and how fresh it is (§2.4), with the versions of an addon
// once it is asked for. Out of date, it lists on and installs nothing.
func TestAddonCatalog(t *testing.T) {
	w := newMarketWorld(t)
	w.installed(notes, notesNew)
	read := func(query string) AddonCatalogView {
		t.Helper()
		got := w.admin(http.MethodGet, "/api/v1/addon-catalog"+query, "")
		expect(t, "the catalog", got, http.StatusOK, "")
		return decoded[AddonCatalogView](t, got)
	}
	all := read("")
	if len(all.Addons) != 6 || len(all.Places) != 3 || all.Places[2].Title != "Solo" || all.Places[2].State != "fresh" {
		t.Fatalf("%d addons, places %+v", len(all.Addons), all.Places)
	}
	one := read("?ref=" + url.QueryEscape(notes))
	if len(one.Addons) != 1 || one.Addons[0].Details == nil {
		t.Fatalf("one addon: %+v", one.Addons)
	}
	item := one.Addons[0]
	if item.Tier != "community" || item.Details.MinSafeVersion != "2.0.0-rc.1" || item.Details.PublisherFP != v3trusttest.Fingerprint(v3trusttest.Key("beta")) ||
		len(item.Installed) != 1 || item.Installed[0] != (AddonOwnBrief{IID: "notes", Version: notesNew}) {
		t.Errorf("%+v, details %+v", item, item.Details)
	}
	told := ""
	for _, v := range item.Details.Versions {
		told += v.Version
		if v.Revoked {
			told += " revoked"
		}
		if v.Unsafe {
			told += " unsafe"
		}
		told += "; "
	}
	if told != "2.0.0; 2.0.0-rc.2 revoked; 1.9.0 unsafe; " {
		t.Errorf("versions: %s", told)
	}
	w.clock.Add(int64((30 * 24 * time.Hour).Seconds()))
	w.exec(`UPDATE sessions SET expires_at = $1, last_seen_at = $2`, w.now().Add(time.Hour).Unix(), w.now().Unix())
	if stale := read(""); stale.Places[1].State != "stale" || stale.Places[1].Document != "community_index" {
		t.Errorf("a month later: %+v", stale.Places[1])
	}
	got := w.consent(notes, notesNew, "")
	expect(t, "a window a month later", got, http.StatusServiceUnavailable, "catalog_stale")
	if got.retryAfter == "" {
		t.Error("no Retry-After")
	}
}

// An addon of the admin's own goes the same way with one call of v3install (Р32), its publisher's key
// "" when it is unsigned; other bytes signed as a version the panel took are refused (Р26).
func TestInstallLocalAddon(t *testing.T) {
	w := newMarketWorld(t)
	s, ctx := w.installer(), context.Background()
	w.shelf.registries["ghcr.io"] = netip.MustParseAddr("10.0.0.5") // his own registry is his to choose
	install := func(body, sig []byte) (v3install.Done, error) {
		t.Helper()
		v, err := v3trust.LinkLocal(body, sig)
		if err != nil {
			t.Fatal(err)
		}
		r := v3install.Request{Version: v, By: 1}
		win, err := s.Window(ctx, r, spec.LangRu)
		if err != nil {
			t.Fatal(err)
		}
		return s.Install(ctx, v3install.Order{Request: r, ConsentSHA256: win.ConsentSHA256, Ack: true, Confirm: func(context.Context, spec.Danger) error { return nil }})
	}
	key := v3trusttest.Key("me")
	manifest := func(ref, description string, signed bool) (body, sig []byte) {
		m := v3trusttest.Manifest(ref, "1.0.0", key)
		m["description"] = v3trusttest.Doc{"en": description}
		if !signed {
			delete(m, "publisher")
			return v3trusttest.Write(m), nil
		}
		body = v3trusttest.Write(m)
		return body, []byte(v3trusttest.SigText(addontrust.ContextManifest, key, body))
	}
	if done, err := install(manifest("local/mine", "One", false)); err != nil || done.IID != "mine" || done.Slot != v3auth.SlotCurrent {
		t.Fatalf("unsigned: %+v, %v", done, err)
	}
	// Its other manifest runs the very image, so the panel has to know what the host runs.
	_, err := install(manifest("local/mine", "Two", false))
	if status, code := giveRefusal(err); status != http.StatusConflict || code != "host_unknown" {
		t.Errorf("before the host reports: %v", err)
	}
	w.runs("mine", "current", 1)
	if done, err := install(manifest("local/mine", "Two", false)); err != nil || done.IID != "mine" || done.Slot != v3auth.SlotNext {
		t.Errorf("its other build: %+v, %v", done, err)
	}
	if done, err := install(manifest("me/mine", "One", true)); err != nil || !strings.HasPrefix(done.IID, "mine-") {
		t.Errorf("signed: %+v, %v", done, err)
	}
	var refused *spec.InstallError
	if _, err := install(manifest("me/mine", "Two", true)); !errors.As(err, &refused) || refused.Value != "/version" {
		t.Errorf("other bytes as the same version: %v", err)
	}
}
