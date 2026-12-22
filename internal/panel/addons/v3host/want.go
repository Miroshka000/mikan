package v3host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"mikan/internal/fsutil"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/secure"
)

const (
	// keepUnused is how long a file nothing needs any more stays: an apply on the server may have read
	// the want.json that named it.
	keepUnused = time.Hour
	// The host reads what the panel writes for it as root, and there is no secret in it.
	hostDirMode, hostFileMode = 0o750, 0o644
)

// write makes want.json of what the grants and the marks of stops say now, anew or when the file there
// says something else, and wakes the host that has not applied it. It gives the gen of the file. The
// database is asked once, and once more for the manifests that do not lie beside the file yet.
func (h *Host) write(ctx context.Context, anew bool) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, wantTimeout)
	defer cancel()
	// The gen is older than the look at the grants. So a stop that committed too late for the look was
	// asked for later than the gen, and the host does not take it off by this file (stamp).
	gen := h.stamp()
	h.marks = h.reader.Stops()
	wanted, err := h.grants.Wanted(ctx)
	if err != nil {
		return 0, err
	}
	want := wantOf(wanted, h.marks)
	if err := h.putManifests(ctx, want); err != nil {
		return 0, err
	}
	h.putChains(ctx, wanted, want)
	there := h.written()
	want.Gen = there.Gen
	if anew || !reflect.DeepEqual(want, there) {
		want.Gen = gen
		if err := h.put(want, WantMaxBytes, WantFile); err != nil {
			return 0, err
		}
	}
	if h.reader.WantGen() < want.Gen {
		if err := h.wake(); err != nil {
			return 0, fmt.Errorf("v3host: want.json is written and the host is not woken: %w", err)
		}
	}
	h.sweep(want)
	return want.Gen, nil
}

// written is the want.json that is there, the zero one when there is none or it does not read: a new
// one takes its place then.
func (h *Host) written() Want {
	data, err := readFile(h.at(WantFile), WantMaxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return Want{}
	}
	var want Want
	if err == nil {
		err = decode(data, WantMaxBytes, &want)
	}
	if err != nil {
		h.log.Warn("addons v3: want.json does not read, a new one takes its place", "err", err)
		return Want{}
	}
	return want
}

// wantOf is want.json of wanted but for its gen, with the starts that take off marks among marks.
func wantOf(wanted []v3store.Wanted, marks map[string]Stop) Want {
	want := Want{Format: FileFormat, Installs: make(map[string]WantInstall, len(wanted))}
	for _, w := range wanted {
		if w.Removed {
			want.Removed = append(want.Removed, w.IID)
			continue
		}
		in := WantInstall{Ref: w.Ref, Version: w.Build.Version, Tier: spec.Tier(w.Tier), SourceKind: w.SourceKind,
			Digest: w.Build.Digest, ManifestSHA256: w.Build.ManifestSHA256, Rev: w.Build.Rev, Holder: w.Build.Holder,
			Run: w.Run, Lift: liftOf(w, marks[w.IID])}
		if w.Fallback != nil {
			in.Fallback = &Fallback{Digest: w.Fallback.Digest, ManifestSHA256: w.Fallback.ManifestSHA256}
		}
		want.Installs[w.IID] = in
	}
	return want
}

// liftOf is the id of mark, the host's on an installation, when what the grants say is a start that
// takes it off; "" otherwise. A state that lets an installation run came after a stop the panel asked
// for: the stop changed the state first. The host makes marks by itself too, for mikan addon stop and
// for a container that keeps crashing, and such a mark holds until the state tells of it
// (v3store.Wanted.StopSeen): before that the state is the one from before the stop.
func liftOf(w v3store.Wanted, mark Stop) string {
	if !w.Run || mark.By != StoppedByPanel && mark.ID != w.StopSeen {
		return ""
	}
	return mark.ID
}

