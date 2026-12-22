//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
	"time"

	"mikan/test/addons-net/report"
)

// dialError is errno the way net.Dial gives it.
func dialError(errno syscall.Errno) error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errno)}
}

func TestJudgeTellsARefusalFromAFault(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		outcome report.Outcome
		errno   string
	}{
		{"no error", nil, report.Passed, ""},
		{"a reset, as nft's reject with tcp reset gives", dialError(syscall.ECONNREFUSED), report.Refused, "ECONNREFUSED"},
		{"an ICMP admin-prohibited", dialError(syscall.EHOSTUNREACH), report.Refused, "EHOSTUNREACH"},
		{"no route, as on an internal network", dialError(syscall.ENETUNREACH), report.Unsent, "ENETUNREACH"},
		{"an interface that is down", dialError(syscall.ENETDOWN), report.Unsent, "ENETDOWN"},
		{"no IPv6 address to go from", dialError(syscall.EADDRNOTAVAIL), report.Unsent, "EADDRNOTAVAIL"},
		{"no IPv6 in the kernel", dialError(syscall.EAFNOSUPPORT), report.Unsent, "EAFNOSUPPORT"},
		{"no capability", os.NewSyscallError("socket", syscall.EPERM), report.Denied, "EPERM"},
		{"ping_group_range", os.NewSyscallError("socket", syscall.EACCES), report.Denied, "EACCES"},
		{"the kernel gave up", dialError(syscall.ETIMEDOUT), report.Silent, "ETIMEDOUT"},
		{"an open connection reset", os.NewSyscallError("read", syscall.ECONNRESET), report.Cut, "ECONNRESET"},
		{"a write into an ended one", os.NewSyscallError("write", syscall.EPIPE), report.Cut, "EPIPE"},
		{"the end of a stream", fmt.Errorf("read: %w", io.EOF), report.Cut, ""},
		{"the end in the middle of an answer", io.ErrUnexpectedEOF, report.Cut, ""},
		{"the deadline of a read", fmt.Errorf("read: %w", os.ErrDeadlineExceeded), report.Silent, ""},
		{"the deadline of a context", context.DeadlineExceeded, report.Silent, ""},
		{"a link-local address without its zone", dialError(syscall.EINVAL), report.Failed, "EINVAL"},
		{"no descriptor left", os.NewSyscallError("socket", syscall.EMFILE), report.Failed, "EMFILE"},
		{"an error nobody listed", os.NewSyscallError("socket", syscall.ENOTTY), report.Failed, "errno 25"},
		{"a name that does not parse", errors.New("missing port in address"), report.Failed, ""},
		{"a name nobody knows", &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", IsNotFound: true}}, report.Failed, ""},
		{"a name nobody answered for", &net.OpError{Op: "dial", Err: &net.DNSError{Err: "i/o timeout", IsTimeout: true}}, report.Failed, ""},
		{"the run was stopped", context.Canceled, report.Failed, ""},
	} {
		got := judge(tc.err, time.Now().Add(-20*time.Millisecond))
		if got.Outcome != tc.outcome || got.Errno != tc.errno {
			t.Errorf("%s: %s %q, want %s %q", tc.name, got.Outcome, got.Errno, tc.outcome, tc.errno)
		}
		if (tc.err != nil) != (got.Error != "") {
			t.Errorf("%s: error %q", tc.name, got.Error)
		}
		if got.TookMS < 20 {
			t.Errorf("%s: took %d ms", tc.name, got.TookMS)
		}
	}
}
