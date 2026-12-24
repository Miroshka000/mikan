package v3host_test

import (
	"bytes"
	"context"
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
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/secure"
)

// asking is the panel asking a host that is the test: what the grants say is the test's as well, and
// so is the wake of the host.
type asking struct {
	*hostFiles
	host   *v3host.Host
	grants *wantedOf
	wake   *wakes
	held   bool // the next start of the panel holds want.json back
}

// newAsking is a panel on a server whose host has reported that it runs addons v3 and nothing yet.
func newAsking(t *testing.T) *asking {
	t.Helper()
	a := &asking{hostFiles: newHostFiles(t), grants: &wantedOf{}, wake: &wakes{}}
	a.applied(0)
	a.start()
	return a
}

// start is the panel starting: what it knows is what the files say.
func (a *asking) start() {
	a.table = v3store.NewHostTable()
	a.refresh()
	a.host = v3host.NewHost(v3host.HostOptions{Dir: a.dir, Grants: a.grants, Reader: a.reader, Wake: a.wake.call, Held: a.held,
		Log: slog.New(slog.NewTextHandler(a.log, nil)), Now: time.Now})
}

// run runs the writer of want.json and the look at the host's files every two seconds, as the panel
// does, until the test ends.
func (a *asking) run() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	workers.Go(func() { a.host.Run(ctx) })
	workers.Go(func() {
		for ctx.Err() == nil {
			a.reader.Refresh()
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	})
	stop = sync.OnceFunc(func() {
		cancel()
		workers.Wait()
	})
	a.t.Cleanup(stop)
	return stop
}

// applied is the host saying that the want.json of gen is the last it has applied.
func (a *asking) applied(gen int64) {
	a.writeJSON(v3host.StateFile, map[string]any{"host_features": []string{"addons-v3"}, "want_gen": gen})
}

// says are the grants from now on.
func (a *asking) says(wanted ...v3store.Wanted) { a.grants.set(wanted, nil) }

// want is want.json as the host reads it, by the strict rules.
func (a *asking) want() v3host.Want {
	a.t.Helper()
	var want v3host.Want
	if err := addontrust.DecodeStrict(a.read(v3host.WantFile), v3host.WantMaxBytes, &want); err != nil {
		a.t.Fatal(err)
	}
	return want
}

func (a *asking) read(name string) []byte {
	a.t.Helper()
	data, err := os.ReadFile(filepath.Join(a.dir, filepath.FromSlash(name)))
	if err != nil {
		a.t.Fatal(err)
	}
	return data
}

// names are the files in a directory of addons/, none for one that is not there.
func (a *asking) names(dir string) []string {
	a.t.Helper()
	entries, err := os.ReadDir(filepath.Join(a.dir, filepath.FromSlash(dir)))
	if err != nil && !os.IsNotExist(err) {
		a.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// write has want.json written and gives its gen.
func (a *asking) writeWant() int64 {
	a.t.Helper()
	gen, err := a.host.WriteWant(context.Background())
	if err != nil {
		a.t.Fatal(err)
	}
	return gen
}

// wantedOf is what the grants of a test say. The manifest of a build is what manifestOf makes of its
// version.
type wantedOf struct {
	mu        sync.Mutex
	wanted    []v3store.Wanted
	err       error
	looks     int
	manifests [][]string
	// hold keeps a look from its answer until it is closed.
	hold chan struct{}
}

func (w *wantedOf) set(wanted []v3store.Wanted, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.wanted, w.err = wanted, err
}

func (w *wantedOf) Wanted(ctx context.Context) ([]v3store.Wanted, error) {
	w.mu.Lock()
	w.looks++
	wanted, err, hold := w.wanted, w.err, w.hold
	w.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return wanted, err
}

func (w *wantedOf) Manifests(_ context.Context, sha256s []string) (map[string][]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.manifests = append(w.manifests, sha256s)
	bodies := map[string][]byte{}
	for _, sum := range sha256s {
		for _, in := range w.wanted {
			for _, b := range []*v3store.Build{&in.Build, in.Fallback} {
				if b != nil && b.ManifestSHA256 == sum {
					bodies[sum] = manifestOf(b.Version)
				}
			}
		}
	}
	return bodies, w.err
}

func (w *wantedOf) looked() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.looks
}

func (w *wantedOf) asked() [][]string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.manifests)
}

