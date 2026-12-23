package v3host_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/secure"
)

// runs is the host saying that it runs subs in epoch at addr, and that the want.json of gen is the last
// it has applied.
func (a *asking) runs(addr string, epoch, gen int64) {
	runtime, digest := "container", "sha256:"+secure.SHA256Hex("1.4.0")
	if addr == v3host.ExternalAddr {
		runtime, digest = "external", "sha256:"+secure.SHA256Hex("m")
	}
	a.writeJSON(v3host.StateFile, map[string]any{"host_features": []string{"addons-v3"}, "want_gen": gen,
		"bridge": map[string]any{"subnet": "172.30.0.0/24", "gateway": "172.30.0.1", "stub": "172.30.0.254", "listen_port": 1, "egress_port": 2},
		"installs": map[string]any{"subs": map[string]any{"runtime": runtime, "addr": addr, "epoch": epoch, "digest": digest,
			"manifest_sha256": secure.SHA256Hex("m"), "status": "running"}}})
}

// marks is the host saying that it holds subs stopped by mark.
func (a *asking) marks(mark v3host.Stop) {
	a.writeJSON(v3host.StopsFile, marksOf(map[string]v3host.Stop{"subs": mark}))
}

// takes is the unit of the host's emergency stops taking the request to stop subs, by the strict rules.
func (a *asking) takes() v3host.StopRequest {
	a.t.Helper()
	var request v3host.StopRequest
	if err := addontrust.DecodeStrict(a.read(v3host.StopDir+"/subs"), v3host.StopMaxBytes, &request); err != nil {
		a.t.Fatal(err)
	}
	a.remove(v3host.StopDir + "/subs")
	return request
}

// stopping asks for the stop of subs as a change of its grant does, within ten seconds (v3auth.Hooks);
// done gives the answer, and false while there is none.
func (a *asking) stopping() (done func() (error, bool)) {
	answer, over := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(over)
		answer <- v3auth.Hooks{Host: a.host}.Revoked(context.Background(), "subs")
	}()
	a.t.Cleanup(func() { <-over })
	synctest.Wait()
	return func() (error, bool) {
		a.t.Helper()
		synctest.Wait()
		select {
		case err := <-answer:
			return err, true
		default:
			return nil, false
		}
	}
}

// wantAnswered fails the test unless the stop has come back without an error.
func wantAnswered(t *testing.T, done func() (error, bool)) {
	t.Helper()
	if err, over := done(); !over || err != nil {
		t.Fatalf("the stop is over %t, %v; want an answer without an error", over, err)
	}
}

func wantWaiting(t *testing.T, what string, done func() (error, bool)) {
	t.Helper()
	if err, over := done(); over {
		t.Fatalf("the stop came back at %s: %v", what, err)
	}
}

// newRunning is a panel whose host runs subs at addr, with want.json that says so applied.
func newRunning(t *testing.T, addr string) *asking {
	t.Helper()
	a := newAsking(t)
	a.runs(addr, 1, 0)
	a.start()
	a.says(running("subs", "1.4.0", 1))
	a.run()
	a.runs(addr, 1, a.writeWant())
	return a
}

