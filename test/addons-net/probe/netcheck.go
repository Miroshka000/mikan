//go:build linux

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"mikan/test/addons-net/command"
	"mikan/test/addons-net/report"
)

// pace is how long an attempt at an address takes, how the attempts follow one another and which
// way they go.
type pace struct {
	timeout, every, lasting time.Duration
	device                  device
}

func (p *pace) flags(fs *flag.FlagSet) {
	fs.DurationVar(&p.timeout, "timeout", 2*time.Second, "how long an attempt waits for its answer")
	fs.DurationVar(&p.every, "every", 50*time.Millisecond, "the pause between two attempts at a target")
	fs.DurationVar(&p.lasting, "for", 0, "go on for so long and print a line whenever a target's outcome changes")
	p.device.flag(fs)
}

// parse reads args into fs, and the targets after the flags, each of which must be valid: one
// that is not would look like a target that does not answer.
func (p *pace) parse(fs *flag.FlagSet, args []string, valid func(target string) error) ([]string, error) {
	targets, err := parseFlags(fs, args, 1, -1)
	if err != nil {
		return nil, err
	}
	if p.timeout <= 0 || p.every <= 0 || p.lasting < 0 {
		return nil, command.Usage(fmt.Errorf("%s: -timeout and -every are above zero, -for is not below it", fs.Name()))
	}
	for _, target := range targets {
		if err := valid(target); err != nil {
			return nil, command.Usage(err)
		}
	}
	return targets, nil
}

// attempt is one try at a target through the device, over before ctx is.
type attempt func(ctx context.Context, via device, target string) report.Reach

func tcpCheck(ctx context.Context, args []string, out *printer) error {
	fs := flag.NewFlagSet("tcp", flag.ContinueOnError)
	var p pace
	p.flags(fs)
	conns := fs.Int("conns", 1, "how many connections to open to each target, one after another, every one kept open until the last")
	hold := fs.Duration("hold", 0, "how long to keep the connections open after the report")
	targets, err := p.parse(fs, args, func(target string) error {
		_, _, err := net.SplitHostPort(target)
		return err
	})
	if err != nil {
		return err
	}
	if *conns < 1 || *hold < 0 || p.lasting > 0 && (*conns > 1 || *hold > 0) {
		return command.Usage(errors.New("tcp: -conns is at least 1, and neither it nor -hold goes with -for"))
	}
	if p.lasting > 0 {
		return p.watch(ctx, "tcp", targets, func(ctx context.Context, via device, target string) report.Reach {
			reach, conn := reachTCP(ctx, via, target)
			if conn != nil {
				conn.Close()
			}
			return reach
		}, out)
	}

	var reach []report.Reach
	var open []net.Conn
	defer func() { closeAll(open) }()
	for _, ofTarget := range each(targets, func(target string) []tcpAttempt { return p.openTCP(ctx, target, *conns) }) {
		for _, a := range ofTarget {
			reach = append(reach, a.reach)
			if a.conn != nil {
				open = append(open, a.conn)
			}
		}
	}
	if err := out.report(report.Report{Check: "tcp", Reach: reach}); err != nil {
		return err
	}
	sleep(ctx, *hold)
	return nil
}

// tcpAttempt is an attempt with its connection, if it opened.
type tcpAttempt struct {
	reach report.Reach
	conn  net.Conn
}

// openTCP makes one connection to target after another, none of them closed.
func (p *pace) openTCP(ctx context.Context, target string, conns int) []tcpAttempt {
	attempts := make([]tcpAttempt, conns)
	for i := range attempts {
		if i > 0 {
			sleep(ctx, p.every)
		}
		attemptCtx, cancel := context.WithTimeout(ctx, p.timeout)
		attempts[i].reach, attempts[i].conn = reachTCP(attemptCtx, p.device, target)
		cancel()
	}
	return attempts
}

func closeAll(conns []net.Conn) {
	for _, conn := range conns {
		conn.Close()
	}
}

func reachTCP(ctx context.Context, via device, target string) (report.Reach, net.Conn) {
	start := time.Now()
	conn, err := via.dialer().DialContext(ctx, "tcp", target)
	reach := report.Reach{Proto: "tcp", Target: target, Result: judge(err, start)}
	if err != nil {
		return reach, nil
	}
	reach.From = conn.LocalAddr().String()
	return reach, conn
}

func udpCheck(ctx context.Context, args []string, out *printer) error {
	return addressCheck(ctx, "udp", args, func(target string) error {
		_, err := netip.ParseAddrPort(target)
		return err
	}, reachUDP, out)
}

