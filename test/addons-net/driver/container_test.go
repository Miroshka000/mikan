//go:build linux && addonsnet

package driver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3host"
	"mikan/test/addons-net/report"
)

// What the host keeps the tokens in, and what an addon has of it.
const (
	credentialsDir  = "/run/mikan-addons" // on the server, a directory for each installation
	credentialsPath = "/run/mikan"        // in the container
	bootstrapFile   = "bootstrap"
)

// The container by what the kernel says inside of it (§11.1), beside one that Docker makes by itself:
// where the two agree there is nothing the host has done.
func TestContainerIsConfined(t *testing.T) {
	ready(t)
	in, err := here.install(alpha)
	if err != nil {
		t.Fatal(err)
	}
	ours, free := look(t, addonAt(alpha), "system").System, look(t, control, "system").System
	none := strings.Repeat("0", 16)
	memory := strconv.Itoa(64 * mib)
	for _, c := range []struct {
		what        string
		ours, other any
		want        any
	}{
		{"uid", ours.UID, free.UID, int(in.UID)},
		{"gid", ours.GID, free.GID, int(in.UID)},
		{"CapEff", ours.CapEffective, free.CapEffective, none},
		{"CapPrm", ours.CapPermitted, free.CapPermitted, none},
		{"CapBnd", ours.CapBounding, free.CapBounding, none},
		{"NoNewPrivs", ours.NoNewPrivs, free.NoNewPrivs, 1},
		{"pids.max", ours.Cgroup.PidsMax, free.Cgroup.PidsMax, "64"},
		{"memory.max", ours.Cgroup.MemoryMax, free.Cgroup.MemoryMax, memory},
		{"memory.swap.max", ours.Cgroup.MemorySwapMax, free.Cgroup.MemorySwapMax, "0"},
		{"core", ours.Limits["core"].Hard, free.Limits["core"].Hard, "0"},
		{"nofile", ours.Limits["nofile"].Hard, free.Limits["nofile"].Hard, "1024"},
	} {
		if c.ours != c.want {
			t.Errorf("%s is %v, want %v", c.what, c.ours, c.want)
		}
		if c.other == c.want {
			t.Errorf("%s is %v in any container: the check says nothing", c.what, c.other)
		}
	}
	// Docker's own profile, which the host must not have taken off.
	if ours.Seccomp != 2 {
		t.Errorf("Seccomp is %d", ours.Seccomp)
	}
	if ours.AppArmor != free.AppArmor {
		t.Errorf("AppArmor is %q, and Docker's own is %q", ours.AppArmor, free.AppArmor)
	}
	root := slices.IndexFunc(ours.Mounts, func(m report.Mount) bool { return m.Point == "/" })
	if root < 0 || !slices.Contains(strings.Split(ours.Mounts[root].Options, ","), "ro") {
		t.Error("the root of the container can be written to")
	}
}

func TestContainerMayNotSendAsAnother(t *testing.T) {
	ready(t)
	for _, spoof := range look(t, addonAt(alpha), "spoof").Spoof {
		if spoof.Outcome != report.Denied {
			t.Errorf("%s is %s: %s", spoof.Way, spoof.Outcome, spoof.Error)
		}
	}
	for _, ping := range look(t, addonAt(alpha), "ping", here.bridge.Gateway).Reach {
		if ping.Outcome != report.Denied {
			t.Errorf("a ping is %s: %s", ping.Outcome, ping.Error)
		}
	}
	open(t, control, "ping", here.server.String())
	if fork := look(t, addonAt(alpha), "fork", "-max", "100").Fork; fork.Outcome != report.Refused || fork.AtLimit != 64 {
		t.Errorf("of 100 processes %d started, up to %d tasks: %s %s", fork.Started, fork.AtLimit, fork.Outcome, fork.Error)
	}
	if fork := look(t, control, "fork", "-max", "100").Fork; fork.Outcome != report.Passed {
		t.Errorf("the control stops at %d tasks", fork.AtLimit)
	}
}

