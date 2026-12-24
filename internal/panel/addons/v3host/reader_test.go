package v3host_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3net"
	"mikan/internal/panel/secure"
)

// hostFiles is a host of a test: addons/ of the panel's data directory, what the panel reads of it
// and what the panel says of that in its log.
type hostFiles struct {
	t      *testing.T
	dir    string
	table  *v3store.HostTable
	reader *v3host.Reader
	log    *logText
}

// logText is what the panel says in its log, which its goroutines write at once with a test that reads
// it.
type logText struct {
	mu   sync.Mutex
	said bytes.Buffer
}

func (l *logText) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.said.Write(p)
}

func (l *logText) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.said.String()
}

func (l *logText) Len() int { return len(l.String()) }

func (l *logText) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.said.Reset()
}

// newHostFiles is a server on whose bridge, that of the examples, nothing was written yet.
func newHostFiles(t *testing.T) *hostFiles {
	t.Helper()
	v3net.Set(netip.MustParsePrefix("172.30.0.0/24"))
	t.Cleanup(func() { v3net.Set(netip.Prefix{}) })
	h := &hostFiles{t: t, dir: t.TempDir(), table: v3store.NewHostTable(), log: &logText{}}
	h.reader = v3host.NewReader(h.dir, h.table, slog.New(slog.NewTextHandler(h.log, nil)))
	return h
}

// write puts data at name as the host does: whole, by a rename. It does not wait for the disk as
// fsutil.WriteFileAtomic does: that takes most of the time of a hundred writes.
func (h *hostFiles) write(name string, data []byte) {
	h.t.Helper()
	path := filepath.Join(h.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		h.t.Fatal(err)
	}
}

func (h *hostFiles) remove(name string) {
	h.t.Helper()
	if err := os.Remove(filepath.Join(h.dir, filepath.FromSlash(name))); err != nil {
		h.t.Fatal(err)
	}
}

// refresh looks at the files at once: the look is the first of its reader's, which waits for none.
func (h *hostFiles) refresh() {
	h.reader = v3host.NewReader(h.dir, h.table, slog.New(slog.NewTextHandler(h.log, nil)))
	h.reader.Refresh()
}

// examples writes the three files of the host as the shared examples have them.
func (h *hostFiles) examples() {
	h.t.Helper()
	h.write(v3host.StateFile, example(h.t, "state.json"))
	h.write(v3host.StopsFile, example(h.t, "stops.json"))
	h.write(v3host.HealthFile, example(h.t, "health.json"))
}

// exampleState is the example of state.json to change, key by key.
func exampleState(t *testing.T) map[string]any {
	t.Helper()
	var state map[string]any
	if err := json.Unmarshal(example(t, "state.json"), &state); err != nil {
		t.Fatal(err)
	}
	return state
}

// installIn is the entry of iid in a state.
func installIn(state map[string]any, iid string) map[string]any {
	return state["installs"].(map[string]any)[iid].(map[string]any)
}

func (h *hostFiles) writeJSON(name string, v any) {
	h.t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		h.t.Fatal(err)
	}
	h.write(name, data)
}

