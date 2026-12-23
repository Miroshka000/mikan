package egresspolicy

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// Until the host has reported nothing is written, and what the panel before left stays in force: an
// empty table says nothing of what runs. A server without addons has a policy too, as the proxy is out
// of order without one. Many signals make one policy, and the seq goes on over a restart of the panel.
func TestRunWaitsForTheHost(t *testing.T) {
	w := newWorld(t)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.keep.Run(ctx) }()
	time.Sleep(50 * time.Millisecond)
	if w.file() != nil || w.keep.Policy() != nil {
		t.Error("a policy before the host's report")
	}
	w.host.Sync(map[string]v3store.HostEntry{})
	for deadline := time.Now().Add(10 * time.Second); w.file() == nil && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	first := w.file().Seq()
	w.install("subs", "running", bridgeAddr)
	for range 100 {
		w.keep.Wake()
	}
	time.Sleep(10 * gatherFor)
	stop()
	<-done
	// The clock of the test stands, so each policy written has the seq after the one before.
	if w.wantFile(v1); first == 0 || w.file().Seq() != first+1 {
		t.Errorf("seq %d, then %d after a hundred signals", first, w.file().Seq())
	}
	first = w.file().Seq()
	w.now = w.now.Add(-time.Hour) // the clock was set back
	w.restart()
	w.round()
	w.round() // with nothing new to say
	if w.wantFile(v1); w.file().Seq() != first+1 {
		t.Errorf("seq %d after %d", w.file().Seq(), first)
	}
}

// A request of an installation waits for the policy that knows it, and for the round that sees what a
// save has changed. One the policy does not get to know goes by what there is.
func TestForWaitsForTheRound(t *testing.T) {
	w := newWorld(t)
	ask := func(iid string) <-chan []string {
		got := make(chan []string, 1)
		go func() { got <- lets(w.keep.For(t.Context(), iid)) }()
		return got
	}
	waits := func(what string, got <-chan []string) {
		t.Helper()
		select {
		case policy := <-got:
			t.Errorf("%s: a request goes by %q", what, policy)
		case <-time.After(50 * time.Millisecond):
		}
	}
	gets := func(what string, got <-chan []string, want string) {
		t.Helper()
		select {
		case policy := <-got:
			if !slices.Equal(policy, []string{want}) {
				t.Errorf("%s: a request goes by %q, want %q", what, policy, want)
			}
		case <-time.After(awaitMax / 2):
			t.Errorf("%s: a request waits", what)
		}
	}

	first := ask("subs")
	waits("before the first policy", first)
	w.round()
	waits("before it is there", first)
	w.install("subs", "running", bridgeAddr)
	w.round()
	gets("once it is there", first, v1)
	gets("with nothing changed", ask("subs"), v1)

	w.save("subs", "crm.acme.dev")
	w.keep.Wake()
	saved := ask("subs")
	waits("after a save", saved)
	w.round()
	gets("after the round of the save", saved, v1+" crm.acme.dev[443]")

	began := time.Now()
	if policy := lets(w.keep.For(t.Context(), "other")); len(policy) != 1 || time.Since(began) < awaitMax {
		t.Errorf("after %s an unknown one goes by %q", time.Since(began), policy)
	}
}

// A suspended installation is out of the file and of the memory once Drop returns, and a policy made
// of the database before its suspension does not bring it back; the next one does, when it runs again.
func TestDrop(t *testing.T) {
	w := newWorld(t)
	w.install("subs", "running", bridgeAddr)
	w.round()
	since := w.keep.dropCount()
	before, err := w.keep.build.build(context.Background(), w.host.Snapshot(), faults{})
	if err != nil || len(before.Installs) != 1 {
		t.Fatal(before, err)
	}
	if err := w.keep.Drop("subs"); err != nil {
		t.Fatal(err)
	}
	w.wantFile()
	if got := lets(w.keep.Policy()); len(got) != 0 {
		t.Errorf("net/fetch lets out %q", got)
	}
	if err := w.keep.publish(before, since); err != nil {
		t.Fatal(err)
	}
	w.wantFile()
	w.round()
	w.wantFile(v1)
}

// Before the first policy of a panel that has just started, Drop changes the one left in the file.
func TestDropFromTheFileLeft(t *testing.T) {
	w := newWorld(t)
	w.install("subs", "running", bridgeAddr)
	w.install("other", "running", "172.30.0.8")
	w.round()
	w.restart()
	if err := w.keep.Drop("subs"); err != nil {
		t.Fatal(err)
	}
	w.wantFile("other api.acme.dev[443] v1.acme.dev[8443]")
	if w.keep.Policy() != nil {
		t.Error("net/fetch goes by a policy of the panel before")
	}
}

// A policy that cannot be written without the installation is gone altogether: the proxy then lets
// nobody out. It comes back with the first that can be.
func TestDropThatCannotWrite(t *testing.T) {
	w := newWorld(t)
	w.install("subs", "running", bridgeAddr)
	w.round()
	path := filepath.Join(w.dir, egress.PolicyFile)
	w.keep.path = filepath.Join(w.dir, "missing", egress.PolicyFile)
	if err := w.keep.Drop("subs"); err == nil {
		t.Error("no error")
	}
	w.keep.path = path
	w.exec(`UPDATE addon_installs SET state = 'suspended'`)
	w.round()
	w.wantFile()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	w.round() // the volume was made anew
	if w.file() == nil {
		t.Error("the file does not come back")
	}
}