var stopID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// A stop is a request of its own, whole in its place from the start and with nothing left beside it,
// and it is over once the host tells that it has done this very request: neither the mark of a stop
// before nor a mark that has cut nothing off yet is an answer. want.json says the same for the apply
// that comes later.
func TestStopWaitsUntilTheHostHasDoneIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		gen := a.want().Gen
		a.says(stopped(running("subs", "1.4.0", 1)))
		time.Sleep(time.Second)
		done := a.stopping()
		if got := a.names(v3host.StopDir); !slices.Equal(got, []string{"subs"}) || len(a.names(v3host.StopDir+".tmp")) != 0 {
			t.Fatalf("the requests are %q, with %q beside", got, a.names(v3host.StopDir+".tmp"))
		}
		request := a.takes()
		if request.Format != 1 || !stopID.MatchString(request.ID) || request.At <= gen || request.At > time.Now().UnixMilli() {
			t.Errorf("the request is %+v, asked for at %d after want.json of %d", request, time.Now().UnixMilli(), gen)
		}
		if want := a.want(); want.Installs["subs"].Run || want.Gen <= request.At {
			t.Errorf("want.json is %+v, want one of the stopped after %d", want, request.At)
		}
		for what, mark := range map[string]v3host.Stop{
			"the mark of another stop":        {ID: "m1", By: v3host.StoppedByCLI, NFT: true, Container: true, Req: "r1", ReqAt: request.At - 1},
			"a mark that has cut nothing off": {ID: request.ID, By: v3host.StoppedByPanel, Req: request.ID, ReqAt: request.At},
		} {
			a.marks(mark)
			time.Sleep(3 * time.Second)
			wantWaiting(t, what, done)
		}
		a.marks(v3host.Stop{ID: "m1", By: v3host.StoppedByCLI, NFT: true, Req: request.ID, ReqAt: request.At})
		time.Sleep(2 * time.Second)
		wantAnswered(t, done)
	})
}

// Without nftables the host stops the container all the same, which takes its time: that is an answer
// as well.
func TestStopIsOverOnceTheContainerHasStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		done := a.stopping()
		request := a.takes()
		a.marks(v3host.Stop{ID: request.ID, By: v3host.StoppedByPanel, Container: true, Req: request.ID, ReqAt: request.At})
		time.Sleep(2 * time.Second)
		wantAnswered(t, done)
	})
}

// The process of an admin's has no address of its own to cut off and no container to stop, and nor has
// an installation the host never started: the mark is all there is to it.
func TestStopOfWhatHasNoContainerIsTheMark(t *testing.T) {
	for name, prepare := range map[string]func(a *asking){
		"an external process": func(a *asking) { a.runs(v3host.ExternalAddr, 1, 0) },
		"never started":       func(a *asking) { a.applied(0) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newAsking(t)
				prepare(a)
				a.start()
				a.run()
				done := a.stopping()
				request := a.takes()
				a.marks(v3host.Stop{ID: request.ID, By: v3host.StoppedByPanel, Req: request.ID, ReqAt: request.At})
				time.Sleep(2 * time.Second)
				wantAnswered(t, done)
			})
		})
	}
}

// The host takes no request for one of the future, so after the clock was set back the mark is of an
// earlier time than the request it names: it is an answer all the same.
func TestStopIsAnsweredByItsID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		done := a.stopping()
		request := a.takes()
		a.marks(v3host.Stop{ID: "m1", By: v3host.StoppedByCLI, NFT: true, Req: request.ID, ReqAt: request.At - 1})
		time.Sleep(2 * time.Second)
		wantAnswered(t, done)
	})
}

// A stop that commits while want.json is being made may be missing from it. It is then later than that
// file, by whose word the host takes no mark of it off.
func TestStopDuringALookIsLaterThanTheFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		time.Sleep(time.Second)
		hold := make(chan struct{})
		a.grants.mu.Lock()
		a.grants.hold = hold
		a.grants.mu.Unlock()
		made := make(chan int64)
		go func() { made <- a.writeWant() }()
		synctest.Wait() // it has looked at the grants
		time.Sleep(time.Second)
		a.says(stopped(running("subs", "1.4.0", 1)))
		a.stopping()
		request := a.takes()
		close(hold)
		if gen := <-made; gen >= request.At {
			t.Errorf("the want.json that does not know of the stop is of %d, the stop of %d", gen, request.At)
		}
		synctest.Wait()
		if want := a.want(); want.Gen <= request.At || want.Installs["subs"].Run {
			t.Errorf("the next one is %+v, the stop of %d", want, request.At)
		}
	})
}

