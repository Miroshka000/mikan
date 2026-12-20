package v3store

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/panel/store/storetest"
)

// The sweep of the files and Save share the folder of the bundles with no lock between them,
// each acting first and looking after (UIBundles). These tests run the steps of both in the
// orders where one acts between the other's action and its look.

// lateClock is the clock of a sweep that finds every file past its hour, the one a Save wrote
// just now as well: as for a Save that waited that long between its files and its index.
func lateClock() time.Time { return time.Now().Add(2 * uiFileKeep) }

// putAside leaves the file of content in dir as a sweep moves it aside, last written at
// written, and gives its name.
func putAside(t *testing.T, dir, content string, written time.Time) string {
	t.Helper()
	name := sha256Hex([]byte(content))
	path := filepath.Join(dir, name+uiAsideMark+rand.Text())
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, written, written); err != nil {
		t.Fatal(err)
	}
	return name
}

// A sweep that stopped between its move and its question left files aside: the next one
// settles them as its own, whatever their age. The file a bundle refers to goes back, past its
// hour as it is, and so does one written within the hour; the rest go.
func TestSweepFilesSettlesWhatAStoppedSweepLeftAside(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	s, dir := openUIBundles(t, st)
	b := testBundle(1, map[string]string{"index.html": "<p>subs</p>"})
	save(t, s, "subs", b)
	hour := time.Now().Add(-uiFileKeep - time.Minute)
	indexed := sha256Hex([]byte("<p>subs</p>"))
	moved, err := s.moveAside(inPlace([]string{indexed}))
	if err != nil || len(moved) != 1 {
		t.Fatalf("moved: %v %v", moved, err)
	}
	if err := os.Chtimes(filepath.Join(dir, moved[0].name), hour, hour); err != nil {
		t.Fatal(err)
	}
	putAside(t, dir, "orphan", hour)
	young := putAside(t, dir, "young", time.Now())
	if have(t, s, "subs", b.SHA256) {
		t.Fatal("had with its file aside")
	}

	if err := s.SweepFiles(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !have(t, s, "subs", b.SHA256) {
		t.Fatal("the file of a bundle stays aside")
	}
	if data, _, err := readFile(t, s, "subs", b.SHA256, "index.html"); err != nil || data != "<p>subs</p>" {
		t.Fatalf("file: %q %v", data, err)
	}
	want := []string{indexed, young}
	slices.Sort(want)
	if names := dirNames(t, dir); !slices.Equal(names, want) {
		t.Fatalf("on disk: %v, want the bundle's file and the young one back, the orphan gone", names)
	}
}

// Save looks for its files once its index has committed: a sweep that asked the index before
// the commit, and so took a file the Save had written, costs the bundle nothing.
func TestSaveWritesAgainWhatASweepTookBeforeItsIndex(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	dir := filepath.Join(t.TempDir(), "addons", "v3", "ui")
	sweeper := NewUIBundles(st, dir, lateClock)
	var swept atomic.Bool
	traced, err := storetest.WithFault(context.Background(), st, func(query string) error {
		if strings.HasPrefix(query, "-- name: SaveAddonUIBundle ") && !swept.Swap(true) {
			return sweeper.SweepFiles(context.Background())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { traced.Close() })
	s := NewUIBundles(traced, dir, time.Now)
	b := testBundle(1, map[string]string{"index.html": "<p>subs</p>", "app.js": "app();"})

	save(t, s, "subs", b)
	if !swept.Load() {
		t.Fatal("no sweep between the files and the index")
	}
	if !have(t, s, "subs", b.SHA256) {
		t.Fatal("not whole after its save")
	}
}

// A sweep that cannot ask the index after its move puts back every file it moved: whether a
// bundle came to refer to one meanwhile is unknown, and the next round asks again.
func TestSweepPutsBackWhatItMovedWhenTheIndexFails(t *testing.T) {
	st := openStore(t)
	var asked atomic.Int32
	failing, err := storetest.WithFault(context.Background(), st, func(query string) error {
		if strings.HasPrefix(query, "-- name: ReferencedAddonUIBlobs ") && asked.Add(1) == 2 {
			return errors.New("the index is away")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { failing.Close() })
	dir := filepath.Join(t.TempDir(), "addons", "v3", "ui")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	orphan := sha256Hex([]byte("orphan"))
	if err := os.WriteFile(filepath.Join(dir, orphan), []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := NewUIBundles(failing, dir, lateClock).SweepFiles(context.Background()); err == nil {
		t.Fatal("no error with the index away")
	}
	if names := dirNames(t, dir); !slices.Equal(names, []string{orphan}) {
		t.Fatalf("on disk: %v, want the file back where it was", names)
	}
}

// A file written again after the sweep chose it, for a bundle being saved, is put back by its
// time: the sweep looks at the very file it moved aside, before the bundle's index names it.
// A file gone already is no error.
func TestSweepPutsBackAFileWrittenAgain(t *testing.T) {
	st := openStore(t)
	s, dir := openUIBundles(t, st)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	name := sha256Hex([]byte("x"))
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().Add(-uiFileKeep)
	sweep := func() {
		t.Helper()
		moved, err := s.moveAside(inPlace([]string{name}))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.settle(context.Background(), moved, cutoff); err != nil {
			t.Fatal(err)
		}
	}
	sweep()
	if names := dirNames(t, dir); !slices.Equal(names, []string{name}) {
		t.Fatalf("after a sweep of a file written now: %v", names)
	}
	old := cutoff.Add(-time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	sweep()
	if names := dirNames(t, dir); len(names) != 0 {
		t.Fatalf("after a sweep of an old file: %v", names)
	}
	sweep()
}

// The sweep asks the index again once it has moved its files aside: a bundle saved between
// its first question and the move keeps its file, past its hour as the file is. A sweep that
// stopped after the move leaves the file to the next one, which puts it back the same way.
func TestSweepAsksTheIndexAfterItsMove(t *testing.T) {
	for name, settle := range map[string]func(sweeper *UIBundles, moved []uiEntry) error{
		"by the sweep itself": func(sweeper *UIBundles, moved []uiEntry) error {
			return sweeper.settle(context.Background(), moved, sweeper.now().Add(-uiFileKeep))
		},
		"by the next sweep": func(sweeper *UIBundles, _ []uiEntry) error {
			return sweeper.SweepFiles(context.Background())
		},
	} {
		t.Run(name, func(t *testing.T) {
			st := openStore(t)
			addInstall(t, st, "subs", 3)
			s, dir := openUIBundles(t, st)
			sweeper := NewUIBundles(st, dir, lateClock)
			b := testBundle(1, map[string]string{"index.html": "<p>subs</p>"})
			blob := sha256Hex([]byte("<p>subs</p>"))
			if err := os.MkdirAll(dir, 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, blob), []byte("<p>subs</p>"), 0o600); err != nil {
				t.Fatal(err)
			}
			chosen, err := sweeper.unreferenced(context.Background(), []string{blob})
			if err != nil || !slices.Equal(chosen, []string{blob}) {
				t.Fatalf("chosen: %v %v, want the file no bundle refers to yet", chosen, err)
			}
			save(t, s, "subs", b)
			moved, err := sweeper.moveAside(inPlace(chosen))
			if err != nil || !slices.Equal(blobsOf(moved), chosen) {
				t.Fatalf("moved: %v %v", moved, err)
			}
			if have(t, s, "subs", b.SHA256) {
				t.Fatal("had with its file aside")
			}

			if err := settle(sweeper, moved); err != nil {
				t.Fatal(err)
			}
			if !have(t, s, "subs", b.SHA256) {
				t.Fatal("the file of the bundle saved before the move is gone")
			}
			if names := dirNames(t, dir); !slices.Equal(names, []string{blob}) {
				t.Fatalf("on disk: %v, want the file back alone", names)
			}
		})
	}
}

// Two sweeps that chose the same file before a Save indexed it move it aside one after the
// other: the first the old file, the second the one the Save wrote meanwhile. Each settles only
// the very file it moved, whatever lies aside under that name by then: the first deletes its
// old file by the answer it had before the commit, and the Save's file goes back by the
// second's. The first's cutoff finds every file past its hour, so that deleting another's file
// would show.
func TestTwoSweepsLeaveTheFileOfABundleSavedBetweenThem(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	s, dir := openUIBundles(t, st)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	blob := sha256Hex([]byte("<p>subs</p>"))
	path := filepath.Join(dir, blob)
	if err := os.WriteFile(path, []byte("<p>subs</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-uiFileKeep - time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	var chosen [2][]string
	for i := range chosen {
		var err error
		if chosen[i], err = s.unreferenced(ctx, []string{blob}); err != nil || !slices.Equal(chosen[i], []string{blob}) {
			t.Fatalf("sweep %d chose %v %v, want the file no bundle refers to yet", i, chosen[i], err)
		}
	}
	first, err := s.moveAside(inPlace(chosen[0]))
	if err != nil {
		t.Fatal(err)
	}
	b := testBundle(1, map[string]string{"index.html": "<p>subs</p>"})
	save(t, s, "subs", b)
	second, err := s.moveAside(inPlace(chosen[1]))
	if err != nil {
		t.Fatal(err)
	}

	for _, a := range first {
		if err := s.settleFile(a, false, time.Now().Add(uiFileKeep)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.settle(ctx, second, time.Now().Add(-uiFileKeep)); err != nil {
		t.Fatal(err)
	}
	if !have(t, s, "subs", b.SHA256) {
		t.Fatalf("the saved bundle lost its file, on disk: %v", dirNames(t, dir))
	}
	if names := dirNames(t, dir); !slices.Equal(names, []string{blob}) {
		t.Fatalf("on disk: %v, want the bundle's file alone", names)
	}
}