// What the host wrote of its installations is what the table holds: the build and the address of
// each, the credentials by their hashes and the marks of stops; one the host refused runs nothing.
// The rest the reader tells itself.
func TestReaderReadsTheHostsFiles(t *testing.T) {
	h := newHostFiles(t)
	h.examples()
	h.refresh()
	state := exampleState(t)
	want := map[string]v3store.HostRuntime{}
	for iid := range state["installs"].(map[string]any) {
		in := installIn(state, iid)
		if in["addr"] == nil {
			want[iid] = v3store.HostRuntime{}
			continue
		}
		want[iid] = v3store.HostRuntime{Epoch: int64(in["epoch"].(float64)), RunningDigest: in["digest"].(string),
			ManifestSHA256: in["manifest_sha256"].(string), Addr: netip.MustParseAddr(in["addr"].(string)),
			Stopped: slices.Contains([]string{"crm", "mailer", "own-bot"}, iid)}
	}
	if got := h.table.Snapshot(); !maps.Equal(got, want) {
		t.Errorf("the table holds\n%+v, want\n%+v", got, want)
	}
	if !h.table.Loaded() {
		t.Error("the table is not loaded")
	}
	telegram := installIn(state, "telegram")
	issued := v3store.HostCredential{IID: "telegram", Epoch: 12}
	if c, ok := h.table.Bootstrap(telegram["bootstrap_sha256"].(string)); !ok || c != issued {
		t.Errorf("its bootstrap: %+v %t", c, ok)
	}
	if c, ok := h.table.BotToken(telegram["bot_token_sha256"].(string)); !ok || c != issued {
		t.Errorf("its bot token: %+v %t", c, ok)
	}
	if p, ok := h.table.ByAddr(netip.MustParseAddr("172.30.0.4")); !ok || p != (v3store.HostPeer{IID: "crm", Epoch: 31, Stopped: true}) {
		t.Errorf("the address of a stopped one: %+v %t", p, ok)
	}

	if got := h.reader.HostFeatures(); !slices.Equal(got, []string{"addons-v3", "bridge-subnet", "nft", "stop", "uid", "egress"}) {
		t.Errorf("features %q", got)
	}
	if b, ok := h.reader.Bridge(); !ok || b.Gateway != "172.30.0.1" || b.ListenPort != 41990 {
		t.Errorf("bridge %+v %t", b, ok)
	}
	if gen := h.reader.WantGen(); gen != int64(state["want_gen"].(float64)) {
		t.Errorf("the want.json applied is of %d", gen)
	}
	if marks := h.reader.Stops(); len(marks) != 3 || marks["crm"].By != v3host.StoppedByHealth || marks["mailer"].Req != marks["mailer"].ID {
		t.Errorf("marks %+v", marks)
	}
	if last, ok := h.reader.Last("referrals"); !ok || last.State != v3host.OutcomeFailed || last.Code != v3host.CodeNoHandshake || last.Rev != 8 {
		t.Errorf("the outcome of the update: %+v %t", last, ok)
	}
	if last, ok := h.reader.Last("exporter"); !ok || last.Code != v3host.CodeWantInvalid {
		t.Errorf("the outcome of a refused one: %+v %t", last, ok)
	}
	if last, ok := h.reader.Last("crm"); ok {
		t.Errorf("the outcome of one without: %+v", last)
	}
	health, ok := h.reader.Health()
	if !ok || !health.At.Equal(time.UnixMilli(1797930960123)) || health.Net.OK || len(health.Installs) != 3 ||
		health.Installs["crm"].Restarts10m != v3host.CrashloopRestarts {
		t.Errorf("health %+v %t", health, ok)
	}
	if h.log.Len() != 0 {
		t.Errorf("the examples are told of in the log: %s", h.log)
	}
}

