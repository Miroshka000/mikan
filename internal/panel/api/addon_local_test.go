package api

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

const localConsentPath = addonInstallsPath + "/consent"

var asksRouting = v3trusttest.Doc{"scope": "traffic-control:write", "why": v3trusttest.Doc{"en": "Route"}}

// localManifest is an unsigned manifest of ref with permissions, as edit leaves it.
func localManifest(ref, version string, edit func(v3trusttest.Doc), permissions ...v3trusttest.Doc) string {
	doc := v3trusttest.Manifest(ref, version, v3trusttest.Key("me"))
	delete(doc, "publisher")
	if len(permissions) > 0 {
		doc["permissions"] = permissions
	}
	if edit != nil {
		edit(doc)
	}
	return string(v3trusttest.Write(doc))
}

// asProcess makes a manifest that of a process of the admin's own.
func asProcess(doc v3trusttest.Doc) { doc["runtime"] = v3trusttest.Doc{"type": "external"} }

// signedManifest is a manifest of ref by the key "me", with its .sig file by the key named by.
func signedManifest(ref, by string) (body, sig string) {
	raw := v3trusttest.Write(v3trusttest.Manifest(ref, "1.0.0", v3trusttest.Key("me")))
	return string(raw), v3trusttest.SigText(addontrust.ContextManifest, v3trusttest.Key(by), raw) + "\n"
}

type localBody map[string]any

func (w *v3World) postLocal(path string, body localBody) addonAnswer {
	w.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		w.t.Fatal(err)
	}
	return w.admin(http.MethodPost, path, string(raw))
}

func (w *v3World) localWindow(manifest string) v3consent.ConsentWindow {
	w.t.Helper()
	got := w.postLocal(localConsentPath, localBody{"manifest": manifest})
	expect(w.t, "the window", got, http.StatusOK, "")
	return decoded[v3consent.ConsentWindow](w.t, got)
}

// approveLocal approves manifest by the window of now, with the admin's word and password, and the
// members of more over them.
func (w *v3World) approveLocal(manifest string, more localBody) addonAnswer {
	w.t.Helper()
	body := localBody{}
	if err := json.Unmarshal([]byte(w.credentials("")), &body); err != nil {
		w.t.Fatal(err)
	}
	body["manifest"], body["consent_sha256"], body["ack"] = manifest, w.localWindow(manifest).ConsentSHA256, true
	maps.Copy(body, more)
	return w.postLocal(addonInstallsPath, body)
}

// A manifest the admin uploads may be anybody's work: whatever breaks a rule of his own addons (Р32) is
// refused with its code before the window and at the install, and leaves nothing.
func TestLocalManifestIsHeldToItsRules(t *testing.T) {
	w := newMarketWorld(t)
	w.devModeOn()
	signed, sig := signedManifest("me/mine", "me")
	_, foreign := signedManifest("me/mine", "somebody")
	official, officialSig := signedManifest("getmikan/mine", "me")
	reserved, reservedSig := signedManifest("local/mine", "me")
	for name, c := range map[string]struct {
		manifest, sig string
		status        int
		code          string
	}{
		"unsigned outside of local/":        {localManifest("acme/extra", "1.0.0", nil), "", http.StatusForbidden, "manifest_signature"},
		"a key named and no signature":      {signed, "", http.StatusForbidden, "manifest_signature"},
		"another's signature":               {signed, foreign, http.StatusForbidden, "manifest_signature"},
		"changed after the signature":       {strings.Replace(signed, "For the tests", "For the tricks", 1), sig, http.StatusForbidden, "manifest_signature"},
		"signed as getmikan":                {official, officialSig, http.StatusForbidden, "ns_reserved"},
		"signed in local/":                  {reserved, reservedSig, http.StatusForbidden, "ns_reserved"},
		"no manifest":                       {"[]", "", http.StatusUnprocessableEntity, "manifest_invalid"},
		"larger than a manifest may be":     {localManifest("local/extra", "1.0.0", nil) + strings.Repeat(" ", 64<<10), "", http.StatusUnprocessableEntity, "manifest_invalid"},
		"the routing for an image, in mode": {localManifest("local/extra", "1.0.0", nil, asksRouting), "", http.StatusForbidden, "tier_denied"},
	} {
		body := localBody{"manifest": c.manifest, "sig": c.sig}
		expect(t, name+": the window", w.postLocal(localConsentPath, body), c.status, c.code)
		body["consent_sha256"], body["ack"] = strings.Repeat("a", 64), true
		expect(t, name+": the install", w.postLocal(addonInstallsPath, body), c.status, c.code)
	}
	if w.left() != 0 || len(w.outside.asked()) != 0 {
		t.Error("something is left of a manifest refused")
	}
}

