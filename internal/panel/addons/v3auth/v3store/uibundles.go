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
// way left (fsutil.WriteFileAtomic) and what a sweep that stopped half way moved aside.
const (
	uiTempPrefix, uiTempSuffix = ".", ".tmp"
	uiAsideSuffix              = ".swept"
)

// uiBlobName is the name of a file of the bundles: the hex sha256 of its contents.
var uiBlobName = regexp.MustCompile(`^[0-9a-f]{64}$`)

// UIBundles keeps the bundles of the addons' pages (§8.6): their index in addon_ui_bundles and
// addon_ui_files, their files on disk in one folder by the hex sha256 of the contents. A name
// of the archive is a key of the index alone and never reaches the file system.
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
// then the write's, and the sweep of the files leaves it its hour.
func (s *UIBundles) Save(ctx context.Context, iid string, b *uibundle.Bundle) error {
	if err := checkContents(b.Files); err != nil {
		return fmt.Errorf("v3store: bundle %s of %q: %w", b.SHA256, iid, err)
	}
	if err := s.writeFiles(b.Files); err != nil {
		return fmt.Errorf("v3store: write the files of bundle %s of %q: %w", b.SHA256, iid, err)
	}
	paths, blobs, types := make([]string, len(b.Files)), make([]string, len(b.Files)), make([]string, len(b.Files))
	for i, f := range b.Files {
		paths[i], blobs[i], types[i] = f.Path, f.SHA256, f.ContentType
	}
	err := s.st.TxRC(ctx, func(q *db.Queries) error {
		if err := q.SaveAddonUIBundle(ctx, db.SaveAddonUIBundleParams{Iid: iid, Bundle: b.SHA256, Files: int32(len(b.Files)),
			Bytes: b.Size, CreatedAt: s.now().Unix()}); err != nil {
			return err
		}
		return q.SaveAddonUIFiles(ctx, db.SaveAddonUIFilesParams{Iid: iid, Bundle: b.SHA256, Paths: paths, Blobs: blobs, ContentTypes: types})
	})
	if err != nil {
		return fmt.Errorf("v3store: index bundle %s of %q: %w", b.SHA256, iid, err)
	}
	return nil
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

// writeFiles writes each content of files once, under its sha256.
func (s *UIBundles) writeFiles(files []uibundle.File) error {
	if err := os.MkdirAll(s.dir, 0o750); err != nil {
		return err
	}
	written := make(map[string]bool, len(files))
	for _, f := range files {
		if written[f.SHA256] {
			continue
		}
		if err := fsutil.WriteFileAtomic(s.blobPath(f.SHA256), f.Data, uiFileMode); err != nil {
			return err
		}
		written[f.SHA256] = true
	}
	return nil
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
// write, and what a write or a sweep that stopped half way left. Sweep drops the index of the
// bundles no grant names first, so their files go a round after the hour at the latest. The
// index is asked a batch of names at a time.
func (s *UIBundles) SweepFiles(ctx context.Context) error {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("v3store: sweep the files of the bundles: %w", err)
	}
	cutoff := s.now().Add(-uiFileKeep)
	old, errs := s.oldBlobs(entries, cutoff)
	for batch := range slices.Chunk(old, sweepBatch) {
		referred, err := s.st.Q.ReferencedAddonUIBlobs(ctx, batch)
		if err != nil {
			return errors.Join(append(errs, fmt.Errorf("v3store: sweep the files of the bundles: %w", err))...)
		}
		kept := make(map[string]bool, len(referred))
		for _, name := range referred {
			kept[name] = true
		}
		for _, name := range batch {
			if !kept[name] {
				errs = append(errs, s.dropBlob(name, cutoff))
			}
		}
	}
	return errors.Join(errs...)
}

// oldBlobs are the files of entries last written before cutoff; what a stopped write or sweep
// left from before then it deletes on the way.
func (s *UIBundles) oldBlobs(entries []fs.DirEntry, cutoff time.Time) ([]string, []error) {
	var old []string
	var errs []error
	for _, e := range entries {
		name := e.Name()
		blob := uiBlobName.MatchString(name)
		if !blob && !uiLeftover(name) {
			continue // not the store's: left alone
		}
		info, err := e.Info()
		if err != nil {
			errs = append(errs, ignoreGone(err))
			continue
		}
		if !info.ModTime().Before(cutoff) {
			continue
		}
		if blob {
			old = append(old, name)
			continue
		}
		errs = append(errs, ignoreGone(os.Remove(filepath.Join(s.dir, name))))
	}
	return old, errs
}

// dropBlob deletes the file of blob name unless it was written again since cutoff. It moves
// the file aside first and looks at the time of the very file it moved: a Save that writes the
// blob after that makes a file of its own under the name, and one written just before is put
// back, the same contents as anything a Save may have written there meanwhile.
func (s *UIBundles) dropBlob(name string, cutoff time.Time) error {
	path := s.blobPath(name)
	aside := path + uiAsideSuffix
	if err := os.Rename(path, aside); err != nil {
		return ignoreGone(err)
	}
	info, err := os.Stat(aside)
	if err != nil {
		return err
	}
	if !info.ModTime().Before(cutoff) {
		return os.Rename(aside, path)
	}
	return os.Remove(aside)
}

func (s *UIBundles) blobPath(name string) string { return filepath.Join(s.dir, name) }

// uiLeftover: name is what a write or a sweep of the files left when it stopped half way.
func uiLeftover(name string) bool {
	return strings.HasPrefix(name, uiTempPrefix) && strings.HasSuffix(name, uiTempSuffix) || strings.HasSuffix(name, uiAsideSuffix)
}

// ignoreGone is err but for a file that is not there: what a sweep deletes may be gone already.
func ignoreGone(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
