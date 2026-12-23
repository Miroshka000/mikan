package v3store

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"testing"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
)

// wantedCase is an installation in state with the slots of its grant, each active or suspended for
// a reason, "" for one it does not have, and what the host is to make of it.
type wantedCase struct {
	iid           string
	state         v3auth.InstallState
	current, next string
	run           bool
	build         v3auth.GrantSlot
	fallback      bool
}

// wantedCases are the states of §11.4 the panel stores with the slots each can have.
var wantedCases = []wantedCase{
	{iid: "running", state: v3auth.InstallRunning, current: "active", run: true, build: v3auth.SlotCurrent},
	{iid: "running-update", state: v3auth.InstallRunning, current: "active", next: "active", run: true, build: v3auth.SlotNext, fallback: true},
	{iid: "running-revoked-update", state: v3auth.InstallRunning, current: "active", next: "revoked", run: true, build: v3auth.SlotCurrent},
	{iid: "installing", state: v3auth.InstallInstalling, current: "active", run: true, build: v3auth.SlotCurrent},
	{iid: "installing-update", state: v3auth.InstallInstalling, current: "active", next: "active", run: true, build: v3auth.SlotNext, fallback: true},
	{iid: "consent", state: v3auth.InstallPendingConsent, current: "active", run: true, build: v3auth.SlotCurrent},
	{iid: "consent-given", state: v3auth.InstallPendingConsent, current: "active", next: "active", run: true, build: v3auth.SlotNext, fallback: true},
	{iid: "suspended", state: v3auth.InstallSuspended, current: "admin", build: v3auth.SlotCurrent},
	{iid: "suspended-update", state: v3auth.InstallSuspended, current: "emergency_stop", next: "emergency_stop", build: v3auth.SlotCurrent},
	{iid: "suspended-updated", state: v3auth.InstallSuspended, current: "admin", next: "active", run: true, build: v3auth.SlotNext},
	{iid: "stopped", state: v3auth.InstallStopped, current: "active", build: v3auth.SlotCurrent},
	{iid: "stopped-update", state: v3auth.InstallStopped, current: "active", next: "active", build: v3auth.SlotNext},
	{iid: "stopped-suspended", state: v3auth.InstallStopped, current: "dev_mode", build: v3auth.SlotCurrent},
	{iid: "crashloop", state: v3auth.InstallCrashloop, current: "active", build: v3auth.SlotCurrent},
	{iid: "crashloop-update", state: v3auth.InstallCrashloop, current: "active", next: "active", build: v3auth.SlotNext},
	{iid: "revoked", state: v3auth.InstallRevoked, current: "revoked", build: v3auth.SlotCurrent},
	{iid: "revoked-updated", state: v3auth.InstallRevoked, current: "revoked", next: "active", run: true, build: v3auth.SlotNext},
	{iid: "outdated", state: v3auth.InstallOutdated, current: "outdated", build: v3auth.SlotCurrent},
	{iid: "outdated-updated", state: v3auth.InstallOutdated, current: "outdated", next: "active", run: true, build: v3auth.SlotNext},
}

// add adds the installation of the case, its slots of revs 4 and 5, the update with bot:holder.
func (c wantedCase) add(t *testing.T, st *store.Store) {
	t.Helper()
	addInstall(t, st, c.iid, 3)
	exec(t, st, `UPDATE addon_installs SET state = $2 WHERE iid = $1`, c.iid, string(c.state))
	for slot, state := range map[v3auth.GrantSlot]string{v3auth.SlotCurrent: c.current, v3auth.SlotNext: c.next} {
		if state == "" {
			continue
		}
		b := c.buildOf(slot)
		permissions := `{"users:read": {"objects": ["all"]}}`
		if b.Holder {
			permissions = `{"bot:holder": {}, "users:read": {"objects": ["all"]}}`
		}
		addManifest(t, st, "acme/"+c.iid, b.Version)
		exec(t, st, `INSERT INTO addon_grants_v3 (iid, slot, rev, state, suspend_reason, suspended_at, digest, manifest_sha256, consent_sha256,
				permissions, approved_at)
			VALUES ($1, $2, $3, CASE $4 WHEN 'active' THEN 'active' ELSE 'suspended' END, CASE $4 WHEN 'active' THEN '' ELSE $4 END,
				CASE $4 WHEN 'active' THEN NULL ELSE 7 END, $5, $6, repeat('c', 64), $7, 1)`,
			c.iid, string(slot), b.Rev, state, b.Digest, b.ManifestSHA256, permissions)
	}
}

