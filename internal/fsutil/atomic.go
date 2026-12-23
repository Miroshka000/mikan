// Package fsutil holds the file helpers several packages of the panel and the node share.
package fsutil

import (
	"os"
	"path/filepath"
)

// WriteFileAtomic replaces path with data so that a reader, or a crash, sees the old file
// or the whole new one: the data goes to a temporary file in the same directory, is
// flushed to disk and renamed over the target.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	return placeFile(path, data, perm, os.Rename)
}

// WriteNewFileAtomic is WriteFileAtomic for a path where there is nothing yet: fs.ErrExist, and what is
// there stays, when somebody was faster.
func WriteNewFileAtomic(path string, data []byte, perm os.FileMode) error {
	return placeFile(path, data, perm, os.Link)
}

// placeFile writes a temporary file beside path and has place put it there.
func placeFile(path string, data []byte, perm os.FileMode, place func(from, to string) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op after a rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return place(tmp.Name(), path)
}