// putManifests has the manifests want names lie beside it, each by the sha256 of its bytes. One that
// is there whole stays as it is.
func (h *Host) putManifests(ctx context.Context, want Want) error {
	missing := slices.DeleteFunc(manifestsOf(want), h.hasManifest)
	if len(missing) == 0 {
		return nil
	}
	bodies, err := h.grants.Manifests(ctx, missing)
	if err != nil {
		return err
	}
	for _, sum := range missing {
		body, ok := bodies[sum]
		if !ok {
			// A look at the grants later than this one names it no more.
			return fmt.Errorf("v3host: the panel holds no manifest %s", sum)
		}
		if err := writeFile(h.at(ManifestDir, sum), body); err != nil {
			return fmt.Errorf("v3host: manifest %s: %w", sum, err)
		}
	}
	return nil
}

// hasManifest: the file of the manifest of sum is there, and its bytes are those.
func (h *Host) hasManifest(sum string) bool { return h.has(ManifestDir, sum, ManifestMaxBytes) }

// has: the file of sum is there in dir, and its bytes are those.
func (h *Host) has(dir, sum string, limit int) bool {
	data, err := readFile(h.at(dir, sum), limit)
	return err == nil && secure.SHA256Hex(string(data)) == sum
}

// manifestsOf are the manifests of the builds want names, by their hex sha256, each once.
func manifestsOf(want Want) []string {
	named := map[string]bool{}
	for _, in := range want.Installs {
		named[in.ManifestSHA256] = true
		if in.Fallback != nil {
			named[in.Fallback.ManifestSHA256] = true
		}
	}
	return slices.Sorted(maps.Keys(named))
}

// sweep deletes what the panel wrote for the host and want needs no more, once keepUnused has passed
// since: manifests, documents of trust, handshakes, and what a write that stopped half way left.
func (h *Host) sweep(want Want) {
	needed := map[string]bool{}
	for _, sum := range manifestsOf(want) {
		needed[h.at(ManifestDir, sum)] = true
	}
	for iid, in := range want.Installs {
		needed[h.at(HandshakeDir, iid+HandshakeExt)] = true
		for _, doc := range in.Docs {
			needed[h.at(DocDir, doc.SHA256)] = true
		}
	}
	unused := map[string]time.Time{}
	for _, dir := range []string{ManifestDir, DocDir, HandshakeDir, stagedStops} {
		entries, err := os.ReadDir(h.at(dir))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			h.log.Warn("addons v3: files the host needs no more are not looked for", "dir", dir, "err", err)
		}
		for _, e := range entries {
			path := h.at(dir, e.Name())
			if needed[path] {
				continue
			}
			if since := h.unusedSince(path); h.now().Sub(since) < keepUnused || !h.drop(path) {
				unused[path] = since
			}
		}
	}
	h.unused = unused
}

// unusedSince is when a sweep first found that nothing needs the file at path: now for a new one.
func (h *Host) unusedSince(path string) time.Time {
	if since, known := h.unused[path]; known {
		return since
	}
	return h.now()
}

// drop deletes the file at path and tells whether it is gone.
func (h *Host) drop(path string) bool {
	err := os.Remove(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		h.log.Warn("addons v3: a file the host needs no more stays", "file", path, "err", err)
		return false
	}
	return true
}

// put writes form as the file of host.yaml at file, or the one called name in that directory, for the
// host to read. The host reads none over limit bytes, so none is written.
func (h *Host) put(form any, limit int, file string, name ...string) error {
	data, err := json.Marshal(form)
	if err != nil {
		return fmt.Errorf("v3host: %s: %w", file, err)
	}
	if len(data) > limit {
		return fmt.Errorf("v3host: %s would be of %d bytes, and the host reads %d at most", file, len(data), limit)
	}
	if err := writeFile(h.at(file, name...), data); err != nil {
		return fmt.Errorf("v3host: write %s: %w", file, err)
	}
	return nil
}

// writeFile writes data whole at path, in a directory it makes when there is none.
func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), hostDirMode); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, data, hostFileMode)
}