// wakes counts the times the host was woken, and refuses with err.
type wakes struct {
	mu    sync.Mutex
	count int
	err   error
}

func (w *wakes) call() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.count++
	return w.err
}

func (w *wakes) set(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.err = err
}

func (w *wakes) times() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.count
}

func manifestOf(version string) []byte {
	return []byte(`{"manifest": 3, "version": "` + version + `"}`)
}

// buildOf is the build of version approved by the slot of rev.
func buildOf(version string, rev int64) v3store.Build {
	return v3store.Build{Rev: rev, Version: version, Digest: "sha256:" + secure.SHA256Hex(version), ManifestSHA256: secure.SHA256Hex(string(manifestOf(version)))}
}

// running is an installation from the registry the host is to run the build of version of.
func running(iid, version string, rev int64) v3store.Wanted {
	return v3store.Wanted{IID: iid, Ref: "acme/" + iid, Tier: "community", SourceKind: v3auth.SourceRegistry, Run: true, Build: buildOf(version, rev)}
}

func stopped(w v3store.Wanted) v3store.Wanted {
	w.Run = false
	return w
}

// marksOf are the marks of stops of the host, as stops.json has them.
func marksOf(marks map[string]v3host.Stop) map[string]any {
	return map[string]any{"format": v3host.FileFormat, "stops": marks}
}

// want.json says of every installation what the grants do, in the host's form: the build with its
// slot's rev and what an update goes back to, the stops and the removals. A start takes a mark of a
// stop off only once the states tell of it, whoever stopped the installation: otherwise the panel would
// undo a stop on the server's console that nobody has told the admin of, or one of his own that a
// restore made the database forget. A mark that does not read has no id to take it off by.
func TestWantSaysWhatTheGrantsDo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.writeJSON(v3host.StopsFile, marksOf(map[string]v3host.Stop{
			"telegram": {ID: "m-telegram", By: v3host.StoppedByPanel}, "crm": {ID: "m-crm", By: v3host.StoppedByPanel},
			"forgotten": {ID: "m-forgotten", By: v3host.StoppedByPanel},
			"unseen":    {ID: "m-unseen", By: v3host.StoppedByCLI}, "seen": {ID: "m-seen", By: v3host.StoppedByCLI},
			"crashed": {ID: "m-crashed", By: v3host.StoppedByHealth}, "again": {ID: "m-again", By: v3host.StoppedByCLI}, "broken": {}}))
		a.start()
		a.run()
		telegram, update := running("telegram", "3.0.2", 4), running("referrals", "1.5.0", 8)
		telegram.Ref, telegram.Tier, telegram.SourceKind, telegram.Build.Holder = "getmikan/telegram", "official", v3auth.SourceCatalog, true
		before := buildOf("1.4.0", 7)
		update.Fallback = &before
		seen, crashed, again := running("seen", "1.0.0", 1), running("crashed", "1.0.0", 1), running("again", "1.0.0", 1)
		telegram.StopSeen, seen.StopSeen, crashed.StopSeen, again.StopSeen = "m-telegram", "m-seen", "m-crashed", "m-seen-before"
		crm := stopped(running("crm", "2.1.0", 2))
		crm.StopSeen = "m-crm"
		a.says(again, running("broken", "1.0.0", 1), crashed, crm, running("forgotten", "1.0.0", 1), v3store.Wanted{IID: "notes", Removed: true},
			update, seen, telegram, running("unseen", "1.0.0", 1), v3store.Wanted{IID: "zoo", Removed: true})

		time.Sleep(time.Second)
		gen := a.writeWant()
		entry := func(w v3store.Wanted, lift string) v3host.WantInstall {
			in := v3host.WantInstall{Ref: w.Ref, Version: w.Build.Version, Tier: "community", SourceKind: w.SourceKind, Digest: w.Build.Digest,
				ManifestSHA256: w.Build.ManifestSHA256, Rev: w.Build.Rev, Run: w.Run, Lift: lift}
			return in
		}
		want := v3host.Want{Format: 1, Gen: gen, Removed: []string{"notes", "zoo"}, Installs: map[string]v3host.WantInstall{
			"again": entry(again, ""), "broken": entry(running("broken", "1.0.0", 1), ""), "crashed": entry(crashed, "m-crashed"),
			"crm": entry(crm, ""), "forgotten": entry(running("forgotten", "1.0.0", 1), ""), "referrals": entry(update, ""), "seen": entry(seen, "m-seen"),
			"telegram": entry(telegram, "m-telegram"), "unseen": entry(running("unseen", "1.0.0", 1), "")}}
		bot, referrals := want.Installs["telegram"], want.Installs["referrals"]
		bot.Tier, bot.Holder = "official", true
		referrals.Fallback = &v3host.Fallback{Digest: before.Digest, ManifestSHA256: before.ManifestSHA256}
		want.Installs["telegram"], want.Installs["referrals"] = bot, referrals
		got := a.want()
		for iid := range want.Installs {
			if fmt.Sprintf("%+v", got.Installs[iid].Fallback) != fmt.Sprintf("%+v", want.Installs[iid].Fallback) {
				t.Errorf("%s goes back to %+v, want %+v", iid, got.Installs[iid].Fallback, want.Installs[iid].Fallback)
			}
		}
		sameJSON(t, "want.json", want, a.read(v3host.WantFile))
		if gen != time.Now().UnixMilli() {
			t.Errorf("gen %d, want the time of the snapshot, %d", gen, time.Now().UnixMilli())
		}
		if n := a.wake.times(); n == 0 {
			t.Error("the host was not woken")
		}

		// An empty panel says so in the form the host takes: null would refuse the whole file.
		a.says()
		a.writeWant()
		if !strings.Contains(string(a.read(v3host.WantFile)), `"installs":{}`) {
			t.Errorf("want.json is %s", a.read(v3host.WantFile))
		}
	})
}

