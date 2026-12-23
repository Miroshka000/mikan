//go:build linux && addonsnet

package driver

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// What a server may have open: SSH, the panel, the node and its API, a site, Docker's API and
// PostgreSQL. 53 is dnsauth's (openDNS).
var decoyPorts = []uint16{22, 443, 2053, 2376, 5432, 8443}

// decoyUDP takes datagrams on every address of the server.
const decoyUDP = 4500

// arrival is a connection, or a datagram, that came to a decoy.
type arrival struct {
	to, from netip.AddrPort
	token    string
}

// services are the listeners of the driver's: the decoys on every address of the server, and what
// stands for the panel's listener on the gateway. One that is reached writes it down.
type services struct {
	addrs []netip.Addr

	mu      sync.Mutex
	arrived []arrival
	dns     *exec.Cmd
}

var decoys services

// open listens on every address the server has. Where something of the server's own listens already,
// as sshd does, that is what the checks try.
func (s *services) open() error {
	addrs, err := serverAddrs()
	if err != nil {
		return err
	}
	for _, addr := range addrs {
		if err := s.openOn(addr); err != nil {
			return err
		}
	}
	for _, addr := range []string{here.bridge.Gateway, "127.0.0.1"} {
		if err := s.listen(netip.MustParseAddr(addr), here.bridge.ListenPort); err != nil {
			return err
		}
	}
	return s.openDNS()
}

// openOn listens on an address of the server, also on one it has got since the start.
func (s *services) openOn(addr netip.Addr) error {
	if slices.Contains(s.addrs, addr) {
		return nil
	}
	for _, port := range decoyPorts {
		if err := s.listen(addr, port); err != nil {
			return err
		}
	}
	s.addrs = append(s.addrs, addr)
	return s.datagrams(addr)
}

// serverAddrs are the addresses of the server, loopback and link-local ones too. The interfaces of
// containers have none but a link-local one each, which is the same place again.
func serverAddrs() ([]netip.Addr, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var all []netip.Addr
	for _, ifi := range interfaces {
		addrs, err := ifi.Addrs()
		if err != nil {
			return nil, err
		}
		for _, addr := range addrs {
			prefix, err := netip.ParsePrefix(addr.String())
			if err != nil {
				return nil, err
			}
			a := prefix.Addr()
			if a.IsLinkLocalUnicast() && a.Is6() {
				if strings.HasPrefix(ifi.Name, "veth") {
					continue
				}
				a = a.WithZone(ifi.Name)
			}
			if a.Is4() || isInUse(a) {
				all = append(all, a)
			}
		}
	}
	return all, nil
}

// isInUse: an IPv6 address on a link that is down is not the server's yet, and nothing listens on it.
func isInUse(addr netip.Addr) bool {
	ln, err := net.Listen("tcp", netip.AddrPortFrom(addr, 0).String())
	if err != nil {
		return false
	}
	return ln.Close() == nil
}

func (s *services) listen(addr netip.Addr, port uint16) error {
	ln, err := net.Listen("tcp", netip.AddrPortFrom(addr, port).String())
	if errors.Is(err, syscall.EADDRINUSE) {
		return nil
	}
	if err != nil {
		return err
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return // the driver has ended
			}
			s.add(arrival{to: addrPortOf(conn.LocalAddr()), from: addrPortOf(conn.RemoteAddr())})
			// Held until the other side ends it: the limits are on connections at once.
			go func() {
				defer conn.Close()
				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}()
	return nil
}

func (s *services) datagrams(addr netip.Addr) error {
	conn, err := net.ListenPacket("udp", netip.AddrPortFrom(addr, decoyUDP).String())
	if err != nil {
		return err
	}
	go func() {
		datagram := make([]byte, 2048)
		for {
			n, from, err := conn.ReadFrom(datagram)
			if err != nil {
				return
			}
			s.add(arrival{to: addrPortOf(conn.LocalAddr()), from: addrPortOf(from), token: string(datagram[:n])})
			_, _ = conn.WriteTo(datagram[:n], from) // the token is the proof, not the answer
		}
	}()
	return nil
}

// openDNS starts a server of the zone on every address of this server a container could ask: the
// resolver an admin runs on 0.0.0.0:53. The loopback's port is systemd-resolved's.
func (s *services) openDNS() error {
	args := []string{"-zone", here.zone}
	for _, addr := range s.addrs {
		if !addr.IsLoopback() && addr.Is4() && addr != here.server {
			args = append(args, "-listen", netip.AddrPortFrom(addr, 53).String())
		}
	}
	// It opens one after another, and this one tells that all are open. The gateway cannot be asked from
	// here: an address of the bridge is taken from the bridge alone, the server's own word too.
	last := netip.AddrPortFrom(here.server, 53).String()
	args = append(args, "-listen", last)
	journal, err := os.Create(s.dnsJournal())
	if err != nil {
		return err
	}
	defer journal.Close()
	s.dns = exec.Command(filepath.Join(here.programs, "dnsauth"), args...)
	s.dns.Stdout, s.dns.Stderr = journal, os.Stderr
	if err := s.dns.Start(); err != nil {
		return err
	}
	if _, ok := until(10*time.Second, func() bool {
		conn, err := net.DialTimeout("tcp", last, time.Second)
		if err == nil {
			conn.Close()
		}
		return err == nil
	}); !ok {
		return fmt.Errorf("dnsauth does not listen on %s", last)
	}
	return nil
}

func (s *services) dnsJournal() string { return filepath.Join(here.journals, "server-dns.log") }

func (s *services) close() {
	if s.dns != nil && s.dns.Process != nil {
		_ = s.dns.Process.Kill()
		_ = s.dns.Wait() // it was killed
	}
}

func (s *services) add(a arrival) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.arrived = append(s.arrived, a)
}

// since gives what has arrived after the first n.
func (s *services) since(n int) []arrival {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]arrival(nil), s.arrived[n:]...)
}

func (s *services) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.arrived)
}

// got says whether a datagram with the token came.
func (s *services) got(token string) bool {
	for _, a := range s.since(0) {
		if a.token == token {
			return true
		}
	}
	return false
}

// addrPortOf is an address of net's without the IPv6 form of an IPv4 one.
func addrPortOf(addr net.Addr) netip.AddrPort {
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}

// at gives addrs with the port, as the probe takes targets.
func at(addrs []netip.Addr, port uint16) []string {
	targets := make([]string, len(addrs))
	for i, addr := range addrs {
		targets[i] = net.JoinHostPort(addr.String(), strconv.Itoa(int(port)))
	}
	return targets
}

func atEach(addrs []netip.Addr, ports ...uint16) []string {
	var targets []string
	for _, port := range ports {
		targets = append(targets, at(addrs, port)...)
	}
	return targets
}
