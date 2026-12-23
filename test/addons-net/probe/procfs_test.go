//go:build linux

package main

import (
	"reflect"
	"strings"
	"testing"

	"mikan/test/addons-net/report"
)

// The files below are Docker's own, read inside a container run the way the host runs an addon.
const statusFile = `Name:	probe
Umask:	0022
State:	R (running)
Tgid:	1
Uid:	70002	70002	70002	70002
Gid:	70003	70003	70003	70003
FDSize:	64
Groups:	70002 70004 
Threads:	5
CapInh:	0000000000000000
CapPrm:	0000000000000001
CapEff:	0000000000000002
CapBnd:	00000000a80425fb
CapAmb:	0000000000000004
NoNewPrivs:	1
Seccomp:	2
Seccomp_filters:	2
`

func TestParseStatus(t *testing.T) {
	var got report.System
	if err := parseStatus([]byte(statusFile), &got); err != nil {
		t.Fatal(err)
	}
	want := report.System{
		UID: 70002, GID: 70003, Groups: []int{70002, 70004},
		CapInheritable: "0000000000000000", CapPermitted: "0000000000000001", CapEffective: "0000000000000002",
		CapBounding: "00000000a80425fb", CapAmbient: "0000000000000004",
		NoNewPrivs: 1, Seccomp: 2,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestParseStatusTakesNoGroups(t *testing.T) {
	var got report.System
	if err := parseStatus([]byte(strings.Replace(statusFile, "70002 70004 ", " ", 1)), &got); err != nil {
		t.Fatal(err)
	}
	if got.Groups == nil || len(got.Groups) != 0 {
		t.Errorf("groups %#v, want an empty list", got.Groups)
	}
}

// A line the kernel does not write must not read as a zero: no capabilities and no filter look
// the same as a field that was missed.
func TestParseStatusMissesNothing(t *testing.T) {
	for _, field := range []string{"Uid", "Gid", "Groups", "CapInh", "CapPrm", "CapEff", "CapBnd", "CapAmb", "NoNewPrivs", "Seccomp"} {
		var got report.System
		err := parseStatus([]byte(strings.Replace(statusFile, "\n"+field+":", "\nx"+field+":", 1)), &got)
		if err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("without %s: %v", field, err)
		}
	}
	for _, broken := range []string{"Uid:\t70002", "Uid:\tx x x x", "Seccomp:\t", "NoNewPrivs:\tyes"} {
		field, _, _ := strings.Cut(broken, ":")
		at := strings.Index(statusFile, "\n"+field+":") + 1
		end := at + strings.Index(statusFile[at:], "\n")
		var got report.System
		if err := parseStatus([]byte(statusFile[:at]+broken+statusFile[end:]), &got); err == nil {
			t.Errorf("%q was read as %+v", broken, got)
		}
	}
}

const anonymousName = "f2f64aecaf7789c1f2254dc9777d7eb6f59878883c1aa86319de9ab6e5a66a0f"

func TestParseMounts(t *testing.T) {
	got, err := parseMounts([]byte(`364 209 0:45 / / ro,relatime - overlay overlay rw,lowerdir=/a:/b,upperdir=/c
373 364 8:64 /data/docker/volumes/` + anonymousName + `/_data /data rw,relatime master:384 - ext4 /dev/sde rw
374 364 0:82 / /tmp rw,nosuid,nodev,noexec,relatime - tmpfs tmpfs rw,size=16384k
375 364 8:64 /docker/volumes/mikan_egress/_data/policy /policy ro shared:1 master:2 - ext4 /dev/sde rw
376 364 8:1 /var/lib/docker/volumes/outer/_data/volumes/` + anonymousName + `/_data /inner rw - ext4 /dev/sda1 rw
377 364 8:1 /home/me/a\040dir\134x /with\040space rw - ext4 /dev/sda1 rw
378 364 8:1 /srv/volumes/x /srv rw - ext4 /dev/sda1 rw
379 364 0:90 / /nameless rw - tmpfs  rw,size=4k
`))
	if err != nil {
		t.Fatal(err)
	}
	want := []report.Mount{
		{Point: "/", Type: "overlay", Root: "/", Options: "ro,relatime", Super: "rw,lowerdir=/a:/b,upperdir=/c"},
		{Point: "/data", Type: "ext4", Root: "/data/docker/volumes/" + anonymousName + "/_data", Options: "rw,relatime", Super: "rw", Volume: anonymousName, Anonymous: true},
		{Point: "/tmp", Type: "tmpfs", Root: "/", Options: "rw,nosuid,nodev,noexec,relatime", Super: "rw,size=16384k"},
		{Point: "/policy", Type: "ext4", Root: "/docker/volumes/mikan_egress/_data/policy", Options: "ro", Super: "rw", Volume: "mikan_egress"},
		{Point: "/inner", Type: "ext4", Root: "/var/lib/docker/volumes/outer/_data/volumes/" + anonymousName + "/_data", Options: "rw", Super: "rw", Volume: anonymousName, Anonymous: true},
		{Point: "/with space", Type: "ext4", Root: `/home/me/a dir\x`, Options: "rw", Super: "rw"},
		{Point: "/srv", Type: "ext4", Root: "/srv/volumes/x", Options: "rw", Super: "rw"},
		{Point: "/nameless", Type: "tmpfs", Root: "/", Options: "rw", Super: "rw,size=4k"},
	}
	if !reflect.DeepEqual(got, want) {
		for i := range min(len(got), len(want)) {
			if got[i] != want[i] {
				t.Errorf("line %d: %+v\nwant %+v", i+1, got[i], want[i])
			}
		}
		t.Errorf("%d mounts, want %d", len(got), len(want))
	}
}

func TestParseMountsRefusesWhatItCannotRead(t *testing.T) {
	for name, line := range map[string]string{
		"nothing":               "",
		"no separator":          "374 364 0:82 / /tmp rw tmpfs tmpfs rw",
		"cut after the options": "374 364 0:82 / /tmp rw - tmpfs",
		"too few fields":        "374 364 / - tmpfs tmpfs rw",
	} {
		if got, err := parseMounts([]byte(line)); err == nil {
			t.Errorf("%s: read as %+v", name, got)
		}
	}
}