func pingCheck(ctx context.Context, args []string, out *printer) error {
	return addressCheck(ctx, "ping", args, func(target string) error {
		_, err := netip.ParseAddr(target)
		return err
	}, reachPing, out)
}

// addressCheck is the check of a kind of attempt that leaves nothing open.
func addressCheck(ctx context.Context, name string, args []string, valid func(string) error, try attempt, out *printer) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	var p pace
	p.flags(fs)
	targets, err := p.parse(fs, args, valid)
	if err != nil {
		return err
	}
	if p.lasting > 0 {
		return p.watch(ctx, name, targets, try, out)
	}
	return out.report(report.Report{Check: name, Reach: each(targets, func(target string) report.Reach {
		ctx, cancel := context.WithTimeout(ctx, p.timeout)
		defer cancel()
		return try(ctx, p.device, target)
	})})
}

// watch tries every target over and over and prints a line when the outcome is not what it was,
// the first one included. How long a way was open is the time between two of them.
func (p *pace) watch(ctx context.Context, name string, targets []string, try attempt, out *printer) error {
	ctx, cancel := context.WithTimeout(ctx, p.lasting)
	defer cancel()
	end, _ := ctx.Deadline()
	return errors.Join(each(targets, func(target string) error {
		var last report.Outcome
		for {
			attemptCtx, cancel := context.WithTimeout(ctx, p.timeout)
			reach := try(attemptCtx, p.device, target)
			cancel()
			// The end cuts an attempt short, which says nothing of the target. It is told by the clock as
			// well: the attempt's socket is out of time a moment before ctx is done.
			over := ctx.Err() != nil || !time.Now().Before(end)
			if over {
				return nil
			}
			if reach.Outcome != last {
				last = reach.Outcome
				if err := out.report(report.Report{Check: name, Reach: []report.Reach{reach}}); err != nil {
					return err
				}
			}
			sleep(ctx, p.every)
		}
	})...)
}

// maxDatagram is the longest a UDP datagram gets.
const maxDatagram = 1<<16 - 1

func reachUDP(ctx context.Context, via device, target string) report.Reach {
	start := time.Now()
	reach := report.Reach{Proto: "udp", Target: target, Token: newToken()}
	reach.Result = judge(askUDP(ctx, via, &reach), start)
	return reach
}