// The admin's own addon is approved by the window he saw as any other (§4.8), always with his word on
// its code (Р33), and its update names what changes and moves the data (§11.5).
func TestInstallAndUpdateLocalAddon(t *testing.T) {
	w := newMarketWorld(t)
	first := localManifest("local/mine", "1.0.0", asProcess, asksHolder)
	win := w.localWindow(first)
	if !win.RequiresAck || !win.RequiresReauth || win.Publisher != nil || win.InstalledVersion != "" || w.left() != 0 {
		t.Fatalf("the window %+v, left %d", win, w.left())
	}
	other := localManifest("local/mine", "1.0.0", asProcess, asksHolder, asksUsers)
	expect(t, "other bytes than the window's", w.approveLocal(other, localBody{"consent_sha256": win.ConsentSHA256}), http.StatusConflict, "permissions_changed")
	expect(t, "no word on the code", w.approveLocal(first, localBody{"ack": false}), http.StatusUnprocessableEntity, "validation")
	expect(t, "no password", w.approveLocal(first, localBody{"password": ""}), http.StatusUnprocessableEntity, "validation")
	expect(t, "an installation there is not", w.approveLocal(first, localBody{"iid": "nobody"}), http.StatusNotFound, "not_found")
	if w.left() != 0 {
		t.Fatal("a refused approval left something")
	}

	got := w.approveLocal(first, nil) // bot:holder is no scope of the developer mode (§16.11)
	expect(t, "install", got, http.StatusOK, "")
	if card := decoded[AddonInstallView](t, got); card.IID != "mine" || card.Tier != "local" || card.SourceKind != "local" || card.PublisherFP != "" {
		t.Fatalf("card %+v", card.AddonInstallBrief)
	}
	w.runs("mine", "current", 1)

	second := localManifest("local/mine", "1.1.0", asProcess, asksHolder, asksUsers)
	if win := w.localWindow(second); win.InstalledVersion != "1.0.0" || len(win.Diff.Added) == 0 {
		t.Errorf("the window of the update: from %q, %+v", win.InstalledVersion, win.Diff)
	}
	got = w.approveLocal(second, localBody{"iid": "mine"})
	expect(t, "update", got, http.StatusOK, "")
	if card := decoded[AddonInstallView](t, got); card.Version != "1.0.0" || card.Update == nil || card.Update.Version != "1.1.0" {
		t.Errorf("card %+v", card.AddonInstallBrief)
	}
	if n := w.count(`SELECT count(*) FROM addon_runtime WHERE iid = 'mine' AND migrate_from = '1.0.0'`); n != 1 {
		t.Error("the data are not to be moved")
	}
}

// A process of the admin's own gets the scopes of the developer mode while it lasts (§2.8, Р23).
func TestLocalAddonInDeveloperMode(t *testing.T) {
	w := newMarketWorld(t)
	routing := localManifest("local/router", "1.0.0", asProcess, asksRouting)
	expect(t, "outside of the mode", w.postLocal(localConsentPath, localBody{"manifest": routing}), http.StatusForbidden, "tier_denied")
	until := w.devModeOn()
	expect(t, "in the mode", w.approveLocal(routing, nil), http.StatusOK, "")
	if got := w.count(`SELECT dev_until FROM addon_grants_v3 WHERE iid = 'router'`); got != until.Unix() {
		t.Errorf("dev_until %d, want the mode's end %d", got, until.Unix())
	}
}

