package api

import (
	"crypto/ed25519"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/release"
)

// The registry's index of v2 as the panel reads it, with the numbers of the fixtures (registryRepo).
const listedNotes = `{"id": "notes", "repo": "github.com/beta/notes", "repo_id": 812345678, "owner_id": 91234567, "added_at": 50}`

func (w *v3World) publishRegistryV2(entries ...string) {
	doc := []byte(`{"version": 1, "addons": [` + strings.Join(entries, ",") + `], "revoked": []}`)
	w.shelf.mu.Lock()
	defer w.shelf.mu.Unlock()
	w.shelf.files[addons.CommunityURL] = doc
	w.shelf.files[addons.CommunityURL+release.SigSuffix] = []byte(release.SignIn(release.CommunityContext, doc, shelfRegistryV2))
}

// stoppedV2 is what the move to addons v3 left of an addon of protocol 2 by the id iid: its card with what
// column says of where it is from, the rows of v2 and its data, rid of the panel's credentials.
func (w *v3World) stoppedV2(iid, ref, fp, kind string, sourceID any) {
	w.t.Helper()
	tier := map[string]string{"registry": "community", "source": "community", "local": "local", "catalog": "official"}[kind]
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, source_kind, source_id, state, state_reason, handle_key, created_at, updated_at)
		VALUES ($1, $2, $3, $4, 2, '2.0.2', 'sha256:old', $5, $6, 'stopped', 'protocol_removed', decode(repeat('ab', 32), 'hex'), 1, 1)`, iid, ref, fp, tier, kind, sourceID)
	w.exec(`INSERT INTO addon_grants (addon_id, version, permissions, approved_by, approved_at) VALUES ($1, '2.0.2', '["bot","kv"]', 1, 100)`, iid)
	w.exec(`INSERT INTO addon_cursors (addon_id, last_id, updated_at) VALUES ($1, 5, 1)`, iid)
	w.exec(`INSERT INTO settings (key, value) VALUES ('addon.' || $1::TEXT, '{"enabled":true}')`, iid)
	if kind == "source" {
		w.exec(`INSERT INTO addon_origins (addon_id, source_id) VALUES ($1, $2)`, iid, sourceID)
	} else if kind == "registry" {
		w.exec(`INSERT INTO addon_community (addon_id, repo, key) VALUES ($1, 'github.com/' || $2::TEXT, '')`, iid, ref)
	}
	w.keptData(iid)
	w.exec(`INSERT INTO addon_migration_runs (id, release, basis, ack, holder, started_at) VALUES (repeat('a', 32), '0.6.0', 'update', 'none', 'keep', 1) ON CONFLICT DO NOTHING`)
	w.exec(`INSERT INTO addon_migrations (iid, run_id, outcome, protocol, from_version, kv_scanned_at, at) VALUES ($1, repeat('a', 32), 'stopped', 2, '2.0.2', 1, 1)`, iid)
}

func (w *v3World) keptData(iid string) {
	w.t.Helper()
	w.exec(`INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ($1, 'k', '"v"', 1, 1)`, iid)
	w.exec(`INSERT INTO addon_account_refs (iid, ref, tg_id) VALUES ($1, 'acc_1', 7)`, iid)
	w.exec(`INSERT INTO addon_grant_keys (addon_id, key, user_id, result, created_at) VALUES ($1, 'k', $2, '', 1)`, iid, w.addUser("of-"+iid))
}

// text is what a query of one value gives, "-" for none.
func (w *v3World) text(query string, args ...any) string {
	w.t.Helper()
	out := "-"
	rows, err := w.st.DB.Query(query, args...)
	if err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := rows.Scan(&out); err != nil {
			w.t.Fatalf("%s: %v", query, err)
		}
	}
	if err := rows.Err(); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
	return out
}

// standsAs is the installation iid with the data under it.
func (w *v3World) standsAs(iid string) string {
	return w.text(`SELECT concat_ws(' ', protocol, ref, state, version, 'kv', (SELECT count(*) FROM addon_kv WHERE addon_id = iid),
		'refs', (SELECT count(*) FROM addon_account_refs r WHERE r.iid = i.iid), 'keys', (SELECT count(*) FROM addon_grant_keys WHERE addon_id = iid),
		CASE WHEN handle_key IS NULL THEN 'no handles' ELSE 'handles' END, 'from', COALESCE((SELECT migrate_from FROM addon_runtime m WHERE m.iid = i.iid), '-'))
		FROM addon_installs i WHERE iid = $1`, iid)
}

// ofV2 is every row the panel keeps of iid by protocol 2, and its card.
func (w *v3World) ofV2(iid string) string {
	return w.text(`SELECT concat_ws(E'\n', (SELECT i::TEXT FROM addon_installs i WHERE iid = $1), (SELECT g::TEXT FROM addon_grants g WHERE addon_id = $1),
		(SELECT o::TEXT FROM addon_origins o WHERE addon_id = $1), (SELECT c::TEXT FROM addon_community c WHERE addon_id = $1),
		(SELECT c::TEXT FROM addon_cursors c WHERE addon_id = $1), (SELECT s::TEXT FROM settings s WHERE key = 'addon.' || $1), (SELECT outcome FROM addon_migrations WHERE iid = $1),
		(SELECT count(*) FROM addon_grants_v3 WHERE iid = $1))`, iid)
}

func refusedField(t *testing.T, name string, got addonAnswer, location, code string) {
	t.Helper()
	expect(t, name, got, http.StatusUnprocessableEntity, "validation")
	if !strings.Contains(got.body, `"`+location+`"`) || !strings.Contains(got.body, `"`+code+`"`) {
		t.Errorf("%s: %s", name, got.body)
	}
}

const transfer = `, "ack": true, "transfer_data": "notes"`

// Whose the data of a stopped addon are is told by the numbers of its repository and never by its name
// (§16.7), and by the key a source had: what is not proven is told in the window and cannot be asked for.
func TestDataOfAStoppedAddonGoToItsAuthorAlone(t *testing.T) {
	w := newMarketWorld(t)
	w.publishRegistryV2(listedNotes)
	w.stoppedV2("notes", notes, "", "registry", nil)
	w.stoppedV2("tools", "solo/tools", v3trusttest.Fingerprint(v3trusttest.Key("source")), "source", v3trusttest.SourceID)
	was := w.ofV2("notes")
	fails := func(ref, version, set, reason string) {
		t.Helper()
		_, name, _ := strings.Cut(ref, "/")
		w.exec(`UPDATE addon_installs SET ` + set + ` WHERE iid = '` + name + `'`)
		win := w.window(ref, version)
		if len(win.Previous) != 1 || win.Previous[0].Proof != "none" || win.Previous[0].Reason != reason || win.Previous[0].Decide {
			t.Errorf("%s: %+v, want %s", set, win.Previous, reason)
		}
		refusedField(t, set, w.approve(ref, version, strings.Replace(transfer, "notes", name, 1)), "body.transfer_data", "choice_invalid")
	}
	fails(notes, notesNew, "repo_id = 7, owner_id = 91234567", "repo_other")
	fails(notes, notesNew, "repo_id = 812345678, owner_id = 7", "owner_other")
	fails(notes, notesNew, "source_kind = 'local', repo_id = NULL, owner_id = NULL", "origin_other")
	w.publishRegistryV2(strings.Replace(listedNotes, `"owner_id": 91234567, `, "", 1))
	w.clock.Add(int64(addons.DocFresh/time.Second) + 1)
	fails(notes, notesNew, "source_kind = 'registry', repo_id = NULL, owner_id = NULL", "owner_unknown")
	w.publishRegistryV2()
	w.clock.Add(int64(addons.DocFresh/time.Second) + 1)
	fails(notes, notesNew, "repo_id = NULL", "repo_unknown")
	fails(tools, "0.1.0", "publisher_fp = '"+v3PublisherFP+"'", "source_key_other")
	fails(tools, "0.1.0", "publisher_fp = ''", "source_unsigned")
	if got := w.ofV2("notes"); got != was {
		t.Errorf("the refusals changed\n%s\nto\n%s", was, got)
	}

	// Without the admin's mark it is an addon of its own, which sees nothing of the other.
	if card := w.installed(notes, notesNew); !strings.HasPrefix(card.IID, "notes-") || w.text(`SELECT COALESCE((SELECT migrate_from FROM addon_runtime WHERE iid = $1), '')`, card.IID) != "" {
		t.Errorf("installed as %s", card.IID)
	}
	if got := w.ofV2("notes"); got != was {
		t.Errorf("the other installation changed\n%s\nto\n%s", was, got)
	}
}

// By the admin's mark the version takes the place of the stopped addon (§16.7): its id with the data, and
// nothing of what it could do. The window tells the rights of v2 beside those of v3. What the host refuses
// puts the addon of v2 back whole, and of two approvals at once one stands.
func TestAVersionTakesThePlaceOfAStoppedAddon(t *testing.T) {
	w := newMarketWorld(t)
	w.publishRegistryV2(listedNotes)
	w.stoppedV2("notes", notes, "", "registry", nil)
	w.exec(`UPDATE addon_migrations SET kv_scanned_at = NULL`)
	win := w.window(notes, notesNew)
	if len(win.Previous) != 1 {
		t.Fatalf("previous %+v", win.Previous)
	}
	p := win.Previous[0]
	if p.IID != "notes" || p.Proof != "registry" || p.Decide || p.Protocol != 2 || p.Version != "2.0.2" || p.KVBytes != 4 || p.GrantKeys != 1 ||
		len(p.Rights) != 2 || p.Rights[0].Right != "bot" || p.Rights[0].Was == "" || !slices.Contains(p.Rights[0].Scopes, "bot:holder") {
		t.Errorf("previous %+v", p)
	}
	hash := win.ConsentSHA256
	unscanned := w.approveHash(notes, notesNew, hash, transfer)
	expect(t, "the panel's keys are still in the data", unscanned, http.StatusConflict, "migration_pending")
	if unscanned.retryAfter == "" {
		t.Error("the admin is not told when to try again")
	}
	w.exec(`UPDATE addon_migrations SET kv_scanned_at = 1`)
	was := w.ofV2("notes")

	w.outside.applyErr = errors.New("the disk is full")
	expect(t, "the host refuses", w.approveHash(notes, notesNew, hash, transfer), http.StatusInternalServerError, "host_failed")
	w.outside.applyErr = nil
	if got := w.ofV2("notes"); got != was {
		t.Errorf("undone it is\n%s\nit was\n%s", got, was)
	}

	answers := make([]addonAnswer, 2)
	var both sync.WaitGroup
	for i := range answers {
		both.Go(func() { answers[i] = w.approveHash(notes, notesNew, hash, transfer) })
	}
	both.Wait()
	slices.SortFunc(answers, func(a, b addonAnswer) int { return a.status - b.status })
	expect(t, "one of two at once", answers[0], http.StatusOK, "")
	expect(t, "the other", answers[1], http.StatusConflict, "permissions_changed")
	if got, want := w.standsAs("notes"), "3 beta/notes installing 2.0.0 kv 1 refs 1 keys 1 handles from 2.0.2"; got != want || w.repo("notes") != registryRepo {
		t.Errorf("stands as %s, want %s", got, want)
	}
	if n := w.count(`SELECT (SELECT count(*) FROM addon_grants) + (SELECT count(*) FROM addon_community) + (SELECT count(*) FROM addon_cursors) + (SELECT count(*) FROM settings WHERE key LIKE 'addon.%')`); n != 0 {
		t.Errorf("%d rows of v2 are left", n)
	}
	if got := w.text(`SELECT outcome FROM addon_migrations WHERE iid = 'notes'`); got != "replaced" {
		t.Errorf("the move has %s", got)
	}
	if got := w.text(`SELECT details::TEXT FROM audit_log WHERE action = 'addon.installed' ORDER BY id DESC LIMIT 1`); !strings.Contains(got, `transferred`) || !strings.Contains(got, `"proof": "registry"`) && !strings.Contains(got, `"proof":"registry"`) {
		t.Errorf("the journal has %s", got)
	}
}

// Nothing deletes a source while an addon of v2 is from it. One whose place a version took is of v3.
func TestTheSourceOfAReplacedAddonIsItsOwn(t *testing.T) {
	w := newMarketWorld(t)
	w.stoppedV2("tools", "someone/tools", v3trusttest.Fingerprint(v3trusttest.Key("source")), "source", v3trusttest.SourceID)
	if win := w.window(tools, "0.1.0"); len(win.Previous) != 1 || win.Previous[0].Proof != "source_key" {
		t.Fatalf("previous %+v", win.Previous)
	}
	expect(t, "transfer", w.approve(tools, "0.1.0", strings.Replace(transfer, "notes", "tools", 1)), http.StatusOK, "")
	if got, want := w.standsAs("tools"), "3 solo/tools installing 0.1.0 kv 1 refs 1 keys 1 handles from 2.0.2"; got != want {
		t.Errorf("stands as %s, want %s", got, want)
	}
	if n := w.count(`SELECT count(*) FROM addon_origins`); n != 0 {
		t.Error("the row of v2 holds the source")
	}
}

// Any manifest may carry the name of the admin's own addon, so the one that stopped gives its data by his
// decision, and there is no installing beside it (§16.7).
func TestAnUnsignedAddonOverAStoppedOne(t *testing.T) {
	w := newMarketWorld(t)
	w.stoppedV2("mine", "local/mine", "", "local", nil)
	w.stoppedV2("other", "local/other", "", "local", nil)
	manifest := localManifest("local/mine", "3.0.0", nil)
	if win := w.localWindow(manifest); len(win.Previous) != 1 || !win.Previous[0].Decide || win.Previous[0].Proof != "admin" {
		t.Fatalf("previous %+v", win.Previous)
	}
	was := w.ofV2("mine")
	for name, more := range map[string]localBody{"no decision": nil, "both": {"transfer_data": "mine", "discard_data": true}, "another's": {"transfer_data": "other"}} {
		refusedField(t, name, w.approveLocal(manifest, more), "body.transfer_data", "addon_not_confirmed")
	}
	if got := w.ofV2("mine"); got != was {
		t.Errorf("a refusal changed\n%s\nto\n%s", was, got)
	}
	expect(t, "discard", w.approveLocal(manifest, localBody{"discard_data": true}), http.StatusOK, "")
	if got, want := w.standsAs("mine"), "3 local/mine installing 3.0.0 kv 0 refs 0 keys 0 no handles from -"; got != want {
		t.Errorf("discarded it stands as %s, want %s", got, want)
	}

	// One of another name may take it too: it is the admin who says whose it is. What the pair itself had
	// left makes way.
	expect(t, "remove", w.admin(http.MethodPost, addonInstallsPath+"/mine/remove", ""), http.StatusOK, "")
	if win := w.localWindow(manifest); len(win.Previous) != 2 || win.Previous[0].IID != "mine" || !win.Previous[0].Removed || win.Previous[1].Decide {
		t.Errorf("previous %+v", win.Previous)
	}
	expect(t, "transfer", w.approveLocal(manifest, localBody{"transfer_data": "other"}), http.StatusOK, "")
	if got, want := w.standsAs("other"), "3 local/mine installing 3.0.0 kv 1 refs 1 keys 1 handles from 2.0.2"; got != want || w.standsAs("mine") != "-" {
		t.Errorf("stands as %s, want %s; the pair's: %s", got, want, w.standsAs("mine"))
	}
}

// Another key of the author without a rotation is another publisher (§2.6). By the admin's mark it gets the
// data and the settings, and nothing the key before had: neither its sessions nor its secrets. The host is
// told to stop the build of the key before first.
func TestANewKeyOfTheAuthorTakesOver(t *testing.T) {
	w := newMarketWorld(t)
	w.installed(notes, notesNew)
	w.runs("notes", "current", 1)
	token := w.session(v3Other, v3Bootstrap(11))
	w.keptData("notes")
	w.exec(`UPDATE addon_installs SET handle_key = decode(repeat('ab', 32), 'hex') WHERE iid = 'notes'`)
	w.exec(`INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ('notes', 7, 1, 1)`)
	w.exec(`INSERT INTO addon_secrets (iid, name, key_id, nonce, ciphertext, set_at) VALUES ('notes', 'token', repeat('a', 16), decode(repeat('00', 12), 'hex'), decode(repeat('00', 17), 'hex'), 1)`)

	r := v3trusttest.Registry(w.now())
	r.Addons[1].Keys = r.Addons[0].Keys[:1]
	r.Seq++
	w.shelf.put(shelfRegistry, r)
	w.clock.Add(int64(addons.DocFresh/time.Second) + 1)
	win := w.window(notes, notesNew)
	if len(win.Previous) != 1 || win.Previous[0].Protocol != 3 || win.Previous[0].Proof != "registry" || win.Previous[0].Decide || win.InstalledVersion != "" {
		t.Fatalf("the window from %q, previous %+v", win.InstalledVersion, win.Previous)
	}
	w.outside.asked()
	w.outside.applyErr = errors.New("the disk is full")
	expect(t, "the host refuses", w.approve(notes, notesNew, transfer), http.StatusInternalServerError, "host_failed")
	w.outside.applyErr = nil
	if calls := w.outside.asked(); slices.Index(calls, "host.Stop notes") < 0 || slices.Index(calls, "host.Stop notes") > slices.IndexFunc(calls, func(c string) bool { return strings.HasPrefix(c, "host.Apply") }) {
		t.Errorf("told outside: %q", calls)
	}
	if got, want := w.standsAs("notes"), "3 beta/notes pending_consent 2.0.0 kv 1 refs 1 keys 1 handles from 2.0.0"; got != want {
		t.Errorf("undone it stands as %s, want %s", got, want)
	}
	expect(t, "approved again", w.approve(notes, notesNew, `, "ack": true`), http.StatusOK, "")
	if got, want := w.standsAs("notes"), "3 beta/notes installing 2.0.0 kv 1 refs 1 keys 1 handles from 2.0.0"; got != want {
		t.Errorf("stands as %s, want %s", got, want)
	}
	if n := w.count(`SELECT (SELECT count(*) FROM addon_secrets) + (SELECT count(*) FROM addon_contacts) + (SELECT count(*) FROM addon_tokens WHERE iid = 'notes') + (SELECT count(*) FROM addon_grants_v3 WHERE iid = 'notes' AND slot = 'next')`); n != 0 {
		t.Errorf("%d of what the key before had are left", n)
	}
	if got := call(w.via(v3Other, true), http.MethodGet, "/api/v1/addon/settings", "", "Authorization", "Bearer "+token); got.status != http.StatusUnauthorized {
		t.Errorf("the session of the key before: %d %s", got.status, got.body)
	}
}

// The bot goes to the new publisher with what the admin approves now (§8.2): a version that asks for it takes
// it over without a word on another holder, as nobody else had it, and one that does not ask leaves it.
func TestANewKeyOfTheHolderOfTheBot(t *testing.T) {
	w := newMarketWorld(t)
	take := func(key, more string, permissions ...v3trusttest.Doc) {
		t.Helper()
		r := asks(v3trusttest.Registry(w.now()), notes, permissions...)
		r.Addons[1].Keys, r.Seq = []ed25519.PrivateKey{v3trusttest.Key(key)}, w.clock.Load()
		w.shelf.put(shelfRegistry, r)
		w.clock.Add(int64(addons.DocFresh/time.Second) + 1)
		hash := w.window(notes, notesNew).ConsentSHA256
		expect(t, "by "+key, w.approveHash(notes, notesNew, hash, `, "ack": true, `+strings.Trim(w.credentials(more), "{}")), http.StatusOK, "")
	}
	take("beta", "", asksHolder)
	w.exec(`INSERT INTO addon_updates (update_id, body, holder_iid, kind, tg_id, created_at) VALUES (1, '{}', 'notes', 'message', 7, 1)`)
	take("gamma", `, "transfer_data": "notes"`, asksHolder)
	if w.slot() != "notes" || w.holding() != "notes" || w.count(`SELECT count(*) FROM addon_updates`) != 0 {
		t.Errorf("the bot is of %q, the scope of %q", w.slot(), w.holding())
	}
	take("delta", `, "transfer_data": "notes"`, asksUsers)
	if w.slot() != "" || w.holding() != "" {
		t.Errorf("without the scope the bot is of %q, the scope of %q", w.slot(), w.holding())
	}
}

// The admin is shown where the version of v3 of a stopped addon is (§16.8): by its repository, whatever
// name it has there, and never a stranger's of the same name.
func TestAddonSuccessor(t *testing.T) {
	w := newMarketWorld(t)
	w.publishRegistryV2(listedNotes, strings.NewReplacer("notes", "memo", "812345678", "5").Replace(listedNotes))
	w.stoppedV2("notes", notes, "", "registry", nil)
	w.stoppedV2("tools", "solo/tools", "", "source", v3trusttest.SourceID)
	w.stoppedV2("mine", "local/mine", "", "local", nil)
	w.stoppedV2("ghost", "beta/ghost", "", "registry", nil)
	w.stoppedV2("telegram", bot, "", "catalog", nil)
	for iid, want := range map[string]AddonSuccessorView{
		"notes":    {State: "available", Kind: "registry", Ref: notes, Version: notesNew, Proof: "registry"},
		"tools":    {State: "available", Kind: "source", SourceID: v3trusttest.SourceID, Ref: tools, Version: "0.2.0", Proof: "none", Reason: "source_unsigned"},
		"mine":     {State: "own"},
		"ghost":    {State: "unknown", Kind: "registry"},
		"telegram": {State: "available", Kind: "catalog", Ref: bot, Version: "3.0.2", Proof: "catalog"},
	} {
		got := w.admin(http.MethodGet, addonInstallsPath+"/"+iid+"/successor", "")
		expect(t, iid, got, http.StatusOK, "")
		if view := decoded[AddonSuccessorView](t, got); view != want {
			t.Errorf("%s: %+v, want %+v", iid, view, want)
		}
	}
	w.exec(`UPDATE addon_installs SET repo_id = 5 WHERE iid = 'notes'`)
	if view := decoded[AddonSuccessorView](t, w.admin(http.MethodGet, addonInstallsPath+"/notes/successor", "")); view.State != "none" {
		t.Errorf("of another repository: %+v", view)
	}
	expect(t, "one of v3", w.admin(http.MethodGet, v3InstallPath+"/successor", ""), http.StatusNotFound, "not_found")
}