// An entry the host cannot have written for this bridge is passed over, told of in the log, and the
// others stay: a container has its own address in the subnet the panel was started with, and an
// external process none but 127.0.0.1. A container at 127.0.0.1 would be let in as any local
// process, and one at the gateway as the server itself.
func TestReaderPassesOverABadEntry(t *testing.T) {
	long := strings.Repeat("a", 64)
	set := func(key string, value any) func(map[string]any) { return func(in map[string]any) { in[key] = value } }
	without := func(key string) func(map[string]any) { return func(in map[string]any) { delete(in, key) } }
	for _, c := range []struct {
		name, iid string
		spoil     func(in map[string]any)
	}{
		{"no runtime", "telegram", without("runtime")},
		{"a runtime of another phase", "telegram", set("runtime", "wasm")},
		{"no status", "telegram", without("status")},
		{"another subnet", "telegram", set("addr", "172.30.1.2")},
		{"the loopback of a container", "telegram", set("addr", "127.0.0.1")},
		{"the gateway", "telegram", set("addr", "172.30.0.1")},
		{"an address in IPv6", "telegram", set("addr", "::ffff:172.30.0.2")},
		{"an address and more", "telegram", set("addr", "172.30.0.2\n")},
		{"no address at all", "telegram", set("addr", "bridge")},
		{"no epoch", "telegram", without("epoch")},
		{"an epoch below one", "telegram", set("epoch", -1)},
		{"an epoch with a fraction", "telegram", set("epoch", 1.5)},
		{"no digest", "telegram", without("digest")},
		{"a digest in capitals", "telegram", set("digest", "sha256:"+strings.ToUpper(long))},
		{"a digest and more", "telegram", set("digest", "sha256:"+long+"\n")},
		{"a short manifest", "telegram", set("manifest_sha256", long[1:])},
		{"a bootstrap in the clear", "telegram", set("bootstrap_sha256", "mab_x")},
		{"a bot token in the clear", "telegram", set("bot_token_sha256", "0:mbt_x")},
		{"an outcome that is no object", "telegram", set("last", "done")},
		{"an external process on the bridge", "own-bot", set("addr", "172.30.0.9")},
		{"an external process at another loopback", "own-bot", set("addr", "127.0.0.2")},
		{"an external process of another build", "own-bot", set("digest", "sha256:"+long)},
		{"an external process of no manifest", "own-bot", without("manifest_sha256")},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHostFiles(t)
			state := exampleState(t)
			c.spoil(installIn(state, c.iid))
			h.writeJSON(v3host.StateFile, state)
			h.refresh()
			if rt, ok := h.table.Runtime(c.iid); ok {
				t.Errorf("it runs as %+v", rt)
			}
			if _, ok := h.reader.Last(c.iid); ok {
				t.Error("its outcome is told")
			}
			if n := len(h.table.Snapshot()); n != 5 {
				t.Errorf("%d installations, want the other 5", n)
			}
			if said := h.log.String(); strings.Count(said, "\n") != 1 || !strings.Contains(said, c.iid) {
				t.Errorf("the log says %q", said)
			}
		})
	}
}

// An entry under no id an installation can have, or that is no entry, is passed over as well.
func TestReaderPassesOverABadID(t *testing.T) {
	h := newHostFiles(t)
	state := exampleState(t)
	installs := state["installs"].(map[string]any)
	for i, iid := range []string{"", "-a", "A", "../x", "a\nb", strings.Repeat("a", 33)} {
		in := maps.Clone(installIn(state, "telegram"))
		in["addr"] = fmt.Sprintf("172.30.0.%d", 100+i)
		installs[iid] = in
	}
	installs["number"], installs["nothing"] = 5, nil
	h.writeJSON(v3host.StateFile, state)
	h.refresh()
	if n := len(h.table.Snapshot()); n != 6 {
		t.Errorf("%d installations, want the 6 of the example: %+v", n, h.table.Snapshot())
	}
	if said := h.log.String(); strings.Count(said, "\n") != 8 {
		t.Errorf("the log says\n%s", said)
	}
}

// Two containers at one address: the table lets neither in, and the log names both.
func TestReaderTellsOfASharedAddress(t *testing.T) {
	h := newHostFiles(t)
	state := exampleState(t)
	installIn(state, "crm")["addr"] = "172.30.0.3"
	h.writeJSON(v3host.StateFile, state)
	h.refresh()
	for _, iid := range []string{"crm", "referrals"} {
		if rt, ok := h.table.Runtime(iid); ok {
			t.Errorf("%s runs as %+v", iid, rt)
		}
		if !strings.Contains(h.log.String(), iid) {
			t.Errorf("the log says nothing of %s: %s", iid, h.log)
		}
	}
	if n := len(h.table.Snapshot()); n != 4 {
		t.Errorf("%d installations, want the other 4", n)
	}
}

