package v3store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
)

func TestInstallByIIDJoinsGrantAndHostState(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "referrals", 3)
	addGrant(t, st, "referrals", map[string]StoredPermission{
		"users:grant":  {Objects: []addonauth.Selector{addonauth.SelectorContacts}, Fields: []addonauth.FieldClass{addonauth.ClassPublic}, Limits: map[string]int64{"days_per_day": 300}},
		"users:create": {Limits: map[string]int64{"users_per_day": 10}, Lists: map[string][]int64{"tariffs": {2, 5}}},
		"catalog:write": {Limits: map[string]int64{"changes_per_day": 20},
			Ranges: map[string]v3auth.PriceRanges{"price_per_30d_bounds": {"RUB": {Min: 10000, Max: 50000}}}},
	})
	host := NewHostTable()
	host.Run("referrals", HostRuntime{Epoch: 4, RunningDigest: "sha256:build", Addr: bridgeAddr}, "", "")

	inst, err := NewInstalls(st.Q, host).InstallByIID(context.Background(), "referrals")
	if err != nil {
		t.Fatal(err)
	}
	if inst.Ref != "acme/referrals" || inst.Tier != addonauth.TierCommunity || inst.Epoch != 4 || inst.Addr != bridgeAddr || inst.CredentialEpoch != 0 {
		t.Fatalf("install = %+v", inst)
	}
	if inst.State != v3auth.InstallRunning || inst.SourceKind != v3auth.SourceRegistry || inst.SourceID != 0 ||
		inst.ManifestSHA256 != sha256Hex(manifestBody("acme/referrals", "1.4.0")) || inst.Next != nil {
		t.Fatalf("install = %+v", inst)
	}
	g := inst.Grant
	if g == nil || g.Slot != v3auth.SlotCurrent || g.Rev != 7 || g.State != v3auth.GrantActive || g.ContactsWindowDays != 90 ||
		!g.DevUntil.Equal(time.Unix(devUntil, 0)) || g.ApprovedBy != 0 || g.ConsentSHA256 != strings.Repeat("c", 64) {
		t.Fatalf("grant = %+v", g)
	}
	p := g.Permissions["users:grant"]
	if !slices.Equal(p.Objects, []addonauth.Selector{addonauth.SelectorContacts}) || p.Limits["days_per_day"] != 300 {
		t.Fatalf("permission = %+v", p)
	}
	// The allowlist and the ranges sit apart from the numbers of limits, which they would not
	// parse among.
	if !slices.Equal(g.Allowlists["users:create"]["tariffs"], []int64{2, 5}) || g.Permissions["users:create"].Limits["users_per_day"] != 10 || len(g.Allowlists) != 1 {
		t.Fatalf("allowlists = %+v", g.Allowlists)
	}
	if g.Ranges["catalog:write"]["price_per_30d_bounds"]["RUB"] != (v3auth.PriceBounds{Min: 10000, Max: 50000}) ||
		g.Permissions["catalog:write"].Limits["changes_per_day"] != 20 || len(g.Ranges) != 1 {
		t.Fatalf("ranges = %+v", g.Ranges)
	}
	if !slices.Equal(g.Segments["users:grant"].Tariffs, []int64{3}) {
		t.Fatalf("segments = %+v", g.Segments)
	}
}

// An update the host has not started yet waits in the slot next with the grant of its build;
// the running build keeps the grant of current until the host runs the new one (§11.5).
func TestInstallGrantIsTheRunningBuilds(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "referrals", 3)
	addGrant(t, st, "referrals", nil)
	next := addManifest(t, st, "acme/referrals", "1.5.0")
	bundle := "sha256:" + strings.Repeat("a", 64)
	exec(t, st, `INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, denied_optional,
			inactive, events, ui_bundle, approved_at)
		VALUES ('referrals', 'next', 8, 'active', 'sha256:next', $1, repeat('d', 64), '{billing.payments:read}',
			'[{"point": "ui.slots", "reason": "unsupported"}, {"scope": "bot:send", "reason": "phase"}]', '{user.created,payment.paid}', $2, 2)`,
		next, bundle)
	host := NewHostTable()
	installs := NewInstalls(st.Q, host)
	slotOf := func(running string) (v3auth.GrantSlot, *v3auth.GrantRecord) {
		t.Helper()
		host.Run("referrals", HostRuntime{Epoch: 2, RunningDigest: running, Addr: bridgeAddr}, "", "")
		inst, err := installs.InstallByIID(context.Background(), "referrals")
		if err != nil || inst.Grant == nil {
			t.Fatalf("running %s: %+v, %v", running, inst, err)
		}
		return inst.Grant.Slot, inst.Next
	}
	for _, c := range []struct {
		running string
		want    v3auth.GrantSlot
	}{
		{"sha256:build", v3auth.SlotCurrent},
		{"sha256:next", v3auth.SlotNext},
		// A build of neither slot: current, whose digest the token service refuses (grant_digest).
		{"sha256:other", v3auth.SlotCurrent},
	} {
		if got, n := slotOf(c.running); got != c.want || n == nil || n.Digest != "sha256:next" {
			t.Errorf("running %s: slot %s, next %+v; want %s", c.running, got, n, c.want)
		}
	}
	_, n := slotOf("sha256:next")
	if n.Slot != v3auth.SlotNext || n.Rev != 8 || n.ManifestSHA256 != next || n.ConsentSHA256 != strings.Repeat("d", 64) ||
		!slices.Equal(n.DeniedOptional, []string{"billing.payments:read"}) || !slices.Equal(n.Events, []string{"user.created", "payment.paid"}) ||
		!slices.Equal(n.Inactive, []v3auth.Inactive{{Point: "ui.slots", Reason: "unsupported"}, {Scope: "bot:send", Reason: "phase"}}) ||
		n.UIBundle != bundle || !n.DevUntil.IsZero() || n.Reason != "" || !n.SuspendedAt.IsZero() {
		t.Fatalf("next = %+v", n)
	}
	// With current gone, next is the only grant there is, whichever build runs.
	exec(t, st, `DELETE FROM addon_grants_v3 WHERE slot = 'current'`)
	if got, _ := slotOf("sha256:build"); got != v3auth.SlotNext {
		t.Fatalf("without current: slot %s", got)
	}
}

