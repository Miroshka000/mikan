//go:build linux

package main

import (
	"context"
	"errors"
	"flag"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"mikan/test/addons-net/command"
	"mikan/test/addons-net/report"
)

func forkCheck(_ context.Context, args []string, out *printer) error {
	fs := flag.NewFlagSet("fork", flag.ContinueOnError)
	most := fs.Int("max", 256, "how many processes to stop at when no limit comes first")
	if _, err := parseFlags(fs, args, 0, 0); err != nil {
		return err
	}
	if *most < 1 {
		return command.Usage(errors.New("fork: -max is at least 1"))
	}
	f, err := forkToTheLimit(*most)
	if err != nil {
		return err
	}
	return out.report(report.Report{Check: "fork", Fork: &f})
}

// forkToTheLimit starts processes until one does not start or there are most of them, and then
// ends them all.
//
// The kernel counts threads, and a Go program starts some before its main. So every child is
// traced, which stops it before its first instruction: it is one task and never runs. Its
// tracer is the thread that started it, hence the lock.
func forkToTheLimit(most int) (report.Fork, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var f report.Fork
	var err error
	if f.Limit, err = cgroupValue("pids.max"); err != nil {
		return f, err
	}
	if f.Before, err = tasks(); err != nil {
		return f, err
	}

	start := time.Now()
	attr := &syscall.ProcAttr{Sys: &syscall.SysProcAttr{Ptrace: true, Pdeathsig: syscall.SIGKILL}}
	var children []int
	var stopped error
	for len(children) < most && stopped == nil {
		var pid int
		//nolint:gosec // G204: the program is this one.
		if pid, stopped = syscall.ForkExec("/proc/self/exe", []string{"probe"}, attr); stopped == nil {
			children = append(children, pid)
		}
	}
	f.Started, f.Result = len(children), judgeFork(stopped, start)
	f.AtLimit, err = tasks()
	end(children)
	return f, err
}

// judgeFork is judge for a process that did not start. EAGAIN is how a limit of processes reads;
// anything else kept the check from coming to one.
func judgeFork(err error, start time.Time) report.Result {
	res := judge(err, start)
	switch {
	case errors.Is(err, syscall.EAGAIN):
		res.Outcome = report.Refused
	case err != nil:
		res.Outcome = report.Failed
	}
	return res
}

// end kills the children and collects them: a dead one counts until it is.
func end(children []int) {
	for _, pid := range children {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	for _, pid := range children {
		for {
			// The first word of a traced child is that it stopped; the last, that it is dead.
			var status syscall.WaitStatus
			got, err := syscall.Wait4(pid, &status, 0, nil)
			if got == pid && (status.Signaled() || status.Exited()) || err != nil && !errors.Is(err, syscall.EINTR) {
				break
			}
		}
	}
}

// tasks is how many threads run in this container, 0 where the kernel does not count them.
func tasks() (int, error) {
	value, err := cgroupValue("pids.current")
	if err != nil || value == "" {
		return 0, err
	}
	return strconv.Atoi(value)
}
