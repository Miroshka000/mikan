package hello

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"net"
	"slices"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"golang.org/x/crypto/cryptobyte"

	"mikan/internal/egress"
)

// theirs is what crypto/tls's server made of a client's first flight.
type theirs struct {
	taken bool // the ClientHello was read to its end and has nothing wrong
	name  string
	exts  []uint16
}

// asOf is a client whose first flight is all there, and what the server read in it.
type asOf struct {
	net.Conn
	rest *bytes.Reader
	read theirs
}

func (c *asOf) Read(b []byte) (int, error)  { return c.rest.Read(b) }
func (c *asOf) Write(b []byte) (int, error) { return len(b), nil }

var errRead = errors.New("the ClientHello was read")

var reading = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
	hello.Conn.(*asOf).read = theirs{taken: true, name: hello.ServerName, exts: hello.Extensions}
	return nil, errRead
}}

func cryptoTLS(flight []byte) theirs {
	conn := &asOf{rest: bytes.NewReader(flight)}
	_ = tls.Server(conn, reading).Handshake() // errRead, or what it did not like
	return conn.read
}

// ours is what the proxy made of the same flight: the name it read, "" with a code other than
// sni_mismatch. A name that is no host is a mismatch for every CONNECT.
func ours(t testing.TB, flight []byte) (read string, body []byte, code egress.Code) {
	t.Helper()
	switch code = codeOf(t, flight, ""); code { // for a host that no name is
	case egress.CodeSNIMismatch:
	case "":
		t.Fatalf("%x passed for no host", flight)
	default:
		return "", nil, code
	}
	var m message
	if err := m.readClientHello(bufio.NewReader(bytes.NewReader(flight))); err != nil {
		t.Fatal(err)
	}
	a, ok := parse(m.body)
	if !ok {
		t.Fatalf("%x was judged and does not parse", flight)
	}
	asked, err := manifest.NormalizeHost(a.name)
	if err != nil {
		return a.name, m.body, egress.CodeSNIMismatch
	}
	if code := codeOf(t, flight, asked); code != "" {
		t.Fatalf("%x asks for %q and is refused for it: %s", flight, asked, code)
	}
	return a.name, m.body, ""
}

// codeOf is what Open says to a client that sends flight and no more; "" when it passes.
func codeOf(t testing.TB, flight []byte, host string) egress.Code {
	t.Helper()
	up, _, err := Open(source{bytes.NewReader(flight)}, silent{t}, host)
	if err == nil {
		head := make([]byte, headerLen)
		if n, err := up.Read(head); err != nil || !bytes.HasPrefix(flight, head[:n]) {
			t.Fatalf("%x passed and does not go out: %v", flight, err)
		}
		return ""
	}
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Code == "" {
		t.Fatalf("%x: %v is no refusal with a code", flight, err)
	}
	return refusal.Code
}

// framing is how a flight carries its ClientHello, found the plain way.
type framing struct {
	message []byte
	noTLS   bool // the first record is no handshake, or has a version of nothing
	mixed   bool // so is a later one
	behind  bool // the last record has more than the ClientHello
	large   bool // it is over the limit with the headers of its records
}

func framingOf(flight []byte) (f framing) {
	size := 0
	for first := true; len(flight) >= headerLen; first = false {
		h := header(flight)
		n := min(h.size(), len(flight)-headerLen)
		content := flight[headerLen : headerLen+n]
		flight = flight[headerLen+n:]
		if h[0] != handshake || h[1] != 3 {
			f.noTLS, f.mixed = f.noTLS || first, f.mixed || !first
		}
		if h[0] != handshake {
			continue
		}
		size += headerLen + n
		f.message = append(f.message, content...)
		if len(f.message) < messageHeader {
			continue
		}
		whole := messageHeader + int(f.message[1])<<16 + int(f.message[2])<<8 + int(f.message[3])
		f.large = size > egress.HelloMaxBytes
		if len(f.message) >= whole {
			f.behind = len(f.message) > whole
			f.message = f.message[:whole]
			return f
		}
	}
	return f
}

