package subrelay

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A client that sends its body slowly holds its upload slot for bodyWait at most, not until
// the server's ReadTimeout: the slots stay free for the others' unbind and app state.
func TestSlowBodyLetsItsSlotGo(t *testing.T) {
	p, _ := New("https://panel.example/sub/relay", "key", "sub")
	p.bodyWait = 200 * time.Millisecond
	p.client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return profileResponse(200), nil })}
	srv := httptest.NewServer(p)
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, "POST /sub/tg/session HTTP/1.1\r\nHost: sub.example\r\nContent-Length: 100\r\n\r\nx"); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatalf("no answer while the body is still coming: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestTimeout {
		t.Fatalf("status %d", resp.StatusCode)
	}
	for deadline := time.Now().Add(2 * time.Second); len(p.uploads) != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the slow upload kept its slot")
		}
	}
}

// A WAF or a site in front of the panel may answer every request without the relay's marks:
// the revocation check behind them runs once in authCheckEvery, not once for each of them,
// and its verdict stands meanwhile.
func TestRevocationCheckIsPaced(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	p, _ := New("https://panel.example/sub/relay", "key", "sub")
	p.now = func() time.Time { return now }
	p.client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return profileResponse(200), nil })}
	edgeFetch(p, "GET", tokenPath) // the panel's ticket the checks show
	checks := 0
	p.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, AuthPath) {
			checks++
		}
		resp := profileResponse(403)
		resp.Header.Del(RelayAuthHeader)
		resp.Header.Del(RelayProofHeader)
		return resp, nil
	})}
	for range 5 {
		edgeFetch(p, "GET", otherToken)
	}
	if checks != 1 {
		t.Fatalf("%d checks for five unmarked answers in a row", checks)
	}
	now = now.Add(authCheckEvery)
	edgeFetch(p, "GET", otherToken)
	if checks != 2 {
		t.Fatalf("the verdict outlived its time: %d checks", checks)
	}
}
