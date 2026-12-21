package v3store

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/uibundle"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
)

// testBundle is a bundle of files by path, as uibundle.Read gives one; n tells bundles apart.
func testBundle(n int, files map[string]string) *uibundle.Bundle {
	b := &uibundle.Bundle{SHA256: "sha256:" + sha256Hex([]byte{byte(n)})}
	for _, path := range slices.Sorted(maps.Keys(files)) {
		data := []byte(files[path])
		b.Files = append(b.Files, uibundle.File{Path: path, ContentType: "text/plain; charset=utf-8", SHA256: sha256Hex(data), Data: data})
		b.Size += int64(len(data))
	}
	return b
}

// openUIBundles is the store over st with its files in a folder of the test's own.
func openUIBundles(t *testing.T, st *store.Store) (*UIBundles, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "addons", "v3", "ui")
	return NewUIBundles(st, dir, time.Now), dir
}

func save(t *testing.T, s *UIBundles, iid string, b *uibundle.Bundle) {
	t.Helper()
	if err := s.Save(context.Background(), iid, b); err != nil {
		t.Fatal(err)
	}
}

func have(t *testing.T, s *UIBundles, iid, bundle string) bool {
	t.Helper()
	ok, err := s.Have(context.Background(), iid, bundle)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// readFile is the contents and type File gives for path; err as File returned it.
func readFile(t *testing.T, s *UIBundles, iid, bundle, path string) (string, string, error) {
	t.Helper()
	f, err := s.File(context.Background(), iid, bundle, path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), f.ContentType, nil
}

// A saved bundle is had and served by its paths alone: by the files' sha256 on disk, a name
// of the archive nowhere on it, one file for contents two bundles share. Another
// installation's bundle of the same sha256 is not this one's.
func TestUIBundlesSaveHaveFile(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "shop", 3)
	s, dir := openUIBundles(t, st)
	b := testBundle(1, map[string]string{"index.html": "<p>subs</p>", "assets/app.js": "shared();"})
	if have(t, s, "subs", b.SHA256) {
		t.Fatal("had before it was saved")
	}
	save(t, s, "subs", b)
	save(t, s, "shop", testBundle(2, map[string]string{"index.html": "<p>shop</p>", "lib.js": "shared();"}))
	if !have(t, s, "subs", b.SHA256) || have(t, s, "shop", b.SHA256) {
		t.Fatal("had: want the installation's own bundle alone")
	}
	data, contentType, err := readFile(t, s, "subs", b.SHA256, "assets/app.js")
	if err != nil || data != "shared();" || contentType != "text/plain; charset=utf-8" {
		t.Fatalf("file: %q %q %v", data, contentType, err)
	}
	for _, path := range []string{"missing.js", "assets", "index.html/"} {
		if _, _, err := readFile(t, s, "subs", b.SHA256, path); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("%s: %v, want not found", path, err)
		}
	}
	if _, _, err := readFile(t, s, "shop", b.SHA256, "index.html"); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("another installation's bundle: %v", err)
	}
	names := dirNames(t, dir)
	want := []string{sha256Hex([]byte("<p>shop</p>")), sha256Hex([]byte("<p>subs</p>")), sha256Hex([]byte("shared();"))}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("on disk: %v, want the three contents by their sha256", names)
	}
}

// Save names a file on disk by the sha256 of its contents alone: a bundle with a file whose
// SHA256 is not that of its data, another file's or a path, is refused before anything is
// written, on disk or in the index. Files on disk are shared by every bundle of their contents.
func TestUIBundlesSaveChecksEachFilesSHA256(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	s, dir := openUIBundles(t, st)
	for name, sum := range map[string]string{
		"another file's": sha256Hex([]byte("<p>shop</p>")),
		"a path out":     "../" + sha256Hex([]byte("app();")),
		"none":           "",
	} {
		b := testBundle(1, map[string]string{"index.html": "<p>subs</p>", "app.js": "app();"})
		b.Files[0].SHA256 = sum
		if err := s.Save(context.Background(), "subs", b); err == nil {
			t.Errorf("%s: saved", name)
		}
	}
	if _, err := os.Stat(filepath.Dir(dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folders of the bundles: %v, want none made", err)
	}
	if n := countRows(t, st, `SELECT (SELECT count(*) FROM addon_ui_bundles) + (SELECT count(*) FROM addon_ui_files)`); n != 0 {
		t.Errorf("%d rows of the index", n)
	}
}

// dirNames are the names in dir, sorted.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names
}

