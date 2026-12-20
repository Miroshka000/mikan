package v3store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/uibundle"

	"mikan/internal/fsutil"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// uiFileKeep is how long a file of the bundles stays on disk after its last write while no
// bundle refers to it (§8.6): a bundle being saved writes its files before its index.
const uiFileKeep = time.Hour

// uiFileMode is a file of the bundles: the pages are public, nothing in them is the panel's.
const uiFileMode = 0o644

// The names in the folder of the bundles besides their files: what a write that stopped half
// way left (fsutil.WriteFileAtomic) and a file a sweep moved aside until it settles it.
const (
	uiTempPrefix, uiTempSuffix = ".", ".tmp"
	uiAsideSuffix              = ".swept"
)

// uiBlobName is the name of a file of the bundles: the hex sha256 of its contents.
var uiBlobName = regexp.MustCompile(`^[0-9a-f]{64}$`)

// UIBundles keeps the bundles of the addons' pages (§8.6): their index in addon_ui_bundles and
// addon_ui_files, their files on disk in one folder by the hex sha256 of the contents. A name
// of the archive is a key of the index alone and never reaches the file system.
//
// Save and the sweep of the files (SweepFiles) share the folder with no lock between them: one
// in the panel's memory would bind neither another process nor a sweep that stopped half way.
// Each acts first and looks after. The sweep moves a file aside and only then asks the index
// whether a bundle refers to it; Save commits its index and only then looks that each of its
// files is in place. Whichever looks second sees what the other did: a sweep that asks after
// the commit puts the file back, and a Save whose index commits after the sweep asked looks
// after the sweep's move, so it finds the file gone and writes it again. A file aside is
// settled by one rule whoever moved it, a sweep that stopped after its move included: the next
// one puts back what a bundle refers to or what was written within the hour and deletes the
// rest. While a file lies aside Have and File do not find it, and a handshake then asks for
// the bundle again (ui_bundle.have), which Save takes as any other.
type UIBundles struct {
	st  *store.Store
	dir string
	now func() time.Time
}

// UIFile is a file of a bundle open for serving; the caller closes it.
type UIFile struct {
	*os.File
	ContentType string
	// SHA256 is the hex sha256 of the contents: the file's name on disk and its ETag.
	SHA256 string
}

// NewUIBundles keeps the index in st and the files in dir, which it makes with the first one.
func NewUIBundles(st *store.Store, dir string, now func() time.Time) *UIBundles {
	return &UIBundles{st: st, dir: dir, now: now}
}

// Have: iid has bundle (sha256:<hex>) whole, its index and every file of it on disk. A panel
// restored from its copy in Telegram has the index without the files, and the handshake asks
// the addon for the bundle again (ui_bundle.have).
func (s *UIBundles) Have(ctx context.Context, iid, bundle string) (bool, error) {
	rows, err := s.st.Q.ListAddonUIBlobs(ctx, db.ListAddonUIBlobsParams{Iid: iid, Bundle: bundle})
	if err != nil {
		return false, fmt.Errorf("v3store: bundle %s of %q: %w", bundle, iid, err)
	}
	if len(rows) == 0 || len(rows) != int(rows[0].Files) {
		return false, nil
	}
	for _, r := range rows {
		_, err := os.Stat(s.blobPath(r.Blob))
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("v3store: bundle %s of %q: %w", bundle, iid, err)
		}
	}
	return true, nil
}

// Save puts a bundle uibundle.Read took for iid: its files on disk first, then its index in
// one short transaction, so the index never names a file that is not there yet. A file is
// written anew when it is there already, from another bundle or a Save before: its time is
// then the write's, and the sweep of the files leaves it its hour. Once the index commits,
// Save writes again a file a sweep took meanwhile (UIBundles).
func (s *UIBundles) Save(ctx context.Context, iid string, b *uibundle.Bundle) error {
	if err := checkContents(b.Files); err != nil {
		return fmt.Errorf("v3store: bundle %s of %q: %w", b.SHA256, iid, err)
	}
	contents := uniqueContents(b.Files)
	if err := s.writeFiles(contents); err != nil {
		return fmt.Errorf("v3store: write the files of bundle %s of %q: %w", b.SHA256, iid, err)
	}
	if err := s.index(ctx, iid, b); err != nil {
		return fmt.Errorf("v3store: index bundle %s of %q: %w", b.SHA256, iid, err)
	}
	if err := s.writeMissing(contents); err != nil {
		return fmt.Errorf("v3store: write again the files of bundle %s of %q: %w", b.SHA256, iid, err)
	}
	return nil
}

