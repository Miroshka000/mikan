// Command dnsauth is the server of the stand's test zone. It prints every question that reaches
// it, a report.Query a line: that a name an addon asked for is not among them is how the stand
// knows the question got nowhere. And it moves a name from one address to another between two
// questions, as whoever wants to be let in under a harmless address does (DNS rebinding).
//
//	dnsauth -zone addons-net.test -listen 11.77.0.53:53 \
//	    -rr 'allowed 60 A 11.77.0.10' \
//	    -rr 'mixed 0 A 11.77.0.10,127.0.0.1' -rr 'mixed 0 AAAA ::1' \
//	    -rr 'rebind 0 A 11.77.0.10 | 127.0.0.1'
//
// A record is NAME TTL TYPE ADDRESS[,ADDRESS]…, the type A or AAAA, the name one in the zone or
// @ for the zone itself. Sets of addresses with a bar between them take turns: every question for
// that name and type gets the next one, and after the last the first again. Names are in lower
// case; the questions may be in any.
//
// Each -listen is a socket for UDP and one for TCP. On a machine with several addresses give
// every one its own: a socket on all of them answers from the address the route picks, and a
// client takes no answer from another than it asked.
//
// Build it with CGO_ENABLED=0 and it runs in any image.
package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"mikan/test/addons-net/command"
)

func main() { command.Main("dnsauth", run) }

func run(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("dnsauth", flag.ContinueOnError)
	name := fs.String("zone", "", "the zone to answer for")
	var addrs, records command.List
	fs.Var(&addrs, "listen", "an IP:PORT to take questions on; may be given again")
	fs.Var(&records, "rr", "a record: NAME TTL TYPE ADDRESS[,ADDRESS] [| ADDRESS…]; may be given again")
	if err := fs.Parse(args); err != nil {
		return command.Usage(err)
	}
	if fs.NArg() > 0 || len(addrs) == 0 {
		return command.Usage(errors.New("-listen is needed, and there are flags alone"))
	}
	z, err := newZone(*name, records)
	if err != nil {
		return command.Usage(err)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	s := &server{zone: z, enc: json.NewEncoder(stdout)}
	for _, addr := range addrs {
		if err := s.listen(ctx, addr); err != nil {
			return err
		}
	}
	<-ctx.Done()
	return nil
}

type server struct {
	zone *zone
	mu   sync.Mutex
	enc  *json.Encoder
}

// reply is the zone's, written to the journal before it goes out: whoever has the answer finds
// the question there. One the journal does not take is not answered.
func (s *server) reply(message []byte, limit int, proto string, to, from net.Addr) []byte {
	answer, query := s.zone.reply(message, limit)
	query.At, query.Proto, query.To, query.From = time.Now().UTC(), proto, to.String(), from.String()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enc.Encode(query); err != nil {
		complain(err)
		return nil
	}
	return answer
}

func complain(err error) { fmt.Fprintln(os.Stderr, "dnsauth:", err) }

// bindTries is how many ports the kernel may pick for UDP that somebody has for TCP already.
const bindTries = 10

// bind takes the same port of addr for both, also when the kernel is to pick it.
func bind(ctx context.Context, addr string) (net.PacketConn, net.Listener, error) {
	for try := 1; ; try++ {
		conn, err := new(net.ListenConfig).ListenPacket(ctx, "udp", addr)
		if err != nil {
			return nil, nil, err
		}
		ln, err := new(net.ListenConfig).Listen(ctx, "tcp", conn.LocalAddr().String())
		if err == nil {
			return conn, ln, nil
		}
		conn.Close()
		if picked := conn.LocalAddr().String() != addr; !picked || !errors.Is(err, syscall.EADDRINUSE) || try == bindTries {
			return nil, nil, err
		}
	}
}

func (s *server) listen(ctx context.Context, addr string) error {
	conn, ln, err := bind(ctx, addr)
	if err != nil {
		return err
	}
	context.AfterFunc(ctx, func() {
		conn.Close()
		ln.Close()
	})
	fmt.Fprintf(os.Stderr, "dnsauth: %s on %s\n", s.zone.name, conn.LocalAddr())
	go s.serveUDP(ctx, conn)
	go s.serveTCP(ctx, ln)
	return nil
}

// retryPause is how long a socket that did not take something is left alone.
const retryPause = 50 * time.Millisecond

func (s *server) serveUDP(ctx context.Context, conn net.PacketConn) {
	message := make([]byte, maxTCP)
	for {
		n, from, err := conn.ReadFrom(message)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			complain(err)
			time.Sleep(retryPause)
			continue
		}
		if answer := s.reply(message[:n], maxUDP, "udp", conn.LocalAddr(), from); answer != nil {
			if _, err := conn.WriteTo(answer, from); err != nil {
				complain(err)
			}
		}
	}
}

func (s *server) serveTCP(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			complain(err)
			time.Sleep(retryPause)
			continue
		}
		go s.converse(conn)
	}
}

// tcpIdle is how long a client may keep a connection without a question.
const tcpIdle = 10 * time.Second

// converse answers the questions of a connection, each behind its length, until the client is
// done or says something that is no question.
func (s *server) converse(conn net.Conn) {
	defer conn.Close()
	for {
		if err := conn.SetDeadline(time.Now().Add(tcpIdle)); err != nil {
			return
		}
		var length [2]byte
		if _, err := io.ReadFull(conn, length[:]); err != nil {
			return
		}
		message := make([]byte, binary.BigEndian.Uint16(length[:]))
		if _, err := io.ReadFull(conn, message); err != nil {
			return
		}
		answer := s.reply(message, maxTCP, "tcp", conn.LocalAddr(), conn.RemoteAddr())
		if answer == nil {
			return
		}
		if _, err := conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(answer))), answer...)); err != nil {
			return
		}
	}
}
