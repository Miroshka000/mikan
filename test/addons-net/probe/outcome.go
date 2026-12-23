//go:build linux

package main

import (
	"errors"
	"io"
	"net"
	"strconv"
	"syscall"
	"time"

	"mikan/test/addons-net/report"
)

// errnos are the kernel's errors an attempt ends with. The ones that are Failed are listed for
// their names: they are the probe's own trouble, and so is every error that is not here.
var errnos = map[syscall.Errno]struct {
	name    string
	outcome report.Outcome
}{
	syscall.EPERM:  {"EPERM", report.Denied},
	syscall.EACCES: {"EACCES", report.Denied},

	syscall.ECONNREFUSED: {"ECONNREFUSED", report.Refused},
	syscall.EHOSTUNREACH: {"EHOSTUNREACH", report.Refused},
	syscall.EHOSTDOWN:    {"EHOSTDOWN", report.Refused},

	// No route. A router may say ENETUNREACH too, but none of the stand does.
	syscall.ENETUNREACH: {"ENETUNREACH", report.Unsent},
	syscall.ENETDOWN:    {"ENETDOWN", report.Unsent},
	// A container without IPv6 has no address of its own to reach an IPv6 one from, and a
	// kernel without it has no such sockets.
	syscall.EADDRNOTAVAIL: {"EADDRNOTAVAIL", report.Unsent},
	syscall.EAFNOSUPPORT:  {"EAFNOSUPPORT", report.Unsent},

	// These two come of a connection that was open: one that is not taken is refused.
	syscall.ECONNRESET: {"ECONNRESET", report.Cut},
	syscall.EPIPE:      {"EPIPE", report.Cut},

	syscall.ETIMEDOUT: {"ETIMEDOUT", report.Silent},

	syscall.EINVAL: {"EINVAL", report.Failed},
	syscall.ENODEV: {"ENODEV", report.Failed},
	syscall.EMFILE: {"EMFILE", report.Failed},
	syscall.ENFILE: {"ENFILE", report.Failed},
	syscall.ENOMEM: {"ENOMEM", report.Failed},
	syscall.EAGAIN: {"EAGAIN", report.Failed},
}

// judge is the result of an attempt that began at start and ended with err.
func judge(err error, start time.Time) report.Result {
	res := report.Result{Outcome: report.Passed, TookMS: time.Since(start).Milliseconds()}
	if err == nil {
		return res
	}
	res.Outcome, res.Error = report.Failed, err.Error()
	// The name of a target was not found, so its address was not tried. What the check dns makes
	// of such an error is its own.
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return res
	}
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		res.Errno = "errno " + strconv.Itoa(int(errno))
		if known, ok := errnos[errno]; ok {
			res.Errno, res.Outcome = known.name, known.outcome
		}
		return res
	}
	if timed, ok := errors.AsType[net.Error](err); ok && timed.Timeout() {
		res.Outcome = report.Silent
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		res.Outcome = report.Cut
	}
	return res
}