// buildOf is the build a slot of the case approves.
func (c wantedCase) buildOf(slot v3auth.GrantSlot) Build {
	version, b := "1.4.0", Build{Rev: 4, Digest: "sha256:build"}
	if slot == v3auth.SlotNext {
		version, b = "1.5.0", Build{Rev: 5, Digest: "sha256:next", Holder: true}
	}
	b.Version, b.ManifestSHA256 = version, sha256Hex(manifestBody("acme/"+c.iid, version))
	return b
}

func (c wantedCase) want() Wanted {
	w := Wanted{IID: c.iid, Ref: "acme/" + c.iid, Tier: "community", SourceKind: v3auth.SourceRegistry, State: c.state, Run: c.run, Build: c.buildOf(c.build),
		Update: c.build == v3auth.SlotNext}
	if c.fallback {
		current := c.buildOf(v3auth.SlotCurrent)
		w.Fallback = &current
	}
	return w
}

// What the host is to run goes by the state and the slots of every installation together (§11.4,
// §11.5): the approved update rather than the build in force, which it goes back to while that is
// approved still; nothing of one the admin or the host stopped, nor of a suspended build. An update
// approved over a suspension, as to a safe version after a revocation, runs, with nothing to go back
// to. A removed installation is told of as that; one without a grant, and one of protocol 1 or 2,
// not at all. It is one query, whatever the number of installations.
func TestWantedGoesByStateAndSlots(t *testing.T) {
	st := openStore(t)
	want := map[string]Wanted{"gone": {IID: "gone", Ref: "acme/gone", Tier: "community", SourceKind: v3auth.SourceRegistry, State: v3auth.InstallRemoved, Removed: true}}
	for _, c := range wantedCases {
		c.add(t, st)
		want[c.iid] = c.want()
	}
	addInstall(t, st, "gone", 3)
	exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = 5 WHERE iid = 'gone'`)
	addInstall(t, st, "unapproved", 3)
	addInstall(t, st, "of-v2", 2)
	exec(t, st, `UPDATE addon_installs SET state = 'stopped', state_reason = 'protocol_removed' WHERE iid = 'of-v2'`)
	addInstall(t, st, "of-v1-gone", 1)
	exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = 5 WHERE iid = 'of-v1-gone'`)

	statements := 0
	counted, err := storetest.WithFault(context.Background(), st, func(string) error {
		statements++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer counted.Close()
	got, err := NewInstalls(counted.Q, NewHostTable()).Wanted(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if statements != 1 {
		t.Errorf("%d statements, want one", statements)
	}
	iids := make([]string, len(got))
	for i, w := range got {
		iids[i] = w.IID
		if !reflect.DeepEqual(w, want[w.IID]) {
			t.Errorf("%s: %+v (fallback %+v), want %+v (fallback %+v)", w.IID, w, w.Fallback, want[w.IID], want[w.IID].Fallback)
		}
	}
	if !slices.Equal(iids, slices.Sorted(maps.Keys(want))) {
		t.Errorf("told of %q, want %q", iids, slices.Sorted(maps.Keys(want)))
	}
}

// The mark of a stop the states already tell of comes with the installation: the host's word on it is
// another file's.
func TestWantedTellsTheStopSeen(t *testing.T) {
	st := openStore(t)
	c := wantedCases[0]
	c.add(t, st)
	exec(t, st, `INSERT INTO addon_runtime (iid, host_stop_seen) VALUES ($1, 'a1b2')`, c.iid)
	got, err := NewInstalls(st.Q, NewHostTable()).Wanted(context.Background())
	if err != nil || len(got) != 1 || got[0].StopSeen != "a1b2" {
		t.Fatalf("%+v, %v", got, err)
	}
}

// The host is told by which source an installation came: that names the documents it checks a build by.
func TestWantedTellsTheSource(t *testing.T) {
	st := openStore(t)
	c := wantedCases[0]
	c.add(t, st)
	source := addSource(t, st)
	exec(t, st, `UPDATE addon_installs SET source_kind = 'source', source_id = $2 WHERE iid = $1`, c.iid, source)
	got, err := NewInstalls(st.Q, NewHostTable()).Wanted(context.Background())
	if err != nil || len(got) != 1 || got[0].SourceKind != v3auth.SourceThirdParty || got[0].SourceID != source {
		t.Fatalf("%+v, %v", got, err)
	}
}

// The bytes of the manifests come as they were signed; one the panel does not hold is left out.
func TestManifestsAreTheBytesApproved(t *testing.T) {
	st := openStore(t)
	first, second := addManifest(t, st, worldRef, "1.4.0"), addManifest(t, st, worldRef, "1.5.0")
	got, err := NewInstalls(st.Q, NewHostTable()).Manifests(context.Background(), []string{first, second, sha256Hex(nil)})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{first: manifestBody(worldRef, "1.4.0"), second: manifestBody(worldRef, "1.5.0")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
}