// Without the bridge the host has, no address is a container's: neither a bridge the panel was not
// started for nor a missing one lets a container in. An external process has no part in it.
func TestReaderWithoutTheBridge(t *testing.T) {
	for name, bridge := range map[string]any{
		"none":                 nil,
		"another subnet":       map[string]any{"subnet": "10.9.0.0/24", "gateway": "10.9.0.1", "stub": "10.9.0.254", "listen_port": 1, "egress_port": 2},
		"a gateway outside it": map[string]any{"subnet": "10.9.0.0/24", "gateway": "172.30.0.1", "stub": "10.9.0.254", "listen_port": 1, "egress_port": 2},
		"no gateway":           map[string]any{"subnet": "172.30.0.0/24", "stub": "172.30.0.254", "listen_port": 1, "egress_port": 2},
		"no subnet":            map[string]any{"subnet": "172.30.0.0", "gateway": "172.30.0.1", "stub": "172.30.0.254", "listen_port": 1, "egress_port": 2},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHostFiles(t)
			state := exampleState(t)
			if delete(state, "bridge"); bridge != nil {
				state["bridge"] = bridge
			}
			h.writeJSON(v3host.StateFile, state)
			h.refresh()
			if b, ok := h.reader.Bridge(); ok {
				t.Errorf("the bridge is %+v", b)
			}
			if got := slices.Sorted(maps.Keys(h.table.Snapshot())); !slices.Equal(got, []string{"exporter", "own-bot"}) {
				t.Errorf("the table holds %q", got)
			}
		})
	}
}

// The host may be newer than the panel (§14.4): a field the panel does not know, at any level, and a
// value of a list it does not know make no entry bad. A panel left as it was by an update that was
// refused must not lose its installations.
func TestReaderTakesANewerHost(t *testing.T) {
	h := newHostFiles(t)
	state := exampleState(t)
	state["weather"] = map[string]any{"rain": 0.5}
	state["bridge"].(map[string]any)["mtu"] = 1500
	telegram := installIn(state, "telegram")
	telegram["status"], telegram["nap"] = "hibernating", []any{1, 2}
	telegram["last"].(map[string]any)["state"] = "postponed"
	telegram["last"].(map[string]any)["code"] = "full_moon"
	delete(installIn(state, "referrals"), "manifest_sha256") // the epoch tells its updates apart then
	h.writeJSON(v3host.StateFile, state)
	h.write(v3host.StopsFile, []byte(`{"format": 1, "phase": 2, "stops": {"crm": {"id": "x", "by": "moon", "at": 5, "nft": true, "container": true, "why": "tide"}}}`))
	h.write(v3host.HealthFile, []byte(`{"format": 1, "at": 7, "net": {"ok": true, "speed": 1}, "installs": {"crm": {"status": "napping", "restarts_10m": 1, "oom_10m": 0, "dreams": 3}}}`))
	h.refresh()
	if rt, ok := h.table.Runtime("telegram"); !ok || rt.Epoch != 12 {
		t.Errorf("telegram runs as %+v %t", rt, ok)
	}
	if rt, ok := h.table.Runtime("referrals"); !ok || rt.Epoch != 9 || rt.ManifestSHA256 != "" {
		t.Errorf("referrals runs as %+v %t", rt, ok)
	}
	if last, ok := h.reader.Last("telegram"); !ok || last.State != "postponed" {
		t.Errorf("its outcome: %+v %t", last, ok)
	}
	if rt, _ := h.table.Runtime("crm"); !rt.Stopped || h.reader.Stops()["crm"].By != "moon" {
		t.Errorf("crm runs as %+v by %+v", rt, h.reader.Stops())
	}
	if health, ok := h.reader.Health(); !ok || !health.Net.OK || health.Installs["crm"].Restarts10m != 1 {
		t.Errorf("health %+v %t", health, ok)
	}
	if h.log.Len() != 0 {
		t.Errorf("the log says %s", h.log)
	}
}

