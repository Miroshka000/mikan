package geo

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"mikan/internal/fsutil"
	"mikan/internal/nodeapi"
)

// The files of Dir: each base under a name of its content, <kind>-<sha256>.<ext>, so that a
// newer download never writes over a file a node is still being sent; state.json says which
// file of each kind is in force and how the downloads went.
const stateName = "state.json"

var exts = map[string]string{nodeapi.GeoSite: ".dat", nodeapi.GeoIP: ".metadb"}

func fileName(kind, sum string) string { return kind + "-" + sum + exts[kind] }

// baseState is what is known of one kind's downloads.
type baseState struct {
	File      string `json:"file,omitempty"` // the file in force, in Dir
	FetchedAt int64  `json:"fetched_at,omitempty"`
	CheckedAt int64  `json:"checked_at,omitempty"`
	Error     string `json:"error,omitempty"`
}

// base is a base in force: its file and what the panel reads of it.
type base struct {
	kind  string
	path  string
	asset nodeapi.GeoAsset
	names []string        // the categories or codes a rule may name, sorted
	sites map[string]span // geosite: each list, by its name in lower case, and where it lies
	codes map[string]bool // geoip
	ip    *ipDB           // geoip: the open base

	// parsed are geosite lists a match read, by name (siteList); the readers of a base share
	// it under the manager's lock held shared, so these have a lock of their own.
	parsedMu sync.Mutex
	parsed   map[string][]siteDomain
}

// openBase reads the file at path as a base of kind: its hash, its size and its index. A
// file that does not read whole as its kind is errFormat.
func openBase(kind, path string) (*base, error) {
	asset, err := hashFile(path)
	if err != nil {
		return nil, err
	}
	b := &base{kind: kind, path: path, asset: asset}
	switch kind {
	case nodeapi.GeoSite:
		err = b.indexSites()
	case nodeapi.GeoIP:
		err = b.openIPs()
	default:
		err = errFormat
	}
	if err != nil {
		return nil, err
	}
	return b, nil
}

// close lets go of the open geoip base.
func (b *base) close() error {
	if b.ip == nil {
		return nil
	}
	return b.ip.r.Close()
}

func hashFile(path string) (nodeapi.GeoAsset, error) {
	f, err := os.Open(path)
	if err != nil {
		return nodeapi.GeoAsset{}, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return nodeapi.GeoAsset{SHA256: hex.EncodeToString(h.Sum(nil)), Size: n}, err
}

// load opens the bases state.json names: one whose file is gone, was changed or no longer
// reads as its kind is not in force. Files no state names are removed.
func (m *Manager) load() {
	raw, err := os.ReadFile(filepath.Join(m.o.Dir, stateName))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.o.Log.Warn("geo bases: the state", "err", err)
	}
	var state map[string]baseState
	if err == nil {
		if err := json.Unmarshal(raw, &state); err != nil {
			m.o.Log.Warn("geo bases: the state", "err", err)
		}
	}
	for _, kind := range kinds {
		st, ok := state[kind]
		if !ok {
			continue
		}
		m.state[kind] = st
		if st.File == "" {
			continue
		}
		b, err := openBase(kind, filepath.Join(m.o.Dir, st.File))
		if err == nil && fileName(kind, b.asset.SHA256) != st.File {
			err = errors.Join(errFormat, b.close())
		}
		if err != nil {
			m.o.Log.Warn("geo bases: the base in force", "kind", kind, "err", err)
			continue
		}
		m.bases[kind] = b
	}
	m.removeStale(kinds, true)
}

// saveState writes the state with st as kind's; the caller holds mu.
func (m *Manager) saveState(kind string, st baseState) error {
	next := maps.Clone(m.state)
	next[kind] = st
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(filepath.Join(m.o.Dir, stateName), raw, 0o600); err != nil {
		return err
	}
	m.state[kind] = st
	return nil
}

// install puts b in force, downloaded at now, and closes the base it replaces; changed says
// whether the base of its kind is another than before: none was, or of another content.
func (m *Manager) install(b *base, now int64) (changed bool, err error) {
	m.mu.Lock()
	st := m.state[b.kind]
	st.File, st.FetchedAt, st.CheckedAt, st.Error = filepath.Base(b.path), now, now, ""
	if err := m.saveState(b.kind, st); err != nil {
		m.mu.Unlock()
		return false, err
	}
	old := m.bases[b.kind]
	m.bases[b.kind] = b
	m.mu.Unlock()
	changed = old == nil || old.asset.SHA256 != b.asset.SHA256
	// Whoever read old held mu: nobody reads it now but a node being sent its file, whose
	// open file outlives the name.
	if old != nil {
		if err := old.close(); err != nil {
			m.o.Log.Warn("geo bases: the former base", "kind", b.kind, "err", err)
		}
	}
	m.removeStale([]string{b.kind}, false)
	return changed, nil
}

// recordFailure says in the state that kind's download at now failed with code.
func (m *Manager) recordFailure(kind string, now int64, code string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.state[kind]
	st.CheckedAt, st.Error = now, code
	if err := m.saveState(kind, st); err != nil {
		m.o.Log.Warn("geo bases: the state", "err", err)
	}
}

// removeStale removes the files of ks no state names and, with tmp, the downloads a former
// run left half done. A file still open on a system that keeps it (Windows) goes next time.
func (m *Manager) removeStale(ks []string, tmp bool) {
	entries, err := os.ReadDir(m.o.Dir)
	if err != nil {
		m.o.Log.Warn("geo bases: the directory", "err", err)
		return
	}
	keep := map[string]bool{}
	m.mu.RLock()
	for _, b := range m.bases {
		keep[filepath.Base(b.path)] = true
	}
	m.mu.RUnlock()
	for _, e := range entries {
		name := e.Name()
		if keep[name] || !(tmp && strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".tmp") || baseFileOf(name, ks)) {
			continue
		}
		if err := os.Remove(filepath.Join(m.o.Dir, name)); err != nil {
			m.o.Log.Warn("geo bases: a former base", "file", name, "err", err)
		}
	}
}

// baseFileOf says whether name is a base file of one of ks.
func baseFileOf(name string, ks []string) bool {
	for _, kind := range ks {
		sum, ok := strings.CutPrefix(name, kind+"-")
		if sum, ok2 := strings.CutSuffix(sum, exts[kind]); ok && ok2 && len(sum) == sha256.Size*2 {
			if _, err := hex.DecodeString(sum); err == nil {
				return true
			}
		}
	}
	return false
}