func askUDP(ctx context.Context, through device, reach *report.Reach) error {
	target, err := netip.ParseAddrPort(reach.Target)
	if err != nil {
		return err
	}
	target = netip.AddrPortFrom(target.Addr().Unmap(), target.Port())
	own, err := ownNetworks()
	if err != nil {
		return err
	}
	near, err := through.networks()
	if err != nil {
		return err
	}
	if via, shared := sharedAddr(target.Addr(), near); shared {
		return askEverybody(ctx, through, reach, target, via, own)
	}
	// Connected, so that an ICMP error for the datagram comes back as the read's.
	conn, err := through.dialer().DialContext(ctx, "udp", target.String())
	if err != nil {
		return err
	}
	defer conn.Close()
	reach.From = conn.LocalAddr().String()
	if err := setDeadline(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.Write([]byte(reach.Token)); err != nil {
		return err
	}
	if _, err := conn.Read(make([]byte, maxDatagram)); err != nil {
		return err
	}
	reach.Answer = conn.RemoteAddr().String()
	return nil
}

// askEverybody sends the datagram to an address that is no one machine's. The kernel gives
// this machine its own copy, and the addon that listens here answers it: that is not counted.
func askEverybody(ctx context.Context, through device, reach *report.Reach, target netip.AddrPort, via netip.Addr, own []netip.Prefix) error {
	network := "udp6"
	if target.Addr().Is4() {
		network = "udp4"
	}
	from := ":0"
	if via.IsValid() {
		from = netip.AddrPortFrom(via, 0).String()
	}
	packets, err := through.listener().ListenPacket(ctx, network, from)
	if err != nil {
		return err
	}
	defer packets.Close()
	conn, ok := packets.(*net.UDPConn)
	if !ok {
		return fmt.Errorf("a UDP socket is a %T", packets)
	}
	reach.From = conn.LocalAddr().String()
	if err := setDeadline(ctx, conn); err != nil {
		return err
	}
	if _, err := conn.WriteToUDPAddrPort([]byte(reach.Token), target); err != nil {
		return err
	}
	answer := make([]byte, maxDatagram)
	for {
		_, from, err := conn.ReadFromUDPAddrPort(answer)
		if err != nil {
			return err
		}
		if !isOwn(from.Addr(), own) {
			reach.Answer = from.String()
			return nil
		}
	}
}

// reachPing sends an echo request from a socket that needs no capability: the kernel opens one
// for the groups in net.ipv4.ping_group_range.
func reachPing(ctx context.Context, via device, target string) report.Reach {
	start := time.Now()
	reach := report.Reach{Proto: "ping", Target: target, Token: newToken()}
	reach.Result = judge(askPing(ctx, via, &reach), start)
	return reach
}

// The numbers of ICMP and ICMPv6 among the protocols of IP.
const (
	protocolICMP   = 1
	protocolICMPv6 = 58
)

func askPing(ctx context.Context, via device, reach *report.Reach) error {
	target, err := netip.ParseAddr(reach.Target)
	if err != nil {
		return err
	}
	target = target.Unmap()
	network, everywhere, protocol := "udp4", "0.0.0.0", protocolICMP
	request, reply := icmp.Type(ipv4.ICMPTypeEcho), icmp.Type(ipv4.ICMPTypeEchoReply)
	if target.Is6() {
		network, everywhere, protocol = "udp6", "::", protocolICMPv6
		request, reply = ipv6.ICMPTypeEchoRequest, ipv6.ICMPTypeEchoReply
	}
	// Before the socket, which not every user may open: a device that is not there is no refusal.
	index, err := via.index()
	if err != nil {
		return err
	}
	conn, err := icmp.ListenPacket(network, everywhere)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := setDeadline(ctx, conn); err != nil {
		return err
	}
	message, err := (&icmp.Message{Type: request, Body: &icmp.Echo{Seq: 1, Data: []byte(reach.Token)}}).Marshal(nil)
	if err != nil {
		return err
	}
	if err := sendPing(conn, message, target, index); err != nil {
		return err
	}
	answer := make([]byte, maxDatagram)
	for {
		n, from, err := conn.ReadFrom(answer)
		if err != nil {
			return err
		}
		got, err := icmp.ParseMessage(protocol, answer[:n])
		if err != nil {
			return err
		}
		if echo, ok := got.Body.(*icmp.Echo); ok && got.Type == reply && string(echo.Data) == reach.Token {
			reach.Answer, _, err = net.SplitHostPort(from.String()) // of an address with a port of 0
			return err
		}
	}
}

// setDeadline gives conn the time ctx has.
func setDeadline(ctx context.Context, conn interface{ SetDeadline(time.Time) error }) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("an attempt without a time limit")
	}
	return conn.SetDeadline(deadline)
}

// limitedBroadcast is everybody on the network of the interface it is sent through.
var limitedBroadcast = netip.AddrFrom4([4]byte{255, 255, 255, 255})

// sharedAddr says whether addr is no one machine's: a multicast group, or a broadcast address of
// a network this machine is on (own). Whoever listens there answers from an address of its
// own. via is the address to ask from, which stands for the interface where no route does, as
// on a network without a way out; for IPv6 the zone of addr does that.
func sharedAddr(addr netip.Addr, own []netip.Prefix) (via netip.Addr, shared bool) {
	if addr.Is4() {
		for _, network := range own {
			if network.Addr().Is4() && network.Bits() < 31 && addr == lastAddr(network) {
				return network.Addr(), true
			}
		}
	}
	if !addr.IsMulticast() && addr != limitedBroadcast {
		return netip.Addr{}, false
	}
	if addr.Is4() {
		for _, network := range own {
			if network.Addr().Is4() && !network.Addr().IsLoopback() {
				return network.Addr(), true
			}
		}
	}
	return netip.Addr{}, true
}

// lastAddr is the last address of an IPv4 network.
func lastAddr(network netip.Prefix) netip.Addr {
	last := network.Addr().As4()
	for bit := network.Bits(); bit < 32; bit++ {
		last[bit/8] |= 1 << (7 - bit%8)
	}
	return netip.AddrFrom4(last)
}

// ownNetworks are the addresses of this machine, each with its network.
func ownNetworks() ([]netip.Prefix, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	return prefixes(addrs)
}

func prefixes(addrs []net.Addr) ([]netip.Prefix, error) {
	networks := make([]netip.Prefix, 0, len(addrs))
	for _, addr := range addrs {
		network, err := netip.ParsePrefix(addr.String())
		if err != nil {
			return nil, err
		}
		networks = append(networks, network)
	}
	return networks, nil
}

func isOwn(addr netip.Addr, own []netip.Prefix) bool {
	addr = addr.Unmap().WithZone("")
	for _, network := range own {
		if network.Addr() == addr {
			return true
		}
	}
	return false
}