// Two stops of one installation are one request, the later: done, it answers both.
func TestLaterStopCoversTheEarlier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		first := a.stopping()
		second := a.stopping()
		if got := a.names(v3host.StopDir); len(got) != 1 {
			t.Fatalf("the requests are %q", got)
		}
		request := a.takes()
		a.marks(v3host.Stop{ID: "m1", By: v3host.StoppedByPanel, NFT: true, Req: request.ID, ReqAt: request.At})
		time.Sleep(2 * time.Second)
		wantAnswered(t, first)
		wantAnswered(t, second)
	})
}

// The host takes the mark of a removed installation away with all the rest, maybe before the panel has
// seen it: that it has applied the want.json of the removal is the answer then. One applied before is
// not.
func TestStopOfARemovedInstallation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		before := a.want().Gen
		gone := running("subs", "1.4.0", 1)
		gone.Removed = true
		a.says(gone)
		done := a.stopping()
		a.takes()
		a.applied(before)
		time.Sleep(3 * time.Second)
		wantWaiting(t, "the want.json before", done)
		if want := a.want(); !slices.Equal(want.Removed, []string{"subs"}) || len(want.Installs) != 0 {
			t.Fatalf("want.json is %+v", want)
		}
		a.applied(a.want().Gen)
		time.Sleep(2 * time.Second)
		wantAnswered(t, done)
	})
}

// The want.json of the removal cannot be written at first: the one written once it can is the answer.
func TestStopOfARemovedInstallationAfterAFailedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		gone := running("subs", "1.4.0", 1)
		gone.Removed = true
		a.grants.mu.Lock()
		a.grants.err = errors.New("no connection")
		a.grants.mu.Unlock()
		done := a.stopping()
		request := a.takes()
		time.Sleep(2 * time.Second)
		wantWaiting(t, "the database away", done)
		a.says(gone)
		for a.want().Gen <= request.At {
			time.Sleep(time.Second)
		}
		a.applied(a.want().Gen)
		time.Sleep(2 * time.Second)
		wantAnswered(t, done)
	})
}

// A host that is away is an error after ten seconds, for the admin to know. The request and want.json
// stand: the host stops the installation once it is back.
func TestStopThatNobodyTakes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		a.says(stopped(running("subs", "1.4.0", 1)))
		began := time.Now()
		done := a.stopping()
		time.Sleep(9 * time.Second)
		wantWaiting(t, "nine seconds", done)
		time.Sleep(2 * time.Second)
		err, over := done()
		if !over || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("over %t after %v, %v", over, time.Since(began), err)
		}
		if got := a.names(v3host.StopDir); !slices.Equal(got, []string{"subs"}) || a.want().Installs["subs"].Run {
			t.Errorf("the requests are %q, want.json %+v", got, a.want())
		}
	})
}

// A request that cannot be written is told of at once, and leaves nothing half done; want.json asks for
// the stop all the same.
func TestStopThatCannotBeWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		a.says(stopped(running("subs", "1.4.0", 1)))
		a.write(v3host.StopDir, []byte("a file where the directory of the requests goes"))
		if err := a.host.Stop(context.Background(), "subs"); err == nil {
			t.Error("the stop is asked for")
		}
		synctest.Wait()
		if got := a.names(v3host.StopDir + ".tmp"); len(got) != 0 || a.want().Installs["subs"].Run {
			t.Errorf("left beside: %q, want.json %+v", got, a.want())
		}
		a.remove(v3host.StopDir)
		if err := os.RemoveAll(filepath.Join(a.dir, "stop.tmp")); err != nil {
			t.Fatal(err)
		}
		a.write("stop.tmp", []byte("a file where the requests are written first"))
		if err := a.host.Stop(context.Background(), "subs"); err == nil || len(a.names(v3host.StopDir)) != 0 {
			t.Errorf("a request that could not be written whole: %v, the requests are %q", err, a.names(v3host.StopDir))
		}
	})
}