// A state without a key of v3 is no fault: so a server looks before it runs addons v3, its host an
// older one or its switch off. The host has not reported, and the panel knows of no epoch and no
// feature of it.
func TestReaderWithoutAReport(t *testing.T) {
	state := exampleState(t)
	for _, key := range []string{"installs", "host_features", "bridge", "want_gen"} {
		delete(state, key)
	}
	for name, prepare := range map[string]func(h *hostFiles){
		"no file":                 func(*hostFiles) {},
		"addons of v1 and v2":     func(h *hostFiles) { h.writeJSON(v3host.StateFile, state) },
		"an empty state":          func(h *hostFiles) { h.write(v3host.StateFile, []byte("{}")) },
		"marks without the state": func(h *hostFiles) { h.write(v3host.StopsFile, example(h.t, "stops.json")) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHostFiles(t)
			prepare(h)
			h.refresh()
			if h.table.Loaded() || len(h.table.Snapshot()) != 0 {
				t.Errorf("the host has reported: %+v", h.table.Snapshot())
			}
			if _, ok := h.reader.Bridge(); ok || len(h.reader.HostFeatures()) != 0 {
				t.Errorf("a bridge %t, features %q", ok, h.reader.HostFeatures())
			}
			if _, ok := h.reader.Health(); ok {
				t.Error("a health without its file")
			}
			if h.log.Len() != 0 {
				t.Errorf("the log says %s", h.log)
			}
		})
	}
	// The first write of v3 may tell of no installation yet: it is a report.
	h := newHostFiles(t)
	h.write(v3host.StateFile, []byte(`{"adapters": {}, "bridge": {"subnet": "172.30.0.0/24", "gateway": "172.30.0.1", "stub": "172.30.0.254", "listen_port": 1, "egress_port": 2}}`))
	h.refresh()
	if !h.table.Loaded() {
		t.Error("a report without installations is none")
	}
}

// Where addons v3 are off the host says what the server lacks for them, one of a newer host too, and
// asking for it is no report: the table stays as it was.
func TestReaderTellsWhyAddonsV3AreOff(t *testing.T) {
	var states []json.RawMessage
	if err := json.Unmarshal(example(t, "state-off.json"), &states); err != nil || len(states) == 0 {
		t.Fatalf("%d states, %v", len(states), err)
	}
	h := newHostFiles(t)
	if off := h.reader.Off(); off != "" {
		t.Errorf("off %q without the file", off)
	}
	for _, state := range append(states, json.RawMessage(`{"v3_off": {"code": "no_moon", "phase": 3}}`)) {
		var want v3host.StateV3
		if err := json.Unmarshal(state, &want); err != nil {
			t.Fatal(err)
		}
		h.write(v3host.StateFile, state)
		if off := h.reader.Off(); off == "" || off != want.V3Off.Code {
			t.Errorf("off %q, want %q", off, want.V3Off.Code)
		}
	}
	h.write(v3host.StateFile, example(t, "state.json"))
	if off := h.reader.Off(); off != "" || h.table.Loaded() {
		t.Errorf("off %q where they are on, loaded %t", off, h.table.Loaded())
	}
	if h.log.Len() != 0 {
		t.Errorf("the log says %s", h.log)
	}
}

// A host that turned addons v3 off writes no key of theirs: nothing of theirs runs there, so the
// panel lets none of them in from then on.
func TestReaderForgetsWhatTheHostNoLongerRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHostFiles(t)
		h.examples()
		h.reader.Refresh()
		h.write(v3host.StateFile, []byte(`{"adapters": {}}`))
		h.reader.Refresh()
		if n := len(h.table.Snapshot()); n != 0 || !h.table.Loaded() || len(h.reader.HostFeatures()) != 0 {
			t.Errorf("%d installations, loaded %t, features %q", n, h.table.Loaded(), h.reader.HostFeatures())
		}
		h.examples()
		h.reader.Refresh()
		h.remove(v3host.StateFile)
		h.reader.Refresh()
		if n := len(h.table.Snapshot()); n != 0 {
			t.Errorf("%d installations without the file", n)
		}
	})
}