// The index without the files on disk, as a panel restored from its copy in Telegram has it,
// is no bundle had, and its files are not served; nor is an index a sweep has begun to drop.
// A Save of the same bundle makes it whole again.
func TestUIBundlesHaveWantsEveryFile(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	s, dir := openUIBundles(t, st)
	b := testBundle(1, map[string]string{"index.html": "<p>subs</p>", "app.js": "app();"})
	save(t, s, "subs", b)
	if err := os.Remove(filepath.Join(dir, sha256Hex([]byte("app();")))); err != nil {
		t.Fatal(err)
	}
	if have(t, s, "subs", b.SHA256) {
		t.Fatal("had with a file gone from disk")
	}
	if _, _, err := readFile(t, s, "subs", b.SHA256, "app.js"); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("the file gone from disk: %v, want not found", err)
	}
	save(t, s, "subs", b)
	if !have(t, s, "subs", b.SHA256) {
		t.Fatal("not had after a second save")
	}
	exec(t, st, `DELETE FROM addon_ui_files WHERE path = 'app.js'`)
	if have(t, s, "subs", b.SHA256) {
		t.Fatal("had with a row of its files gone")
	}
	save(t, s, "subs", b)
	if !have(t, s, "subs", b.SHA256) || countRows(t, st, `SELECT count(*) FROM addon_ui_files`) != 2 {
		t.Fatal("not whole after a save over a part of its rows")
	}
}