// The request is a file called by the id of the installation, so nothing but an id is taken: no name
// leads out of the directory of the requests.
func TestStopTakesAnIDAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		before := a.names("")
		ended, cancel := context.WithCancel(context.Background())
		cancel() // no answer is waited for
		for _, iid := range []string{"", ".", "../subs", "a/b", "A", "-a", strings.Repeat("a", 33)} {
			if err := a.host.Stop(ended, iid); err == nil || errors.Is(err, context.Canceled) {
				t.Errorf("%q is asked to stop: %v", iid, err)
			}
		}
		if got := a.names(""); !slices.Equal(got, before) {
			t.Errorf("the files are %q, were %q", got, before)
		}
	})
}

// The host takes a mark off for a start alone that came after the last request to stop, and tells them
// apart by their times: they follow one another in the order they were made in even when the clock is
// set back between them.
func TestStopAndStartKeepTheirOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		started := a.want().Gen
		a.host = v3host.NewHost(v3host.HostOptions{Dir: a.dir, Grants: a.grants, Reader: a.reader, Wake: a.wake.call,
			Log: discard, Now: func() time.Time { return time.Now().Add(-time.Hour) }})
		a.run()
		synctest.Wait()
		last := a.want().Gen
		if last <= started {
			t.Fatalf("gen %d after %d", last, started)
		}
		for range 3 {
			ctx, cancel := context.WithCancel(context.Background())
			cancel() // the answer does not matter here
			if err := a.host.Stop(ctx, "subs"); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			request, gen := a.takes(), a.writeWant()
			if request.At <= last || gen <= request.At {
				t.Errorf("stopped at %d after want.json of %d, started again at %d", request.At, last, gen)
			}
			last = gen
		}
	})
}

// The database is away as the admin stops an installation and starts it again, and once it is back the
// grants say what want.json says already. The host takes the mark off by no file from before the stop,
// so there is a later one all the same.
func TestStartIsLaterThanAStopWhoseWriteFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		subs := running("subs", "1.4.0", 1)
		subs.StopSeen = "m1"
		a.says(subs)
		a.marks(v3host.Stop{ID: "m1", By: v3host.StoppedByPanel, NFT: true, Req: "r0", ReqAt: 1})
		time.Sleep(3 * time.Second)
		if want := a.want(); want.Installs["subs"].Lift != "m1" {
			t.Fatalf("want.json is %+v", want)
		}
		a.grants.mu.Lock()
		a.grants.err = errors.New("no connection")
		a.grants.mu.Unlock()
		a.stopping()
		request := a.takes()
		a.marks(v3host.Stop{ID: "m1", By: v3host.StoppedByPanel, NFT: true, Req: request.ID, ReqAt: request.At})
		time.Sleep(time.Second)
		if gen := a.want().Gen; gen >= request.At {
			t.Fatalf("want.json is of %d with the database away, the stop of %d", gen, request.At)
		}
		a.says(subs)
		time.Sleep(time.Minute)
		if want := a.want(); want.Gen <= request.At || want.Installs["subs"].Lift != "m1" {
			t.Errorf("want.json is %+v, the stop of %d", want, request.At)
		}
	})
}

// What a stop that was cut short left where it is written goes an hour later.
func TestHalfAStopIsSweptAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newRunning(t, "172.30.0.7")
		a.write(v3host.StopDir+".tmp/"+strings.Repeat("a", 32), []byte(`{"form`))
		time.Sleep(59 * time.Minute)
		if len(a.names(v3host.StopDir+".tmp")) != 1 {
			t.Error("it is gone within the hour: it may be a stop under way")
		}
		time.Sleep(22 * time.Minute)
		if got := a.names(v3host.StopDir + ".tmp"); len(got) != 0 {
			t.Errorf("%q stays", got)
		}
		if _, err := os.Stat(filepath.Join(a.dir, "stop.tmp")); err != nil {
			t.Error(err)
		}
	})
}
