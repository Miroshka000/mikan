//go:build linux && addonsnet

package driver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"mikan/internal/egress"
	"mikan/internal/egress/proxy"
	"mikan/internal/fsutil"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
)

// addon is an installation as the checks ask for one.
type addon struct {
	iid   string
	image string // probeImage when empty
	// lift is the mark of a stop the start takes off.
	lift string
}

// panel is who tells the host what to run and the proxy whom to let out. The checks ask it for no
// more than this, so they run on a server whose panel does it as well as here, where the driver
// writes the panel's files itself.
type panel interface {
	// install has these installations running, and no others.
	install(addons ...addon) error
	// want asks for them and waits for no more than the host's answer to it (mikan addon apply).
	want(addons ...addon) error
	// stop asks for an emergency stop and does not wait for it.
	stop(iid string) error
	close()
}

const (
	mib = 1 << 20
	// budgetOf is the budget of an installation for a day, and dryBudget that of delta.
	budgetOf  = 64 * mib
	dryBudget = mib
	// policyWait is how long the proxy may take to come up and to go by a new policy.
	policyWait = 40 * time.Second
	// stopWait is how long a stop may take: ten seconds for the process, and Docker's own time.
	stopWait = 40 * time.Second
)

// driverPanel plays the panel: the files of host.yaml and the policy of the proxy, by the panel's
// own types. What a panel does all the time, it does in the background: it answers a new epoch with
// its handshake, takes a stopped installation out of the policy, and writes the policy again when the
// proxy's directory is empty, as it is after a restart of Docker.
type driverPanel struct {
	images *images
	cancel context.CancelFunc
	over   sync.WaitGroup

	mu       sync.Mutex
	gen      int64
	policy   int64            // seq of the policy written last
	byIID    map[string]addon // what is wanted
	stopped  map[string]bool  // asked to stop since
	allowed  string           // the installations of that policy, for a change to be seen
	problems error            // of the background, for the next who asks
}

func newDriverPanel(from *images) *driverPanel {
	ctx, cancel := context.WithCancel(context.Background())
	p := &driverPanel{images: from, cancel: cancel, byIID: map[string]addon{}, stopped: map[string]bool{}}
	p.over.Go(func() {
		for ctx.Err() == nil {
			p.mu.Lock()
			p.problems = errors.Join(p.shakeHands(), p.keepPolicy())
			p.mu.Unlock()
			time.Sleep(200 * time.Millisecond)
		}
	})
	return p
}

func (p *driverPanel) close() {
	p.cancel()
	p.over.Wait()
}

func (p *driverPanel) install(addons ...addon) error {
	if p.runs(addons) {
		return p.awaitPolicy()
	}
	// A stop is of a check before, and the admin starts the installation again: once the host is
	// done with it, or it would stop what has just been started.
	var marks map[string]v3host.Stop
	var err error
	if _, ok := until(here.slack*stopWait, func() bool {
		marks, err = here.stops()
		return err == nil && p.areStopped(marks)
	}); !ok {
		return fmt.Errorf("the host is not done with the stops, it tells of %v: %v", marks, err)
	}
	for i := range addons {
		addons[i].lift = marks[addons[i].iid].ID
	}
	if err := p.want(addons...); err != nil {
		return err
	}
	if !p.runs(addons) {
		state, _ := os.ReadFile(here.panelFile(v3host.StateFile)) // for the error alone
		return fmt.Errorf("the host does not run %v: %s", addons, state)
	}
	return p.awaitPolicy()
}

// areStopped: every installation that was asked to stop has.
func (p *driverPanel) areStopped(marks map[string]v3host.Stop) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for iid := range p.stopped {
		if !marks[iid].Container {
			return false
		}
	}
	return true
}

// runs: these installations run and no other is wanted.
func (p *driverPanel) runs(addons []addon) bool {
	p.mu.Lock()
	same := len(p.byIID) == len(addons)
	for _, a := range addons {
		_, wanted := p.byIID[a.iid]
		same = same && wanted && !p.stopped[a.iid]
	}
	p.mu.Unlock()
	return same && !slices.ContainsFunc(addons, func(a addon) bool {
		in, err := here.install(a.iid)
		return err != nil || in.Status != v3host.StatusRunning || !isRunning(containerOf(a.iid))
	})
}

