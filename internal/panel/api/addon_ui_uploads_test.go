package api

import (
	"testing"
	"time"
)

var uploadsAt = time.Unix(1_800_000_000, 0)

// slot is a slot u gives iid for bundle at at; the test fails without one.
func slot(t *testing.T, u *uploadSlots, iid, bundle string, at time.Time) func() {
	t.Helper()
	release, wait := u.take(iid, bundle, at)
	if release == nil {
		t.Fatalf("%s: no slot, wait %v", iid, wait)
	}
	return release
}

// noSlot is the wait u answers iid's upload of bundle with at at; the test fails with a slot.
func noSlot(t *testing.T, u *uploadSlots, iid, bundle string, at time.Time) time.Duration {
	t.Helper()
	release, wait := u.take(iid, bundle, at)
	if release != nil {
		t.Fatalf("%s: a slot", iid)
	}
	return wait
}

// The panel reads two bundles at once, and an installation's one: a slot given back is free.
func TestUploadSlots(t *testing.T) {
	var u uploadSlots
	releaseA := slot(t, &u, "a", "x", uploadsAt)
	if wait := noSlot(t, &u, "a", "x", uploadsAt); wait != uploadRetry {
		t.Errorf("a second upload of one installation: wait %v", wait)
	}
	releaseB := slot(t, &u, "b", "x", uploadsAt)
	if wait := noSlot(t, &u, "c", "x", uploadsAt); wait != uploadRetry {
		t.Errorf("a third upload at once: wait %v", wait)
	}
	releaseA()
	releaseC := slot(t, &u, "c", "x", uploadsAt)
	releaseB()
	releaseC()
}

// A refused upload makes its installation wait uploadPause before its next upload of that
// bundle, holding no slot meanwhile, and twice as long after each refusal of it in a row, up
// to uploadPauseMax. Another installation, and the installation's upload of another bundle,
// wait for nothing; an upload taken ends the pause.
func TestUploadPauses(t *testing.T) {
	var u uploadSlots
	u.refuse("a", "x", uploadsAt)
	if wait := noSlot(t, &u, "a", "x", uploadsAt.Add(time.Second)); wait != uploadPause-time.Second {
		t.Errorf("a second after a refusal: wait %v", wait)
	}
	slot(t, &u, "b", "x", uploadsAt)()
	slot(t, &u, "a", "y", uploadsAt)()
	u.refuse("a", "x", uploadsAt.Add(uploadPause))
	if wait := noSlot(t, &u, "a", "x", uploadsAt.Add(uploadPause)); wait != 2*uploadPause {
		t.Errorf("after a second refusal in a row: wait %v", wait)
	}
	for range 10 {
		u.refuse("a", "x", uploadsAt)
	}
	if wait := noSlot(t, &u, "a", "x", uploadsAt); wait != uploadPauseMax {
		t.Errorf("after refusals on end: wait %v", wait)
	}
	u.refuse("a", "y", uploadsAt)
	if wait := noSlot(t, &u, "a", "y", uploadsAt); wait != uploadPause {
		t.Errorf("a first refusal of another bundle: wait %v", wait)
	}
	slot(t, &u, "a", "y", uploadsAt.Add(uploadPause))()
	u.forgive("a")
	slot(t, &u, "a", "y", uploadsAt)()
}

// pause is the wait take answers an upload in the pause with, and 0 where take waits for no
// pause: another bundle, another installation, the pause ended.
func TestUploadPause(t *testing.T) {
	var u uploadSlots
	u.refuse("a", "x", uploadsAt)
	at := uploadsAt.Add(time.Second)
	if pause, wait := u.pause("a", "x", at), noSlot(t, &u, "a", "x", at); pause != uploadPause-time.Second || pause != wait {
		t.Errorf("a second after a refusal: pause %v, take's wait %v", pause, wait)
	}
	for name, c := range map[string]struct {
		iid, bundle string
		at          time.Time
	}{
		"another bundle":       {"a", "y", at},
		"another installation": {"b", "x", at},
		"the pause ended":      {"a", "x", uploadsAt.Add(uploadPause)},
	} {
		if pause := u.pause(c.iid, c.bundle, c.at); pause != 0 {
			t.Errorf("%s: pause %v", name, pause)
		}
	}
}