// What the admin and the host see of an installation: its state and why, where it came from,
// and a suspended grant with its reason and time (§4.9, §11.4).
func TestInstallReadsItsStateAndSource(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	addInstall(t, st, "referrals", 3)
	addGrant(t, st, "referrals", nil)
	source := addSource(t, st)
	exec(t, st, `UPDATE addon_installs SET state = 'revoked', state_reason = 'key leaked', source_kind = 'source', source_id = $1`, source)
	exec(t, st, `UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'revoked', suspended_at = 1800000000`)

	inst, err := NewInstalls(st.Q, NewHostTable()).InstallByIID(ctx, "referrals")
	if err != nil {
		t.Fatal(err)
	}
	if inst.State != v3auth.InstallRevoked || inst.StateReason != "key leaked" || inst.SourceKind != v3auth.SourceThirdParty || inst.SourceID != source {
		t.Fatalf("install = %+v", inst)
	}
	g := inst.Grant
	if g == nil || g.State != v3auth.GrantSuspended || g.Reason != v3auth.SuspendRevoked || !g.SuspendedAt.Equal(time.Unix(1_800_000_000, 0)) {
		t.Fatalf("grant = %+v", g)
	}
}

func TestInstallWithoutGrantOrContainer(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "fresh", 3)
	inst, err := NewInstalls(st.Q, NewHostTable()).InstallByIID(context.Background(), "fresh")
	if err != nil {
		t.Fatal(err)
	}
	// Not running: no address any peer could match, and no grant to act by.
	if inst.Grant != nil || inst.Next != nil || inst.Addr.IsValid() || inst.Epoch != 0 {
		t.Fatalf("install = %+v", inst)
	}
}

// A v1 or v2 installation step 10 kept, stopped, never authenticates as v3.
func TestInstallOfOldProtocolIsNotFound(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "telegram", 2)
	addGrant(t, st, "telegram", map[string]StoredPermission{})
	host := NewHostTable()
	host.Run("telegram", HostRuntime{Epoch: 1, Addr: bridgeAddr}, "", "")
	installs := NewInstalls(st.Q, host)
	for _, iid := range []string{"telegram", "missing"} {
		if _, err := installs.InstallByIID(context.Background(), iid); !errors.Is(err, v3auth.ErrNotFound) {
			t.Fatalf("%s: err = %v, want ErrNotFound", iid, err)
		}
	}
}

func TestInstallByCredential(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	host := NewHostTable()
	host.Run("subs", HostRuntime{Epoch: 4, Addr: bridgeAddr}, hashOf("mab_old"), "")
	host.Run("subs", HostRuntime{Epoch: 5, Addr: bridgeAddr}, "", hashOf("1:mbt_bot"))
	installs := NewInstalls(st.Q, host)
	ctx := context.Background()

	inst, err := installs.InstallByBootstrap(ctx, hashOf("mab_old"))
	if err != nil || inst.IID != "subs" || inst.CredentialEpoch != 4 || inst.Epoch != 5 {
		t.Fatalf("by bootstrap = %+v, %v", inst, err)
	}
	inst, err = installs.InstallByBotToken(ctx, hashOf("1:mbt_bot"))
	if err != nil || inst.CredentialEpoch != 5 {
		t.Fatalf("by bot token = %+v, %v", inst, err)
	}
	// A bootstrap is not a bot token, and an unknown hash is nobody's.
	for name, find := range map[string]func() (v3auth.Install, error){
		"bootstrap as bot":  func() (v3auth.Install, error) { return installs.InstallByBotToken(ctx, hashOf("mab_old")) },
		"bot as bootstrap":  func() (v3auth.Install, error) { return installs.InstallByBootstrap(ctx, hashOf("1:mbt_bot")) },
		"unknown bootstrap": func() (v3auth.Install, error) { return installs.InstallByBootstrap(ctx, hashOf("mab_other")) },
	} {
		if _, err := find(); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("%s: err = %v, want ErrNotFound", name, err)
		}
	}
}

// The host may still hold a credential of an installation the panel removed.
func TestInstallByCredentialOfRemovedInstall(t *testing.T) {
	st := openStore(t)
	host := NewHostTable()
	host.Run("gone", HostRuntime{Epoch: 1, Addr: bridgeAddr}, hashOf("mab_gone"), "")
	if _, err := NewInstalls(st.Q, host).InstallByBootstrap(context.Background(), hashOf("mab_gone")); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}
