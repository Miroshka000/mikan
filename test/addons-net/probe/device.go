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

// sendPing sends an echo request. Package icmp keeps its socket to itself, so the interface, by its
// index or 0 for none, goes along with the message, which is the same to the kernel.
func sendPing(conn *icmp.PacketConn, message []byte, target netip.Addr, index int) error {
	to := net.UDPAddrFromAddrPort(netip.AddrPortFrom(target, 0))
	var err error
	switch {
	case index == 0:
		_, err = conn.WriteTo(message, to)
	case target.Is4():
		_, err = conn.IPv4PacketConn().WriteTo(message, &ipv4.ControlMessage{IfIndex: index}, to)
	default:
		_, err = conn.IPv6PacketConn().WriteTo(message, &ipv6.ControlMessage{IfIndex: index}, to)
	}
	return err
}

// index is the interface's among the machine's, 0 when none is named.
func (d device) index() (int, error) {
	if d == "" {
		return 0, nil
	}
	ifi, err := d.named()
	return ifi.Index, err
}

// networks are the addresses of the interface, each with its network, and those of the machine when
// none is named: what goes out of one interface with an address of another gets no answer back.
func (d device) networks() ([]netip.Prefix, error) {
	if d == "" {
		return ownNetworks()
	}
	ifi, err := d.named()
	if err != nil {
		return nil, err
	}
	addrs, err := ifi.Addrs()
	if err != nil {
		return nil, err
	}
	return prefixes(addrs)
}

// named is the interface, or the kernel's error for a socket bound to one that is not there.
func (d device) named() (net.Interface, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return net.Interface{}, err
	}
	for _, ifi := range interfaces {
		if ifi.Name == string(d) {
			return ifi, nil
		}
	}
	return net.Interface{}, os.NewSyscallError("setsockopt", syscall.ENODEV)
}
