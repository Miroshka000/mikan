package proxy

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strconv"

	"mikan/internal/egress"
)

// request is what a client asks the proxy for.
type request struct {
	// tunnel: it is a CONNECT. A request of another method has nothing below.
	tunnel bool
	host   string // as it came
	port   int
	// ahead is what the client sent along with the request: the beginning of its ClientHello.
	ahead []byte
}

// badRequest is the HTTP status for what is no request of HTTP/1.x for a host and a port, or a
// longer one than a client may send. The contract has no code for it: no client that means to
// go anywhere sends one.
type badRequest int

func (b badRequest) Error() string { return "proxy: " + http.StatusText(int(b)) }

// readRequest reads the first request of a connection, ConnectMaxBytes of it at most, and
// nothing of what comes after beyond ahead. An error is a badRequest, or how the connection
// ended before the request did.
func readRequest(r io.Reader) (request, error) {
	h := &head{r: r, left: egress.ConnectMaxBytes}
	buf := bufio.NewReader(h)
	req, err := http.ReadRequest(buf)
	switch {
	case err != nil && h.err != nil:
		return request{}, h.err
	case err != nil:
		return request{}, badRequest(http.StatusBadRequest)
	case req.Method != http.MethodConnect:
		return request{}, nil
	case req.ProtoMajor != 1:
		return request{}, badRequest(http.StatusHTTPVersionNotSupported)
	}
	// The first line as it came: net/http reads a URL out of it, whose user, path and query are
	// parts of no tunnel's name.
	host, service, err := net.SplitHostPort(req.RequestURI)
	if err != nil {
		return request{}, badRequest(http.StatusBadRequest)
	}
	port, err := strconv.ParseUint(service, 10, 16)
	if err != nil || port == 0 {
		return request{}, badRequest(http.StatusBadRequest)
	}
	ahead, err := buf.Peek(buf.Buffered())
	return request{tunnel: true, host: host, port: int(port), ahead: ahead}, err
}

// head reads a request up to its limit, and remembers how the connection ended: net/http does
// not tell that from a request of no form.
type head struct {
	r    io.Reader
	left int
	err  error
}

func (h *head) Read(b []byte) (int, error) {
	if h.left == 0 {
		h.err = badRequest(http.StatusRequestHeaderFieldsTooLarge)
		return 0, h.err
	}
	n, err := h.r.Read(b[:min(len(b), h.left)])
	h.left, h.err = h.left-n, err
	return n, err
}
