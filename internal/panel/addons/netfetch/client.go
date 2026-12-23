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

// Traffic is what a connection carried, TLS included. Down of a packed answer to a request with a text
// to hide is what it would be of the answer unpacked, and the most there may be of one that failed.
type Traffic struct{ Up, Down int64 }

// Do sends a call of the installation iid, once, and gives the host's answer, whatever its status, with the traffic it
// took, which a call that failed has as well. A call that does not come to an answer gives an
// *Error, or the cause of ctx when it is ctx that ended it. The host may have got the request even
// so. No connection of the call outlives Do.
//
// Do holds nothing of the panel's: a transaction or a lock of its caller's must not be open.
func (c *Client) Do(ctx context.Context, iid string, call *Call) (*Answer, Traffic, error) {
	var t trip
	limited, cancel := context.WithTimeout(ctx, call.timeout)
	defer cancel()
	out := c.transport(call, &t)
	defer out.CloseIdleConnections() // ends the dial and the handshake too, which do not go by limited
	resp, err := out.RoundTrip(c.request(httptrace.WithClientTrace(limited, t.trace()), call))
	if err != nil {
		return nil, t.traffic(), t.failure(ctx, limited, call, err)
	}
	defer resp.Body.Close()
	hide := len(call.hidden) > 0 && len(encodings(resp.Header)) > 0
	head := headSize(resp) // before read cuts the texts out of the headers
	if hide {
		t.hideLength(head + egress.FetchResponseMaxBytes)
	}
	answer, length, err := read(limited, iid, resp, call.hidden)
	if err == nil && hide {
		t.hideLength(head + int64(length))
	}
	if err != nil {
		return nil, t.traffic(), t.failure(ctx, limited, call, err)
	}
	if ctx.Err() != nil { // while the answer was searched, which nothing breaks off
		return nil, t.traffic(), context.Cause(ctx)
	}
	if err := limited.Err(); err != nil { // nor does the end of the call's own time
		return nil, t.traffic(), t.failure(ctx, limited, call, err)
	}
	return answer, t.traffic(), nil
}

// transport is the way out of one call: safefetch's, which takes no proxy and keeps no connection,
// over the connection the call's Way makes. It is used without an http.Client, so no redirect is
// followed, no cookie kept and no address put into an error.
func (c *Client) transport(call *Call, t *trip) *http.Transport {
	out := safefetch.Transport(safefetch.PublicOnly, egress.DialTimeout)
	out.TLSClientConfig = &tls.Config{RootCAs: c.Roots, MinVersion: tls.VersionTLS12}
	out.DisableCompression = true // read unpacks, so that it knows what it could not
	out.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		conn, err := call.dial(ctx, call.Host, call.Port) // what the address of the request says
		if err != nil {
			return nil, err
		}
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
	r.Header.Set("Accept-Encoding", acceptEncoding(r.Header, len(call.hidden) > 0))
	return r.WithContext(ctx)
}

// trip is what became of one call on its way.
type trip struct {
	up, down  atomic.Int64
	handshake atomic.Int64 // what of down came before the request went out
	noTLS     atomic.Bool  // the handshake failed
	// answer stands for all that came after the handshake; 0: that is counted as it came.
	answer int64
}

func (t *trip) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
		t.handshake.Store(t.down.Load())
		if err != nil {
			t.noTLS.Store(true)
		}
	}}
}

func (t *trip) traffic() Traffic {
	if t.answer > 0 {
		return Traffic{Up: t.up.Load(), Down: t.handshake.Load() + t.answer}
	}
	return Traffic{Up: t.up.Load(), Down: t.down.Load()}
}

// hideLength counts the answer as size bytes, whatever came. The addon finds out to a byte what is left
// of its budget, so the length of a packed page would give away the secret on it a character at a time.
func (t *trip) hideLength(size int64) { t.answer = size }

// headSize is the head of an answer as HTTP/1.1 writes it, less Content-Length, whose digits are of a
// length too.
func headSize(resp *http.Response) int64 {
	size := len(resp.Proto + " " + resp.Status + "\r\n\r\n")
	for name, values := range resp.Header {
		if name == "Content-Length" {
			continue
		}
		for _, v := range values {
			size += len(name + ": " + v + "\r\n")
		}
	}
	return int64(size)
}

// failure is the code of what went wrong. err itself goes no further: it may quote the address, a
// header or the host's words.
func (t *trip) failure(ctx, limited context.Context, call *Call, err error) error {
	if ctx.Err() != nil {
		return context.Cause(ctx) // the caller's own: an installation suspended, an addon that hung up
	}
	var dns *net.DNSError
	code := egress.CodeConnect
	switch {
	case errors.Is(err, egress.ErrAddress):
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
