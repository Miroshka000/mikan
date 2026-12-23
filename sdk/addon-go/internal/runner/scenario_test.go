package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/bundle"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/runner"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/sdktest"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

const (
	repoRoot     = "../../../.."
	panelAddress = "10.77.0.1:9443"
	// secretBody is in the bodies of the scenarios: a journal must have none of it.
	secretBody = "sekret"
	caseLimit  = 24 * time.Hour // of the bubble's clock
)

// TestScenarios plays the cases of testdata/addons-v3/sdk that are of the runtime. The clock is
// synctest's.
func TestScenarios(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(repoRoot, "testdata", "addons-v3", "sdk", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no scenarios: %v", err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		cases, err := sdktest.Load(repoRoot, name)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cases {
			if c.Manifest != nil {
				continue // of the whole SDK: the App plays it
			}
			t.Run(name+"/"+c.Name, func(t *testing.T) {
				bootstrap := filepath.Join(t.TempDir(), "bootstrap")
				synctest.Test(t, func(t *testing.T) { play(t, c, bootstrap) })
			})
		}
	}
}

func play(t *testing.T, c sdktest.Case, bootstrap string) {
	ctx, cancel := context.WithTimeout(t.Context(), caseLimit)
	defer cancel()
	panel, err := sdktest.NewPanel(c, bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	journal := &journal{}
	author := &author{t: t, actions: c.Handlers, handled: map[string]int{}}
	run := assemble(t, c, panel, bootstrap, author, slog.New(slog.NewTextHandler(journal, nil)))
	term, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		wait := time.Duration(c.StopAtMS) * time.Millisecond
		if wait == 0 {
			wait = time.Second
			if panel.Done(ctx) != nil {
				return
			}
		}
		if transport.Sleep(ctx, wait) != nil {
			return
		}
		if c.Want.Exit == "" {
			stop()
		}
	}()
	began := time.Now()
	err = run.Run(term)
	end := time.Since(began)
	for _, failure := range panel.Failures() {
		t.Error(failure)
	}
	checkExit(t, c.Want.Exit, err)
	if b := c.Want.EndMS; len(b) == 2 && (end.Milliseconds() < b[0] || end.Milliseconds() > b[1]) {
		t.Errorf("it ended after %v, want %v ms", end, b)
	}
	for kind, want := range c.Want.Handled {
		if got := author.handled[kind]; got != want {
			t.Errorf("%s handled %d times, want %d", kind, got, want)
		}
	}
	text := journal.String() + fmt.Sprint(err)
	if leak := regexp.MustCompile(`m(ab|at|bt)_|10\.77\.0\.1|` + secretBody).FindString(text); leak != "" {
		t.Errorf("the journal has %q in it", leak)
	}
	if t.Failed() {
		t.Logf("journal:\n%s", journal)
	}
}

// Of several troubles the panel hears the latest, ten seconds apart, and ok after the last one.
func TestStatus(t *testing.T) {
	bootstrap := filepath.Join(t.TempDir(), "bootstrap")
	synctest.Test(t, func(t *testing.T) {
		report := func(status, code string, at int64) sdktest.Step {
			body := map[string]any{"status": status}
			if code != "" {
				body["code"] = code
			}
			return sdktest.Step{Expect: sdktest.Expect{Method: "POST", Path: "/api/v1/addon/status", Body: body}, Reply: sdktest.Reply{Status: 204}, AtMS: []int64{at, at}}
		}
		c := sdktest.Case{Steps: []sdktest.Step{report("ok", "", 0), report("degraded", "second", 10_000), report("degraded", "first", 20_000), report("ok", "", 30_000)}}
		panel, err := sdktest.NewPanel(c, bootstrap)
		if err != nil {
			t.Fatal(err)
		}
		run := assemble(t, c, panel, bootstrap, &author{t: t}, slog.New(slog.DiscardHandler))
		ctx, stop := context.WithCancel(t.Context())
		go func() {
			time.Sleep(time.Second)
			run.Status().Report("first", map[string]string{"en": "a"})
			run.Status().Report("second", map[string]string{"en": "b"})
			time.Sleep(15 * time.Second)
			run.Status().Clear("second")
			time.Sleep(10 * time.Second)
			run.Status().Clear("first")
			_ = panel.Done(ctx)
			stop()
		}()
		if err := run.Run(ctx); err != nil {
			t.Error(err)
		}
		for _, failure := range panel.Failures() {
			t.Error(failure)
		}
	})
}

