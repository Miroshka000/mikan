package v3store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
)

func TestInstallByIIDJoinsGrantAndHostState(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "referrals", 3)
	addGrant(t, st, "referrals", "active", map[string]StoredPermission{
		"users:grant":  {Objects: []addonauth.Selector{addonauth.SelectorContacts}, Fields: []addonauth.FieldClass{addonauth.ClassPublic}, Limits: map[string]int64{"days_per_day": 300}},
		"users:create": {Limits: map[string]int64{"users_per_day": 10}, Lists: map[string][]int64{"tariffs": {2, 5}}},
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
	g := inst.Grant
	if g == nil || g.Rev != 7 || g.State != v3auth.GrantActive || g.ContactsWindowDays != 90 || !g.DevMode || g.ApprovedBy != 0 {
		t.Fatalf("grant = %+v", g)
	}
	p := g.Permissions["users:grant"]
	if !slices.Equal(p.Objects, []addonauth.Selector{addonauth.SelectorContacts}) || p.Limits["days_per_day"] != 300 {
		t.Fatalf("permission = %+v", p)
	}
	// The allowlist sits apart from the numbers of limits, which it would not parse among.
	if !slices.Equal(g.Allowlists["users:create"]["tariffs"], []int64{2, 5}) || g.Permissions["users:create"].Limits["users_per_day"] != 10 || len(g.Allowlists) != 1 {
		t.Fatalf("allowlists = %+v", g.Allowlists)
	}
	if !slices.Equal(g.Segments["users:grant"].Tariffs, []int64{3}) {
		t.Fatalf("segments = %+v", g.Segments)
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
	if inst.Grant != nil || inst.Addr.IsValid() || inst.Epoch != 0 {
		t.Fatalf("install = %+v", inst)
	}
}

// A v1 or v2 installation step 10 kept, stopped, never authenticates as v3.
func TestInstallOfOldProtocolIsNotFound(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "telegram", 2)
	addGrant(t, st, "telegram", "active", map[string]StoredPermission{})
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
