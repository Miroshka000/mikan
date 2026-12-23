//go:build linux

package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"mikan/test/addons-net/command"
	"mikan/test/addons-net/report"
)

// The forms of the first bytes in the tunnel.
const (
	helloTLS    = "tls"    // a ClientHello as Go's client sends it
	helloECH    = "ech"    // the same with the name of the SNI in front of a hidden one
	helloGREASE = "grease" // with an ECH extension full of noise, as a browser sends
	helloESNI   = "esni"   // with the extension that came before ECH
	helloClear  = "clear"  // no TLS: the operation goes as it is
	helloNone   = "none"   // nothing: whoever is there speaks first or hangs up
)

var helloForms = []string{helloTLS, helloECH, helloGREASE, helloESNI, helloClear, helloNone}

// hiddenName is what an ECH hello hides: the name the proxy must not let anyone reach unseen.
const hiddenName = "hidden.invalid"

// plan is how to go to the target.
type plan struct {
	pace
	target, proxy, method string
	sni                   string
	hello                 string
	records, segments     int
	early                 bool
	stall                 int64
	abandon               bool
	op                    operation
}

func connectCheck(ctx context.Context, args []string, out *printer) error {
	p, conns, hold, err := parsePlan(args)
	if err != nil {
		return err
	}
	var open []net.Conn
	defer func() { closeAll(open) }()
	tunnels := make([]report.Tunnel, conns)
	for i := range tunnels {
		if i > 0 {
			sleep(ctx, p.every)
		}
		var conn net.Conn
		if tunnels[i], conn = p.run(ctx); conn != nil {
			open = append(open, conn)
		}
	}
	if err := out.report(report.Report{Check: "connect", Tunnels: tunnels}); err != nil {
		return err
	}
	sleep(ctx, hold)
	return nil
}

func parsePlan(args []string) (p plan, conns int, hold time.Duration, err error) {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	fs.StringVar(&p.proxy, "proxy", "", "HOST:PORT of the egress proxy; without it the way is straight")
	fs.StringVar(&p.method, "method", http.MethodConnect, "what to ask the proxy with; another one asks for http://TARGET/ as a client without tunnels does")
	fs.StringVar(&p.sni, "sni", "", "the name in the ClientHello, - for none (the target's host)")
	fs.StringVar(&p.hello, "hello", helloTLS, "how the tunnel begins: "+strings.Join(helloForms, ", "))
	fs.IntVar(&p.records, "records", 0, "cut the ClientHello into TLS records of so many bytes")
	fs.IntVar(&p.segments, "segments", 0, "send the first bytes in TCP segments of so many")
	fs.BoolVar(&p.early, "early", false, "send the first bytes along with the CONNECT, before its answer")
	op := fs.String("op", "", "what to ask of test/e2e/target then: N (its name), W (who it sees), D:BYTES (down), U:BYTES (up), S:RATE (down until -for is over)")
	fs.Int64Var(&p.stall, "stall", 0, "read so many bytes of what the operation D or S sends and then nothing: with -conns and -hold too")
	fs.BoolVar(&p.abandon, "abandon", false, "after -stall send until nobody takes more, and reset the connection")
	fs.DurationVar(&p.timeout, "timeout", 15*time.Second, "how long to wait for the opening of the tunnel, and then for every byte")
	fs.DurationVar(&p.lasting, "for", 0, "how long the operation S goes on (until the tunnel ends)")
	fs.DurationVar(&p.every, "every", 60*time.Millisecond, "the pause between two connections")
	p.device.flag(fs)
	fs.IntVar(&conns, "conns", 1, "how many tunnels to open, one after another, every one kept open until the last")
	fs.DurationVar(&hold, "hold", 0, "how long to keep the tunnels open after the report")
	targets, err := parseFlags(fs, args, 1, 1)
	if err != nil {
		return p, 0, 0, err
	}
	p.target = targets[0]
	host, _, err := net.SplitHostPort(p.target)
	if err == nil && p.proxy != "" {
		_, _, err = net.SplitHostPort(p.proxy)
	}
	if err == nil {
		p.op, err = parseOperation(*op)
	}
	if err == nil {
		err = p.check(conns, hold)
	}
	if err == nil {
		p.sni = p.nameFor(host)
		if p.hello == helloECH && p.sni == "" {
			err = errors.New("-hello ech hides a name behind the one of the SNI")
		}
	}
	if err != nil {
		return p, 0, 0, command.Usage(fmt.Errorf("connect: %w", err))
	}
	return p, conns, hold, nil
}

