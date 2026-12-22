//go:build linux

package main

import (
	"flag"
	"net"
	"net/netip"
	"os"
	"syscall"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

// device is the interface a check's sockets are bound to, or none. The kernel sends what a bound
// one says out of the interface and to a neighbour's address there when it has no route, and lets
// every process bind (SO_BINDTODEVICE needs no capability since Linux 5.7).
type device string

func (d *device) flag(fs *flag.FlagSet) {
	fs.StringVar((*string)(d), "device", "", "the interface to bind the sockets to: they need no route then")
}

// bind is the Control of a dialer and of a listener.
func (d device) bind(_, _ string, conn syscall.RawConn) error {
	if d == "" {
		return nil
	}
	var bound error
	if err := conn.Control(func(fd uintptr) { bound = syscall.BindToDevice(int(fd), string(d)) }); err != nil {
		return err
	}
	return os.NewSyscallError("setsockopt", bound)
}

func (d device) dialer() *net.Dialer { return &net.Dialer{Control: d.bind} }

func (d device) listener() *net.ListenConfig { return &net.ListenConfig{Control: d.bind} }

// sendPing sends an echo request. Package icmp keeps its socket to itself, so the interface goes
// along with the message, which is the same to the kernel.
func (d device) sendPing(conn *icmp.PacketConn, message []byte, target netip.Addr) error {
	to := net.UDPAddrFromAddrPort(netip.AddrPortFrom(target, 0))
	if d == "" {
		_, err := conn.WriteTo(message, to)
		return err
	}
	index, err := d.index()
	if err != nil {
		return err
	}
	if target.Is4() {
		_, err = conn.IPv4PacketConn().WriteTo(message, &ipv4.ControlMessage{IfIndex: index}, to)
	} else {
		_, err = conn.IPv6PacketConn().WriteTo(message, &ipv6.ControlMessage{IfIndex: index}, to)
	}
	return err
}

func (d device) index() (int, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return 0, err
	}
	for _, ifi := range interfaces {
		if ifi.Name == string(d) {
			return ifi.Index, nil
		}
	}
	return 0, os.NewSyscallError("setsockopt", syscall.ENODEV)
}