// asBuilt makes a manifest that of an image mikan addon build named.
func asBuilt(doc v3trusttest.Doc) {
	doc["runtime"].(v3trusttest.Doc)["image"] = "mikan-local/router"
}

// The developer mode covers an image that is on the host's record of its builds, and no other whatever
// its name (§2.8). The window shows what it is made of, and the record gone since is another window.
func TestBuiltAddonInDeveloperMode(t *testing.T) {
	w := newMarketWorld(t)
	routing := localManifest("local/router", "1.0.0", asBuilt, asksRouting)
	built := v3host.Build{ImageID: v3trusttest.Digest("local/router", "1.0.0"), LocalBuild: v3host.LocalBuild{Ref: "local/router",
		ContextSHA256: strings.Repeat("ab", 32), From: []string{"FROM <b>scratch</b>"}, External: []string{"ADD https://acme.dev/x /x"}, BuiltAt: 1797920000000}}
	onRecord := func(records ...v3host.Build) { w.outside.builds.records = records }

	onRecord(built)
	expect(t, "outside of the mode", w.postLocal(localConsentPath, localBody{"manifest": routing}), http.StatusForbidden, "tier_denied")
	until := w.devModeOn()
	win := w.localWindow(routing)
	if b := win.Build; b == nil || b.ImageID != win.Digest || b.ContextSHA256 != built.ContextSHA256 || !slices.Equal(b.From, built.From) ||
		!slices.Equal(b.External, built.External) || b.BuiltAt.UnixMilli() != built.BuiltAt {
		t.Errorf("the build in the window: %+v", b)
	}

	onRecord()
	expect(t, "loaded by docker, or of a registry", w.postLocal(localConsentPath, localBody{"manifest": routing}), http.StatusForbidden, "tier_denied")
	body := localBody{}
	if err := json.Unmarshal([]byte(w.credentials("")), &body); err != nil {
		t.Fatal(err)
	}
	body["manifest"], body["consent_sha256"], body["ack"] = routing, win.ConsentSHA256, true
	expect(t, "the record went after the window", w.postLocal(addonInstallsPath, body), http.StatusConflict, "permissions_changed")
	if w.left() != 0 {
		t.Fatal("a refused approval left something")
	}

	onRecord(built)
	expect(t, "in the mode", w.approveLocal(routing, nil), http.StatusOK, "")
	if got := w.count(`SELECT dev_until FROM addon_grants_v3 WHERE iid = 'router'`); got != until.Unix() {
		t.Errorf("dev_until %d, want the mode's end %d", got, until.Unix())
	}
	card := decoded[AddonInstallView](t, w.admin(http.MethodGet, addonInstallsPath+"/router", ""))
	if g := card.Grant; g == nil || g.Refused != "" || len(g.Scopes) != 1 || !g.Scopes[0].Given {
		t.Errorf("the grant of the installation reads %+v", g)
	}
}

// The admin sees his builds with the manifests they are installed by.
func TestListAddonBuilds(t *testing.T) {
	w := newMarketWorld(t)
	list := func() string {
		t.Helper()
		got := w.admin(http.MethodGet, addonInstallsPath+"/builds", "")
		expect(t, "the list", got, http.StatusOK, "")
		return got.body
	}
	if body := list(); !strings.Contains(body, `"builds":[]`) {
		t.Errorf("no builds: %s", body)
	}
	one, two := v3trusttest.Digest("local/one", "1"), v3trusttest.Digest("local/two", "1")
	from := []string{"FROM scratch"}
	w.outside.builds = outsideBuilds{manifests: map[string]string{one: `{"manifest": 3}`}, records: []v3host.Build{
		{ImageID: one, LocalBuild: v3host.LocalBuild{Ref: "local/one", From: from, BuiltAt: 1}}, {ImageID: two, LocalBuild: v3host.LocalBuild{Ref: "local/two", From: from, BuiltAt: 1}}}}
	var got struct{ Builds []AddonLocalBuild }
	if err := json.Unmarshal([]byte(list()), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Builds) != 2 || got.Builds[0].Ref != "local/one" || got.Builds[0].ImageID != one || got.Builds[0].Manifest != `{"manifest": 3}` ||
		got.Builds[1].Manifest != "" || got.Builds[1].External == nil {
		t.Errorf("builds %+v", got.Builds)
	}
}