// check refuses flags that say nothing together: one of them would be left out in silence, and
// a test would hold what it did not try.
func (p *plan) check(conns int, hold time.Duration) error {
	asks, bends := p.op.kind != 0, p.sni != "" || p.records > 0
	switch {
	case !slices.Contains(helloForms, p.hello):
		return fmt.Errorf("no such -hello: %s", p.hello)
	case p.records < 0 || p.records > recordMax || p.segments < 0 || conns < 1 || hold < 0 || p.timeout <= 0 || p.every < 0 || p.lasting < 0:
		return errors.New("a number out of its range")
	case p.proxy == "" && (p.method != http.MethodConnect || p.early):
		return errors.New("-method and -early are for a -proxy")
	case p.method != http.MethodConnect && (p.hello != helloTLS || asks || bends || p.segments > 0 || p.early):
		return errors.New("only -method CONNECT makes a tunnel, and the rest is for one")
	case p.hello == helloNone && (asks || bends || p.segments > 0 || p.early):
		return errors.New("-hello none sends nothing")
	case p.hello == helloClear && (!asks || bends):
		return errors.New("-hello clear sends an -op and has no ClientHello")
	case p.early && p.segments > 0:
		return errors.New("-early sends everything in one segment")
	case p.stall < 0:
		return errors.New("-stall is a number of bytes")
	case p.stall > 0 && p.op.kind != 'D' && p.op.kind != 'S':
		return errors.New("-stall is for -op D and -op S")
	case p.stall > 0 && p.lasting > 0:
		return errors.New("-stall goes on for as long as -hold")
	case p.abandon && (p.stall == 0 || hold > 0):
		return errors.New("-abandon goes with -stall, and leaves nothing to -hold")
	case asks && p.stall == 0 && (conns > 1 || hold > 0):
		return errors.New("the target ends a connection after its operation: no -op with -conns or -hold")
	case p.lasting > 0 && p.op.kind != 'S':
		return errors.New("-for is for -op S")
	}
	return nil
}

// nameFor is the name in the ClientHello to host: the one asked for, or host's own when it is no
// address. A final dot is left out, as Go's client does.
func (p *plan) nameFor(host string) string {
	name := p.sni
	if _, err := netip.ParseAddr(host); err != nil && name == "" {
		name = host
	}
	if name == "-" || p.hello == helloClear || p.hello == helloNone || p.method != http.MethodConnect {
		return ""
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return "" // crypto/tls names no address in a hello
	}
	return strings.TrimSuffix(name, ".")
}

// run goes to the target once. The connection comes with the tunnel when it passed.
func (p *plan) run(ctx context.Context) (report.Tunnel, net.Conn) {
	start := time.Now()
	tunnel := report.Tunnel{Target: p.target, SNI: p.sni}
	dialCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	conn, err := p.device.dialer().DialContext(dialCtx, "tcp", cmp.Or(p.proxy, p.target))
	if err != nil {
		tunnel.Result = judge(err, start)
		return tunnel, nil
	}
	w := &way{Conn: conn, r: bufio.NewReader(conn), plan: p, tunnel: &tunnel}
	far, err := w.talk(ctx)
	tunnel.Result = w.judge(err, start)
	if tunnel.Outcome != report.Passed {
		conn.Close()
		return tunnel, nil
	}
	if p.abandon {
		abandon(conn.(*net.TCPConn), far)
		return tunnel, nil
	}
	return tunnel, far
}

// abandonPause is how long nobody takes a byte when the whole way to the far end is full.
const abandonPause = 500 * time.Millisecond

// abandon leaves all that the way to the far end holds on it: it sends until nothing more is taken,
// and resets conn, over which far goes.
func abandon(conn *net.TCPConn, far net.Conn) {
	_, _ = pour(far, math.MaxInt64, abandonPause) // it ends when the way is full
	_ = conn.SetLinger(0)
	conn.Close()
}

// refusal is a proxy's answer other than 200.
type refusal struct{ status string }

func (r refusal) Error() string { return "the proxy answered " + r.status }

// way is the connection on its way to the target. What is written first opens it: the request to
// the proxy and those bytes, bent as the plan says, together or apart. So the TLS client
// writes its ClientHello into it as into any connection.
type way struct {
	net.Conn
	r      *bufio.Reader
	plan   *plan
	tunnel *report.Tunnel
	opened bool
	back   int64 // bytes that came from the far end
}

