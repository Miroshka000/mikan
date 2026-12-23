package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/runner"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

const (
	probeEvery  = 200 * time.Millisecond
	dialTimeout = 5 * time.Second
	// idleConns is the crowd of the interactive lane.
	idleConns   = 32
	idleTimeout = 90 * time.Second
)

var errGone = errors.New("the application has exited")

// downMessage is what the admin reads while nobody takes the events.
var downMessage = map[string]string{
	"ru": "Приложение аддона не запущено или не принимает соединения: события ждут его",
	"en": "The addon's application does not run or takes no connections: the events wait for it",
}

// application is the HTTP server the relay works for.
type application struct {
	base   *url.URL
	client http.RoundTripper
	// dial tells whether the application listens.
	dial func(ctx context.Context) error

	up   chan struct{} // closed once it listens
	gone chan struct{} // closed once its process has ended

	first sync.Once
	alive chan struct{} // closed by its first call
}

func newApplication(base *url.URL) *application {
	dialer := &net.Dialer{Timeout: dialTimeout}
	a := &application{base: base, up: make(chan struct{}), gone: make(chan struct{}), alive: make(chan struct{})}
	// No Proxy: the one of the environment is for the hosts of egress.
	a.client = &http.Transport{DialContext: dialer.DialContext, MaxIdleConnsPerHost: idleConns, IdleConnTimeout: idleTimeout, DisableCompression: true}
	a.dial = func(ctx context.Context) error {
		conn, err := dialer.DialContext(ctx, "tcp", base.Host)
		if err != nil {
			return err
		}
		return conn.Close()
	}
	return a
}

// probe looks for the port of the application until it opens.
func (a *application) probe(ctx context.Context) {
	for a.dial(ctx) != nil {
		if transport.Sleep(ctx, probeEvery) != nil {
			return
		}
	}
	close(a.up)
}

// sign is a call of the application, which so works already. Many read their settings before they
// listen, and would wait for a session that waits for their port.
func (a *application) sign() { a.first.Do(func() { close(a.alive) }) }

// awaitStart waits until the application listens or calls, but not longer than the host waits for
// the handshake.
func (a *application) awaitStart(ctx context.Context, log *slog.Logger) {
	limit := time.NewTimer(appWait)
	defer limit.Stop()
	select {
	case <-a.up:
	case <-a.alive:
	case <-ctx.Done():
	case <-limit.C:
		log.Warn("the application does not listen yet: the items wait for it", "app", a.base.Host)
	}
}

// ready waits until the application listens; it is a *runner.Unseen that it does not.
func (a *application) ready(ctx context.Context) error {
	select {
	case <-a.up:
		return nil
	case <-a.gone:
		return unseen(errGone)
	case <-ctx.Done():
		return unseen(ctx.Err())
	}
}

// send makes one request to the application once it listens, and gives up to a byte more of its
// answer than the panel takes. The errors leave out the address: a page may have put anything into
// its query. An application the request did not get to is a *runner.Unseen.
func (a *application) send(ctx context.Context, req *http.Request) (*transport.Response, error) {
	if err := a.ready(ctx); err != nil {
		return nil, err
	}
	req.URL.Scheme, req.URL.Host = a.base.Scheme, a.base.Host
	resp, err := a.client.RoundTrip(req)
	if dial := (*net.OpError)(nil); errors.As(err, &dial) && dial.Op == "dial" {
		return nil, unseen(unanswered(ctx, err))
	}
	if err != nil {
		return nil, unanswered(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, contract.AnswerBodyMax+1))
	if err != nil {
		return nil, unanswered(ctx, err)
	}
	return &transport.Response{Status: resp.StatusCode, Header: resp.Header, Body: body}, nil
}

func unseen(err error) error { return &runner.Unseen{Message: downMessage, Err: err} }

func unanswered(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("the application does not answer: %w", err)
}