func (p *driverPanel) want(addons ...addon) error {
	if err := p.write(addons); err != nil {
		return err
	}
	_, err := command("mikan", "addon", "apply")
	return err
}

// write puts want.json with its manifests where the host looks for them.
func (p *driverPanel) write(addons []addon) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gen = max(p.gen+1, time.Now().UnixMilli())
	want := v3host.Want{Format: v3host.FileFormat, Gen: p.gen, Installs: map[string]v3host.WantInstall{}}
	before := p.byIID
	p.byIID = map[string]addon{}
	for _, a := range addons {
		if a.image == "" {
			a.image = probeImage
		}
		manifest, digest := p.manifest(a)
		sum := sha256.Sum256(manifest)
		hash := hex.EncodeToString(sum[:])
		if err := writePanelFile(filepath.Join(v3host.ManifestDir, hash), manifest); err != nil {
			return err
		}
		want.Installs[a.iid] = v3host.WantInstall{
			Ref: "local/" + a.iid, Version: "1.0.0", Tier: spec.TierLocal, SourceKind: v3auth.SourceLocal,
			Digest: digest, ManifestSHA256: hash, Rev: p.gen, Run: true, Lift: a.lift,
		}
		p.byIID[a.iid] = a
		if a.lift != "" {
			delete(p.stopped, a.iid)
		}
	}
	for iid := range before {
		if _, stays := p.byIID[iid]; !stays {
			want.Removed = append(want.Removed, iid)
			delete(p.stopped, iid)
		}
	}
	return writeForm(v3host.WantFile, want)
}

func (p *driverPanel) manifest(a addon) (text []byte, digest string) {
	digest = p.images.digests[a.image]
	text, err := json.Marshal(map[string]any{
		"manifest": 3, "ref": "local/" + a.iid, "version": "1.0.0",
		"runtime": map[string]any{"type": "container", "image": p.images.name(a.image), "digest": digest, "mem_mb": 64, "cpus": 0.5},
	})
	if err != nil {
		panic(err) // strings and numbers
	}
	return text, digest
}

func (p *driverPanel) stop(iid string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	id := make([]byte, 16)
	_, _ = rand.Read(id) // it does not fail, it ends the program
	request := v3host.StopRequest{Format: v3host.FileFormat, ID: hex.EncodeToString(id), At: time.Now().UnixMilli()}
	raw, err := json.Marshal(request)
	if err != nil {
		return err
	}
	// By a rename from beside the directory: the unit sees a request whole or not at all.
	staged := here.panelFile("stop.tmp/" + request.ID)
	if err := errors.Join(os.MkdirAll(filepath.Dir(staged), 0o755), os.MkdirAll(here.panelFile(v3host.StopDir), 0o755),
		os.WriteFile(staged, raw, 0o600), os.Rename(staged, here.panelFile(filepath.Join(v3host.StopDir, iid)))); err != nil {
		return err
	}
	p.stopped[iid] = true
	return nil
}

// shakeHands tells the host of every epoch that began since: the addon of a panel would have called by
// now.
func (p *driverPanel) shakeHands() error {
	var errs []error
	for iid := range p.byIID {
		in, err := here.install(iid)
		if err != nil || in.Epoch == 0 || !isRunning(containerOf(iid)) {
			continue // it is not started yet
		}
		name := filepath.Join(v3host.HandshakeDir, iid+v3host.HandshakeExt)
		var told v3host.Handshake
		if raw, err := os.ReadFile(here.panelFile(name)); err == nil && json.Unmarshal(raw, &told) == nil && told.Epoch == in.Epoch {
			continue
		}
		errs = append(errs, writeForm(name, v3host.Handshake{Format: v3host.FileFormat, Epoch: in.Epoch, Digest: in.Digest,
			ManifestSHA256: in.ManifestSHA256, At: time.Now().UnixMilli()}))
	}
	return errors.Join(errs...)
}

// Names of the zone (stand.sh) and what the installations may reach by them.
var (
	openNames = []string{"allowed", "private", "metadata", "server", "server6", "loop", "gateway", "telegram4", "telegram6", "mixed", "rebind", "rebound", "panel"}
	// closedNames are the panel's own.
	closedNames = []string{"panel"}
)

