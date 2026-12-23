package sdktest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
)

const (
	pathSession = "/api/v1/addon/session"
	pathPoll    = "/api/v1/addon/inbox/poll"
	pathStatus  = "/api/v1/addon/status"
	// pathSettings is asked by an SDK before the first handler, whatever the case is about.
	pathSettings = "/api/v1/addon/settings"
)

// Panel is the panel of a case, as the transport of the SDK's HTTP client: no socket is opened, so
// a test may run on the clock of testing/synctest.
//
// What no step takes it answers as a panel with nothing to say: a handshake with a session, a poll
// with nothing once its wait is over, a status of ok with 204, the settings with those of an admin who
// saved nothing. Any other request fails the case.
type Panel struct {
	c         Case
	bootstrap string
	began     time.Time

	mu       sync.Mutex
	served   []int           // how many requests each step has taken
	ids      map[string]bool // steps served whole
	moved    chan struct{}   // closed and replaced whenever a step is served
	failures []string
	pending  int
	sessions int
	rotated  int
	revoked  bool // a step with Revokes is served
}

// NewPanel begins the case; bootstrap is the file the SDK reads its bootstrap from.
func NewPanel(c Case, bootstrap string) (*Panel, error) {
	p := &Panel{c: c, bootstrap: bootstrap, began: time.Now(), served: make([]int, len(c.Steps)), ids: map[string]bool{}, moved: make(chan struct{})}
	if err := p.rotate(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Panel) rotate() error {
	p.rotated++
	return os.WriteFile(p.bootstrap, []byte(Bootstrap(p.rotated)+"\n"), 0o600)
}

// Bootstrap is the n-th bootstrap of a case, from 1.
func Bootstrap(n int) string { return "mab_test_" + strconv.Itoa(n) }

// Done waits until every step is served.
func (p *Panel) Done(ctx context.Context) error {
	for {
		p.mu.Lock()
		left, moved := p.left(), p.moved
		p.mu.Unlock()
		if len(left) == 0 {
			return nil
		}
		select {
		case <-moved:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (p *Panel) left() []string {
	var left []string
	for i, s := range p.c.Steps {
		if p.served[i] < Times(s.Times) {
			left = append(left, fmt.Sprintf("step %d %s %s %s", i+1, s.ID, s.Expect.Method, s.Expect.Path))
		}
	}
	return left
}

// Failures are what went otherwise than the case says.
func (p *Panel) Failures() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := slices.Clone(p.failures)
	for _, step := range p.left() {
		out = append(out, "never asked: "+step)
	}
	if want := p.c.Want.Sessions; want > 0 && p.sessions != want {
		out = append(out, fmt.Sprintf("%d handshakes, want %d", p.sessions, want))
	}
	return out
}

type request struct {
	method, path string
	header       http.Header
	raw          []byte
	body         any
}

// RoundTrip implements http.RoundTripper.
func (p *Panel) RoundTrip(req *http.Request) (*http.Response, error) {
	r := request{method: req.Method, path: req.URL.RequestURI(), header: req.Header}
	if req.Body != nil {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		r.raw = raw
		_ = json.Unmarshal(raw, &r.body) // an archive is no JSON
	}
	reply, err := p.answer(req.Context(), r)
	if err != nil {
		return nil, err
	}
	if reply.Broken {
		return nil, io.ErrUnexpectedEOF
	}
	return response(req, reply)
}

func (p *Panel) answer(ctx context.Context, r request) (Reply, error) {
	p.mu.Lock()
	revoked := p.revoked
	p.mu.Unlock()
	if revoked {
		return Reply{Status: http.StatusUnauthorized, Body: map[string]any{"status": http.StatusUnauthorized, "detail": "unauthorized"}}, nil
	}
	if r.path == pathSession {
		p.mu.Lock()
		p.sessions++
		p.mu.Unlock()
	}
	if r.path == pathPoll {
		return p.poll(ctx, r)
	}
	p.mu.Lock()
	i := p.match(r)
	if i >= 0 {
		p.served[i]++
	}
	p.mu.Unlock()
	if i >= 0 {
		return p.serve(ctx, i, r)
	}
	switch body, _ := r.body.(map[string]any); {
	case r.path == pathSession:
		return p.session(Reply{}), nil
	case r.path == pathStatus && body["status"] == "ok":
		return Reply{Status: http.StatusNoContent}, nil
	case r.path == pathSettings:
		return Reply{Body: map[string]any{"values": map[string]any{}, "secrets": map[string]any{}, "rev": 0, "verified": "unchecked"}}, nil
	}
	p.fail("unexpected %s %s %v %s", r.method, r.path, r.header, r.raw)
	return Reply{Status: http.StatusTeapot}, nil
}

// poll holds a poll until a step has something for it or its wait is over.
func (p *Panel) poll(ctx context.Context, r request) (Reply, error) {
	p.mu.Lock()
	p.pending++
	if p.pending > contract.PendingPollsMax {
		p.failures = append(p.failures, "more polls wait than the panel lets")
	}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.pending--
		p.mu.Unlock()
	}()
	body, _ := r.body.(map[string]any)
	wait, _ := body["wait_ms"].(float64)
	over := time.NewTimer(time.Duration(wait) * time.Millisecond)
	defer over.Stop()
	for {
		p.mu.Lock()
		i, moved := p.match(r), p.moved
		var soon <-chan time.Time
		if i >= 0 {
			step := p.c.Steps[i]
			early := time.Duration(0)
			if len(step.AtMS) > 0 {
				early = time.Duration(step.AtMS[0])*time.Millisecond - time.Since(p.began)
			}
			if early <= 0 && (step.After == "" || p.ids[step.After]) {
				p.served[i]++
				p.mu.Unlock()
				return p.serve(ctx, i, r)
			}
			if early > 0 {
				soon = time.After(early)
			}
		}
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return Reply{}, ctx.Err()
		case <-over.C:
			return Reply{Status: http.StatusOK, Body: map[string]any{"items": []any{}}}, nil
		case <-moved:
		case <-soon:
		}
	}
}

// match is the first step not served yet that r is, -1 for none. The caller holds mu.
func (p *Panel) match(r request) int {
	for i, s := range p.c.Steps {
		if p.served[i] < Times(s.Times) && s.Expect.is(r) {
			return i
		}
	}
	return -1
}

// Fits tells whether an application got what e says.
func (e *Expect) Fits(req *http.Request) (bool, error) {
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		return false, err
	}
	r := request{method: req.Method, path: req.RequestURI, header: req.Header, raw: raw}
	_ = json.Unmarshal(raw, &r.body) // a request may have none
	return e.is(r), nil
}