// A file that does not read changes nothing: what the host said before holds, and the log says why
// once, however often the panel looks. Repaired, the file counts again.
func TestReaderKeepsWhatItReadBefore(t *testing.T) {
	state, stops := exampleState(t), string(example(t, "stops.json"))
	spoiled := func(key string, value any) []byte {
		broken := maps.Clone(state)
		broken[key] = value
		data, err := json.Marshal(broken)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	for _, c := range []struct {
		name, file string
		data       []byte
	}{
		{"half a state", v3host.StateFile, example(t, "state.json")[:1000]},
		{"an empty state", v3host.StateFile, nil},
		{"a key twice", v3host.StateFile, []byte(`{"installs": {}, "Installs": {}}`)},
		{"installations in a list", v3host.StateFile, spoiled("installs", []any{})},
		{"features that are none", v3host.StateFile, spoiled("host_features", "all")},
		{"a bridge that is none", v3host.StateFile, spoiled("bridge", 5)},
		{"a state over its size", v3host.StateFile, append([]byte(`{"installs": {}}`), bytes.Repeat([]byte(" "), v3host.StateMaxBytes)...)},
		{"marks of another format", v3host.StopsFile, []byte(strings.Replace(stops, `"format": 1`, `"format": 2`, 1))},
		{"marks without a format", v3host.StopsFile, []byte(`{"stops": {}}`)},
		{"half the marks", v3host.StopsFile, []byte(stops[:100])},
		{"a health of another format", v3host.HealthFile, []byte(`{"format": 0, "at": 1, "net": {"ok": true}, "installs": {}}`)},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHostFiles(t)
				h.examples()
				h.reader.Refresh()
				table, marks := h.table.Snapshot(), h.reader.Stops()
				health, _ := h.reader.Health()
				changed := h.reader.Changed()
				h.write(c.file, c.data)
				for range 3 {
					h.reader.Refresh()
				}
				if got := h.table.Snapshot(); !maps.Equal(got, table) {
					t.Errorf("the table holds %+v", got)
				}
				if got := h.reader.Stops(); !maps.Equal(got, marks) || len(h.reader.HostFeatures()) != 6 {
					t.Errorf("marks %+v, features %q", got, h.reader.HostFeatures())
				}
				if got, _ := h.reader.Health(); !reflect.DeepEqual(got, health) {
					t.Errorf("health %+v", got)
				}
				if closed(changed) {
					t.Error("it is told as a change")
				}
				if said := h.log.String(); strings.Count(said, "\n") != 1 || !strings.Contains(said, filepath.Base(c.file)) {
					t.Errorf("the log says\n%s", said)
				}
				h.write(v3host.StateFile, []byte(`{"installs": {}}`))
				h.write(v3host.StopsFile, []byte(`{"format": 1, "stops": {}}`))
				h.reader.Refresh()
				if n := len(h.table.Snapshot()); n != 0 || len(h.reader.Stops()) != 0 {
					t.Errorf("repaired: %d installations, marks %+v", n, h.reader.Stops())
				}
			})
		})
	}
}

// An installation whose mark of a stop cannot be read must not pass for one that runs: with the
// marks unreadable from the start the panel lets nobody in, and a mark that does not read by itself
// holds its installation stopped all the same. A server without the file has stopped nothing.
func TestReaderHoldsAStopItCannotRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHostFiles(t)
		h.write(v3host.StateFile, example(t, "state.json"))
		h.write(v3host.StopsFile, []byte("{"))
		h.reader.Refresh()
		if h.table.Loaded() || len(h.table.Snapshot()) != 0 {
			t.Fatalf("without the marks the table holds %+v", h.table.Snapshot())
		}
		h.log.Reset()
		h.write(v3host.StopsFile, []byte(`{"format": 1, "stops": {"telegram": {"id": 5}, "referrals": {"by": "cli"}, "own-bot": null}}`))
		h.reader.Refresh()
		for iid, stopped := range map[string]bool{"telegram": true, "referrals": true, "own-bot": true, "crm": false} {
			if rt, ok := h.table.Runtime(iid); !ok || rt.Stopped != stopped {
				t.Errorf("%s runs as %+v %t, want stopped %t", iid, rt, ok, stopped)
			}
		}
		if marks := h.reader.Stops(); len(marks) != 3 || marks["telegram"] != (v3host.Stop{}) || marks["referrals"] != (v3host.Stop{}) {
			t.Errorf("marks %+v", marks)
		}
		if said := h.log.String(); strings.Count(said, "\n") != 3 {
			t.Errorf("the log says\n%s", said)
		}
		h.remove(v3host.StopsFile)
		h.reader.Refresh()
		if rt, _ := h.table.Runtime("telegram"); rt.Stopped || len(h.reader.Stops()) != 0 {
			t.Errorf("without the file telegram runs as %+v, marks %+v", rt, h.reader.Stops())
		}
	})
}

// Two looks are a second apart at least, whoever asks (§5.1): guesses at a bootstrap cost one look a
// second. A call that comes sooner waits for the next look, which serves everyone who waits, so
// what the host wrote before the call is there when it returns.
func TestRefreshIsOnceASecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHostFiles(t)
		started := time.Now()
		h.write(v3host.StateFile, []byte(`{"host_features": ["first"]}`))
		h.reader.Refresh()
		if waited := time.Since(started); waited != 0 {
			t.Errorf("the first look came after %s", waited)
		}
		time.Sleep(300 * time.Millisecond)
		h.write(v3host.StateFile, []byte(`{"host_features": ["second"]}`))
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				h.reader.Refresh()
				if waited := time.Since(started); waited != time.Second || !slices.Equal(h.reader.HostFeatures(), []string{"second"}) {
					t.Errorf("after %s the features are %q", waited, h.reader.HostFeatures())
				}
			})
		}
		wg.Wait()
		h.write(v3host.StateFile, []byte(`{"host_features": ["third"]}`))
		h.reader.Refresh()
		if waited := time.Since(started); waited != 2*time.Second || !slices.Equal(h.reader.HostFeatures(), []string{"third"}) {
			t.Errorf("after %s the features are %q", waited, h.reader.HostFeatures())
		}
		time.Sleep(time.Minute)
		started = time.Now()
		h.reader.Refresh()
		if waited := time.Since(started); waited != 0 {
			t.Errorf("a look a minute later waited %s", waited)
		}
	})
}

// The host writes an installation down before it starts it, and its first handshake finds its
// bootstrap whenever the panel looked last (§5.1): an unknown one would end the addon, and five of
// those are a crash loop. A bootstrap nobody issued is unknown still.
func TestFirstHandshakeFindsItsBootstrap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHostFiles(t)
		h.table.OnMiss(h.reader.Refresh)
		h.examples()
		h.reader.Refresh()
		state := exampleState(t)
		started := installIn(state, "telegram")
		started["epoch"], started["bootstrap_sha256"], started["bot_token_sha256"] = 13, secure.SHA256Hex("mab_new"), secure.SHA256Hex("0:mbt_new")
		h.writeJSON(v3host.StateFile, state)
		if c, ok := h.table.Bootstrap(secure.SHA256Hex("mab_new")); !ok || c != (v3store.HostCredential{IID: "telegram", Epoch: 13}) {
			t.Fatalf("the first bootstrap of the epoch: %+v %t", c, ok)
		}
		if c, ok := h.table.BotToken(secure.SHA256Hex("0:mbt_new")); !ok || c.Epoch != 13 {
			t.Fatalf("its bot token: %+v %t", c, ok)
		}
		if c, ok := h.table.Bootstrap(secure.SHA256Hex("mab_guess")); ok {
			t.Fatalf("a guess is %+v's", c)
		}
	})
}

