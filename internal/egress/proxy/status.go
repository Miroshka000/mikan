package proxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

const (
	// StatusFile is where the proxy says how it is: in the directory of the spool, the only one
	// it writes to. The panel, mikan doctor and the health check of the container read it, as
	// nobody on the server can ask the proxy itself: its port is open to the bridge alone.
	StatusFile = "status.json"
	// StatusFormat is the format of the file: a change of the keys of Status is another one.
	StatusFormat = 1
	// statusMode: as the spool's files, for a reader with a user of its own.
	statusMode = 0o644
	// unfinished ends the name of the file until it is whole. What a proxy that was killed left of
	// it, the journal of the next one clears away with its own.
	unfinished = ".part"
	// statusMaxBytes bounds the file, problemMaxBytes the words of one problem in it.
	statusMaxBytes  = 16 << 10
	problemMaxBytes = 512
	// statusStale is how old the status of a proxy that works may be. It is written every
	// flushEvery; a few of those are let pass to a server that is out of breath.
	statusStale = 20 * time.Second
)

// Status is how the proxy is.
type Status struct {
	Format int `json:"format"`
	// At is when it was written, in unix milliseconds.
	At int64 `json:"at"`
	// Listening: the proxy has its address. Until the host has made the bridge there is none.
	Listening bool `json:"listening"`
	// Seq is the number of the policy in force; 0: there is none, and nothing goes out.
	Seq int64 `json:"seq"`
	// Problems are the parts that are out of order, each with what is wrong with it.
	Problems map[string]string `json:"problems,omitempty"`
}

// The parts of the proxy, the keys of Status.Problems.
const (
	partListener = "listener"
	partPolicy   = "policy"
	partSpool    = "spool"
	// partStatus is the log's alone: a status that cannot be written does not say so.
	partStatus = "status"
)

// ReadStatus reads the status of the proxy whose spool is dir.
func ReadStatus(dir string) (Status, error) {
	raw, err := readStatusFile(dir)
	if err != nil {
		return Status{}, fmt.Errorf("proxy: the status: %w", err)
	}
	var st Status
	if err := addontrust.DecodeStrict(raw, statusMaxBytes, &st); err != nil {
		return Status{}, fmt.Errorf("proxy: the status: %w", err)
	}
	if st.Format != StatusFormat {
		return Status{}, fmt.Errorf("proxy: a status of format %d", st.Format)
	}
	return st, nil
}

// readStatusFile reads no more than a status may have, from a regular file of dir alone.
func readStatusFile(dir string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(StatusFile, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.Join(err, errors.New("no regular file"))
	}
	return io.ReadAll(io.LimitReader(f, statusMaxBytes+1))
}

// Check says why the proxy that gave the status lets nothing out; nil: it does its work.
func (s Status) Check(now time.Time) error {
	age := now.Sub(time.UnixMilli(s.At))
	switch {
	case age > statusStale:
		return fmt.Errorf("the proxy was last heard of %s ago", age.Round(time.Second))
	case !s.Listening:
		return fmt.Errorf("the proxy does not listen: %s", s.Problems[partListener])
	case s.Seq == 0:
		return fmt.Errorf("the proxy has no policy to go by: %s", s.Problems[partPolicy])
	}
	return nil
}

// health keeps the status and brings it to StatusFile. What is out of order goes to the log as
// well, once when it breaks and once when it works again: most of it is tried every few seconds.
type health struct {
	log *slog.Logger
	dir string

	mu     sync.Mutex // held over the writing too, so that the file ends up with the last word
	status Status
	broken map[string]problem
}

func newHealth(dir string, log *slog.Logger) *health {
	return &health{log: log, dir: dir, broken: map[string]problem{}}
}

// problem is what is wrong with a part.
type problem struct{ words, cause string }

func problemOf(err error) problem {
	words := err.Error()
	p := problem{words: words[:min(len(words), problemMaxBytes)], cause: words}
	// Every file the proxy writes has a name of its own, which makes no other problem of it.
	if file, ok := errors.AsType[*fs.PathError](err); ok {
		p.cause = file.Op + ": " + file.Err.Error()
	}
	return p
}

// listener says whether the proxy has its address.
func (h *health) listener(err error) {
	h.change(partListener, err, func(s *Status) { s.Listening = err == nil })
}

// policy says which policy is in force, none with an error.
func (h *health) policy(seq int64, err error) {
	if err != nil {
		seq = 0
	}
	h.change(partPolicy, err, func(s *Status) { s.Seq = seq })
}

// spool says whether the panel has the journal; it renews the status every flushEvery.
func (h *health) spool(err error) {
	h.change(partSpool, err, func(*Status) {})
}

func (h *health) change(part string, err error, set func(*Status)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	set(&h.status)
	h.tell(part, err)
	h.tell(partStatus, h.write())
}

// tell notes what is wrong with a part, nil: nothing, and logs it when that is news; h.mu is held.
func (h *health) tell(part string, err error) {
	before, was := h.broken[part]
	if err == nil {
		if was {
			delete(h.broken, part)
			h.log.Info("egress: works again", "part", part)
		}
		return
	}
	now := problemOf(err)
	h.broken[part] = now
	if now.cause != before.cause {
		h.log.Warn("egress: out of order", "part", part, "err", now.words)
	}
}

// write brings the status to its file; h.mu is held.
func (h *health) write() error {
	st := h.status
	st.Format, st.At, st.Problems = StatusFormat, time.Now().UnixMilli(), map[string]string{}
	for part, p := range h.broken {
		if part != partStatus {
			st.Problems[part] = p.words
		}
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	path := filepath.Join(h.dir, StatusFile)
	if err := os.WriteFile(path+unfinished, raw, statusMode); err != nil { //nolint:gosec // G306: see statusMode
		return err
	}
	return os.Rename(path+unfinished, path)
}
