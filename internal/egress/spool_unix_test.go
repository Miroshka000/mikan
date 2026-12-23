//go:build unix

package egress

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A pipe at the name of a file is refused at once: whoever opened one to read it would wait for a
// writer that never comes.
func TestReadSpoolDoesNotWaitForAPipe(t *testing.T) {
	dir := t.TempDir()
	name := spoolName(noon, spoolProcess, 1) + spoolExt
	if err := syscall.Mkfifo(filepath.Join(dir, name), 0o600); err != nil {
		t.Skipf("no pipes here: %v", err)
	}
	read := make(chan error, 1)
	go func() {
		_, err := ReadSpool(dir, name, noon)
		read <- err
	}()
	select {
	case err := <-read:
		if err == nil {
			t.Error("a pipe is read")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reader waits for the pipe")
	}
	if names, err := SpoolFiles(dir); err != nil || len(names) != 0 {
		t.Errorf("a pipe is listed: %v %v", names, err)
	}
}