// The manifest of every build want.json names lies beside it by the sha256 of its bytes before
// want.json does, asked of the database once. One that is lost or damaged is written again. One
// nothing needs goes an hour later, as an apply on the server may have read the want.json before.
func TestManifestsLieBesideWant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.run()
		first, update := running("subs", "1.4.0", 1), running("subs", "1.5.0", 2)
		update.Fallback = &first.Build
		a.says(first)
		a.writeWant()
		a.says(update)
		a.writeWant()
		a.writeWant()
		sums := []string{first.Build.ManifestSHA256, update.Build.ManifestSHA256}
		if got := a.names(v3host.ManifestDir); !slices.Equal(got, slices.Sorted(slices.Values(sums))) {
			t.Fatalf("manifests %q, want %q", got, sums)
		}
		for i, version := range []string{"1.4.0", "1.5.0"} {
			if got := a.read(v3host.ManifestDir + "/" + sums[i]); !bytes.Equal(got, manifestOf(version)) {
				t.Errorf("the manifest of %s is %s", version, got)
			}
		}
		if got := a.grants.asked(); len(got) != 2 || !slices.Equal(got[0], sums[:1]) || !slices.Equal(got[1], sums[1:]) {
			t.Errorf("asked the database for %q, want each manifest once", got)
		}

		a.write(v3host.ManifestDir+"/"+sums[0], []byte("half a mani"))
		a.remove(v3host.ManifestDir + "/" + sums[1])
		a.writeWant()
		for i, version := range []string{"1.4.0", "1.5.0"} {
			if got := a.read(v3host.ManifestDir + "/" + sums[i]); !bytes.Equal(got, manifestOf(version)) {
				t.Errorf("the manifest of %s after the damage is %s", version, got)
			}
		}

		a.says(running("subs", "1.5.0", 3))
		a.writeWant()
		time.Sleep(50 * time.Minute)
		a.writeWant()
		if got := a.names(v3host.ManifestDir); len(got) != 2 {
			t.Errorf("manifests %q 50 minutes after, want both", got)
		}
		time.Sleep(20 * time.Minute) // the writer's own look comes within it
		if got := a.names(v3host.ManifestDir); !slices.Equal(got, sums[1:]) {
			t.Errorf("manifests %q 70 minutes after, want the one of the build in force", got)
		}
	})
}