// index writes the index of b, iid's, in one transaction.
func (s *UIBundles) index(ctx context.Context, iid string, b *uibundle.Bundle) error {
	paths, blobs, types := make([]string, len(b.Files)), make([]string, len(b.Files)), make([]string, len(b.Files))
	for i, f := range b.Files {
		paths[i], blobs[i], types[i] = f.Path, f.SHA256, f.ContentType
	}
	return s.st.TxRC(ctx, func(q *db.Queries) error {
		if err := q.SaveAddonUIBundle(ctx, db.SaveAddonUIBundleParams{Iid: iid, Bundle: b.SHA256, Files: int32(len(b.Files)),
			Bytes: b.Size, CreatedAt: s.now().Unix()}); err != nil {
			return err
		}
		return q.SaveAddonUIFiles(ctx, db.SaveAddonUIFilesParams{Iid: iid, Bundle: b.SHA256, Paths: paths, Blobs: blobs, ContentTypes: types})
	})
}

// checkContents holds each of files to the sha256 of its data before any is written: the
// name of its file on disk. A file named by another sum would land outside the folder or
// over the contents of another, which the bundles of every installation share.
func checkContents(files []uibundle.File) error {
	for _, f := range files {
		sum := sha256.Sum256(f.Data)
		if hex.EncodeToString(sum[:]) != f.SHA256 {
			return fmt.Errorf("file %q: %q is not the sha256 of its contents", f.Path, f.SHA256)
		}
	}
	return nil
}

// uniqueContents are the first file of files of each contents: the disk keeps a contents once,
// under its sha256.
func uniqueContents(files []uibundle.File) []uibundle.File {
	seen := make(map[string]bool, len(files))
	unique := make([]uibundle.File, 0, len(files))
	for _, f := range files {
		if !seen[f.SHA256] {
			seen[f.SHA256] = true
			unique = append(unique, f)
		}
	}
	return unique
}

// writeFiles writes each of contents under its sha256.
func (s *UIBundles) writeFiles(contents []uibundle.File) error {
	if err := os.MkdirAll(s.dir, 0o750); err != nil {
		return err
	}
	for _, f := range contents {
		if err := s.writeBlob(f); err != nil {
			return err
		}
	}
	return nil
}

// writeMissing writes again each of contents that is not on disk.
func (s *UIBundles) writeMissing(contents []uibundle.File) error {
	for _, f := range contents {
		_, err := os.Stat(s.blobPath(f.SHA256))
		if errors.Is(err, fs.ErrNotExist) {
			err = s.writeBlob(f)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *UIBundles) writeBlob(f uibundle.File) error {
	return fsutil.WriteFileAtomic(s.blobPath(f.SHA256), f.Data, uiFileMode)
}

// File opens the file at path of iid's bundle. v3auth.ErrNotFound: the bundle has no such
// path, or its file is not on disk.
func (s *UIBundles) File(ctx context.Context, iid, bundle, path string) (UIFile, error) {
	row, err := s.st.Q.GetAddonUIFile(ctx, db.GetAddonUIFileParams{Iid: iid, Bundle: bundle, Path: path})
	if errors.Is(err, sql.ErrNoRows) {
		return UIFile{}, v3auth.ErrNotFound
	}
	if err != nil {
		return UIFile{}, fmt.Errorf("v3store: file of bundle %s of %q: %w", bundle, iid, err)
	}
	f, err := os.Open(s.blobPath(row.Blob))
	if errors.Is(err, fs.ErrNotExist) {
		return UIFile{}, v3auth.ErrNotFound
	}
	if err != nil {
		return UIFile{}, fmt.Errorf("v3store: file of bundle %s of %q: %w", bundle, iid, err)
	}
	return UIFile{File: f, ContentType: row.ContentType, SHA256: row.Blob}, nil
}

// SweepFiles deletes the files on disk no bundle refers to (§8.6) an hour after their last
// write, and what a write that stopped half way left. Sweep drops the index of the bundles no
// grant names first, so their files go a round after the hour at the latest. The files a sweep
// before left aside it settles first (UIBundles), then it asks the index a batch of names at a
// time, before the move of those no bundle refers to and after it.
func (s *UIBundles) SweepFiles(ctx context.Context) error {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("v3store: sweep the files of the bundles: %w", err)
	}
	cutoff := s.now().Add(-uiFileKeep)
	found := s.scan(entries, cutoff)
	errs := found.errs
	for batch := range slices.Chunk(found.aside, sweepBatch) {
		errs = append(errs, s.settle(ctx, batch, cutoff))
	}
	for batch := range slices.Chunk(found.old, sweepBatch) {
		errs = append(errs, s.drop(ctx, batch, cutoff))
	}
	return errors.Join(errs...)
}

// uiSweepable is what a sweep finds in the folder: the files last written before its cutoff,
// those a sweep before left aside, of any age, and how the deletion of what a stopped write
// left went.
type uiSweepable struct {
	old, aside []string
	errs       []error
}

// scan sorts entries into uiSweepable, deleting on the way what a stopped write left before
// cutoff.
func (s *UIBundles) scan(entries []fs.DirEntry, cutoff time.Time) uiSweepable {
	var found uiSweepable
	for _, e := range entries {
		name := e.Name()
		if blob, ok := strings.CutSuffix(name, uiAsideSuffix); ok && uiBlobName.MatchString(blob) {
			found.aside = append(found.aside, blob)
			continue
		}
		blob := uiBlobName.MatchString(name)
		if !blob && !uiTempFile(name) {
			continue // not the store's: left alone
		}
		info, err := e.Info()
		switch {
		case err != nil:
			found.errs = append(found.errs, ignoreGone(err))
		case !info.ModTime().Before(cutoff):
			// Written within the hour: a Save may not have indexed it yet.
		case blob:
			found.old = append(found.old, name)
		default:
			found.errs = append(found.errs, ignoreGone(os.Remove(filepath.Join(s.dir, name))))
		}
	}
	return found
}

// drop deletes those of names, files past their hour, no bundle refers to: it moves them aside
// and settles them by the index asked after the move (UIBundles).
func (s *UIBundles) drop(ctx context.Context, names []string, cutoff time.Time) error {
	chosen, err := s.unreferenced(ctx, names)
	if err != nil {
		return err
	}
	moved, err := s.moveAside(chosen)
	return errors.Join(err, s.settle(ctx, moved, cutoff))
}

// unreferenced are those of names no bundle refers to.
func (s *UIBundles) unreferenced(ctx context.Context, names []string) ([]string, error) {
	referred, err := s.referenced(ctx, names)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return referred[name] }), nil
}

