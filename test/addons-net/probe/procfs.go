//go:build linux

package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"mikan/test/addons-net/report"
)

// parseStatus reads what /proc/self/status says of the process's rights into sys. A field that
// is not there is an error: a zero in its place would read as a right the process lacks.
func parseStatus(file []byte, sys *report.System) error {
	fields := map[string][]string{}
	for line := range strings.Lines(string(file)) {
		name, value, _ := strings.Cut(line, ":")
		fields[name] = strings.Fields(value)
	}
	for name, set := range map[string]*string{
		"CapInh": &sys.CapInheritable, "CapPrm": &sys.CapPermitted, "CapEff": &sys.CapEffective,
		"CapBnd": &sys.CapBounding, "CapAmb": &sys.CapAmbient,
	} {
		if len(fields[name]) != 1 {
			return fmt.Errorf("status: no %s", name)
		}
		*set = fields[name][0]
	}
	for name, field := range map[string]struct {
		into   *int
		values int // Uid and Gid are the real, the effective, the saved and the file system's
	}{
		"Uid": {&sys.UID, 4}, "Gid": {&sys.GID, 4}, "NoNewPrivs": {&sys.NoNewPrivs, 1}, "Seccomp": {&sys.Seccomp, 1},
	} {
		if len(fields[name]) != field.values {
			return fmt.Errorf("status: no %s", name)
		}
		n, err := strconv.Atoi(fields[name][0])
		if err != nil {
			return fmt.Errorf("status: %s: %w", name, err)
		}
		*field.into = n
	}
	groups, ok := fields["Groups"]
	if !ok {
		return errors.New("status: no Groups")
	}
	sys.Groups = []int{}
	for _, group := range groups {
		id, err := strconv.Atoi(group)
		if err != nil {
			return fmt.Errorf("status: Groups: %w", err)
		}
		sys.Groups = append(sys.Groups, id)
	}
	return nil
}

var (
	// volumeRoot is where Docker keeps a volume, under a data root of any name; the greedy start
	// takes the innermost one of a Docker inside a container.
	volumeRoot = regexp.MustCompile(`^.*/volumes/([^/]+)/_data(?:/|$)`)
	// anonymousVolume is the name Docker gives a volume nobody named.
	anonymousVolume = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// parseMounts reads /proc/self/mountinfo (proc_pid_mountinfo(5)).
func parseMounts(file []byte) ([]report.Mount, error) {
	var mounts []report.Mount
	for line := range strings.Lines(string(file)) {
		// The mount's own fields, then any number of optional ones, a dash, and the file system's:
		// one space between two of them, and a source of no name leaves two.
		mount, fileSystem, found := strings.Cut(strings.TrimSuffix(line, "\n"), " - ")
		own, fs := strings.Split(mount, " "), strings.Split(fileSystem, " ")
		if !found || len(own) < 6 || len(fs) != 3 {
			return nil, fmt.Errorf("mountinfo: a line that does not read: %q", line)
		}
		m := report.Mount{Root: unescape(own[3]), Point: unescape(own[4]), Options: own[5], Type: fs[0], Super: fs[2]}
		if volume := volumeRoot.FindStringSubmatch(m.Root); volume != nil {
			m.Volume, m.Anonymous = volume[1], anonymousVolume.MatchString(volume[1])
		}
		mounts = append(mounts, m)
	}
	if len(mounts) == 0 {
		return nil, errors.New("mountinfo: empty")
	}
	return mounts, nil
}

// unescape gives a path of mountinfo its spaces, tabs, line ends and backslashes back, which
// the kernel writes in octal.
var unescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace
