package netfetch

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"sync/atomic"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/egress"
	"mikan/internal/panel/safefetch"
)

// Client sends the calls of all installations. The zero Client is ready.
type Client struct {
	// Roots are who a host's certificate is checked against; nil: the system's. Tests set it, as
	// they let 127.0.0.1 in by the Way they give.
	Roots *x509.CertPool
	// Agent is the User-Agent of a request whose addon names none; "": net/http's.
	Agent string
}

// Traffic is what a connection carried, TLS included.
type Traffic struct{ Up, Down int64 }

// Do sends a call of the installation iid, once, and gives the host's answer, whatever its status, with the traffic it
// took, which a call that failed has as well. A call that does not come to an answer gives an
// *Error, or the cause of ctx when it is ctx that ended it. The host may have got the request even
// so.
//
// Do holds nothing of the panel's: a transaction or a lock of its caller's must not be open.
func (c *Client) Do(ctx context.Context, iid string, call *Call) (*Answer, Traffic, error) {
	var t trip
	limited, cancel := context.WithTimeout(ctx, call.timeout)
	defer cancel()
	resp, err := c.transport(call, &t).RoundTrip(c.request(httptrace.WithClientTrace(limited, t.trace()), call))
	if err != nil {
		return nil, t.traffic(), t.failure(ctx, limited, call, err)
	}
	defer resp.Body.Close()
	answer, err := read(limited, iid, resp, call.hidden)
	if err != nil {
		return nil, t.traffic(), t.failure(ctx, limited, call, err)
	}
	if ctx.Err() != nil { // while the answer was searched, which nothing breaks off
		return nil, t.traffic(), context.Cause(ctx)
	}
	return answer, t.traffic(), nil
}

// transport is the way out of one call: safefetch's, which takes no proxy, keeps no connection
// and judges each address as it is dialled. It is used without an http.Client, so no redirect is
// followed, no cookie kept and no address put into an error.
func (c *Client) transport(call *Call, t *trip) *http.Transport {
	out := safefetch.Transport(t.judge(call.reach), egress.DialTimeout)
	out.TLSClientConfig = &tls.Config{RootCAs: c.Roots, MinVersion: tls.VersionTLS12}
	out.DisableCompression = true // read unpacks, so that it knows what it could not
	dial := out.DialContext
	out.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		t.connected.Store(true)
		return &counted{Conn: conn, trip: t}, nil
	}
	return out
}

// request is the call as net/http sends it.
func (c *Client) request(ctx context.Context, call *Call) *http.Request {
	d := call.out
	r := &http.Request{Method: d.method, URL: d.url, Host: d.url.Host, Header: d.header.Clone(),
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1}
	if len(d.body) > 0 {
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(d.body)), int64(len(d.body))
	}
	if c.Agent != "" && r.Header.Get("User-Agent") == "" {
		r.Header.Set("User-Agent", c.Agent)
	}
	r.Header.Set("Accept-Encoding", acceptEncoding(r.Header))
	return r.WithContext(ctx)
}

// trip is what became of one call on its way.
type trip struct {
	up, down  atomic.Int64
	closed    atomic.Bool // an address was refused
	connected atomic.Bool // another one of the name's was not
	noTLS     atomic.Bool // the handshake failed
}

var errClosedAddress = errors.New("netfetch: a closed address")

// judge is the policy of the call's addresses, which remembers a refusal: of several addresses
// net gives the first error, and an address that is closed is told from one that is down.
func (t *trip) judge(policy func(netip.Addr) error) safefetch.Policy {
	return func(a netip.Addr) error {
		if policy(a) != nil {
			t.closed.Store(true)
			return errClosedAddress
		}
		return nil
	}
}

func (t *trip) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
		if err != nil {
			t.noTLS.Store(true)
		}
	}}
}

func (t *trip) traffic() Traffic { return Traffic{Up: t.up.Load(), Down: t.down.Load()} }

// failure is the code of what went wrong. err itself goes no further: it may quote the address, a
// header or the host's words.
func (t *trip) failure(ctx, limited context.Context, call *Call, err error) error {
	if ctx.Err() != nil {
		return context.Cause(ctx) // the caller's own: an installation suspended, an addon that hung up
	}
	var dns *net.DNSError
	code := egress.CodeConnect
	switch {
	case t.closed.Load() && !t.connected.Load():
		return denied(egress.CodeAddress, call.Host, call.Port)
	case errors.Is(err, errTooLarge):
		code = egress.CodeTooLarge
	case errors.Is(err, errEncoding):
		code = egress.CodeEncoding
	case limited.Err() != nil:
		code = egress.CodeTimeout
	case errors.As(err, &dns):
		code = egress.CodeDNS
	case safefetch.Timeout(err):
		code = egress.CodeTimeout
	case t.noTLS.Load():
		code = egress.CodeTLS
	}
	e := &Error{Code: addonauth.CodeFetchFailed, Value: string(code), Result: code, Host: call.Host, Port: call.Port}
	if code == egress.CodeTimeout {
		e.Code, e.Value = addonauth.CodeFetchTimeout, ""
	}
	return e
}

// counted is a connection that counts its traffic.
type counted struct {
	net.Conn
	trip *trip
}

func (c *counted) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.trip.down.Add(int64(n))
	return n, err
}

func (c *counted) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.trip.up.Add(int64(n))
	return n, err
}