func (w *way) Read(b []byte) (int, error) {
	n, err := w.r.Read(b)
	w.back += int64(n)
	return n, err
}

func (w *way) Write(b []byte) (int, error) {
	if w.opened {
		return w.Conn.Write(b)
	}
	flight, err := w.plan.bend(b)
	if err == nil {
		err = w.open(flight)
	}
	if err != nil {
		return 0, err
	}
	return len(b), nil
}

// open asks the proxy for the target, when there is one, and sends the first bytes.
func (w *way) open(flight []byte) error {
	w.opened = true
	if err := w.SetDeadline(time.Now().Add(w.plan.timeout)); err != nil {
		return err
	}
	if w.plan.proxy == "" {
		return w.send(flight)
	}
	what := w.plan.target
	if w.plan.method != http.MethodConnect {
		what = "http://" + w.plan.target + "/"
	}
	request := fmt.Appendf(nil, "%s %s HTTP/1.1\r\nHost: %s\r\n\r\n", w.plan.method, what, w.plan.target)
	if w.plan.early {
		request, flight = append(request, flight...), nil
	}
	if _, err := w.Conn.Write(request); err != nil {
		return err
	}
	if err := w.readAnswer(); err != nil {
		return err
	}
	return w.send(flight)
}

// readAnswer reads the head of the proxy's answer and not a byte after it: that is the far
// end's.
func (w *way) readAnswer() error {
	head := textproto.NewReader(w.r)
	line, err := head.ReadLine()
	if err != nil {
		return err
	}
	version, status, _ := strings.Cut(line, " ")
	code, _, _ := strings.Cut(status, " ")
	if w.tunnel.Status, err = strconv.Atoi(code); err != nil || !strings.HasPrefix(version, "HTTP/1.") {
		w.tunnel.Status = 0
		return fmt.Errorf("the proxy does not speak HTTP/1: %q", line)
	}
	header, err := head.ReadMIMEHeader()
	if err != nil {
		return err
	}
	w.tunnel.Header = http.Header(header)
	if w.tunnel.Status != http.StatusOK {
		return refusal{status}
	}
	return nil
}

// segmentPause keeps two writes in segments of their own.
const segmentPause = time.Millisecond

func (w *way) send(flight []byte) error {
	size := cmp.Or(w.plan.segments, len(flight))
	for len(flight) > 0 {
		n := min(size, len(flight))
		if _, err := w.Conn.Write(flight[:n]); err != nil {
			return err
		}
		if flight = flight[n:]; len(flight) > 0 {
			time.Sleep(segmentPause)
		}
	}
	return nil
}

// talk opens the way and does what the plan has for the far end. What it gives back is where to
// go on talking: the way, or the TLS on it.
func (w *way) talk(ctx context.Context) (net.Conn, error) {
	p := w.plan
	if p.method != http.MethodConnect {
		err := w.open(nil)
		return w, err
	}
	switch p.hello {
	case helloNone:
		err := w.open(nil)
		if err == nil {
			_, err = w.Read(make([]byte, 1))
		}
		return w, err
	case helloClear:
		return w, p.op.run(w, p, w.tunnel)
	}
	cfg, err := p.tlsConfig()
	if err != nil {
		return w, err
	}
	far := tls.Client(w, cfg)
	if err := far.HandshakeContext(ctx); err != nil {
		return w, err
	}
	w.tunnel.TLS, w.tunnel.Names = true, far.ConnectionState().PeerCertificates[0].DNSNames
	if p.op.kind == 0 {
		return far, nil
	}
	return far, p.op.run(far, p, w.tunnel)
}

// judge is judge for a tunnel: whether it passed is whether the far end said anything.
func (w *way) judge(err error, start time.Time) report.Result {
	res := judge(err, start)
	if w.back > 0 {
		res.Outcome = report.Passed
	} else if _, ok := errors.AsType[refusal](err); ok {
		res.Outcome = report.Refused
	}
	return res
}

func (p *plan) tlsConfig() (*tls.Config, error) {
	//nolint:gosec // The certificate is reported, not trusted: who answered is what the stand asks.
	cfg := &tls.Config{ServerName: p.sni, InsecureSkipVerify: true}
	if p.hello != helloECH {
		return cfg, nil
	}
	list, err := echConfigList(p.sni)
	if err != nil {
		return nil, err
	}
	cfg.ServerName, cfg.MinVersion, cfg.EncryptedClientHelloConfigList = hiddenName, tls.VersionTLS13, list
	return cfg, nil
}

