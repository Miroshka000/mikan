package acme

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"mikan/internal/fsutil"
)

// Attempt is one order at a CA as the admin panel lists it: when, at which CA and how it
// ended. The latest come first.
type Attempt struct {
	At time.Time `json:"at"`
	CA string    `json:"ca" enum:"letsencrypt,zerossl,google"`
	// Identifier is the name ordered: the new one, when the domain is changing.
	Identifier string `json:"identifier,omitempty" doc:"На какое имя заказан сертификат: при смене домена новое"`
	Error      string `json:"error,omitempty" doc:"Код errors.acme; пусто — сертификат получен"`
	Detail     string `json:"detail,omitempty" doc:"Слова центра сертификации или системы как есть"`
	Holder     string `json:"holder,omitempty" doc:"Кто держал порт 80 (port80_busy), если это видно"`
}

// journalLen is how many attempts are kept: enough to tell a fault that keeps coming back
// from one that went away.
const journalLen = 8

// detailMax bounds what a CA's words take in the file: its problem documents can list
// every name of an order.
const detailMax = 600

const journalFile = "attempts.json"

// journal keeps the latest attempts of one certificate in a file next to it, so that they
// outlive a restart of the panel.
type journal struct {
	path string
	log  *slog.Logger

	mu     sync.Mutex
	loaded bool
	list   []Attempt
}

func newJournal(dir string, log *slog.Logger) *journal {
	return &journal{path: filepath.Join(dir, journalFile), log: log}
}

// loadLocked reads the file once. One that is not there yet is an empty list; one that cannot
// be read is too, and the log says why.
func (j *journal) loadLocked() {
	if j.loaded {
		return
	}
	j.loaded = true
	raw, err := os.ReadFile(j.path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var list []Attempt
	if err == nil {
		err = json.Unmarshal(raw, &list)
	}
	if err != nil {
		j.log.Warn("acme: attempts not read", "path", j.path, "err", err)
		return
	}
	j.list = list[:min(len(list), journalLen)]
}

// List is a copy of the attempts, the latest first.
func (j *journal) List() []Attempt {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.loadLocked()
	return append([]Attempt(nil), j.list...)
}

// Add puts a at the top. A file that cannot be written leaves the list in memory, and the
// log says why: the attempt itself is what matters.
func (j *journal) Add(a Attempt) {
	if r := []rune(a.Detail); len(r) > detailMax {
		a.Detail = string(r[:detailMax]) + "…"
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.loadLocked()
	j.list = append([]Attempt{a}, j.list[:min(len(j.list), journalLen-1)]...)
	if err := j.saveLocked(); err != nil {
		j.log.Warn("acme: attempts not saved, kept until a restart", "path", j.path, "err", err)
	}
}

func (j *journal) saveLocked() error {
	raw, err := json.Marshal(j.list)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(j.path), 0o700); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(j.path, raw, 0o600)
}