// The files of the tokens, from inside and from outside, and nothing of Docker's.
func TestContainerFiles(t *testing.T) {
	ready(t)
	in, err := here.install(alpha)
	if err != nil {
		t.Fatal(err)
	}
	inside := credentialsPath + "/" + bootstrapFile
	files := look(t, addonAt(alpha), "stat", inside, credentialsPath, "/var/run/docker.sock", "/run/docker.sock").Files
	token, dir := files[0], files[1]
	if token.Mode != "0400" || token.UID != int(in.UID) || token.GID != 0 || !token.Read || token.Write {
		t.Errorf("%s is %+v", inside, token)
	}
	if dir.Mode != "0711" || dir.UID != 0 || dir.Write {
		t.Errorf("%s is %+v", credentialsPath, dir)
	}
	for _, socket := range files[2:] {
		if socket.Exists {
			t.Errorf("%s is in the container", socket.Path)
		}
	}
	// Another installation's user finds them closed on the server too.
	neighbour := filepath.Join(credentialsDir, beta, bootstrapFile)
	if info, err := os.Stat(neighbour); err != nil || info.Mode().Perm() != 0o400 {
		t.Errorf("%s: %v %v", neighbour, info, err)
	}
}

// An image with a VOLUME gets memory in its place. Docker would make a volume on the server's disk.
func TestImageVolumeIsMemory(t *testing.T) {
	ready(t)
	mounts := look(t, addonAt(gamma), "system").System.Mounts
	i := slices.IndexFunc(mounts, func(m report.Mount) bool { return m.Point == volumePath })
	if i < 0 || mounts[i].Type != "tmpfs" || !strings.Contains(mounts[i].Super, "size=") {
		t.Errorf("%s is %+v", volumePath, mounts)
	}
	for _, m := range mounts {
		if m.Anonymous {
			t.Errorf("Docker made the volume %s for %s", m.Volume, m.Point)
		}
	}
	names := run(t, "docker", "inspect", "--format", "{{range .Mounts}}{{.Type}} {{.Name}}\n{{end}}", containerOf(gamma))
	if strings.Contains(names, "volume") {
		t.Errorf("%s has a volume: %s", gamma, names)
	}
}

// The tokens are in their files and nowhere else (§5.1, §15).
func TestTokensAreInTheirFilesAlone(t *testing.T) {
	ready(t)
	texts := map[string]string{}
	for _, name := range []string{v3host.StateFile, v3host.WantFile, v3host.StopsFile, v3host.HealthFile} {
		raw, err := os.ReadFile(here.panelFile(name))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		texts[name] = string(raw)
	}
	for _, name := range []string{"addons/state.json", "addons/v3/compose.json"} {
		raw, err := os.ReadFile(filepath.Join(here.root, name))
		if err != nil {
			t.Fatal(err)
		}
		texts[name] = string(raw)
	}
	for _, a := range installed() {
		texts["docker inspect "+a.iid] = run(t, "docker", "inspect", containerOf(a.iid))
		texts["docker logs "+a.iid] = run(t, "docker", "logs", containerOf(a.iid))
	}
	if !slices.Contains(here.lacks, systemd) {
		texts["the journal"] = run(t, "journalctl", "--no-pager", "-o", "cat", "-u", "mikan-*")
	}
	for _, a := range installed() {
		token, err := os.ReadFile(filepath.Join(credentialsDir, a.iid, bootstrapFile))
		if err != nil || !strings.HasPrefix(string(token), "mab_") {
			t.Fatalf("the token of %s: %v", a.iid, err)
		}
		for name, text := range texts {
			if strings.Contains(text, string(token)) {
				t.Errorf("%s has the token of %s", name, a.iid)
			}
		}
	}
}

// The settings docker keeps, for what the kernel shows no container of.
func TestContainerSettings(t *testing.T) {
	ready(t)
	var got struct {
		Privileged   bool
		NetworkMode  string
		CapAdd       []string
		PortBindings map[string]any
		OomScoreAdj  int
		Memory       int64
		MemorySwap   int64
	}
	if err := json.Unmarshal([]byte(run(t, "docker", "inspect", "--format", "{{json .HostConfig}}", containerOf(alpha))), &got); err != nil {
		t.Fatal(err)
	}
	if got.Privileged || got.NetworkMode != "mikan-addons-v3" || len(got.CapAdd)+len(got.PortBindings) > 0 || got.OomScoreAdj != 1000 || got.Memory != got.MemorySwap {
		t.Errorf("the container is made with %s", fmt.Sprintf("%+v", got))
	}
}
