package v3host_test

import (
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/secure"
)

var discard = slog.New(slog.DiscardHandler)

// shaken is subs after its handshake in epoch, of a build of manifest that the host names, or not.
func shaken(epoch int64, manifest string, named bool) v3auth.Install {
	sum := secure.SHA256Hex(manifest)
	inst := v3auth.Install{IID: "subs", Epoch: epoch, RunningDigest: "sha256:" + secure.SHA256Hex("image"), Grant: &v3auth.GrantRecord{ManifestSHA256: sum}}
	if named {
		inst.RunningManifestSHA256 = sum
	}
	return inst
}

// started is the host starting subs in epoch, as the table of the panel has it.
func (a *asking) started(epoch int64) {
	a.table.Run("subs", v3store.HostRuntime{Epoch: epoch, RunningDigest: "sha256:" + secure.SHA256Hex("image"), Addr: netip.MustParseAddr("172.30.0.7")}, "", "")
}

// signal is the handshake of subs the host reads, by the strict rules.
func (a *asking) signal() v3host.Handshake {
	a.t.Helper()
	var signal v3host.Handshake
	if err := addontrust.DecodeStrict(a.read(v3host.HandshakeDir+"/subs.json"), v3host.HandshakeMaxBytes, &signal); err != nil {
		a.t.Fatal(err)
	}
	return signal
}

// The host hears of the first handshake of an epoch, with the build it is of, and of no other: a
// session renewed is no news, not after a restart of the panel either. A new epoch is, and so is one
// of a host that numbers them anew.
func TestHostHearsOfAHandshakeOnceAnEpoch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		at := func(epoch int64, manifest string) v3host.Handshake {
			return v3host.Handshake{Format: 1, Epoch: epoch, Digest: "sha256:" + secure.SHA256Hex("image"), ManifestSHA256: secure.SHA256Hex(manifest),
				At: time.Now().UnixMilli()}
		}
		a.started(3)
		a.host.Handshaken(shaken(3, "1.4.0", true))
		first := at(3, "1.4.0")
		if got := a.signal(); got != first {
			t.Fatalf("the host reads %+v, want %+v", got, first)
		}
		time.Sleep(10 * time.Minute)
		a.host.Handshaken(shaken(3, "1.4.0", true))
		restarted := v3host.NewHost(v3host.HostOptions{Dir: a.dir, Grants: a.grants, Reader: a.reader, Wake: a.wake.call, Log: discard, Now: time.Now})
		restarted.Handshaken(shaken(3, "1.4.0", true))
		if got := a.signal(); got != first {
			t.Errorf("a renewed session: %+v, want %+v still", got, first)
		}
		for _, next := range []struct {
			epoch    int64
			manifest string
			named    bool
		}{{4, "1.4.0", true}, {5, "1.5.0", false}, {1, "1.5.0", true}} {
			time.Sleep(time.Second)
			a.started(next.epoch)
			a.host.Handshaken(shaken(next.epoch, next.manifest, next.named))
			if got, want := a.signal(), at(next.epoch, next.manifest); got != want {
				t.Errorf("epoch %d: %+v, want %+v", next.epoch, got, want)
			}
		}
	})
}

// A handshake that committed as the host started the installation anew is of an epoch nobody waits for
// any more: written late, it would take the place of the one the host does wait for.
func TestLateHandshakeIsNotToldOf(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.started(4)
		a.host.Handshaken(shaken(4, "1.5.0", true))
		told := a.signal()
		a.host.Handshaken(shaken(3, "1.4.0", true))
		if got := a.signal(); got != told {
			t.Errorf("the host reads %+v, want %+v", got, told)
		}
		stranger := shaken(1, "1.4.0", true)
		stranger.IID = "gone"
		a.host.Handshaken(stranger)
		if got := a.names(v3host.HandshakeDir); !slices.Equal(got, []string{"subs.json"}) {
			t.Errorf("handshakes %q", got)
		}
	})
}

// A handshake the panel could not tell of is told with the next session of the epoch, and the log says
// so meanwhile.
func TestHandshakeThatCannotBeWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.started(3)
		a.write(v3host.HandshakeDir, []byte("a file where the directory of the handshakes goes"))
		a.host.Handshaken(shaken(3, "1.4.0", true))
		if said := a.log.String(); !strings.Contains(said, "handshake") || !strings.Contains(said, "subs") {
			t.Errorf("the log says %q", said)
		}
		a.remove(v3host.HandshakeDir)
		a.host.Handshaken(shaken(3, "1.4.0", true))
		if got := a.signal(); got.Epoch != 3 {
			t.Errorf("the host reads %+v", got)
		}
	})
}

// The handshake of an installation stays as long as want.json has it, and goes an hour after it is
// removed.
func TestHandshakesOfTheRemovedAreSweptAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		a.says(running("subs", "1.4.0", 1))
		a.started(3)
		a.host.Handshaken(shaken(3, "1.4.0", true))
		a.run()
		time.Sleep(3 * time.Hour)
		if len(a.names(v3host.HandshakeDir)) != 1 {
			t.Fatal("the handshake of an installation that runs is gone")
		}
		gone := running("subs", "1.4.0", 1)
		gone.Removed = true
		a.says(gone)
		a.writeWant()
		time.Sleep(50 * time.Minute)
		if len(a.names(v3host.HandshakeDir)) != 1 {
			t.Error("it is gone within the hour")
		}
		time.Sleep(20 * time.Minute)
		if got := a.names(v3host.HandshakeDir); len(got) != 0 {
			t.Errorf("%q stay", got)
		}
	})
}