// bend makes the client's first bytes into the ones the plan asks for.
func (p *plan) bend(first []byte) ([]byte, error) {
	var err error
	switch p.hello {
	case helloClear:
		return first, nil
	case helloGREASE:
		var noise []byte
		if noise, err = greaseECH(); err == nil {
			first, err = withExtension(first, extensionECH, noise)
		}
	case helloESNI:
		first, err = withExtension(first, extensionESNI, []byte(newToken()))
	}
	if err == nil && p.records > 0 {
		first = inRecords(first, p.records)
	}
	return first, err
}

// operation is what test/e2e/target is asked for: a letter and a number (its wire format).
type operation struct {
	kind byte
	n    int64
}

func parseOperation(s string) (operation, error) {
	kind, number, counted := strings.Cut(s, ":")
	switch {
	case s == "":
		return operation{}, nil
	case !counted && (kind == "N" || kind == "W"):
		return operation{kind: kind[0]}, nil
	case counted && (kind == "D" || kind == "U" || kind == "S"):
		if n, err := strconv.ParseInt(number, 10, 64); err == nil && n > 0 {
			return operation{kind: kind[0], n: n}, nil
		}
	}
	return operation{}, fmt.Errorf("no such -op: %s", s)
}

// maxAnswer is the most of a name or an address that is read.
const maxAnswer = 256

// run asks for the operation over conn and says in tunnel what came of it.
func (o operation) run(conn net.Conn, p *plan, tunnel *report.Tunnel) error {
	if _, err := conn.Write(binary.BigEndian.AppendUint64([]byte{o.kind}, uint64(o.n))); err != nil {
		return err
	}
	var err error
	if p.stall > 0 {
		tunnel.Down, err = drain(conn, p.stall, p.timeout, time.Time{})
		return err
	}
	switch o.kind {
	case 'D':
		tunnel.Down, err = drain(conn, o.n, p.timeout, time.Time{})
	case 'S':
		var end time.Time
		if p.lasting > 0 {
			end = time.Now().Add(p.lasting)
		}
		tunnel.Down, err = drain(conn, math.MaxInt64, p.timeout, end)
	case 'U':
		if tunnel.Up, err = pour(conn, o.n, p.timeout); err == nil {
			_, err = drain(conn, 1, p.timeout, time.Time{}) // the target's K for all of it
		}
	default:
		tunnel.Answer, err = hear(conn, p.timeout)
	}
	return err
}

// hear reads what the target says before it hangs up. To hang up without a word is no answer.
func hear(conn net.Conn, timeout time.Duration) (string, error) {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return "", err
	}
	said, err := io.ReadAll(io.LimitReader(conn, maxAnswer))
	if err == nil && len(said) == 0 {
		err = io.EOF
	}
	return string(said), err
}

// drain reads want bytes, or until end when there is one, and no longer than idle for the next.
func drain(conn net.Conn, want int64, idle time.Duration, end time.Time) (int64, error) {
	buf := make([]byte, 32<<10)
	var got int64
	over := func() bool { return !end.IsZero() && !time.Now().Before(end) }
	for got < want && !over() {
		until := time.Now().Add(idle)
		if !end.IsZero() && end.Before(until) {
			until = end
		}
		if err := conn.SetDeadline(until); err != nil {
			return got, err
		}
		n, err := conn.Read(buf[:min(want-got, int64(len(buf)))])
		got += int64(n)
		if over() && errors.Is(err, os.ErrDeadlineExceeded) {
			return got, nil // the time that was asked for, and not a way that says nothing
		}
		if err != nil && got < want {
			return got, err
		}
	}
	return got, nil
}

// pour writes n bytes, and waits no longer than idle for the way to take some.
func pour(conn net.Conn, n int64, idle time.Duration) (int64, error) {
	buf := make([]byte, 32<<10)
	var sent int64
	for sent < n {
		if err := conn.SetDeadline(time.Now().Add(idle)); err != nil {
			return sent, err
		}
		wrote, err := conn.Write(buf[:min(n-sent, int64(len(buf)))])
		sent += int64(wrote)
		if err != nil {
			return sent, err
		}
	}
	return sent, nil
}