// namesOther says whether a server_name extension of the ClientHello has a name of another type.
func namesOther(message []byte) bool {
	p, ok := partsOf(message)
	if !ok {
		return false
	}
	for _, e := range p.exts {
		var list cryptobyte.String
		if body := cryptobyte.String(e.body); e.id != extServerName || !body.ReadUint16LengthPrefixed(&list) {
			continue
		}
		var kind uint8
		var text cryptobyte.String
		for list.ReadUint8(&kind) && list.ReadUint16LengthPrefixed(&text) {
			if kind != 0 {
				return true
			}
		}
	}
	return false
}

// agree holds the proxy's reading of a flight to crypto/tls's. The two may differ in the ways of
// TestWhereCryptoTLSDiffers alone.
func agree(t testing.TB, flight []byte) {
	t.Helper()
	their := cryptoTLS(flight)
	name, message, code := ours(t, flight)
	if !their.taken {
		if code == "" {
			theirRefusal(t, message, name)
		}
		return
	}
	f := framingOf(flight)
	hidden := slices.Contains(their.exts, extECH) || slices.Contains(their.exts, extESNI)
	var explained bool
	switch code {
	case "":
		p, ok := partsOf(message)
		explained = ok && name == their.name && !hidden && !f.noTLS && !f.mixed && !f.behind && !f.large &&
			slices.EqualFunc(p.exts, their.exts, func(e extension, id uint16) bool { return e.id == id })
	case egress.CodeSNIMismatch: // a name that is no host's
		explained = name == their.name
	case egress.CodeSNIMissing:
		explained = their.name == "" && !slices.Contains(their.exts, extServerName)
	case egress.CodeECH:
		explained = hidden
	case egress.CodeNotTLS:
		explained = f.noTLS
	case egress.CodeHelloTooLarge:
		explained = f.large
	case egress.CodeHelloInvalid:
		explained = f.mixed || f.behind || namesOther(f.message)
	}
	if !explained {
		t.Fatalf("%x: crypto/tls read %q with %x; the proxy read %q and says %q", flight, their.name, their.exts, name, code)
	}
}

// theirRefusal explains a ClientHello that the proxy passes and crypto/tls refuses. The proxy
// leaves to the server what does not touch the name: with that left out crypto/tls must read
// the same name in the same bytes.
func theirRefusal(t testing.TB, message []byte, name string) {
	t.Helper()
	if cryptoTLS(records(message, 1<<14)).taken {
		t.Fatalf("%x: crypto/tls takes the message and not its records", message)
	}
	p, ok := partsOf(message)
	if !ok {
		t.Fatalf("%x passed and does not come apart", message)
	}
	i := slices.IndexFunc(p.exts, func(e extension) bool { return e.id == extServerName })
	bare := &parts{head: append(bytes.Clone(message[messageHeader:messageHeader+2+32]), 0, 0, 2, 0x13, 0x01, 1, 0), exts: p.exts[i : i+1]}
	want := name
	if last := len(name) - 1; name[last] == '.' {
		want = name[:last]
		bare.exts = []extension{{extServerName, serverName(dns(want))}}
	}
	if their := cryptoTLS(bare.record()); !their.taken || their.name != want {
		t.Fatalf("%x: the proxy read %q, crypto/tls %q (%v)", message, name, their.name, their.taken)
	}
}