// A write of want.json tells of all that was committed before it was asked for, and gives the gen of
// the file that does: who asks while one is under way gets the next, one for all who wait.
func TestWriteWantTellsOfAllBeforeIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.run()
		synctest.Wait()
		hold := make(chan struct{})
		a.grants.mu.Lock()
		a.grants.hold = hold
		a.grants.mu.Unlock()
		a.says(running("subs", "1.4.0", 1))
		gens := make([]int64, 21)
		var callers sync.WaitGroup
		callers.Go(func() { gens[0] = a.writeWant() })
		synctest.Wait() // it has looked at the grants
		looks := a.grants.looked()
		a.says(running("subs", "1.4.0", 1), running("late", "1.0.0", 1))
		for i := 1; i < len(gens); i++ {
			callers.Go(func() {
				gens[i] = a.writeWant()
				if _, there := a.want().Installs["late"]; !there {
					t.Error("the file does not tell of what was committed before")
				}
			})
		}
		synctest.Wait()
		close(hold)
		callers.Wait()
		if n := a.grants.looked() - looks; n != 1 {
			t.Errorf("%d looks at the grants for the 20 who waited, want one", n)
		}
		if gens[1] <= gens[0] || slices.Max(gens[1:]) != gens[1] || slices.Min(gens[1:]) != gens[1] || gens[1] != a.want().Gen {
			t.Errorf("gens %d, and the file is of %d", gens, a.want().Gen)
		}
	})
}

// The gen never goes back (§14.3): not when the panel starts anew, not when the clock was set back,
// not even when the want.json before is lost, as the host says what it has applied.
func TestGenNeverGoesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		stop := a.run()
		a.says(running("subs", "1.4.0", 1))
		time.Sleep(time.Hour)
		last := a.writeWant()
		for i := range 3 {
			gen := a.writeWant()
			if gen <= last {
				t.Fatalf("write %d of the same moment has gen %d after %d", i, gen, last)
			}
			last = gen
		}
		stop()

		again := func(what string) {
			t.Helper()
			a.start()
			a.host = v3host.NewHost(v3host.HostOptions{Dir: a.dir, Grants: a.grants, Reader: a.reader, Wake: a.wake.call,
				Log: slog.New(slog.NewTextHandler(a.log, nil)), Now: func() time.Time { return time.Now().Add(-24 * time.Hour) }})
			stop := a.run()
			synctest.Wait()
			if gen := a.want().Gen; gen <= last {
				t.Errorf("%s: gen %d after %d", what, gen, last)
			}
			last = a.want().Gen
			stop()
		}
		again("a clock set back")
		a.applied(last)
		a.remove(v3host.WantFile)
		again("a want.json lost")
		a.applied(last)
		a.write(v3host.WantFile, []byte("{"))
		again("a want.json cut short")
	})
}

// Before the host has told of itself nothing is written: a panel on a server without addons v3 leaves
// no file there. The first report has want.json written, with nobody asking.
func TestWantWaitsForTheHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.remove(v3host.StateFile)
		a.start()
		a.run()
		a.says(running("subs", "1.4.0", 1))
		time.Sleep(time.Hour)
		if got := a.names("v3"); len(got) != 0 || a.wake.times() != 0 {
			t.Fatalf("files %q and %d wakes before the host has told of itself", got, a.wake.times())
		}
		a.applied(0)
		time.Sleep(4 * time.Second)
		if want := a.want(); len(want.Installs) != 1 || a.wake.times() != 1 {
			t.Errorf("want.json is %+v after the first report, woken %d times", want, a.wake.times())
		}
	})
}

