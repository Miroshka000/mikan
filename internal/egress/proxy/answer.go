package proxy

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"time"

	"mikan/internal/egress"
)

const (
	// established is the answer to a CONNECT that goes through. It may not have a length: what
	// follows is the tunnel's.
	established = "HTTP/1.1 200 Connection established\r\n\r\n"
	// answerTimeout is how long a client has for the only answer of a connection that ends.
	answerTimeout = time.Second
	// answerDrain is how much of what the client goes on sending is read away meanwhile.
	answerDrain = 64 << 10
	// limitRetry is Retry-After of CodeLimit: the bucket of CONNECTs has some again within the
	// second, and when a connection of its own ends the installation knows best.
	limitRetry = time.Second
)

// refusal is the answer to a request that does not go through: the status and the headers the
// contract has for code.
func refusal(code egress.Code, now time.Time) []byte {
	h := http.Header{}
	if slices.Contains(egress.Refusals, code) {
		h.Set(egress.RefusedHeader, string(code))
	}
	switch code {
	case egress.CodeMethod:
		h.Set("Allow", http.MethodConnect)
	case egress.CodeLimit:
		h.Set("Retry-After", seconds(limitRetry))
	case egress.CodeBudget:
		h.Set("Retry-After", seconds(untilTomorrow(now)))
	}
	return answer(egress.Statuses[code], h)
}

// answer is the head of an answer without a body, the last one of its connection.
func answer(status int, h http.Header) []byte {
	var out bytes.Buffer
	resp := http.Response{StatusCode: status, ProtoMajor: 1, ProtoMinor: 1, Header: h, Close: true}
	_ = resp.Write(&out) // to memory, and there is no body to fail
	return out.Bytes()
}

// untilTomorrow is how long the UTC day of now, the budget's, still goes on.
func untilTomorrow(now time.Time) time.Duration {
	return time.Unix(egress.Day(now.Add(24*time.Hour)), 0).Sub(now)
}

// seconds writes d as Retry-After has it, rounded up: a client that comes back too soon gets the
// same answer again.
func seconds(d time.Duration) string {
	return strconv.FormatInt(int64((d+time.Second-1)/time.Second), 10)
}

// hangUp sends the last bytes to client and waits for a moment until it has hung up. Closed with
// bytes that nobody has read, a ClientHello that came along with the CONNECT for one, the
// connection would be reset, and the answer lost on its way.
func hangUp(client net.Conn, last []byte) {
	defer release(client)
	if client.SetDeadline(time.Now().Add(answerTimeout)) != nil {
		return
	}
	if _, err := client.Write(last); err != nil {
		return
	}
	if half, ok := client.(halfCloser); ok && half.CloseWrite() != nil {
		return
	}
	_, _ = io.CopyN(io.Discard, client, answerDrain)
}

// halfCloser is a connection whose two ways end apart, as those of TCP do.
type halfCloser interface{ CloseWrite() error }
