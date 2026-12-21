package uibundle

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

const (
	// blockSize is the unit of a tar: a header, a file's data padded with zeros.
	blockSize = 512
	// endOfArchive are the bytes of the two zero blocks that end a tar.
	endOfArchive = 2 * blockSize
)

// sparseRecords start the PAX records of sparse files in GNU's, star's and Solaris' forms: the
// holes of a sparse file unpack to more than the archive holds, and a reader that knows a form
// unpacks the entry otherwise than one that does not (bsdtar cuts a file of SCHILY.realsize to
// that size, archive/tar unpacks all its data).
var sparseRecords = []string{"GNU.sparse.", "SCHILY.realsize", "SUN.holesdata"}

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
	// seen are the paths of the files and directories so far and of the folders they are in,
	// in lower case.
	seen    map[string]pathKind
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
		w.s.headers.start(w.end)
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
	if err := w.checkHeaders(h); err != nil {
		return err
	}
	path, ok := cleanPath(h.Name, dir)
	if !ok {
		return entryRefusal(h.Name, fmt.Sprintf("the path breaks the rules of names: the pattern %s (spec/addons/points.yaml, ui.pages), no segment %s, none that starts with %s, at most %d bytes",
			namePattern, strings.Join(segmentsDenied, " or "), strings.Join(segmentPrefixesDenied, " or "), PathMax))
	}
	if err := w.claim(h.Name, path, dir); err != nil {
		return err
	}
	if dir {
		w.end = w.s.n
		return nil
	}
	return w.readFile(h, path)
}

// entryKind tells a directory from a regular file; any other entry refuses the bundle, as do
// a regular file a sparse record makes sparse and a directory whose header claims data. GNU
// tar skips that much after a directory of the old type '\x00' as it lists the archive or
// picks a member, where archive/tar reads the next header at once. archive/tar takes the old
// type '\x00' as a file, or as a directory when its name ends with "/".
func entryKind(h *tar.Header) (dir bool, err error) {
	for key := range h.PAXRecords {
		if slices.ContainsFunc(sparseRecords, func(prefix string) bool { return strings.HasPrefix(key, prefix) }) {
			return false, entryRefusal(h.Name, "a sparse file, by its "+key+" record: only regular files and directories are taken")
		}
	}
	switch {
	case h.Typeflag == tar.TypeReg:
		return false, nil
	case h.Typeflag == tar.TypeDir && h.Size != 0:
		return true, entryRefusal(h.Name, fmt.Sprintf("a directory with %d bytes of data: tar readers differ on whether they follow it", h.Size))
	case h.Typeflag == tar.TypeDir:
		return true, nil
	}
	name, ok := typeNames[h.Typeflag]
	if !ok {
		name = fmt.Sprintf("an entry of type %q", h.Typeflag)
	}
	return false, entryRefusal(h.Name, name+": only regular files and directories are taken")
}

// checkHeaders holds entry h to the one reading every tar reader makes of it: header blocks
// of ustar or PAX alone whose numbers every reader reads alike, at most one PAX header with
// zeros after its records, no GNU long name and no old type (headerScan), no link name, and
// PAX records as POSIX writes them, each key once, of at most paxKeyMax bytes and with no
// blank at its start, each with a value and a size of decimal digits alone. A PAX record path
// is then the name archive/tar, GNU tar, bsdtar and Python's tarfile read.
func (w *walker) checkHeaders(h *tar.Header) error {
	scan := &w.s.headers
	switch {
	case scan.fault != "":
		return entryRefusal(h.Name, scan.fault)
	case scan.end != w.s.n:
		return entryRefusal(h.Name, "its headers could not be followed block by block")
	case h.Linkname != "":
		return entryRefusal(h.Name, "a link name, by a PAX record linkpath or in its header: bsdtar unpacks a file of one as a hard link to the target and writes the file's data there")
	case paxRecordsSize(h.PAXRecords) != scan.records:
		return entryRefusal(h.Name, `its PAX records are not written as POSIX has them, each key once and each length in decimal digits alone: archive/tar reads "+16 path=app.js" as a path, the other readers drop the record`)
	}
	if reason := paxRecordsFault(h.PAXRecords); reason != "" {
		return entryRefusal(h.Name, reason)
	}
	return nil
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

// checkTail holds what follows the last entry, once the stream is read to its end, to zeros:
// the end-of-archive blocks and the padding of the last record writers fill. GNU tar's
// --ignore-zeros reads on past the end, where another archive would unpack over this one.
func (w *walker) checkTail() error {
	if w.s.zeros < w.s.n-w.end {
		return &Error{Reason: "bytes other than zeros follow the archive's end: a reader that goes on past it would take more files"}
	}
	return nil
}

// broken is the refusal of an archive that cannot be read on, at the entry name when one was
// being read: past StreamMax, a gzip member the stream refused as it came, or no tar or gzip
// there.
func (w *walker) broken(name string, err error) error {
	var refused *Error
	switch {
	case w.s.over:
		return &Error{Value: valueSize, Reason: fmt.Sprintf("the tar stream unpacks to more than %d bytes", StreamMax)}
	case errors.As(err, &refused):
		return refused
	case name == "":
		return &Error{Reason: "no tar or tar in gzip, or one cut short or broken: " + err.Error()}
	}
	return entryRefusal(name, "the archive is cut short or broken inside it: "+err.Error())
}

// blockPadding is the zeros that fill the last block of data of size bytes.
func blockPadding(size int64) int64 {
	return -size & (blockSize - 1)
}