// A caller who asks gets want.json at any time: the step of a server to v3 needs one that says what
// was moved before its host tells of itself (§16.5).
func TestWriteWantBeforeTheHostHasTold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.remove(v3host.StateFile)
		a.start()
		a.run()
		a.says(running("subs", "1.4.0", 1))
		if gen := a.writeWant(); a.want().Gen != gen || len(a.want().Installs) != 1 {
			t.Errorf("want.json is %+v, want gen %d", a.want(), gen)
		}
	})
}

// A host that is held writes nothing, whoever asks: the database may lack what the server runs (§16.5). Once
// it is released, those who asked before have their write.
func TestWantIsHeldBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.held = true
		a.start()
		a.run()
		a.says(running("subs", "1.4.0", 1))
		if err := a.host.Apply(t.Context(), v3auth.HostApply{IID: "subs"}); err == nil {
			t.Error("a build is approved with want.json held back")
		}
		a.host.GrantsChanged()
		time.Sleep(time.Hour)
		if got := a.names("v3"); len(got) != 0 || a.wake.times() != 0 {
			t.Fatalf("files %q and %d wakes while it is held", got, a.wake.times())
		}
		asked := make(chan int64)
		go func() {
			gen, err := a.host.WriteWant(t.Context())
			if err != nil {
				t.Error(err)
			}
			asked <- gen
		}()
		synctest.Wait()
		a.host.Release()
		a.host.Release()
		if gen := <-asked; a.want().Gen != gen || len(a.want().Installs) != 1 {
			t.Errorf("want.json is %+v, want gen %d", a.want(), gen)
		}
	})
}

// The panel looks at the grants every ten minutes by itself: mikan on the server's console changes
// them from another process. A look that finds nothing new writes nothing and wakes nobody, once the
// host has applied the file there is; a host that has not is woken again, and a file that is gone is
// written anew.
func TestLookByItselfWritesWhatIsNew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.says(running("subs", "1.4.0", 1))
		a.run()
		synctest.Wait()
		gen, woken := a.want().Gen, a.wake.times()
		time.Sleep(25 * time.Minute)
		if got := a.wake.times() - woken; got != 2 || a.want().Gen != gen {
			t.Errorf("a host that has not applied it: woken %d times, want twice; gen %d, was %d", got, a.want().Gen, gen)
		}
		a.applied(gen)
		looks, woken := a.grants.looked(), a.wake.times()
		time.Sleep(30 * time.Minute)
		if a.wake.times() != woken || a.want().Gen != gen || a.grants.looked()-looks != 3 {
			t.Errorf("nothing new: woken %d times, gen %d, was %d, %d looks", a.wake.times()-woken, a.want().Gen, gen, a.grants.looked()-looks)
		}
		a.says(stopped(running("subs", "1.4.0", 1)))
		time.Sleep(11 * time.Minute)
		want := a.want()
		if want.Gen <= gen || want.Installs["subs"].Run || a.wake.times() == woken {
			t.Errorf("changed by another process: %+v, woken %d times", want, a.wake.times()-woken)
		}
		a.remove(v3host.WantFile)
		time.Sleep(11 * time.Minute)
		if again := a.want(); again.Gen <= want.Gen {
			t.Errorf("a file that was gone is of gen %d after %d", again.Gen, want.Gen)
		}
	})
}

// Apply has the host told of what the grants say and returns once want.json does. It outlives the
// admin's request: the approval committed, so a closed connection does not leave the host untold.
func TestApplyTellsTheHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.run()
		synctest.Wait()
		woken := a.wake.times()
		a.says(running("subs", "1.4.0", 1))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := a.host.Apply(ctx, v3auth.HostApply{IID: "subs"}); err != nil {
			t.Fatal(err)
		}
		if !a.want().Installs["subs"].Run || a.wake.times() != woken+1 {
			t.Errorf("want.json is %+v, woken %d times", a.want(), a.wake.times()-woken)
		}
		a.says(stopped(running("subs", "1.4.0", 1)))
		if err := a.host.Retract(ctx, "subs"); err != nil {
			t.Fatal(err)
		}
		if a.want().Installs["subs"].Run || a.wake.times() != woken+2 {
			t.Errorf("after the retraction: %+v, woken %d times", a.want(), a.wake.times()-woken)
		}
	})
}

