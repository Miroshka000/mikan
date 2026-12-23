//go:build linux && addonsnet

package driver

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3host"
	"mikan/test/addons-net/report"
)

// The emergency stop (§4.9): how long the drop and the end of the process may take.
const (
	dropMax = 2 * time.Second
	endMax  = 15 * time.Second
)

// lockWait is how long a command of mikan's that has the lock may take to be done.
const lockWait = 30 * time.Second

// holdLock holds the lock every command of mikan's waits for, as an update does for as long as two
// hours.
func holdLock(t *testing.T) (release func()) {
	t.Helper()
	file, err := os.OpenFile("/run/mikan.lock", os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	release = func() { _ = file.Close() } // a second time, at the end of the test, is no news
	t.Cleanup(release)
	// With the panel itself here, a run it has woken the host for may have the lock still.
	if _, ok := until(here.slack*lockWait, func() bool {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		return !errors.Is(err, syscall.EWOULDBLOCK)
	}); !ok || err != nil {
		t.Fatalf("the lock of mikan's commands is not to be had: %v", err)
	}
	return release
}

// isDropped: the firewall drops everything of this address.
func isDropped(addr string) bool {
	set, err := command("nft", "list", "set", "inet", "mikan_addons_stop", "stopped")
	return err == nil && slices.Contains(strings.FieldsFunc(set, func(r rune) bool { return strings.ContainsRune(" ,\n\t{}", r) }), addr)
}

func awaitDrop(t *testing.T, addr string) {
	t.Helper()
	if _, ok := until(here.slack*dropMax, func() bool { return isDropped(addr) }); !ok {
		t.Fatalf("no drop within %s", here.slack*dropMax)
	}
}

// gamma does not end when it is asked to, and is in the middle of a download.
func TestEmergencyStop(t *testing.T) {
	ready(t)
	addr := addrOf(t, gamma)
	before := streams(t)
	stream := begin(t, addonAt(gamma), "connect", "-proxy", here.proxy(), "-op", "S:65536", "-for", "60s", inZone("allowed")+":443")
	defer stream.stop()
	if _, ok := until(10*time.Second, func() bool { return streams(t) > before }); !ok {
		t.Fatal("the download does not begin")
	}
	release := holdLock(t)

	began := time.Now()
	if err := ours.stop(gamma); err != nil {
		t.Fatal(err)
	}
	awaitDrop(t, addr)
	t.Logf("the drop is there after %s", time.Since(began))
	// The process is still there, and reaches nothing any more.
	if isRunning(containerOf(gamma)) {
		closed(t, inNetns(pidOf(t, containerOf(gamma))), "tcp", "-timeout=500ms", here.listener(), here.proxy())
	}
	if _, ok := until(here.slack*endMax-time.Since(began), func() bool { return streams(t) <= before }); !ok {
		t.Error("the download goes on")
	}
	if _, ok := until(here.slack*endMax, func() bool { return !isRunning(containerOf(gamma)) }); !ok {
		t.Fatal("the process does not end")
	}
	// By Docker's own word of when: it may be long in answering while it stops a container.
	ended, err := time.Parse(time.RFC3339Nano, run(t, "docker", "inspect", "--format", "{{.State.FinishedAt}}", containerOf(gamma)))
	if err != nil {
		t.Fatal(err)
	}
	if took := ended.Sub(began); took > here.slack*endMax {
		t.Errorf("the process has run for %s after the stop", took)
	} else {
		t.Logf("the container has ended after %s", took)
	}
	open(t, addonAt(beta), "tcp", here.listener(), here.proxy())

	// What waited for the lock does not bring it back, however new the panel's word is.
	release()
	if err := ours.want(everybody("")...); err != nil {
		t.Fatal(err)
	}
	if isRunning(containerOf(gamma)) {
		t.Fatal("an apply has started what is stopped")
	}
	// The host notes the end when Docker has told it, a moment after the process is gone.
	until(here.slack*dropMax, func() bool { return markOf(t, gamma).Container })
	mark := markOf(t, gamma)
	if mark.By != v3host.StoppedByPanel || !mark.NFT || !mark.Container {
		t.Errorf("the mark is %+v", mark)
	}
	restartDocker(t)
	if _, ok := until(time.Minute, func() bool { return isRunning(containerOf(beta)) }); !ok {
		t.Error("the neighbour does not come back after a restart of Docker")
	}
	if isRunning(containerOf(gamma)) || !isDropped(addr) {
		t.Error("a restart of Docker has undone the stop")
	}
	// The admin's own start does.
	if err := ours.want(everybody(mark.ID)...); err != nil {
		t.Fatal(err)
	}
	if !isRunning(containerOf(gamma)) || isDropped(addr) {
		t.Fatal("the admin's start does not start it")
	}
	open(t, addonAt(gamma), "tcp", here.listener())
}

// A stop that is killed in the middle has cut the addon off already, and the run of the next minute
// does the rest.
func TestStopCutShort(t *testing.T) {
	ready(t)
	addr := addrOf(t, gamma)
	if err := ours.stop(gamma); err != nil {
		t.Fatal(err)
	}
	awaitDrop(t, addr)
	run(t, "pkill", "-KILL", "-f", "^(/usr/local/bin/)?mikan addon stop")
	took, ok := until(100*time.Second, func() bool {
		marks, err := here.stops()
		return err == nil && marks[gamma].Container && !isRunning(containerOf(gamma))
	})
	if !ok {
		t.Fatal("nobody has finished the stop")
	}
	t.Logf("the stop is finished after %s", took)
}

// everybody are all installations, with the mark that gamma's start takes off.
func everybody(lift string) []addon {
	all := installed()
	for i := range all {
		if all[i].iid == gamma {
			all[i].lift = lift
		}
	}
	return all
}

func markOf(t *testing.T, iid string) v3host.Stop {
	t.Helper()
	marks, err := here.stops()
	if err != nil {
		t.Fatal(err)
	}
	mark, ok := marks[iid]
	if !ok {
		t.Fatalf("the panel is not told that %s is stopped", iid)
	}
	return mark
}

// streams is how many connections the hosts of the internet have open.
func streams(t *testing.T) int {
	t.Helper()
	n := 0
	for _, a := range targetJournal(t) {
		switch a.Event {
		case report.EventOpen:
			n++
		case report.EventClose:
			n--
		}
	}
	return n
}

// With the path unit down its timer finds the request, within the minute and the ten seconds of its
// accuracy. The health check would start the path unit again before, so it is down as well.
func TestStopTimer(t *testing.T) {
	needs(t, systemd)
	ready(t)
	units := []string{"mikan-addon-health.timer", "mikan-addon-stop.path"}
	run(t, "systemctl", append([]string{"stop"}, units...)...)
	defer run(t, "systemctl", append([]string{"start"}, units...)...)
	if err := ours.stop(gamma); err != nil {
		t.Fatal(err)
	}
	took, ok := until(90*time.Second, func() bool { return isDropped(addrOf(t, gamma)) })
	if !ok {
		t.Fatal("the timer has not found the request")
	}
	t.Logf("the timer has found the request after %s", took)
}

// The path unit goes on after more stops than systemd lets a unit start in ten seconds by itself. The
// installation is stopped already, so that a run is over in no time, and each stop waits for the run of
// the one before: a run takes what is asked for while it lasts.
func TestStopsInARow(t *testing.T) {
	needs(t, systemd)
	ready(t)
	oftenerThanAllowed(t, "mikan-addon-stop", here.panelFile(filepath.Join(v3host.StopDir, delta)), func(string) error { return ours.stop(delta) })
	if !isDropped(addrOf(t, delta)) {
		t.Error("the installation is not cut off")
	}
}

// oftenerThanAllowed has the path unit called name start its service more often than systemd lets a unit
// start by itself. ask puts the request there, and each waits for the run of the one before.
func oftenerThanAllowed(t *testing.T, name, request string, ask func(request string) error) {
	t.Helper()
	const (
		// DefaultStartLimitBurst and DefaultStartLimitIntervalSec of systemd.
		allowed = 5
		within  = 10 * time.Second
	)
	service, path := name+".service", name+".path"
	wake := func() {
		t.Helper()
		if err := ask(request); err != nil {
			t.Fatal(err)
		}
		if _, ok := until(30*time.Second, func() bool {
			_, err := os.Lstat(request)
			return os.IsNotExist(err) && run(t, "systemctl", "show", "-p", "ActiveState", "--value", service) == "inactive"
		}); !ok {
			t.Fatalf("the request is not carried out: %s", run(t, "systemctl", "show", "-p", "ActiveState,Result", service, path))
		}
	}
	wake()
	run(t, "systemctl", "reset-failed", service) // it counts the starts from nothing
	began := time.Now()
	for range allowed + 1 {
		wake()
	}
	if took := time.Since(began); took > within {
		t.Fatalf("%d runs took %s: systemd allows that without a word of the unit's", allowed+1, took)
	}
	for range 2 {
		wake()
	}
	run(t, "systemctl", "is-active", path)
	if result := run(t, "systemctl", "show", "-p", "Result", "--value", service); result != "success" {
		t.Errorf("the last run of %s ends as %s", service, result)
	}
}