// Any manifest may carry the name of an unsigned addon, so what a removed one left goes to the new code
// by the admin's decision alone, and is there no more for code he does not give it to.
func TestUnsignedLocalAddonGetsKeptDataByDecision(t *testing.T) {
	w := newMarketWorld(t)
	manifest := localManifest("local/mine", "1.0.0", nil)
	remove := func() {
		t.Helper()
		expect(t, "remove", w.admin(http.MethodPost, addonInstallsPath+"/mine/remove", ""), http.StatusOK, "")
	}
	const data = `SELECT (SELECT count(*) FROM addon_kv WHERE addon_id = 'mine') + (SELECT count(*) FROM addon_account_refs WHERE iid = 'mine')
	  + (SELECT count(*) FROM addon_annotations WHERE iid = 'mine')
	  + (SELECT count(*) FROM addon_installs WHERE iid = 'mine' AND handle_key IS NOT NULL)`
	refused := func(name string, more localBody, location, code string) {
		t.Helper()
		got := w.approveLocal(manifest, more)
		expect(t, name, got, http.StatusUnprocessableEntity, "validation")
		if !strings.Contains(got.body, `"`+location+`"`) || !strings.Contains(got.body, `"`+code+`"`) {
			t.Errorf("%s: %s", name, got.body)
		}
	}

	refused("nothing was kept to transfer", localBody{"transfer_data": "mine"}, "body.transfer_data", "choice_invalid")
	refused("nothing was kept to discard", localBody{"discard_data": true}, "body.discard_data", "choice_invalid")
	expect(t, "install", w.approveLocal(manifest, nil), http.StatusOK, "")
	w.exec(`INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ('mine', 'k', '"v"', 1, 1)`)
	w.exec(`INSERT INTO addon_account_refs (iid, ref, tg_id) VALUES ('mine', 'acc_1', 7)`)
	w.exec(`INSERT INTO addon_annotations (iid, user_id, key, value, updated_at) VALUES ('mine', $1, 'k', 'v', 1)`, w.addUser("anna"))
	w.exec(`UPDATE addon_installs SET handle_key = decode(repeat('ab', 32), 'hex') WHERE iid = 'mine'`)
	remove()

	for name, more := range map[string]localBody{
		"no decision":    nil,
		"both of them":   {"transfer_data": "mine", "discard_data": true},
		"another's data": {"transfer_data": v3IID},
	} {
		refused(name, more, "body.transfer_data", "addon_not_confirmed")
	}
	if n := w.count(data + ` + (SELECT count(*) FROM addon_installs WHERE iid = 'mine' AND state = 'removed')`); n != 5 {
		t.Fatalf("a refusal changed what is kept: %d of 5", n)
	}

	expect(t, "transfer", w.approveLocal(manifest, localBody{"transfer_data": "mine"}), http.StatusOK, "")
	if n := w.count(data); n != 4 {
		t.Errorf("transferred %d of 4", n)
	}
	remove()

	w.outside.applyErr = errors.New("the disk is full")
	expect(t, "discard, and the host refuses", w.approveLocal(manifest, localBody{"discard_data": true}), http.StatusInternalServerError, "host_failed")
	w.outside.applyErr = nil
	if n := w.count(data); n != 0 {
		t.Errorf("%d of what was discarded came back", n)
	}
	expect(t, "discard", w.approveLocal(manifest, localBody{"discard_data": true}), http.StatusOK, "")
	if n := w.count(data + ` + (SELECT count(*) FROM addon_runtime WHERE iid = 'mine' AND migrate_from <> '')`); n != 0 {
		t.Errorf("%d of what was discarded is there for the new code", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.installed' AND details::TEXT LIKE '%discarded%'`); n != 2 {
		t.Errorf("the journal has %d decisions to discard, want 2", n)
	}
}