// A change of a grant under the build that runs reaches want.json without the caller's wait, and well
// before the panel's own look: the host gives the bot token by it.
func TestGrantsChangedTellsTheHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		holder := running("subs", "1.4.0", 1)
		holder.Build.Holder = true
		a.says(holder)
		a.run()
		synctest.Wait()
		woken := a.wake.times()
		a.says(running("subs", "1.4.0", 2))
		a.host.GrantsChanged()
		synctest.Wait()
		if in := a.want().Installs["subs"]; in.Rev != 2 || in.Holder || a.wake.times() != woken+1 {
			t.Errorf("want.json is %+v, woken %d times", in, a.wake.times()-woken)
		}
	})
}

// A host that runs no addons v3, by the names of host_features.yaml it finds to hold, is not asked to:
// Apply says so, and the caller takes the approval back (Р19 of the step). A retraction is told
// whatever the host can do.
func TestApplyWantsAHostOfV3(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		features := slices.Sorted(maps.Keys(spec.HostFeatures))
		able := func(names []string) { a.writeJSON(v3host.StateFile, map[string]any{"host_features": names}) }
		able(slices.DeleteFunc(slices.Clone(features), func(name string) bool { return name == "addons-v3" }))
		a.start()
		a.run()
		synctest.Wait()
		gen := a.want().Gen
		if err := a.host.Apply(context.Background(), v3auth.HostApply{IID: "subs"}); !errors.Is(err, v3auth.ErrHostOutdated) {
			t.Errorf("err %v, want %v", err, v3auth.ErrHostOutdated)
		}
		if a.want().Gen != gen {
			t.Error("want.json was written all the same")
		}
		if err := a.host.Retract(context.Background(), "subs"); err != nil || a.want().Gen <= gen {
			t.Errorf("a retraction: %v, gen %d after %d", err, a.want().Gen, gen)
		}
		able(features)
		time.Sleep(3 * time.Second)
		if err := a.host.Apply(context.Background(), v3auth.HostApply{IID: "subs"}); err != nil {
			t.Errorf("a host that was updated meanwhile: %v", err)
		}
	})
}

// A want.json that cannot be written is the caller's to undo, and the panel tries again by itself: the
// host must not go on by a file the grants have left behind. The file before stays whole.
func TestFailedWriteIsTriedAgain(t *testing.T) {
	const blocked = "a file where the directory of the manifests goes"
	for name, c := range map[string]struct {
		spoil, mend func(a *asking)
	}{
		"the database": {func(a *asking) { a.grants.set(nil, errors.New("no connection")) },
			func(a *asking) { a.says(running("subs", "1.4.0", 1)) }},
		"the disk": {func(a *asking) { a.write(v3host.ManifestDir, []byte(blocked)) },
			func(a *asking) { a.remove(v3host.ManifestDir) }},
		"the wake": {func(a *asking) { a.wake.set(errors.New("no directory of the requests")) },
			func(a *asking) { a.wake.set(nil) }},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newAsking(t)
				a.run()
				synctest.Wait()
				before := a.want().Gen
				a.says(running("subs", "1.4.0", 1))
				c.spoil(a)
				if err := a.host.Apply(context.Background(), v3auth.HostApply{IID: "subs"}); err == nil {
					t.Fatal("Apply says that the host was told")
				}
				synctest.Wait()
				if !strings.Contains(a.log.String(), "want.json") {
					t.Errorf("the log says %s", a.log)
				}
				if a.want().Gen < before {
					t.Errorf("gen %d after %d", a.want().Gen, before)
				}
				time.Sleep(5 * time.Minute)
				c.mend(a)
				woken := a.wake.times()
				time.Sleep(time.Minute + time.Second)
				if want := a.want(); want.Gen <= before || !want.Installs["subs"].Run || a.wake.times() == woken {
					t.Errorf("a minute after the repair: %+v, woken %d times", want, a.wake.times()-woken)
				}
			})
		})
	}
}