func (e *Expect) is(r request) bool {
	if e.Method != r.method || e.Path != r.path {
		return false
	}
	for name, want := range e.Headers {
		got, there := r.header.Get(name), len(r.header.Values(name)) > 0
		switch {
		case want == nil:
			if there {
				return false
			}
		case strings.HasSuffix(*want, "*"):
			if !strings.HasPrefix(got, strings.TrimSuffix(*want, "*")) {
				return false
			}
		case got != *want:
			return false
		}
	}
	if text, isText := e.Body.(string); isText {
		return text == string(r.raw)
	}
	return e.Body == nil || includes(r.body, e.Body)
}

// includes tells whether got has everything of want: the fields of objects, lists and values as
// they are.
func includes(got, want any) bool {
	fields, isObject := want.(map[string]any)
	if !isObject {
		return reflect.DeepEqual(got, want)
	}
	have, _ := got.(map[string]any)
	for name, value := range fields {
		if there, ok := have[name]; !ok || !includes(there, value) {
			return false
		}
	}
	return true
}

// serve answers by step i, which the caller has counted in served while it held mu: two polls that
// wait at once must not both get it.
func (p *Panel) serve(ctx context.Context, i int, r request) (Reply, error) {
	step := p.c.Steps[i]
	p.mu.Lock()
	if step.After != "" && !p.ids[step.After] {
		p.failures = append(p.failures, fmt.Sprintf("step %d came before %s", i+1, step.After))
	}
	if at := time.Since(p.began); !within(at, step.AtMS) {
		p.failures = append(p.failures, fmt.Sprintf("step %d came at %v, want %v ms", i+1, at, step.AtMS))
	}
	p.mu.Unlock()
	if step.AfterMS > 0 {
		t := time.NewTimer(time.Duration(step.AfterMS) * time.Millisecond)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
			return Reply{}, ctx.Err()
		}
	}
	if step.Rotate {
		if err := p.rotate(); err != nil {
			return Reply{}, err
		}
	}
	p.mu.Lock()
	if p.served[i] == Times(step.Times) {
		p.ids[step.ID] = true
		p.revoked = p.revoked || step.Revokes
	}
	close(p.moved)
	p.moved = make(chan struct{})
	p.mu.Unlock()
	if r.path == pathSession && step.Reply.Status == 0 && !step.Reply.Broken {
		return p.session(step.Reply), nil
	}
	return step.Reply, nil
}

// session is the usual answer to a handshake with the case's own fields over it and those of the
// step over both.
func (p *Panel) session(step Reply) Reply {
	p.mu.Lock()
	defer p.mu.Unlock()
	body := map[string]any{
		"token": "mat_test_" + strconv.Itoa(p.sessions), "expires_in": 900, "addon_api": "3.0",
		"addon":    map[string]any{"iid": "referrals", "ref": "acme/referrals", "version": "1.4.0", "epoch": 7},
		"features": []any{"inbox.batch"},
		"grant":    map[string]any{"rev": 7, "state": "active", "scopes": []any{}, "contacts": map[string]any{"window_days": 180}, "denied_optional": []any{}, "inactive": []any{}},
		"limits":   map[string]any{"rps": 20, "mutations": 5},
		"inbox":    map[string]any{"lanes": []any{"control"}, "max_wait_ms": 25000}, "deprecations": []any{},
	}
	maps.Copy(body, p.c.Session)
	if own, ok := step.Body.(map[string]any); ok {
		maps.Copy(body, own)
	}
	return Reply{Status: http.StatusOK, Body: body}
}

func (p *Panel) fail(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failures = append(p.failures, fmt.Sprintf(format, args...))
}

func response(req *http.Request, r Reply) (*http.Response, error) {
	if r.Status == 0 {
		r.Status = http.StatusOK
	}
	resp := &http.Response{StatusCode: r.Status, Header: http.Header{}, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Request: req}
	var raw []byte
	switch body := r.Body.(type) {
	case nil:
	case string: // as it is, JSON or not
		raw = []byte(body)
	default:
		var err error
		if raw, err = json.Marshal(body); err != nil {
			return nil, err
		}
		resp.Header.Set("Content-Type", "application/json")
	}
	for name, value := range r.Headers {
		resp.Header.Set(name, value)
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	return resp, nil
}