func inZone(name string) string { return name + "." + here.zone }

// keepPolicy has the proxy's policy as it is to be: every installation that runs with its address,
// and those that were asked to stop without one.
func (p *driverPanel) keepPolicy() error {
	path, there := policyFile()
	if !there {
		return nil // the proxy does not run, and its directory with it
	}
	doc := egress.Doc{Format: egress.PolicyFormat, Installs: []egress.Installation{}}
	for _, name := range closedNames {
		doc.Closed.Panel = append(doc.Closed.Panel, inZone(name))
	}
	for _, iid := range slices.Sorted(maps.Keys(p.byIID)) {
		in, err := here.install(iid)
		if err != nil || in.Addr == "" || p.stopped[iid] {
			continue
		}
		budget := egress.Budget{Day: egress.Day(time.Now()), Limit: budgetOf}
		if iid == delta {
			budget.Limit = dryBudget
		}
		rules := []egress.Rule{{Host: "t.me"}}
		for _, name := range openNames {
			rules = append(rules, egress.Rule{Host: inZone(name)})
		}
		doc.Installs = append(doc.Installs, egress.Installation{IID: iid, Addr: in.Addr, Rules: rules, Budget: budget})
	}
	now := fmt.Sprint(doc)
	if _, err := os.Stat(path); err == nil && now == p.allowed {
		return nil
	}
	doc.Seq = max(p.policy+1, time.Now().UnixMilli())
	policy, err := egress.NewPolicy(doc, here.subnet)
	if err == nil {
		err = policy.Write(path)
	}
	if err == nil {
		p.policy, p.allowed = doc.Seq, now
	}
	return err
}

// The proxy's volumes in Docker (docker.rs of the installer).
const (
	policyVolume = "mikan_egress-policy"
	spoolVolume  = "mikan_egress-spool"
)

// policyFile is where the policy goes; false while the volume, a tmpfs, is not mounted: what is
// written there then is on the disk below it, and nobody reads it.
func policyFile() (string, bool) {
	dir, ok := volume(policyVolume)
	return filepath.Join(dir, egress.PolicyFile), ok
}

func volume(name string) (dir string, mounted bool) {
	dir, err := command("docker", "volume", "inspect", "--format", "{{.Mountpoint}}", name)
	if err != nil {
		return "", false
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	return dir, err == nil && strings.Contains(string(mounts), " "+dir+" ")
}

func proxyStatus() (proxy.Status, error) {
	dir, mounted := volume(spoolVolume)
	if !mounted {
		return proxy.Status{}, errors.New("the egress proxy does not run")
	}
	return proxy.ReadStatus(dir)
}

// awaitPolicy waits until the proxy goes by the policy of what runs now.
func (p *driverPanel) awaitPolicy() error {
	var last error
	_, ok := until(here.slack*policyWait, func() bool {
		p.mu.Lock()
		// What runs may have changed since the background's last look.
		last = errors.Join(p.problems, p.keepPolicy())
		seq := p.policy
		p.mu.Unlock()
		status, err := proxyStatus()
		last = errors.Join(last, err)
		return last == nil && seq > 0 && status.Seq == seq
	})
	if !ok {
		return fmt.Errorf("the proxy does not go by the policy: %w", last)
	}
	return nil
}

func writeForm(name string, form any) error {
	raw, err := json.Marshal(form)
	if err != nil {
		return err
	}
	return writePanelFile(name, raw)
}

func writePanelFile(name string, raw []byte) error {
	path := here.panelFile(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, raw, 0o644)
}

// stops are the marks the host tells the panel of.
func (s *site) stops() (map[string]v3host.Stop, error) {
	var file v3host.Stops
	marks := map[string]v3host.Stop{}
	raw, err := os.ReadFile(s.panelFile(v3host.StopsFile))
	if errors.Is(err, os.ErrNotExist) {
		return marks, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &file)
	}
	for iid, raw := range file.Stops {
		var mark v3host.Stop
		err = errors.Join(err, json.Unmarshal(raw, &mark))
		marks[iid] = mark
	}
	return marks, err
}