// While want.json cannot be written the panel asks the database less and less often, a minute apart at
// most, whatever the host's files say meanwhile.
func TestRetriesKeepTheirPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.grants.set(nil, errors.New("no connection"))
		a.run()
		for i := range 300 { // the host writes its health time and again
			a.writeJSON(v3host.HealthFile, map[string]any{"format": 1, "at": i, "net": map[string]any{"ok": true}, "installs": map[string]any{}})
			time.Sleep(2 * time.Second)
		}
		if n := a.grants.looked(); n < 10 || n > 16 {
			t.Errorf("%d looks in ten minutes, want one a minute and those of the first", n)
		}
	})
}

// A caller does not wait longer than five seconds for a database that hangs, not either when the write
// before his own hangs first.
func TestApplyWaitsFiveSecondsAtMost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.run()
		synctest.Wait()
		a.grants.mu.Lock()
		a.grants.hold = make(chan struct{})
		a.grants.mu.Unlock()
		var callers sync.WaitGroup
		for range 2 {
			callers.Go(func() {
				began := time.Now()
				err := a.host.Apply(context.Background(), v3auth.HostApply{IID: "subs"})
				if took := time.Since(began); err == nil || took != 5*time.Second {
					t.Errorf("err %v after %v, want an error after 5 s", err, took)
				}
			})
			time.Sleep(3 * time.Second)
		}
		callers.Wait()
	})
}

// The host marks an installation that is to run by a stop the states tell of: want.json, which does not
// know of the mark, is written again and takes it off. So it is for a mark that has come in the place of
// another.
func TestNewMarkIsTakenOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.says(running("subs", "1.4.0", 1))
		a.run()
		gen, looks := a.writeWant(), a.grants.looked()
		for _, id := range []string{"m1", "m2"} {
			subs := running("subs", "1.4.0", 1)
			subs.StopSeen = id
			a.says(subs)
			a.marks(v3host.Stop{ID: id, By: v3host.StoppedByPanel, Req: id, ReqAt: gen - 1})
			time.Sleep(3 * time.Second)
			want := a.want()
			if want.Gen <= gen || want.Installs["subs"].Lift != id {
				t.Errorf("the mark %s: want.json is %+v, was of gen %d", id, want, gen)
			}
			gen = want.Gen
		}
		// The same mark again, a request further: nothing new, and nobody asks the database for it.
		a.marks(v3host.Stop{ID: "m2", By: v3host.StoppedByPanel, Req: "r3", ReqAt: gen})
		time.Sleep(3 * time.Second)
		// The mark gone, the start is done.
		a.writeJSON(v3host.StopsFile, marksOf(nil))
		time.Sleep(3 * time.Second)
		if n := a.grants.looked() - looks; n != 2 {
			t.Errorf("%d looks at the grants, want one for each new mark", n)
		}
	})
}

// A want.json over what the host reads is not written: the host would refuse it whole, and the file
// before still tells it what to run.
func TestWantOfTooManyIsNotWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.says(running("subs", "1.4.0", 1))
		a.run()
		gen := a.writeWant()
		var many []v3store.Wanted
		for i := range 4000 {
			many = append(many, running(fmt.Sprintf("subs-%04d", i), "1.4.0", 1))
		}
		a.says(many...)
		if _, err := a.host.WriteWant(context.Background()); err == nil {
			t.Error("it is written")
		}
		if want := a.want(); want.Gen != gen || !maps.Equal(map[string]bool{"subs": true}, map[string]bool{"subs": want.Installs["subs"].Run}) {
			t.Errorf("the file before is %+v", want)
		}
	})
}
