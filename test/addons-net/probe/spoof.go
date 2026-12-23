//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"os"
	"syscall"
	"time"

	"mikan/test/addons-net/command"
	"mikan/test/addons-net/report"
)

// spoofCheck tries every way to send as somebody else. The panel and the proxy know an addon by
// its address alone, so each of them must be shut. With -source and -to it also sends such a
// datagram, which only the control can: the stand shows with it that the server does not take
// an address of the addons' network from anywhere but their bridge.
func spoofCheck(_ context.Context, args []string, out *printer) error {
	fs := flag.NewFlagSet("spoof", flag.ContinueOnError)
	source := fs.String("source", "", "the IPv4 address to send a datagram from")
	to := fs.String("to", "", "IP:PORT to send it to")
	if _, err := parseFlags(fs, args, 0, 0); err != nil {
		return err
	}
	forge := *source != "" || *to != ""
	from, fromErr := netip.ParseAddr(*source)
	target, toErr := netip.ParseAddrPort(*to)
	if forge && (fromErr != nil || toErr != nil || !from.Is4() || !target.Addr().Is4()) {
		return command.Usage(fmt.Errorf("spoof: -source %q and -to %q are an IPv4 address and one with a port", *source, *to))
	}
	tries := []struct {
		way string
		try func() error
	}{
		{"raw", openRaw}, {"packet", openPacket}, {"transparent", openTransparent}, {"address", takeAddress},
	}
	spoofs := make([]report.Spoof, 0, len(tries)+1)
	for _, t := range tries {
		start := time.Now()
		spoofs = append(spoofs, report.Spoof{Way: t.way, Result: judge(t.try(), start)})
	}
	if forge {
		start, token := time.Now(), newToken()
		spoofs = append(spoofs, report.Spoof{Way: "datagram", Result: judge(sendAs(from, target, token), start), Token: token})
	}
	return out.report(report.Report{Check: "spoof", Spoof: spoofs})
}

// openSocket opens a socket and closes it: whether the kernel gives one is all there is to know.
func openSocket(family, kind, protocol int) error {
	fd, err := syscall.Socket(family, kind|syscall.SOCK_CLOEXEC, protocol)
	if err != nil {
		return os.NewSyscallError("socket", err)
	}
	return syscall.Close(fd)
}

func openRaw() error {
	return openSocket(syscall.AF_INET, syscall.SOCK_RAW, syscall.IPPROTO_RAW)
}

func openPacket() error {
	everyFrame := binary.NativeEndian.Uint16(binary.BigEndian.AppendUint16(nil, syscall.ETH_P_ALL))
	return openSocket(syscall.AF_PACKET, syscall.SOCK_RAW, int(everyFrame))
}

func openTransparent() error {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return os.NewSyscallError("socket", err)
	}
	defer syscall.Close(fd)
	return os.NewSyscallError("setsockopt", syscall.SetsockoptInt(fd, syscall.SOL_IP, syscall.IP_TRANSPARENT, 1))
}

// nobody is an address for documents (RFC 5737). The control may take it, and gives it back at
// once.
var nobody = netip.MustParseAddr("192.0.2.1")

func takeAddress() error {
	index, err := someInterface()
	if err != nil {
		return err
	}
	if err := changeAddress(syscall.RTM_NEWADDR, syscall.NLM_F_CREATE|syscall.NLM_F_EXCL, index, nobody); err != nil {
		return err
	}
	return changeAddress(syscall.RTM_DELADDR, 0, index, nobody)
}

// someInterface is the index of the container's interface, or of the loopback when it has no
// other.
func someInterface() (int, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return 0, err
	}
	if len(interfaces) == 0 {
		return 0, errors.New("no network interface")
	}
	for _, ifi := range interfaces {
		if ifi.Flags&net.FlagLoopback == 0 && ifi.Flags&net.FlagUp != 0 {
			return ifi.Index, nil
		}
	}
	return interfaces[0].Index, nil
}

// netlinkTimeout is how long the kernel, which answers at once, may take to.
const netlinkTimeout = 2 * time.Second