func TestUnknownKindOfAHandler(t *testing.T) {
	if _, err := runner.New(nil, nil, map[string]runner.Handler{"evnet": nil}, runner.Options{}); err == nil {
		t.Error("a handler of no kind is taken")
	}
}

func assemble(t *testing.T, c sdktest.Case, panel http.RoundTripper, bootstrap string, a *author, log *slog.Logger) *runner.Runner {
	h, err := transport.NewHTTP(panelAddress, panel)
	if err != nil {
		t.Fatal(err)
	}
	config := session.Config{SDK: "go/1.0.0", Ref: "acme/referrals", Version: "1.4.0", Features: contract.PanelFeatures, BootstrapFile: bootstrap, Log: log}
	options := runner.Options{Log: log, Contained: !c.External}
	if c.Bundle != "" {
		options.Bundle = &bundle.Bundle{SHA256: "sha256:test", Data: []byte(c.Bundle)}
		config.UIBundle = options.Bundle.SHA256
	}
	s := session.New(h, config)
	tr := transport.New(h, s)
	a.client = api.New(tr, s, log)
	handlers := map[string]runner.Handler{}
	for kind := range c.Handlers {
		handlers[kind] = a.handle
	}
	run, err := runner.New(s, tr, handlers, options)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func checkExit(t *testing.T, want string, err error) {
	t.Helper()
	var fatal *session.Fatal
	switch {
	case want == "" && err != nil:
		t.Errorf("it ended with %v", err)
	case want != "" && (!errors.As(err, &fatal) || fatal.Code != want):
		t.Errorf("it ended with %v, want %s", err, want)
	}
}

// author is the handlers of a case.
type author struct {
	t       *testing.T
	client  *api.Client
	actions map[string][]sdktest.Action

	mu      sync.Mutex
	handled map[string]int
}

func (a *author) handle(ctx context.Context, it *runner.Item) (any, error) {
	a.mu.Lock()
	n := a.handled[it.Kind]
	a.handled[it.Kind]++
	a.mu.Unlock()
	actions := a.actions[it.Kind]
	do := actions[min(n, len(actions)-1)]
	for _, c := range do.Calls {
		for range sdktest.Times(c.Times) {
			if err := a.call(ctx, c); err != nil {
				return nil, err
			}
		}
	}
	if err := transport.Sleep(ctx, time.Duration(do.SleepMS)*time.Millisecond); err != nil {
		return nil, err
	}
	switch {
	case do.Panic:
		panic("the proxy http://mbt_test@" + "10.0.0.1")
	case do.Fail:
		return nil, errors.New("the partner does not answer: mat_test_1")
	case do.Error != nil:
		return nil, &runner.Failure{Code: do.Error.Code, Retry: do.Error.Retry}
	}
	return do.Result, nil
}

func (a *author) call(ctx context.Context, c sdktest.APICall) error {
	if c.Key != "" {
		ctx = api.WithKey(ctx, c.Key)
	}
	op := api.Operation{ID: c.Op.ID, Method: c.Op.Method, Path: c.Op.Path, Scope: c.Op.Scope, Since: c.Op.Since, Rate: c.Op.Rate,
		Idempotency: c.Op.Idempotency, Interaction: c.Op.Interaction, Event: c.Op.Event, Silent: c.Op.Silent}
	var out json.RawMessage
	err := a.client.Do(ctx, &op, api.Request{Body: c.Body}, &out)
	var refused *api.Error
	switch {
	case c.Error == "":
		return err
	case c.Error == "scope" && errors.Is(err, api.ErrScope), c.Error == "unsupported" && errors.Is(err, api.ErrUnsupported),
		c.Error == "key" && errors.Is(err, api.ErrKey),
		c.Error == "broken" && err != nil && !errors.As(err, &refused):
	case !errors.As(err, &refused) || refused.Code != c.Error:
		a.t.Errorf("%s: %v, want %s", c.Op.ID, err, c.Error)
	}
	return nil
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
