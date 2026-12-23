package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/sdktest"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

const (
	repoRoot     = "../../../.."
	panelAddress = "10.77.0.1:9443"
	caseLimit    = 3 * time.Hour // of the bubble's clock
)

// leaks are the credentials, the panel's address and the text all bodies of the scenarios have.
var leaks = regexp.MustCompile(`m(ab|at|bt)_|10\.77\.0\.1|sekret`)

// TestScenarios plays the cases of testdata/addons-v3/sdk/relay on the clock of synctest.
func TestScenarios(t *testing.T) {
	for _, name := range []string{"events", "sync"} {
		cases, err := sdktest.Load(repoRoot, "relay/"+name)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cases {
			t.Run(name+"/"+c.Name, func(t *testing.T) {
				dir := t.TempDir()
				synctest.Test(t, func(t *testing.T) { play(t, c, dir) })
			})
		}
	}
}

func play(t *testing.T, c sdktest.Case, dir string) {
	ctx, cancel := context.WithTimeout(t.Context(), caseLimit)
	defer cancel()
	journal := &journal{}
	o := optionsIn(t, dir, journal)
	panel, err := sdktest.NewPanel(c, o.Bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	r, err := o.assemble(panel)
	if err != nil {
		t.Fatal(err)
	}
	app := &author{t: t, out: r.out, actions: c.Handlers, handled: map[string]int{}}
	r.app.client = app
	r.app.dial = func(context.Context) error { return nil }
	term, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		if panel.Done(ctx) == nil && transport.Sleep(ctx, time.Second) == nil {
			stop()
		}
	}()
	r.app.probe(term)
	if err := r.runner.Run(term); err != nil {
		t.Errorf("it ended with %v", err)
	}
	for _, failure := range panel.Failures() {
		t.Error(failure)
	}
	for kind, want := range c.Want.Handled {
		if got := app.handled[kind]; got != want {
			t.Errorf("the application got %s %d times, want %d", kind, got, want)
		}
	}
	if leak := leaks.FindString(journal.String()); leak != "" {
		t.Errorf("the journal has %q in it", leak)
	}
	if t.Failed() {
		t.Logf("journal:\n%s", journal)
	}
}

// optionsIn are the options of a relay whose manifest and bootstrap are in dir.
func optionsIn(t *testing.T, dir string, journal io.Writer) *Options {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, "testdata", "addons-v3", "manifests", "valid", "referrals.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m["contributes"].(map[string]any), "ui")
	if raw, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	o := &Options{App: "http://127.0.0.1:8080", API: "127.0.0.1:0", Manifest: filepath.Join(dir, "addon.json"), Version: "1.0.0",
		Panel: panelAddress, Bootstrap: filepath.Join(dir, "bootstrap"), Log: slog.New(slog.NewTextHandler(journal, nil))}
	if err := os.WriteFile(o.Manifest, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return o
}

// author is the application of a case, reached without a socket.
type author struct {
	t       *testing.T
	out     http.Handler
	actions map[string][]sdktest.Action

	mu      sync.Mutex
	handled map[string]int
}

func (a *author) RoundTrip(req *http.Request) (*http.Response, error) {
	kind, isItem := strings.CutPrefix(req.URL.Path, itemPath)
	if !isItem {
		kind = kindPageCall
	}
	a.mu.Lock()
	n := a.handled[kind]
	a.handled[kind]++
	a.mu.Unlock()
	rec := httptest.NewRecorder()
	if n >= len(a.actions[kind]) {
		a.t.Errorf("the application got %s once more", req.URL)
		return rec.Result(), nil
	}
	do := a.actions[kind][n]
	if do.HTTP.Want != nil {
		got := req.Clone(req.Context())
		got.RequestURI = req.URL.RequestURI()
		if fits, err := do.HTTP.Want.Fits(got); err != nil || !fits {
			a.t.Errorf("the application got %s %s %v (%v), want %+v", req.Method, req.URL, req.Header, err, *do.HTTP.Want)
		}
	}
	for _, call := range do.Calls {
		a.call(req, call)
	}
	switch do.HTTP.Down {
	case "refused":
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	case "cut":
		return nil, io.ErrUnexpectedEOF
	}
	for name, value := range do.HTTP.Headers {
		rec.Header().Set(name, value)
	}
	text, isText := do.HTTP.Body.(string)
	if do.HTTP.Body != nil && !isText {
		rec.Header().Set("Content-Type", "application/json")
	}
	rec.WriteHeader(do.HTTP.Status)
	switch {
	case isText:
		_, _ = rec.WriteString(text)
	case do.HTTP.Body != nil:
		_ = json.NewEncoder(rec).Encode(do.HTTP.Body)
	}
	return rec.Result(), nil
}

// call calls the panel by the relay for the item of req.
func (a *author) call(req *http.Request, c sdktest.APICall) {
	raw, err := json.Marshal(c.Body)
	if err != nil {
		a.t.Error(err)
	}
	out := httptest.NewRequestWithContext(req.Context(), c.Op.Method, c.Op.Path, bytes.NewReader(raw))
	out.URL.Host, out.Host = "", "127.0.0.1:8081"
	out.Header.Set(headerItem, req.Header.Get(headerItem))
	if c.Key != "" {
		out.Header.Set(headerKey, c.Key)
	}
	rec := httptest.NewRecorder()
	a.out.ServeHTTP(rec, out)
	var refused struct {
		Detail string `json:"detail"`
	}
	if rec.Code >= http.StatusBadRequest {
		err = errors.Join(err, json.Unmarshal(rec.Body.Bytes(), &refused))
	}
	if err != nil || refused.Detail != c.Error {
		a.t.Errorf("%s: %d %s (%v), want %q", c.Op.ID, rec.Code, refused.Detail, err, c.Error)
	}
}

type journal struct {
	mu  sync.Mutex
	out bytes.Buffer
}

func (j *journal) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.out.Write(p)
}

func (j *journal) String() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.out.String()
}
