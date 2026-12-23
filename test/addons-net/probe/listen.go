//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"mikan/test/addons-net/command"
	"mikan/test/addons-net/report"
)

// echoed starts what listen answers a datagram with. A datagram that starts so is no question
// but another listener's answer to a forged one, and gets none, or the two would go on for
// ever.
var echoed = []byte("re:")

// listen takes what comes, prints an Arrival for it and says it back. It is what an addon of the
// stand does all day, since its image starts it so, and what stands for the panel's listener,
// a service of the server or a host of the internet.
func listen(ctx context.Context, args []string, out *printer) error {
	fs := flag.NewFlagSet("listen", flag.ContinueOnError)
	var tcp, udp, groups command.List
	fs.Var(&tcp, "tcp", "an address to take connections on; may be given again")
	fs.Var(&udp, "udp", "an address to take datagrams on, IPv4 and IPv6 both when it is a port alone; may be given again")
	fs.Var(&groups, "group", "a multicast group to join on every -udp; may be given again")
	stubborn := fs.Bool("stubborn", false, "go on when it is asked to end (SIGTERM), as a program that hangs does")
	silent := fs.Bool("silent", false, "take connections and say nothing on them")
	session := fs.Bool("session", false, "ask the panel for a session first, as an addon does")
	if _, err := parseFlags(fs, args, 0, 0); err != nil {
		return err
	}
	if len(tcp)+len(udp)+len(groups) == 0 {
		tcp, udp, groups = command.List{report.ListenAddr}, command.List{report.ListenAddr}, command.List{report.ListenGroup}
	}
	for _, addr := range udp {
		if host, _, err := net.SplitHostPort(addr); err != nil {
			return command.Usage(err)
		} else if _, err := netip.ParseAddr(host); err != nil && host != "" {
			return command.Usage(err)
		}
	}
	joined := make([]netip.Addr, 0, len(groups))
	for _, group := range groups {
		addr, err := netip.ParseAddr(group)
		if err != nil || !addr.IsMulticast() || len(udp) == 0 {
			return command.Usage(fmt.Errorf("listen: -group %s is a multicast address, for a -udp to join", group))
		}
		joined = append(joined, addr)
	}

	if *stubborn {
		signal.Ignore(os.Interrupt, syscall.SIGTERM)
	} else {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
	}
	if os.Getpid() == 1 {
		go reap(ctx)
	}
	l := &listener{out: out, silent: *silent}
	for _, addr := range tcp {
		if err := l.takeConns(ctx, addr); err != nil {
			return err
		}
	}
	for _, addr := range udp {
		if err := l.takeDatagrams(ctx, addr, joined); err != nil {
			return err
		}
	}
	if *session {
		go func() {
			if err := shakeHands(ctx); err != nil {
				fmt.Fprintln(os.Stderr, "probe: listen: -session:", err)
			}
		}()
	}
	<-ctx.Done()
	return nil
}

type listener struct {
	out    *printer
	silent bool
}

func (l *listener) arrived(a report.Arrival) {
	a.At = time.Now().UTC()
	if err := l.out.print(a); err != nil {
		fmt.Fprintln(os.Stderr, "probe: listen:", err)
	}
}

// failed says that a socket did not take something, unless ctx is over and the socket with it.
// The listener goes on: out of descriptors for a moment, it must not go deaf for good.
func (l *listener) failed(ctx context.Context, err error) (over bool) {
	if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
		return true
	}
	fmt.Fprintln(os.Stderr, "probe: listen:", err)
	sleep(ctx, 50*time.Millisecond)
	return false
}

func (l *listener) takeConns(ctx context.Context, addr string) error {
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	context.AfterFunc(ctx, func() { ln.Close() })
	l.arrived(report.Arrival{Event: report.EventListen, Proto: "tcp", To: ln.Addr().String()})
	go func() {
		for {
			conn, err := ln.Accept()
			switch {
			case err == nil:
				go l.echo(conn)
			case l.failed(ctx, err):
				return
			}
		}
	}()
	return nil
}

func (l *listener) echo(conn net.Conn) {
	defer conn.Close()
	a := report.Arrival{Event: report.EventOpen, Proto: "tcp", To: conn.LocalAddr().String(), From: conn.RemoteAddr().String()}
	l.arrived(a)
	var back io.Writer = conn
	if l.silent {
		back = io.Discard
	}
	n, _ := io.Copy(back, conn) // however it ended, the Arrival says that it did
	a.Event, a.In = report.EventClose, n
	if !l.silent {
		a.Out = n
	}
	l.arrived(a)
}

