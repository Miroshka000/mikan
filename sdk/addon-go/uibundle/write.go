package uibundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"
)

// fileMode is the mode of every file of a written bundle: the one on the author's disk differs
// between systems, and the panel reads none.
const fileMode = 0o644

// Write packs the files of dir into a tar in gzip that Read takes, and gives it with what Read
// says of it. The same files give the same bytes: they go in the order of their names, without
// times, owners and modes of theirs, and without entries for directories. A file no bundle may
// have refuses the whole by its path; the error is then an *Error, as Read's is.
func Write(dir fs.FS) ([]byte, *Bundle, error) {
	var archive bytes.Buffer
	zipped := gzip.NewWriter(&archive)
	w := &writer{dir: dir, tw: tar.NewWriter(zipped)}
	if err := fs.WalkDir(dir, ".", w.add); err != nil {
		return nil, nil, err
	}
	if err := errors.Join(w.tw.Close(), zipped.Close()); err != nil {
		return nil, nil, err
	}
	b, err := Read(bytes.NewReader(archive.Bytes()))
	if errors.Is(err, ErrTooLarge) {
		return nil, nil, &Error{Value: valueSize, Reason: fmt.Sprintf("the archive is over %d bytes", BodyMax)}
	}
	if err != nil {
		return nil, nil, err
	}
	return archive.Bytes(), b, nil
}

// writer holds the files to the rules that bound its memory and to those of names and types, for
// which Read would name a tar's fault rather than the file's. The others are Read's.
type writer struct {
	dir   fs.FS
	tw    *tar.Writer
	files int
	size  int64
}

// add is the fs.WalkDirFunc of Write. WalkDir goes in the order of names and follows no link.
func (w *writer) add(path string, entry fs.DirEntry, err error) error {
	if err != nil || entry.IsDir() {
		return err
	}
	if !entry.Type().IsRegular() {
		return entryRefusal(path, "a link or another entry that is no regular file: only regular files and directories are taken")
	}
	if _, ok := cleanPath(path, false); !ok {
		return nameRefusal(path)
	}
	if _, ok := typeOf(path); !ok {
		return typeRefusal(path)
	}
	if w.files++; w.files > FilesMax {
		return filesRefusal()
	}
	data, err := w.read(path)
	if err != nil {
		return err
	}
	header := &tar.Header{Typeflag: tar.TypeReg, Name: path, Size: int64(len(data)), Mode: fileMode, ModTime: time.Unix(0, 0)}
	if err := w.tw.WriteHeader(header); err != nil {
		return err
	}
	_, err = w.tw.Write(data)
	return err
}

// read reads a file within what UnpackedMax leaves for it.
func (w *writer) read(path string) ([]byte, error) {
	f, err := w.dir.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	left := UnpackedMax - w.size
	data, err := io.ReadAll(io.LimitReader(f, left+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > left {
		return nil, sizeRefusal()
	}
	w.size += int64(len(data))
	return data, nil
}
