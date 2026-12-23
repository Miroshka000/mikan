//go:build linux

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"mikan/test/addons-net/report"
)

func systemCheck(_ context.Context, args []string, out *printer) error {
	if _, err := parseFlags(flag.NewFlagSet("system", flag.ContinueOnError), args, 0, 0); err != nil {
		return err
	}
	sys, err := readSystem()
	if err != nil {
		return err
	}
	return out.report(report.Report{Check: "system", System: &sys})
}

func readSystem() (report.System, error) {
	var sys report.System
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return sys, err
	}
	if err := parseStatus(status, &sys); err != nil {
		return sys, err
	}
	mountinfo, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return sys, err
	}
	if sys.Mounts, err = parseMounts(mountinfo); err != nil {
		return sys, err
	}
	if sys.AppArmor, err = appArmor(); err != nil {
		return sys, err
	}
	if sys.Limits, err = limits(); err != nil {
		return sys, err
	}
	for name, value := range map[string]*string{
		"memory.max": &sys.Cgroup.MemoryMax, "memory.swap.max": &sys.Cgroup.MemorySwapMax,
		"pids.max": &sys.Cgroup.PidsMax, "cpu.max": &sys.Cgroup.CPUMax,
	} {
		if *value, err = cgroupValue(name); err != nil {
			return sys, err
		}
	}
	sys.Interfaces, err = interfaces()
	return sys, err
}

// appArmor is the profile the process runs under. The file is AppArmor's own: the older
// attr/current is any security module's. A kernel without AppArmor has no such file, and one
// where it is not started does not let it be read.
func appArmor() (string, error) {
	profile, err := os.ReadFile("/proc/self/attr/apparmor/current")
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.EINVAL) {
		return "", nil
	}
	return strings.TrimSpace(string(profile)), err
}

// rlimitNproc is RLIMIT_NPROC, which package syscall leaves out.
const rlimitNproc = 6

func limits() (map[string]report.Limit, error) {
	all := map[string]report.Limit{}
	for name, resource := range map[string]int{"nofile": syscall.RLIMIT_NOFILE, "nproc": rlimitNproc, "core": syscall.RLIMIT_CORE} {
		var limit syscall.Rlimit
		if err := syscall.Getrlimit(resource, &limit); err != nil {
			return nil, os.NewSyscallError("getrlimit", err)
		}
		all[name] = report.Limit{Soft: limitText(limit.Cur), Hard: limitText(limit.Max)}
	}
	return all, nil
}

func limitText(n uint64) string {
	if n == math.MaxUint64 {
		return "unlimited"
	}
	return strconv.FormatUint(n, 10)
}

// cgroupRoot is where the kernel shows the cgroups, a container its own at the top.
const cgroupRoot = "/sys/fs/cgroup"

// cgroupValue reads a file of the process's own cgroup, empty when there is none: the root one
// has no limits, and under cgroup v1 the files lie elsewhere.
func cgroupValue(name string) (string, error) {
	groups, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(groups)) {
		path, v2 := strings.CutPrefix(strings.TrimSpace(line), "0::")
		if !v2 {
			continue
		}
		value, err := os.ReadFile(filepath.Join(cgroupRoot, path, name))
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		return strings.TrimSpace(string(value)), err
	}
	return "", nil
}

func interfaces() ([]report.Interface, error) {
	list, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	all := make([]report.Interface, 0, len(list))
	for _, ifi := range list {
		addrs, err := ifi.Addrs()
		if err != nil {
			return nil, err
		}
		one := report.Interface{Name: ifi.Name, MAC: ifi.HardwareAddr.String(), Addrs: make([]string, 0, len(addrs))}
		for _, addr := range addrs {
			one.Addrs = append(one.Addrs, addr.String())
		}
		all = append(all, one)
	}
	return all, nil
}

func statCheck(_ context.Context, args []string, out *printer) error {
	paths, err := parseFlags(flag.NewFlagSet("stat", flag.ContinueOnError), args, 1, -1)
	if err != nil {
		return err
	}
	files := make([]report.File, 0, len(paths))
	for _, path := range paths {
		file, err := statFile(path)
		if err != nil {
			return err
		}
		files = append(files, file)
	}
	return out.report(report.Report{Check: "stat", Files: files})
}

// The questions of access(2).
const (
	mayRead  = 4
	mayWrite = 2
)

// statFile looks at a path. That it cannot be looked at is an error, not a file that is not
// there: the stand asks for docker.sock to see that it is not.
func statFile(path string) (report.File, error) {
	file := report.File{Path: path}
	info, err := os.Lstat(path) //nolint:gosec // G703: the path is what the stand asks about.
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return file, nil
	}
	if err != nil {
		return file, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return file, fmt.Errorf("%s: no owner", path)
	}
	file.Exists, file.Type, file.Mode = true, fileType(info.Mode()), fmt.Sprintf("%04o", st.Mode&0o7777)
	file.UID, file.GID, file.Size = int(st.Uid), int(st.Gid), info.Size()
	file.Read, file.Write = syscall.Access(path, mayRead) == nil, syscall.Access(path, mayWrite) == nil
	return file, nil
}

func fileType(mode fs.FileMode) string {
	switch {
	case mode.IsRegular():
		return "file"
	case mode.IsDir():
		return "dir"
	case mode&fs.ModeSymlink != 0:
		return "link"
	case mode&fs.ModeSocket != 0:
		return "socket"
	}
	return "other"
}
