package node

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"mikan/internal/fsutil"
	"mikan/internal/nodeapi"
)

// savedState is the state the node had before its restart, brought back by Restore.
type savedState struct {
	state nodeapi.DesiredState
	ok    bool
}

// Restore brings back the state saved before the restart (Start brought the counters back).
// It runs once the API is up: listeners that take long to start (a port to free, a WARP
// endpoint to resolve) must not keep the panel out for half a minute, and a state the panel
// sent in the meantime is newer than the saved one, which is then left out. Only the first
// call does anything.
func (e *Engine) Restore() {
	e.mu.Lock()
	saved := e.saved
	e.saved = nil
	e.mu.Unlock()
	if saved == nil || !saved.ok {
		return
	}
	private := e.lookupRouting(saved.state)
	closeFilter := func() cascadeCloseFilter {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.appliedAny {
			return cascadeCloseFilter{}
		}
		_, cf, err := e.apply(saved.state, private)
		if err != nil {
			e.log.Error("restore saved state", "err", err)
			return cascadeCloseFilter{}
		}
		return cf
	}()
	closeFilter.close()
}

// PersistCounters is called periodically and on shutdown; at most the last interval
// of traffic is lost if the process dies.
func (e *Engine) PersistCounters() error {
	raw, err := json.Marshal(e.Reg.snapshot())
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(e.dataDir, countersFile), raw, 0o600)
}

func (e *Engine) saveState(st nodeapi.DesiredState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(filepath.Join(e.dataDir, stateFile), raw, 0o600); err != nil {
		return err
	}
	e.savedShape, e.savedAt = nodeapi.PolicyShape(st.Policies), time.Now()
	return nil
}

// loadCounters reads the counters file. A missing or broken one starts a new counter
// epoch, which the panel takes as a node with a fresh volume and re-bases its quotas.
func loadCounters(path string, log *slog.Logger) (counterState, error) {
	fresh := func() counterState {
		id := make([]byte, 8)
		_, _ = rand.Read(id)
		return counterState{Epoch: hex.EncodeToString(id)}
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return fresh(), nil
	}
	if err != nil {
		return counterState{}, err
	}
	var cs counterState
	if err := json.Unmarshal(raw, &cs); err != nil || cs.Epoch == "" {
		if err == nil {
			err = errors.New("no epoch")
		}
		if err := setAside(path, err, log); err != nil {
			return counterState{}, err
		}
		return fresh(), nil
	}
	return cs, nil
}

// SavedPanelURL is the panel's address in the state the node saved last (DesiredState.
// PanelURL), for what runs beside the node (mikan-node hello); "" when there is none.
func SavedPanelURL(dataDir string) string {
	raw, err := os.ReadFile(filepath.Join(dataDir, stateFile))
	if err != nil {
		return ""
	}
	var st struct {
		PanelURL string `json:"panel_url"`
	}
	if json.Unmarshal(raw, &st) != nil {
		return ""
	}
	return st.PanelURL
}

// loadState reads the saved desired state; ok is false when there is none to apply: no
// file, or a broken one, which is kept aside. The panel then pushes the whole state, as
// it does to any node that reports revision 0.
func loadState(path string, log *slog.Logger) (st nodeapi.DesiredState, ok bool, err error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, false, nil
	}
	if err != nil {
		return st, false, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		if err := setAside(path, err, log); err != nil {
			return nodeapi.DesiredState{}, false, err
		}
		return nodeapi.DesiredState{}, false, nil
	}
	return st, true, nil
}

// setAside renames a file the node cannot read to <name>.corrupt-<time>, so the node
// starts clean instead of failing on it at every restart, and the evidence stays.
func setAside(path string, why error, log *slog.Logger) error {
	to := path + ".corrupt-" + time.Now().UTC().Format("20060102T150405")
	if err := os.Rename(path, to); err != nil {
		return fmt.Errorf("%s is broken (%v) and cannot be moved aside: %w", filepath.Base(path), why, err)
	}
	log.Error("a saved file is broken: starting without it", "file", filepath.Base(path), "kept_as", filepath.Base(to), "err", why)
	return nil
}