// referenced are those of names a bundle refers to, by one question to the index.
func (s *UIBundles) referenced(ctx context.Context, names []string) (map[string]bool, error) {
	rows, err := s.st.Q.ReferencedAddonUIBlobs(ctx, names)
	if err != nil {
		return nil, fmt.Errorf("v3store: sweep the files of the bundles: %w", err)
	}
	referred := make(map[string]bool, len(rows))
	for _, name := range rows {
		referred[name] = true
	}
	return referred, nil
}

// moveAside moves the file of each of names aside and gives those it moved: a file gone
// already another sweep deleted.
func (s *UIBundles) moveAside(names []string) ([]string, error) {
	moved := make([]string, 0, len(names))
	var errs []error
	for _, name := range names {
		path := s.blobPath(name)
		if err := os.Rename(path, path+uiAsideSuffix); err != nil {
			errs = append(errs, ignoreGone(err))
			continue
		}
		moved = append(moved, name)
	}
	return moved, errors.Join(errs...)
}

// settle decides the files of names that lie aside by the index asked now, after their move: a
// file a bundle refers to goes back, and so does one written since cutoff; the others are
// deleted. When the index cannot be asked, each goes back: a bundle may have come to refer to
// it, and the next round asks again.
func (s *UIBundles) settle(ctx context.Context, names []string, cutoff time.Time) error {
	if len(names) == 0 {
		return nil
	}
	referred, err := s.referenced(ctx, names)
	errs := []error{err}
	for _, name := range names {
		errs = append(errs, s.settleFile(name, err != nil || referred[name], cutoff))
	}
	return errors.Join(errs...)
}

// settleFile puts the file of name back from aside when keep or when it was written since
// cutoff, and deletes it otherwise. A file no longer aside another sweep settled.
func (s *UIBundles) settleFile(name string, keep bool, cutoff time.Time) error {
	path := s.blobPath(name)
	aside := path + uiAsideSuffix
	if !keep {
		info, err := os.Stat(aside)
		if err != nil {
			return ignoreGone(err)
		}
		keep = !info.ModTime().Before(cutoff)
	}
	if keep {
		// Over the file a Save may have written meanwhile: the same contents, by their sha256.
		return ignoreGone(os.Rename(aside, path))
	}
	return ignoreGone(os.Remove(aside))
}

func (s *UIBundles) blobPath(name string) string { return filepath.Join(s.dir, name) }

// uiTempFile: name is what a write of the files left when it stopped half way.
func uiTempFile(name string) bool {
	return strings.HasPrefix(name, uiTempPrefix) && strings.HasSuffix(name, uiTempSuffix)
}

// ignoreGone is err but for a file that is not there: what a sweep deletes may be gone already.
func ignoreGone(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