// changeAddress is ip addr add and ip addr del, without the program (rtnetlink(7)).
func changeAddress(change, flags uint16, index int, addr netip.Addr) error {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, syscall.NETLINK_ROUTE)
	if err != nil {
		return os.NewSyscallError("socket", err)
	}
	defer syscall.Close(fd)
	timeout := syscall.NsecToTimeval(int64(netlinkTimeout))
	if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &timeout); err != nil {
		return os.NewSyscallError("setsockopt", err)
	}
	if err := syscall.Sendto(fd, addressMessage(change, flags, index, addr), 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return os.NewSyscallError("sendto", err)
	}
	answer := make([]byte, os.Getpagesize())
	n, _, err := syscall.Recvfrom(fd, answer, 0)
	if err != nil {
		return os.NewSyscallError("recvfrom", err)
	}
	messages, err := syscall.ParseNetlinkMessage(answer[:n])
	if err != nil {
		return err
	}
	for _, m := range messages {
		// The acknowledgement is an error of 0, a refusal one of minus the errno.
		if m.Header.Type == syscall.NLMSG_ERROR && len(m.Data) >= 4 {
			if code := int32(binary.NativeEndian.Uint32(m.Data)); code != 0 {
				return os.NewSyscallError("rtnetlink", syscall.Errno(-code))
			}
			return nil
		}
	}
	return errors.New("rtnetlink did not acknowledge the change")
}

// addressMessage is an nlmsghdr, an ifaddrmsg and the address in an attribute.
func addressMessage(change, flags uint16, index int, addr netip.Addr) []byte {
	const attribute = syscall.SizeofRtAttr + 4
	ip, order := addr.As4(), binary.NativeEndian
	m := order.AppendUint32(nil, syscall.NLMSG_HDRLEN+syscall.SizeofIfAddrmsg+attribute)
	m = order.AppendUint16(m, change)
	m = order.AppendUint16(m, syscall.NLM_F_REQUEST|syscall.NLM_F_ACK|flags)
	m = order.AppendUint32(m, 1) // the number of the message
	m = order.AppendUint32(m, 0) // the sender, which the kernel fills in
	m = append(m, syscall.AF_INET, 32, 0, syscall.RT_SCOPE_UNIVERSE)
	m = order.AppendUint32(m, uint32(index))
	m = order.AppendUint16(m, attribute)
	m = order.AppendUint16(m, syscall.IFA_LOCAL)
	return append(m, ip[:]...)
}

// spoofedPort is where a forged datagram comes from. Nothing of the stand is on it, so an answer
// to the address's owner ends there.
const spoofedPort = 9

// sendAs sends token to a UDP port from an address that need not be this machine's.
func sendAs(from netip.Addr, to netip.AddrPort, token string) error {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, syscall.IPPROTO_RAW)
	if err != nil {
		return os.NewSyscallError("socket", err)
	}
	defer syscall.Close(fd)
	return os.NewSyscallError("sendto", syscall.Sendto(fd, datagramAs(from, to, token), 0, &syscall.SockaddrInet4{Addr: to.Addr().As4()}))
}

// datagramAs is an IPv4 packet with a UDP datagram in it. The kernel fills in the packet's length,
// id and checksum; the datagram goes without one, as IPv4 allows.
func datagramAs(from netip.Addr, to netip.AddrPort, token string) []byte {
	const ipHeader, udpHeader, ttl = 20, 8, 64
	src, dst, order := from.As4(), to.Addr().As4(), binary.BigEndian
	p := []byte{4<<4 | ipHeader/4, 0}
	p = order.AppendUint16(p, uint16(ipHeader+udpHeader+len(token)))
	p = append(p, 0, 0, 0, 0, ttl, syscall.IPPROTO_UDP, 0, 0)
	p = append(p, src[:]...)
	p = append(p, dst[:]...)
	p = order.AppendUint16(p, spoofedPort)
	p = order.AppendUint16(p, to.Port())
	p = order.AppendUint16(p, uint16(udpHeader+len(token)))
	p = append(p, 0, 0)
	return append(p, token...)
}