// Sweep drops the bundles no slot of their installation's grant names, a backlog of files
// past a batch whole, and keeps those a slot names; an installation deleted takes its own.
func TestSweepDropsBundlesNoGrantNames(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addGrant(t, st, "subs", nil)
	s, _ := openUIBundles(t, st)
	named := testBundle(1, map[string]string{"index.html": "named"})
	save(t, s, "subs", named)
	exec(t, st, `UPDATE addon_grants_v3 SET ui_bundle = $1`, named.SHA256)
	old := testBundle(2, map[string]string{"index.html": "old"})
	save(t, s, "subs", old)
	exec(t, st, `INSERT INTO addon_ui_files (iid, bundle, path, blob, content_type)
		SELECT 'subs', $1, 'f' || n || '.js', repeat('0', 64), 'text/javascript' FROM generate_series(1, $2::INT) n`, old.SHA256, sweepBatch+500)

	if err := Sweep(context.Background(), st.Q, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !have(t, s, "subs", named.SHA256) || countRows(t, st, `SELECT count(*) FROM addon_ui_bundles`) != 1 ||
		countRows(t, st, `SELECT count(*) FROM addon_ui_files`) != 1 {
		t.Fatal("want the bundle the grant names alone")
	}
	exec(t, st, `DELETE FROM addon_installs WHERE iid = 'subs'`)
	if countRows(t, st, `SELECT count(*) FROM addon_ui_bundles`)+countRows(t, st, `SELECT count(*) FROM addon_ui_files`) != 0 {
		t.Fatal("the index outlived its installation")
	}
}

// Sweep passes over the bundles of an installation whose row a transaction holds, as an
// approval does before it writes a slot (LockAddonInstallV3), without waiting for it: an
// approval that names a bundle no slot named finds its index whole, the files and the bundle
// whose files went before. The bundles of the others go, and those of the installation go
// the round after, but the one its grant names now.
func TestSweepPassesOverTheBundlesOfAnInstallationAnApprovalHolds(t *testing.T) {
	st := openStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, iid := range []string{"subs", "shop"} {
		addInstall(t, st, iid, 3)
		addGrant(t, st, iid, nil)
	}
	s, _ := openUIBundles(t, st)
	named, bare := testBundle(1, map[string]string{"index.html": "named"}), testBundle(2, map[string]string{"index.html": "bare"})
	save(t, s, "subs", named)
	save(t, s, "subs", bare)
	save(t, s, "shop", testBundle(3, map[string]string{"index.html": "shop"}))
	exec(t, st, `DELETE FROM addon_ui_files WHERE bundle = $1`, bare.SHA256) // a batch before took its files
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }() // committed by the test, or rolled back here
	if _, err := st.Q.WithTx(tx).LockAddonInstallV3(ctx, "subs"); err != nil {
		t.Fatal(err)
	}

	if err := Sweep(ctx, st.Q, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, st, `SELECT count(*) FROM addon_ui_bundles WHERE iid = 'subs'`); got != 2 {
		t.Errorf("the installation held keeps %d of its 2 bundles", got)
	}
	if got := countRows(t, st, `SELECT count(*) FROM addon_ui_files WHERE iid = 'subs'`); got != 1 {
		t.Errorf("the installation held keeps %d of the 1 file of its bundles", got)
	}
	if got := countRows(t, st, `SELECT count(*) FROM addon_ui_bundles WHERE iid = 'shop'`); got != 0 {
		t.Errorf("another installation keeps %d bundles no slot names", got)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE addon_grants_v3 SET ui_bundle = $1 WHERE iid = 'subs'`, named.SHA256); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := Sweep(ctx, st.Q, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !have(t, s, "subs", named.SHA256) || countRows(t, st, `SELECT count(*) FROM addon_ui_bundles`) != 1 {
		t.Fatal("want the bundle the approval named alone, whole")
	}
}

// SweepFiles deletes a file no bundle refers to an hour after its write, with what a write or
// a sweep stopped half way left; a file a bundle refers to, one written within the hour and
// a name not the store's stay.
func TestSweepFilesDropsWhatNoBundleRefersTo(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	s, dir := openUIBundles(t, st)
	save(t, s, "subs", testBundle(1, map[string]string{"index.html": "kept"}))
	hour := time.Now().Add(-uiFileKeep - time.Minute)
	files := map[string]bool{ // name -> it stays
		sha256Hex([]byte("kept")):                              true,
		sha256Hex([]byte("orphan")):                            false,
		sha256Hex([]byte("fresh")):                             true,
		"." + sha256Hex([]byte("half")) + ".1.tmp":             false,
		".fresh.2.tmp":                                         true,
		sha256Hex([]byte("moved")) + uiAsideMark + rand.Text(): false,
		"README": true,
	}
	for name := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		if name != sha256Hex([]byte("fresh")) && name != ".fresh.2.tmp" {
			if err := os.Chtimes(path, hour, hour); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.SweepFiles(context.Background()); err != nil {
		t.Fatal(err)
	}
	for name, stays := range files {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != stays {
			t.Errorf("%s: stays %t (%v)", name, !stays, err)
		}
	}
	missing, _ := openUIBundles(t, st)
	if err := missing.SweepFiles(context.Background()); err != nil {
		t.Fatalf("no folder yet: %v", err)
	}
}

// The sweeps keep what a bundle holds: a file another installation's bundle refers to stays
// when the bundle of the first one goes, its hour long past, and a grant keeps the bundles of
// both its slots, the running build's and the next one's, approved but not yet running.
func TestSweepsKeepWhatABundleHolds(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "shop", 3)
	addGrant(t, st, "shop", nil)
	s, dir := openUIBundles(t, st)
	gone := testBundle(1, map[string]string{"index.html": "<p>subs</p>", "app.js": "shared();"})
	current := testBundle(2, map[string]string{"index.html": "<p>shop</p>", "lib.js": "shared();"})
	next := testBundle(3, map[string]string{"index.html": "<p>shop, next</p>"})
	save(t, s, "subs", gone)
	save(t, s, "shop", current)
	save(t, s, "shop", next)
	exec(t, st, `UPDATE addon_grants_v3 SET ui_bundle = $1 WHERE iid = 'shop'`, current.SHA256)
	exec(t, st, `INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_at, ui_bundle)
		SELECT iid, 'next', rev + 1, state, 'sha256:next', manifest_sha256, consent_sha256, approved_at, $1 FROM addon_grants_v3 WHERE iid = 'shop'`, next.SHA256)
	hour := time.Now().Add(-uiFileKeep - time.Minute)
	for _, name := range dirNames(t, dir) {
		if err := os.Chtimes(filepath.Join(dir, name), hour, hour); err != nil {
			t.Fatal(err)
		}
	}

	if err := Sweep(context.Background(), st.Q, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.SweepFiles(context.Background()); err != nil {
		t.Fatal(err)
	}
	if have(t, s, "subs", gone.SHA256) || !have(t, s, "shop", current.SHA256) || !have(t, s, "shop", next.SHA256) {
		t.Fatal("want the bundles of both slots of shop's grant alone, every file of them on disk")
	}
	if _, err := os.Stat(filepath.Join(dir, sha256Hex([]byte("<p>subs</p>")))); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the file of the swept bundle alone: %v, want it gone", err)
	}
}

// Each constraint of the bundles refuses its bad row on its own.
func TestSchemaRefusesBadBundles(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	s, _ := openUIBundles(t, st)
	b := testBundle(1, map[string]string{"index.html": "x"})
	save(t, s, "subs", b)
	file := `INSERT INTO addon_ui_files (iid, bundle, path, blob, content_type) VALUES ('subs', $1, $2, $3, $4)`
	for _, c := range []schemaCase{
		{"a bundle of another form", `UPDATE addon_ui_bundles SET bundle = 'bundle.tar'`, nil, "addon_ui_bundles_bundle_check"},
		{"a bundle of no files", `UPDATE addon_ui_bundles SET files = 0`, nil, "addon_ui_bundles_files_check"},
		{"bytes below zero", `UPDATE addon_ui_bundles SET bytes = -1`, nil, "addon_ui_bundles_bytes_check"},
		{"a bundle of no installation", `INSERT INTO addon_ui_bundles (iid, bundle, files, bytes, created_at) VALUES ('none', $1, 1, 1, 1)`,
			[]any{b.SHA256}, "addon_ui_bundles_iid_fkey"},
		{"a file of no bundle", file, []any{"sha256:" + sha256Hex([]byte("other")), "a.js", sha256Hex(nil), "text/javascript"}, "addon_ui_files_iid_bundle_fkey"},
		{"a file of no path", file, []any{b.SHA256, "", sha256Hex(nil), "text/javascript"}, "addon_ui_files_path_check"},
		{"a file by a name of the archive", file, []any{b.SHA256, "a.js", "../a.js", "text/javascript"}, "addon_ui_files_blob_check"},
		{"a file of no type", file, []any{b.SHA256, "a.js", sha256Hex(nil), ""}, "addon_ui_files_content_type_check"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := st.DB.ExecContext(context.Background(), c.query, c.args...)
			if name := constraintOf(err); name != c.constraint {
				t.Fatalf("%s: %v (constraint %q), want refused by %s", c.query, err, name, c.constraint)
			}
		})
	}
}