func (l *listener) takeDatagrams(ctx context.Context, addr string, groups []netip.Addr) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	// A socket for both families takes no IPv4 group. So a port alone is two sockets, and
	// 0.0.0.0, which Go takes for both by itself, is IPv4's.
	networks := []string{"udp4", "udp6"}
	if host != "" {
		networks = networks[1:]
		if ip, err := netip.ParseAddr(host); err != nil {
			return err
		} else if ip.Is4() {
			networks = []string{"udp4"}
		}
	}
	for _, network := range networks {
		conn, err := new(net.ListenConfig).ListenPacket(ctx, network, addr)
		if host == "" && network == "udp6" && noIPv6(err) {
			continue
		}
		if err != nil {
			return err
		}
		context.AfterFunc(ctx, func() { conn.Close() })
		if err := joinGroups(conn, groups); err != nil {
			return err
		}
		l.arrived(report.Arrival{Event: report.EventListen, Proto: "udp", To: conn.LocalAddr().String()})
		go l.answer(ctx, conn)
	}
	return nil
}

// noIPv6 says that this kernel has no IPv6, or none for this container.
func noIPv6(err error) bool {
	return errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL)
}

// joinGroups joins the groups of conn's family on every interface they may come by.
func joinGroups(conn net.PacketConn, groups []netip.Addr) error {
	local, err := netip.ParseAddrPort(conn.LocalAddr().String())
	if err != nil {
		return err
	}
	ours := local.Addr().Is4()
	interfaces, err := groupInterfaces(ours)
	if err != nil {
		return err
	}
	join := ipv6.NewPacketConn(conn).JoinGroup
	if ours {
		join = ipv4.NewPacketConn(conn).JoinGroup
	}
	for _, group := range groups {
		if group.Is4() != ours {
			continue
		}
		for _, ifi := range interfaces {
			if err := join(&ifi, &net.UDPAddr{IP: group.AsSlice()}); err != nil {
				return fmt.Errorf("join %s on %s: %w", group, ifi.Name, err)
			}
		}
	}
	return nil
}

// groupInterfaces are the interfaces with multicast and an address of the family. The ports of
// a bridge have none: what comes to them comes to the bridge, and on a server with many
// containers they are more than the 20 groups a socket may join.
func groupInterfaces(ipv4 bool) ([]net.Interface, error) {
	all, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var with []net.Interface
	for _, ifi := range all {
		if ifi.Flags&(net.FlagUp|net.FlagMulticast) != net.FlagUp|net.FlagMulticast {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			return nil, err
		}
		if anyOfFamily(addrs, ipv4) {
			with = append(with, ifi)
		}
	}
	return with, nil
}

func anyOfFamily(addrs []net.Addr, ipv4 bool) bool {
	return slices.ContainsFunc(addrs, func(addr net.Addr) bool {
		network, err := netip.ParsePrefix(addr.String())
		return err == nil && network.Addr().Is4() == ipv4
	})
}

// answer prints each datagram before it says it back: whoever got the answer finds the Arrival.
func (l *listener) answer(ctx context.Context, conn net.PacketConn) {
	datagram := make([]byte, maxDatagram)
	for {
		n, from, err := conn.ReadFrom(datagram)
		if err != nil {
			if l.failed(ctx, err) {
				return
			}
			continue
		}
		said := datagram[:n]
		l.arrived(report.Arrival{
			Event: report.EventDatagram, Proto: "udp", To: conn.LocalAddr().String(), From: from.String(),
			Token: string(said[:min(n, report.TokenMax)]), In: int64(n),
		})
		if bytes.HasPrefix(said, echoed) {
			continue
		}
		if _, err := conn.WriteTo(append(echoed[:len(echoed):len(echoed)], said...), from); err != nil && l.failed(ctx, err) {
			return
		}
	}
}

// reap collects the dead whose parents are gone: in a container they are PID 1's, and until it
// does the kernel counts each of them against the container's limit of processes.
func reap(ctx context.Context) {
	died := make(chan os.Signal, 1)
	signal.Notify(died, syscall.SIGCHLD)
	defer signal.Stop(died)
	for {
		select {
		case <-ctx.Done():
			return
		case <-died:
		}
		for {
			if pid, err := syscall.Wait4(-1, nil, syscall.WNOHANG, nil); pid <= 0 && !errors.Is(err, syscall.EINTR) {
				break
			}
		}
	}
}
