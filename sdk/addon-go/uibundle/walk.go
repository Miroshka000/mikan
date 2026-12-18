package uibundle

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// blockSize is the unit of a tar: a header, a file's data padded with zeros.
	blockSize = 512
	// endOfArchive are the bytes of the two zero blocks that end a tar.
	endOfArchive = 2 * blockSize
	// gnuSparsePrefix starts the PAX records of GNU's sparse files, whose holes unpack to
	// more than the archive holds.
	gnuSparsePrefix = "GNU.sparse."
)

// typeNames name the types of entries a bundle cannot hold, for the author.
var typeNames = map[byte]string{
	tar.TypeSymlink: "a symbolic link", tar.TypeLink: "a hard link", tar.TypeChar: "a character device",
	tar.TypeBlock: "a block device", tar.TypeFifo: "a FIFO", tar.TypeCont: "a contiguous file",
	tar.TypeGNUSparse: "a sparse file", tar.TypeXGlobalHeader: "a global PAX header",
}

// walker takes the entries of a tar one by one and keeps the files of those that keep the
// rules; it stops at the first one that breaks one.
type walker struct {
	tr *tar.Reader
	s  *stream
	// seen are the paths of the files and directories so far.
	seen    map[string]bool
	files   []File
	entries int
	size    int64
	entry   bool // Entry came as a file
	// end is where in the stream the last entry ends, its data and padding included: the
	// end-of-archive blocks follow it.
	end int64
}

// walk reads the entries to the archive's end.
func (w *walker) walk() error {
	for {
		h, err := w.tr.Next()
		if errors.Is(err, io.EOF) {
			return w.checkEnd()
		}
		if err != nil {
			return w.broken("", err)
		}
		if err := w.take(h); err != nil {
			return err
		}
	}
}

// take checks one entry and keeps it when it is a file.
func (w *walker) take(h *tar.Header) error {
	w.entries++
	if w.entries > EntriesMax {
		return &Error{Value: valueFiles, Reason: fmt.Sprintf("more than %d entries, files and directories together", EntriesMax)}
	}
	dir, err := entryKind(h)
	if err != nil {
		return err
	}
	path, ok := cleanPath(h.Name, dir)
	if !ok {
		return entryRefusal(h.Name, fmt.Sprintf("the path breaks the rules: segments of %s joined by %s, none of them %s, at most %d bytes",
			namePattern, pathSeparator, strings.Join(segmentsDenied, " or "), PathMax))
	}
	if w.seen[path] {
		return entryRefusal(h.Name, "the path comes twice: a directory and a file of one name too")
	}
	w.seen[path] = true
	if dir {
		w.end = w.s.n
		return nil
	}
	return w.readFile(h, path)
}

// entryKind tells a directory from a regular file; any other entry refuses the bundle, as
// does a regular file a GNU.sparse record makes sparse. archive/tar takes the old type '\x00'
// as a file, or as a directory when its name ends with "/".
func entryKind(h *tar.Header) (dir bool, err error) {
	for key := range h.PAXRecords {
		if strings.HasPrefix(key, gnuSparsePrefix) {
			return false, entryRefusal(h.Name, "a sparse file, by its "+key+" record: only regular files and directories are taken")
		}
	}
	switch h.Typeflag {
	case tar.TypeReg:
		return false, nil
	case tar.TypeDir:
		return true, nil
	}
	name, ok := typeNames[h.Typeflag]
	if !ok {
		name = fmt.Sprintf("an entry of type %q", h.Typeflag)
	}
	return false, entryRefusal(h.Name, name+": only regular files and directories are taken")
}

// readFile reads a file whose path is checked: its type by the extension, its size by what
// the header claims before a byte of it is read, then its data, counted as they come.
func (w *walker) readFile(h *tar.Header, path string) error {
	if len(w.files) == FilesMax {
		return &Error{Value: valueFiles, Reason: fmt.Sprintf("more than %d files", FilesMax)}
	}
	contentType, ok := typeOf(path)
	if !ok {
		return entryRefusal(h.Name, "the extension is not one of the closed list of types (spec/addons/points.yaml, ui.pages)")
	}
	if h.Size > UnpackedMax-w.size {
		return &Error{Value: valueSize, Reason: fmt.Sprintf("the files hold more than %d bytes together", UnpackedMax)}
	}
	data := make([]byte, h.Size)
	n, err := io.ReadFull(w.tr, data)
	w.size += int64(n)
	if err != nil {
		return w.broken(h.Name, err)
	}
	w.end = w.s.n + blockPadding(h.Size)
	sum := sha256.Sum256(data)
	w.files = append(w.files, File{Path: path, ContentType: contentType, SHA256: hex.EncodeToString(sum[:]), Data: data})
	w.entry = w.entry || path == Entry
	return nil
}

// checkEnd holds the archive to its end-of-archive blocks. archive/tar also ends where the
// stream stops at a header, inside the last file's padding or after one zero block: an
// archive cut short there would otherwise pass for whole.
func (w *walker) checkEnd() error {
	if w.s.n-w.end < endOfArchive || w.s.zeros < endOfArchive {
		return &Error{Reason: "the archive ends without its two zero blocks: it is cut short"}
	}
	return nil
}

// broken is the refusal of an archive that cannot be read on, at the entry name when one was
// being read: past StreamMax, or no tar or gzip there.
func (w *walker) broken(name string, err error) error {
	if w.s.over {
		return &Error{Value: valueSize, Reason: fmt.Sprintf("the tar stream unpacks to more than %d bytes", StreamMax)}
	}
	if name == "" {
		return &Error{Reason: "no tar or tar in gzip, or one cut short or broken: " + err.Error()}
	}
	return entryRefusal(name, "the archive is cut short or broken inside it: "+err.Error())
}

// blockPadding is the zeros that fill the last block of data of size bytes.
func blockPadding(size int64) int64 {
	return -size & (blockSize - 1)
}
