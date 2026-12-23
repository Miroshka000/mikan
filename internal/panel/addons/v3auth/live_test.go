package v3auth_test

import (
	"context"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
)

// What an installation shows without a credential, the files of its admin pages (§8.6), goes by
// Live: it holds while a token of the running build does and ends with it, by the same rules.
// A new epoch of the same build ends the token alone: the build that runs is the one approved.
func TestLiveHoldsAsATokenOfTheRunningBuildDoes(t *testing.T) {
	grant := func(change func(*v3auth.GrantRecord)) func(*fixture) {
		return func(f *fixture) { f.grant(change) }
	}
	install := func(change func(*v3auth.Install)) func(*fixture) {
		return func(f *fixture) { f.installs.Update(testIID, change) }
	}
	for _, c := range []struct {
		name        string
		change      func(*fixture)
		live, token bool
	}{
		{"approved and running", func(*fixture) {}, true, true},
		{"in developer mode", grant(func(g *v3auth.GrantRecord) { g.DevUntil = time.Unix(1_800_000_001, 0) }), true, true},
		{"rotated: a new epoch", install(func(i *v3auth.Install) { i.Epoch++ }), true, false},
		{"suspended", grant(func(g *v3auth.GrantRecord) { g.State, g.Reason = v3auth.GrantSuspended, v3auth.SuspendAdmin }), false, false},
		{"past the developer mode", grant(func(g *v3auth.GrantRecord) { g.DevUntil = time.Unix(1_800_000_000, 0) }), false, false},
		{"withdrawn", install(func(i *v3auth.Install) { i.Grant = nil }), false, false},
		{"a grant for another build", grant(func(g *v3auth.GrantRecord) { g.Digest = "sha256:bbbb" }), false, false},
		{"another build runs", install(func(i *v3auth.Install) { i.RunningDigest = "sha256:bbbb" }), false, false},
		{"the host does not run it", install(func(i *v3auth.Install) { i.RunningDigest = "" }), false, false},
		{"the admin stopped it", install(func(i *v3auth.Install) { i.State = v3auth.InstallStopped }), false, false},
		{"in crashloop", install(func(i *v3auth.Install) { i.State = v3auth.InstallCrashloop }), false, false},
		{"the host holds it stopped", install(func(i *v3auth.Install) { i.StoppedByHost = true }), false, false},
		{"removed", install(func(i *v3auth.Install) { i.State = v3auth.InstallRemoved }), false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			s := f.session(t)
			c.change(f)
			inst, err := f.installs.InstallByIID(context.Background(), testIID)
			if err != nil {
				t.Fatal(err)
			}
			if live, token := inst.Live(f.now), f.authenticate(s.Token) == nil; live != c.live || token != c.token {
				t.Errorf("live %t, its token holds %t; want %t and %t", live, token, c.live, c.token)
			}
		})
	}
}