// Every change of the host's files is told to those who follow the reader, the health's too, which
// leaves the table as it is; the same files again are no change.
func TestReaderTellsOfChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHostFiles(t)
		h.examples()
		h.reader.Refresh()
		same := h.reader.Changed()
		h.examples()
		h.reader.Refresh()
		if closed(same) {
			t.Error("the same files are a change")
		}
		table := h.table.Changed()
		h.write(v3host.HealthFile, []byte(`{"format": 1, "at": 9, "net": {"ok": true}, "installs": {}}`))
		h.reader.Refresh()
		if !closed(same) || closed(table) {
			t.Errorf("a new health: told %t, by the table %t", closed(same), closed(table))
		}
		// An outcome alone changes no runtime, and closes an update all the same.
		state, outcome := exampleState(t), h.reader.Changed()
		installIn(state, "telegram")["last"].(map[string]any)["state"] = "failed"
		h.writeJSON(v3host.StateFile, state)
		h.reader.Refresh()
		if !closed(outcome) || closed(table) {
			t.Errorf("an outcome: told %t, by the table %t", closed(outcome), closed(table))
		}
		h.write(v3host.StopsFile, []byte(`{"format": 1, "stops": {}}`))
		h.reader.Refresh()
		if !closed(table) {
			t.Error("marks taken off leave the table as it was")
		}
	})
}

// What the reader gives is the caller's to change.
func TestReaderGivesCopies(t *testing.T) {
	h := newHostFiles(t)
	h.examples()
	h.refresh()
	h.reader.HostFeatures()[0] = "changed"
	delete(h.reader.Stops(), "crm")
	health, _ := h.reader.Health()
	delete(health.Installs, "crm")
	again, _ := h.reader.Health()
	if h.reader.HostFeatures()[0] != "addons-v3" || len(h.reader.Stops()) != 3 || len(again.Installs) != 3 {
		t.Errorf("features %q, marks %+v, health %+v", h.reader.HostFeatures(), h.reader.Stops(), again)
	}
}

// The build of an external process is the manifest the admin approved (§11.3), and the panel and the
// host name it alike: the digest of its grant is the one the host reports, so it gets no
// grant_digest. The examples show the pair: want.json asks for the build, state.json runs it.
func TestExternalRunsTheDigestOfItsGrant(t *testing.T) {
	h := newHostFiles(t)
	h.examples()
	h.refresh()
	var want v3host.Want
	if err := json.Unmarshal(example(t, "want.json"), &want); err != nil {
		t.Fatal(err)
	}
	asked := want.Installs["own-bot"]
	rt, ok := h.table.Runtime("own-bot")
	if !ok || rt.RunningDigest != asked.Digest || rt.ManifestSHA256 != asked.ManifestSHA256 || rt.RunningDigest != v3host.ExternalDigestPrefix+rt.ManifestSHA256 {
		t.Fatalf("the host runs %+v %t of the asked %+v", rt, ok, asked)
	}

	manifest := []byte(`{"manifest": 3, "ref": "local/own-bot", "version": "0.3.0", "runtime": {"type": "external"}}`)
	sum := secure.SHA256Hex(string(manifest))
	state := exampleState(t)
	in := installIn(state, "own-bot")
	in["digest"], in["manifest_sha256"] = v3host.ExternalDigestPrefix+sum, sum
	h.writeJSON(v3host.StateFile, state)
	h.write(v3host.StopsFile, []byte(`{"format": 1, "stops": {}}`))
	h.refresh()
	rt, _ = h.table.Runtime("own-bot")
	inst := v3auth.Install{IID: "own-bot", State: v3auth.InstallInstalling, Epoch: rt.Epoch, CredentialEpoch: rt.Epoch, Addr: rt.Addr,
		RunningDigest: rt.RunningDigest, RunningManifestSHA256: rt.ManifestSHA256,
		Grant: &v3auth.GrantRecord{Slot: v3auth.SlotCurrent, State: v3auth.GrantActive, Digest: "sha256:" + sum, ManifestSHA256: sum}}
	if err := v3auth.CheckHandshake(inst, time.Now()); err != nil {
		t.Errorf("the handshake of the approved process: %v", err)
	}
}

func closed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}
