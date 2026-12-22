package netfetch

import (
	"bufio"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"errors"
	"io"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"mikan/internal/egress"
)

// Answer is what a host answered, as net/fetch gives it to the addon.
type Answer struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers"`
	// Body is the body in UTF-8, "" for none; BodyBase64 is any other one, with Body nil.
	Body       *string `json:"body,omitempty"`
	BodyBase64 []byte  `json:"body_base64,omitempty"`
}

var (
	errTooLarge = errors.New("netfetch: the answer is over the limit")
	errEncoding = errors.New("netfetch: the answer does not unpack, or not every secret would be found in it")
	errNoAnswer = errors.New("netfetch: the host switched protocols")
)

// packedSlack is how much longer than its content a packed body may be: what does not pack grows
// by a few bytes in a block, and a stream of empty blocks would never end.
const packedSlack = 64 << 10

// encodingIdentity asks for an answer as it is, and is what one without a Content-Encoding has.
const encodingIdentity = "identity"

// acceptEncoding is what the panel asks the host for. A part of a packed body does not unpack, so
// a request for a range takes it as it is.
func acceptEncoding(request http.Header) string {
	if request.Get("Range") != "" {
		return encodingIdentity
	}
	return strings.Join(egress.FetchUnpacks, ", ")
}

// searchesMax bounds the answers of all installations searched at once: a search keeps a core busy,
// and an addon has the panel make them for a few bytes of traffic each.
const searchesMax = 2

// searches has a place for every search under way, never for more than half of the cores.
var searches = make(chan struct{}, max(1, min(searchesMax, runtime.GOMAXPROCS(0)/2)))

// read reads the host's answer and cuts the texts of hidden out of it. ctx ends the wait for a place
// among searches.
func read(ctx context.Context, resp *http.Response, hidden []string) (*Answer, error) {
	if resp.StatusCode == http.StatusSwitchingProtocols {
		return nil, errNoAnswer // nothing asked for it, and what follows has no end
	}
	body, unpacked, err := readBody(resp, len(hidden) > 0)
	if err != nil {
		return nil, err
	}
	headers := resp.Header
	// Without a body these two are of the one a GET would have. The length of a packed page with a
	// secret and a text of the addon's on it tells how much the two have in common.
	if unpacked || len(hidden) > 0 && len(body) == 0 {
		headers.Del("Content-Encoding")
		headers.Del("Content-Length")
	}
	if len(hidden) > 0 {
		select {
		case searches <- struct{}{}:
			defer func() { <-searches }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		whole := len(body)
		if headers, body, err = newRedactor(hidden).clean(headers, body); err != nil {
			return nil, err
		}
		if len(body) != whole {
			headers.Del("Content-Length")
		}
	}
	a := &Answer{Status: resp.StatusCode, Headers: headers}
	if utf8.Valid(body) {
		text := string(body)
		a.Body = &text
	} else {
		a.BodyBase64 = body
	}
	return a, nil
}

// readBody reads the body, unpacked when it is packed in a way the panel knows. One in another way
// comes as it is, but for a request with a secret, which might be in there unseen.
func readBody(resp *http.Response, secret bool) (body []byte, unpacked bool, err error) {
	wire := &wireBody{from: resp.Body, left: egress.FetchResponseMaxBytes + packedSlack}
	from := bufio.NewReader(wire)
	if _, err := from.Peek(1); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, false, nil // no body: of a HEAD, a 204, a 304
		}
		return nil, false, err
	}
	packed := encodings(resp.Header)
	var plain io.Reader = from
	switch {
	case len(packed) == 1 && slices.Contains(egress.FetchUnpacks, packed[0]):
		if plain, err = unpacker(packed[0], from); err != nil {
			return nil, false, wire.blame()
		}
		unpacked = true
	case len(packed) > 0 && secret:
		return nil, false, errEncoding
	}
	body, err = io.ReadAll(io.LimitReader(plain, egress.FetchResponseMaxBytes+1))
	switch {
	case len(body) > egress.FetchResponseMaxBytes:
		return nil, false, errTooLarge
	case err != nil && unpacked:
		return nil, false, wire.blame()
	case err != nil:
		return nil, false, err
	}
	return body, unpacked, nil
}

// encodings are how a body is packed, in lower case and in the order it was done.
func encodings(h http.Header) []string {
	var out []string
	for _, name := range strings.Split(strings.ToLower(strings.Join(h.Values("Content-Encoding"), ",")), ",") {
		switch name = strings.TrimSpace(name); name {
		case "", encodingIdentity:
		case "x-gzip": // RFC 9110, 8.4.1.3
			out = append(out, "gzip")
		default:
			out = append(out, name)
		}
	}
	return out
}

// unpacker reads what is packed by one of egress.FetchUnpacks.
func unpacker(encoding string, from *bufio.Reader) (io.Reader, error) {
	if encoding == "gzip" {
		return gzip.NewReader(from)
	}
	// deflate is zlib's format, and some servers send the bare stream for it.
	if head, err := from.Peek(2); err == nil && head[0]&0xf == 8 && (int(head[0])<<8|int(head[1]))%31 == 0 {
		return zlib.NewReader(from)
	}
	return flate.NewReader(from), nil
}

// wireBody is a body as it comes, bounded, which remembers what broke it: an unpacker's error is
// the packing's fault only when the bytes came whole.
type wireBody struct {
	from io.Reader
	left int64
	err  error
}

func (w *wireBody) Read(b []byte) (int, error) {
	if w.left <= 0 {
		w.err = errTooLarge
		return 0, w.err
	}
	n, err := w.from.Read(b[:min(int64(len(b)), w.left)])
	w.left -= int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		w.err = err
	}
	return n, err
}

// blame is why an unpacker failed: the bytes that did not come, or how they are packed.
func (w *wireBody) blame() error {
	if w.err != nil {
		return w.err
	}
	return errEncoding
}
