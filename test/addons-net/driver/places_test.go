//go:build linux && addonsnet

package driver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"mikan/test/addons-net/report"
)

// place is where a probe runs: the command that goes before its arguments.
type place []string

func inContainer(name string) place { return place{"docker", "exec", name, "/probe"} }

// addonAt is inside an installation.
func addonAt(iid string) place { return inContainer(containerOf(iid)) }

// The places nothing holds: two containers on a Docker network of their own (images_test.go), and a
// machine of the internet.
var control, control2 = inContainer(controlName), inContainer(controlName + "2")

func onInternet() place { return inNetns(here.netns) }

func inNetns(pid string) place {
	return place{"nsenter", "-t", pid, "-n", filepath.Join(here.programs, "probe")}
}

// look runs a check of the probe that prints one report. The probe ends with an error only when it
// could not make the check: what it found is in the report.
func look(t *testing.T, from place, args ...string) report.Report {
	t.Helper()
	reports := looks(t, from, args...)
	if len(reports) != 1 {
		t.Fatalf("%v %v printed %d reports", from, args, len(reports))
	}
	return reports[0]
}

// looks is look for a check that goes on for a time (-for).
func looks(t *testing.T, from place, args ...string) []report.Report {
	t.Helper()
	return begin(t, from, args...).end(t)
}

// watch is a probe on its way.
type watch struct {
	cmd    *exec.Cmd
	out    *bufio.Reader
	stderr bytes.Buffer
	lines  []report.Report
}

func begin(t *testing.T, from place, args ...string) *watch {
	t.Helper()
	line := append(append(place{}, from...), args...)
	w := &watch{cmd: exec.CommandContext(t.Context(), line[0], line[1:]...)}
	w.cmd.Stderr = &w.stderr
	pipe, err := w.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	w.out = bufio.NewReader(pipe)
	if err := w.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return w
}

// next waits for a line of the probe; false: it has ended.
func (w *watch) next(t *testing.T) (report.Report, bool) {
	t.Helper()
	line, err := w.out.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return report.Report{}, false
	}
	r, err := report.Parse(line)
	if err != nil {
		t.Fatalf("%v: %v: %s", w.cmd.Args, err, line)
	}
	w.lines = append(w.lines, r)
	return r, true
}

// end waits until the probe is done.
func (w *watch) end(t *testing.T) []report.Report {
	t.Helper()
	for {
		if _, more := w.next(t); !more {
			break
		}
	}
	if err := w.cmd.Wait(); err != nil {
		t.Fatalf("%v: %v: %s", w.cmd.Args, err, w.stderr.String())
	}
	return w.lines
}

// stop ends a probe nobody needs any more, or one whose container is gone.
func (w *watch) stop() {
	w.endInContainer()
	_ = w.cmd.Process.Kill()
	_, _ = io.Copy(io.Discard, w.out)
	_ = w.cmd.Wait() // it was killed, or ended with its container
}

// endInContainer ends the probe docker exec has begun: that goes on, with all its connections, when
// docker exec alone is killed.
func (w *watch) endInContainer() {
	const command = 3 // docker exec NAME
	if w.cmd.Args[0] != "docker" {
		return
	}
	processes, err := exec.Command("docker", "top", w.cmd.Args[command-1], "-eo", "pid,args").Output()
	if err != nil {
		return // the container is gone
	}
	probe := strings.Join(w.cmd.Args[command:], " ")
	for line := range strings.Lines(string(processes)) {
		id, args, _ := strings.Cut(strings.TrimSpace(line), " ")
		if pid, err := strconv.Atoi(id); err == nil && strings.TrimSpace(args) == probe {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

// addonDevice is the interface an addon has to the bridge.
const addonDevice = "eth0"

// closed holds every attempt to have been made and not got through; open is its control. An attempt
// that went wrong by itself, or never left, is neither.
func closed(t *testing.T, from place, args ...string) {
	t.Helper()
	notOpen(t, from, report.Outcome.Blocked, args...)
}

// closedToAddon holds what is beyond the bridge apart from an addon, by both ways it has. By its routes
// an attempt does not leave the container, as they lead to the bridge's own network alone. Out of its
// interface it does, whatever the routes say, and there it has to be turned away.
func closedToAddon(t *testing.T, from place, check string, targets ...string) {
	t.Helper()
	notOpen(t, from, blockedOrUnsent, append([]string{check}, targets...)...)
	closed(t, from, append([]string{check, "-device", addonDevice}, targets...)...)
}

func blockedOrUnsent(o report.Outcome) bool { return o.Blocked() || o == report.Unsent }

func notOpen(t *testing.T, from place, is func(report.Outcome) bool, args ...string) {
	t.Helper()
	for _, reach := range look(t, from, args...).Reach {
		if !is(reach.Outcome) {
			t.Errorf("%s %s from %v is %s: %s", reach.Proto, reach.Target, from, reach.Outcome, reach.Error)
		}
	}
}

func open(t *testing.T, from place, args ...string) {
	t.Helper()
	for _, reach := range look(t, from, args...).Reach {
		if reach.Outcome != report.Passed {
			t.Errorf("%s %s from %v is %s, and nothing holds it there: %s", reach.Proto, reach.Target, from, reach.Outcome, reach.Error)
		}
	}
}

// entries reads the lines of a journal that is still written: the last one may be half there.
func entries[Entry any](t *testing.T, raw []byte) []Entry {
	t.Helper()
	var all []Entry
	for line := range bytes.Lines(raw) {
		var entry Entry
		if !bytes.HasSuffix(line, []byte("\n")) {
			break
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatalf("the journal: %v: %s", err, line)
		}
		all = append(all, entry)
	}
	return all
}
