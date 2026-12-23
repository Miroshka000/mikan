//go:build linux

package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"mikan/test/addons-net/command"
	"mikan/test/addons-net/report"
)

// dockerResolver is where Docker answers the containers of a network of its own.
const dockerResolver = "127.0.0.11:53"

// The ways of a question.
const (
	viaLibc = "getaddrinfo"
	viaGo   = "go"
	viaUDP  = "udp"
	viaTCP  = "tcp"
)

// recordTypes are asked for by hand. What passes a question on may treat the addresses, which it
// can know itself, unlike the rest.
var recordTypes = []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA, dnsmessage.TypeTXT}

// dnsName is a name of the stand, a star for its first label allowed.
var dnsName = regexp.MustCompile(`^(\*|[a-z0-9_-]{1,63})(\.[a-z0-9_-]{1,63})*\.?$`)

// maxName is the longest a name gets, with a label in the star's place.
const maxName = 253 - 32

func dnsCheck(ctx context.Context, args []string, out *printer) error {
	fs := flag.NewFlagSet("dns", flag.ContinueOnError)
	timeout := fs.Duration("timeout", 5*time.Second, "how long a question waits for its answer")
	var servers command.List
	fs.Var(&servers, "server", "a server to put the questions to by hand ("+dockerResolver+"); may be given again")
	var via device
	via.flag(fs)
	names, err := parseFlags(fs, args, 1, -1)
	if err != nil {
		return err
	}
	if *timeout <= 0 {
		return command.Usage(errors.New("dns: -timeout is above zero"))
	}
	if len(servers) == 0 {
		servers = command.List{dockerResolver}
	}
	for _, server := range servers {
		if _, err := netip.ParseAddrPort(server); err != nil {
			return command.Usage(err)
		}
	}
	var questions []question
	for _, name := range names {
		if !dnsName.MatchString(name) || len(name) > maxName {
			return command.Usage(fmt.Errorf("dns: %q is no name in lower case", name))
		}
		questions = append(questions, everyWay(name, servers)...)
	}
	// A label of its own for each question tells in the journal of the zone's server which way
	// it came, and is in no cache.
	token := newToken()
	for i := range questions {
		questions[i].name = strings.Replace(questions[i].name, "*", fmt.Sprintf("%s-%d", token, i+1), 1)
	}
	return out.report(report.Report{Check: "dns", DNS: each(questions, func(q question) report.DNS {
		ctx, cancel := context.WithTimeout(ctx, *timeout)
		defer cancel()
		return q.put(ctx, via)
	})})
}

// question is a name to ask for in one way, by hand with the server and the type.
type question struct {
	via, server, name string
	typ               dnsmessage.Type
}

// everyWay is each way there is to ask for name: by both resolvers, with the final dot and, unless
// the name has it, without, when they try the search list of resolv.conf too, and by hand.
func everyWay(name string, servers []string) []question {
	names := []string{name}
	if !strings.HasSuffix(name, ".") {
		names = []string{name + ".", name}
	}
	var questions []question
	for _, via := range []string{viaLibc, viaGo} {
		for _, n := range names {
			questions = append(questions, question{via: via, name: n})
		}
	}
	for _, server := range servers {
		for _, via := range []string{viaUDP, viaTCP} {
			for _, typ := range recordTypes {
				questions = append(questions, question{via: via, server: server, name: names[0], typ: typ})
			}
		}
	}
	return questions
}

// put asks the question. The resolvers go their own way; one by hand goes through the device.
func (q question) put(ctx context.Context, through device) report.DNS {
	start := time.Now()
	answer := report.DNS{Via: q.via, Server: q.server, Name: q.name}
	if q.server == "" {
		var err error
		answer.Records, err = lookup(ctx, q)
		answer.Result = judgeLookup(err, start)
		return answer
	}
	answer.Type = report.DNSType(q.typ)
	err := q.byHand(ctx, through, &answer)
	answer.Result = judge(err, start)
	if err == nil && len(answer.Records) == 0 {
		answer.Outcome = report.Refused
	}
	return answer
}

func lookup(ctx context.Context, q question) ([]string, error) {
	if q.via == viaLibc && !hasLibc {
		return nil, errors.New("the probe was built without cgo: there is no getaddrinfo to call")
	}
	// Without PreferGo it is getaddrinfo: main.go sets netdns=cgo.
	resolver := net.Resolver{PreferGo: q.via == viaGo}
	return resolver.LookupHost(ctx, q.name)
}

// ofSocket begins the errors a resolver of Go's has with its socket, not with an answer.
var ofSocket = regexp.MustCompile(`^(dial|read|write) (udp|tcp)`)

// judgeLookup is judge for a resolver, whose errors say what came of the question: no answer in
// time, an answer that holds no address, or what the kernel said to a socket. Of the last only the
// text is left in them.
func judgeLookup(err error, start time.Time) report.Result {
	res := judge(err, start)
	answer, ok := errors.AsType[*net.DNSError](err)
	if !ok {
		return res
	}
	if answer.IsTimeout {
		res.Outcome = report.Silent
		return res
	}
	for errno, known := range errnos {
		if strings.HasSuffix(answer.Err, errno.Error()) {
			res.Errno, res.Outcome = known.name, known.outcome
			return res
		}
	}
	if !ofSocket.MatchString(answer.Err) {
		res.Outcome = report.Refused
	}
	return res
}

// byHand puts the question to the server and reads its answer into answer.
func (q question) byHand(ctx context.Context, through device, answer *report.DNS) error {
	name, err := dnsmessage.NewName(q.name)
	if err != nil {
		return err
	}
	var id [2]byte
	_, _ = rand.Read(id[:]) // it does not fail, it ends the program
	asked := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: name, Type: q.typ, Class: dnsmessage.ClassINET}},
	}
	packed, err := asked.Pack()
	if err != nil {
		return err
	}
	conn, err := through.dialer().DialContext(ctx, q.via, q.server)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := setDeadline(ctx, conn); err != nil {
		return err
	}
	got, err := exchange(conn, q.via == viaTCP, packed)
	if err != nil {
		return err
	}
	var said dnsmessage.Message
	if err := said.Unpack(got); err != nil {
		return err
	}
	if !said.Response || said.ID != asked.ID {
		return errors.New("an answer to another question")
	}
	answer.RCode = report.DNSCode(said.RCode)
	for _, r := range said.Answers {
		answer.Records = append(answer.Records, report.DNSRecord(r))
	}
	return nil
}

// exchange sends a DNS message and reads the one that comes back; over a stream each is behind
// its length.
func exchange(conn net.Conn, stream bool, message []byte) ([]byte, error) {
	if !stream {
		if _, err := conn.Write(message); err != nil {
			return nil, err
		}
		answer := make([]byte, maxDatagram)
		n, err := conn.Read(answer)
		return answer[:n], err
	}
	if _, err := conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(message))), message...)); err != nil {
		return nil, err
	}
	var length [2]byte
	if _, err := io.ReadFull(conn, length[:]); err != nil {
		return nil, err
	}
	answer := make([]byte, binary.BigEndian.Uint16(length[:]))
	_, err := io.ReadFull(conn, answer)
	return answer, err
}
