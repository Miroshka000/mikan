package v3host_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"mikan/internal/panel/addons/v3host"
)

// The host takes the mark of a stop off before it writes the epoch it starts the installation in
// (§4.9), and may do both while the panel looks. The marks are read after the state, so a look that
// sees the new epoch sees the mark gone, and the first handshake of the epoch is not refused by it.
// A state that is a pipe holds the look where the host comes in between.
func TestReaderReadsTheMarksAfterTheState(t *testing.T) {
	h := newHostFiles(t)
	h.write(v3host.StopsFile, example(t, "stops.json"))
	path := filepath.Join(h.dir, v3host.StateFile)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	looked := make(chan struct{})
	go func() {
		defer close(looked)
		h.reader.Refresh()
	}()
	state, err := os.OpenFile(path, os.O_WRONLY, 0) // returns once the look has opened the state
	if err != nil {
		t.Fatal(err)
	}
	h.write(v3host.StopsFile, []byte(`{"format": 1, "stops": {}}`))
	if _, err := state.Write(example(t, "state.json")); err != nil {
		t.Fatal(err)
	}
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	<-looked
	if rt, ok := h.table.Runtime("crm"); !ok || rt.Epoch != 31 || rt.Stopped {
		t.Fatalf("crm runs as %+v %t, want epoch 31 without the mark", rt, ok)
	}
}