// Where the proxy and crypto/tls part ways, one case for each way the fuzzing knows. In the first
// half the proxy is the stricter: the name, or whose message it is, would hang on the server.
// In the second it passes what a server refuses by itself.
func TestWhereCryptoTLSDiffers(t *testing.T) {
	hello := func(change func(*parts)) []byte { return again(t, change).record() }
	message := again(t, same).message()
	oldVersion := func(record []byte) []byte { record[1] = 2; return record }
	for what, c := range map[string]struct {
		flight []byte
		their  bool   // crypto/tls takes it
		name   string // and reads this name
		code   egress.Code
	}{
		"a name of another type first": {
			hello(func(p *parts) { p.set(extServerName, serverName(sniName{7, "evil.example"}, dns(host))) }), true, host, egress.CodeHelloInvalid,
		},
		"a name of another type alone": {
			hello(func(p *parts) { p.set(extServerName, serverName(sniName{7, host})) }), true, "", egress.CodeHelloInvalid,
		},
		"noise for an ECH": {hello(func(p *parts) { p.add(extECH, greaseECH) }), true, host, egress.CodeECH},
		"an inner ECH":     {hello(func(p *parts) { p.add(extECH, []byte{1}) }), true, host, egress.CodeECH},
		"ESNI":             {hello(func(p *parts) { p.add(extESNI, []byte{1}) }), true, host, egress.CodeECH},
		"no name":          {hello(func(p *parts) { p.drop(extServerName) }), true, "", egress.CodeSNIMissing},
		"a name of one label": {
			hello(func(p *parts) { p.set(extServerName, serverName(dns("localhost"))) }), true, "localhost", egress.CodeSNIMismatch,
		},
		"an address for a name": {
			hello(func(p *parts) { p.set(extServerName, serverName(dns("203.0.113.9"))) }), true, "203.0.113.9", egress.CodeSNIMismatch,
		},
		"bytes that are no name": {
			hello(func(p *parts) { p.set(extServerName, serverName(dns("\x00\xff"))) }), true, "\x00\xff", egress.CodeSNIMismatch,
		},
		"a warning first": {join(record(alert, []byte{1, 0x5a}), records(message, 1<<14)), true, host, egress.CodeNotTLS},
		"a warning inside": {
			join(record(handshake, message[:90]), record(alert, []byte{1, 0x5a}), record(handshake, message[90:])), true, host, egress.CodeHelloInvalid,
		},
		"a version of nothing": {oldVersion(records(message, 1<<14)), true, host, egress.CodeNotTLS},
		"a version of nothing later": {
			join(record(handshake, message[:90]), oldVersion(record(handshake, message[90:]))), true, host, egress.CodeHelloInvalid,
		},
		"a second message in the record": {record(handshake, join(message, again(t, evil).message())), true, host, egress.CodeHelloInvalid},
		"over the limit": {
			records(again(t, func(p *parts) { p.add(21, make([]byte, egress.HelloMaxBytes)) }).message(), 1<<14), true, host, egress.CodeHelloTooLarge,
		},

		"a final dot": {hello(func(p *parts) { p.set(extServerName, serverName(dns(host+"."))) }), false, "", ""},
		"an extension the proxy does not read": {
			hello(func(p *parts) { p.set(43, []byte{1, 3}) }), false, "", "", // supported_versions
		},
		"a pre-shared key that is not the last": {
			hello(func(p *parts) { p.exts = append([]extension{{41, nil}}, p.exts...) }), false, "", "",
		},
		"half a cipher suite": {
			hello(func(p *parts) { p.head = append(bytes.Clone(p.head[:34]), 0, 0, 3, 0x13, 0x01, 0x13, 1, 0) }), false, "", "",
		},
	} {
		t.Run(what, func(t *testing.T) {
			if their := cryptoTLS(c.flight); their.taken != c.their || their.name != c.name {
				t.Errorf("crypto/tls read %q (%v), want %q (%v)", their.name, their.taken, c.name, c.their)
			}
			if code := codeOf(t, c.flight, host); code != c.code {
				t.Errorf("the proxy says %q, want %q", code, c.code)
			}
			agree(t, c.flight)
		})
	}
}

// greaseECH is the body of an ECH extension as a browser fills it with noise: an outer hello under
// HKDF-SHA256 and AES-128-GCM for a config, a key and a payload that are no one's.
var greaseECH = join([]byte{0, 0, 1, 0, 1, 0x5a, 0, 32}, bytes.Repeat([]byte{0xa5}, 32), []byte{0, 144}, bytes.Repeat([]byte{0x5a}, 144))
