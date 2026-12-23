package addon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/bot"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/bundle"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/sdktest"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
	"github.com/Miroshka000/mikan/sdk/addon-go/kv"
	"github.com/Miroshka000/mikan/sdk/addon-go/settings"
)

const (
	repoRoot     = "../.."
	panelAddress = "10.77.0.1:9443"
	caseLimit    = 24 * time.Hour // of the bubble's clock
	archive      = "the archive of the pages"
	kindUpdate   = "update"
)

// leaks are the credentials, the panel's address and the text all bodies of the scenarios have: a
// journal must have none of them.
var leaks = regexp.MustCompile(`m(ab|at|bt)_|10\.77\.0\.1|sekret`)

// TestScenarios plays the cases of testdata/addons-v3/sdk that are of the whole SDK, on the clock of
// synctest.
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
			if c.Manifest == nil {
				continue // of the runtime alone: internal/runner plays it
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
	raw, files := manifestOf(t, c)
	a := newTestApp(panel, raw, WithBootstrapFile(bootstrap), WithLogger(slog.New(slog.NewTextHandler(journal, nil))))
	a.options.dirs = []fs.FS{files}
	author.register(a, c)
	term, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		if panel.Done(ctx) == nil && transport.Sleep(ctx, time.Second) == nil {
			stop()
		}
	}()
	if err := a.run(term); err != nil {
		t.Errorf("it ended with %v", err)
	}
	for _, failure := range panel.Failures() {
		t.Error(failure)
	}
	for kind, want := range c.Want.Handled {
		if got := author.handled[kind]; got != want {
			t.Errorf("%s handled %d times, want %d", kind, got, want)
		}
	}
	if leak := leaks.FindString(journal.String()); leak != "" {
		t.Errorf("the journal has %q in it", leak)
	}
	if t.Failed() {
		t.Logf("journal:\n%s", journal)
	}
}

func newTestApp(network http.RoundTripper, manifest []byte, opts ...Option) *App {
	a := New(append([]Option{WithPanel(panelAddress), WithManifest(manifest)}, opts...)...)
	a.options.network = network
	return a
}

// manifestOf is the manifest of a case and the archive of its pages.
func manifestOf(t *testing.T, c sdktest.Case) ([]byte, fs.FS) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, "testdata", "addons-v3", "manifests", "valid", "referrals.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	contributes, _ := m["contributes"].(map[string]any)
	if pages, _ := contributes["ui"].(map[string]any); c.Handlers[kindPageCall] != nil {
		sum := sha256.Sum256([]byte(archive))
		pages["bundle"] = "sha256:" + hex.EncodeToString(sum[:])
	} else {
		delete(contributes, "ui")
	}
	maps.Copy(m, c.Manifest)
	if raw, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	return raw, fstest.MapFS{bundle.ArchiveFile: {Data: []byte(archive)}}
}

// author is the handlers of a case.
type author struct {
	t       *testing.T
	actions map[string][]sdktest.Action

	mu      sync.Mutex
	handled map[string]int
}

func (a *author) register(app *App, c sdktest.Case) {
	for kind := range c.Handlers {
		plain := func(c *Ctx) error { _, err := a.act(c, kind); return err }
		switch kind {
		case kindConfigure:
			Settings(app, func(c *Ctx, _ map[string]any) []settings.Problem { return a.problems(c, kind) })
		case kindCheck:
			app.Check(func(c *Ctx) settings.Status {
				found := a.problems(c, kind)
				return settings.Status{State: settings.State(a.last(kind).Status), Problems: found}
			})
		case kindMigrate:
			app.OnMigrate(func(c *Ctx, from string) error {
				err := plain(c)
				if want := a.last(kind).From; want != "" && from != want {
					a.t.Errorf("the migration is from %q, want %q", from, want)
				}
				return err
			})
		case kindGrantChanged:
			app.GrantChanged(plain)
		case kindNotice:
			app.Notice(func(c *Ctx, _ *bot.Notice) error { return plain(c) })
		case kindPageCall:
			app.PageRPC(http.HandlerFunc(a.serve))
		case kindUpdate:
			app.Go(kind, func(*Ctx) error { return a.updates(app, c.Updates) })
		default:
			app.Handle(kind, func(c *Ctx, _ *Item) (any, error) { return a.act(c, kind) })
		}
	}
}

func (a *author) updates(app *App, updates []json.RawMessage) error {
	for _, update := range updates {
		c, err := app.FromUpdate(update)
		if err != nil {
			return err
		}
		if _, err := a.act(c, kindUpdate); err != nil {
			return err
		}
	}
	return nil
}

// last is the action the handler of kind did last.
func (a *author) last(kind string) sdktest.Action {
	a.mu.Lock()
	defer a.mu.Unlock()
	actions := a.actions[kind]
	return actions[min(a.handled[kind], len(actions))-1]
}

func (a *author) act(c *Ctx, kind string) (any, error) {
	a.mu.Lock()
	a.handled[kind]++
	a.mu.Unlock()
	do := a.last(kind)
	for _, use := range do.Do {
		if err := a.use(c, use); err != nil {
			return nil, err
		}
	}
	for _, call := range do.Calls {
		if err := a.call(c, call); err != nil {
			return nil, err
		}
	}
	if err := transport.Sleep(c, time.Duration(do.SleepMS)*time.Millisecond); err != nil {
		return nil, err
	}
	switch {
	case do.Panic:
		panic("the proxy http://mbt_test@10.0.0.1")
	case do.Fail:
		return nil, errors.New("the partner does not answer: mat_test_1")
	case do.Error != nil:
		return nil, Fail(do.Error.Code, do.Error.Retry, errors.New("the author's reason"))
	}
	return do.Result, nil
}

// problems is act for a handler that gives no error.
func (a *author) problems(c *Ctx, kind string) []settings.Problem {
	if _, err := a.act(c, kind); err != nil {
		a.t.Errorf("%s: %v", kind, err)
	}
	var found []settings.Problem
	for _, p := range a.last(kind).Problems {
		found = append(found, settings.Problem(p))
	}
	return found
}

// serve is the application behind the pages.
func (a *author) serve(w http.ResponseWriter, r *http.Request) {
	c := FromRequest(r)
	if c == nil || c.Caller == nil || *c.Caller != (Caller{Page: "stats", AdminRef: "adm_1", Role: "owner", Lang: "ru"}) {
		a.t.Errorf("the request has the Ctx %+v", c)
		return
	}
	if _, err := a.act(c, kindPageCall); err != nil {
		a.t.Error(err)
	}
	do := a.last(kindPageCall).HTTP
	if do.Want != nil {
		if fits, err := do.Want.Fits(r); err != nil || !fits {
			a.t.Errorf("the application got %s %s %v (%v), want %+v", r.Method, r.RequestURI, r.Header, err, *do.Want)
		}
	}
	for name, value := range do.Headers {
		w.Header().Set(name, value)
	}
	w.WriteHeader(do.Status)
	switch body := do.Body.(type) {
	case nil:
	case string:
		_, _ = io.WriteString(w, body)
	default:
		_ = json.NewEncoder(w).Encode(body)
	}
}

func (a *author) call(c *Ctx, call sdktest.APICall) error {
	op := api.Operation{ID: call.Op.ID, Method: call.Op.Method, Path: call.Op.Path, Scope: call.Op.Scope, Since: call.Op.Since,
		Idempotency: call.Op.Idempotency, Interaction: call.Op.Interaction}
	return a.expected(call.Op.ID, call.Error, c.API.Do(c, &op, api.Request{Body: call.Body}, nil))
}

// expected is err for the handler to fail with, nil for the one the case wants.
func (a *author) expected(what, want string, err error) error {
	if want == "" {
		return err
	}
	if got := codeOf(err); got != want {
		a.t.Errorf("%s: %v, want %s", what, err, want)
	}
	return nil
}

func codeOf(err error) string {
	var refused *api.Error
	switch {
	case err == nil:
		return "none"
	case errors.Is(err, kv.ErrNotFound):
		return "not_found"
	case errors.Is(err, kv.ErrConflict):
		return "conflict"
	case errors.Is(err, api.ErrScope):
		return "scope"
	case errors.Is(err, api.ErrUnsupported):
		return "unsupported"
	case errors.As(err, &refused):
		return refused.Code
	}
	return "broken"
}

func (a *author) use(c *Ctx, do sdktest.Do) error {
	switch {
	case do.Settings != nil:
		for name, want := range do.Settings {
			if c.Settings.Has(name) != (want != nil) || want != nil && c.Settings.Int(name) != *want {
				a.t.Errorf("the setting %s is %d", name, c.Settings.Int(name))
			}
		}
	case do.Can != nil:
		for asked, want := range do.Can {
			scope, object, named := strings.Cut(asked, " ")
			var objects []addonauth.Selector
			if named {
				objects = append(objects, addonauth.Selector(object))
			}
			if c.Can(scope, objects...) != want {
				a.t.Errorf("Can(%s) is not %v", asked, want)
			}
		}
	case do.Degraded != nil:
		c.Degraded(do.Degraded.Code, do.Degraded.Message)
	case do.Recovered != "":
		c.Recovered(do.Recovered)
	case do.Subject != nil:
		a.subject(c, *do.Subject, do.Linked)
	case do.Fetch != nil:
		return a.expected("Fetch", do.Error, a.fetch(c, do.Fetch))
	case do.Verify != nil:
		v := do.Verify
		valid, err := c.Secrets.Verify(c, v.Secret, v.Alg, []byte(v.Data), v.MAC)
		if err == nil && valid != v.Valid {
			a.t.Errorf("the signature by %s is valid: %v", v.Alg, valid)
		}
		return a.expected("Verify", do.Error, err)
	case do.KV != nil:
		got, err := a.store(c, do.KV)
		if err == nil && got != do.KV.Want {
			a.t.Errorf("kv %s %s gave %q, want %q", do.KV.Op, do.KV.Key, got, do.KV.Want)
		}
		return a.expected("kv "+do.KV.Op, do.Error, err)
	}
	return nil
}

func (a *author) subject(c *Ctx, account string, linked int64) {
	var got string
	var user int64
	if c.Subject != nil {
		got = c.Subject.Account
		if c.Subject.Link != nil {
			user = c.Subject.Link.User
		}
	}
	if got != account || user != linked {
		a.t.Errorf("the subject is %q with %d linked, want %q with %d", got, user, account, linked)
	}
}

// fetch makes the request as authors do who forget the context.
func (a *author) fetch(c *Ctx, f *sdktest.Fetch) error {
	req, err := http.NewRequest(f.Method, f.URL, strings.NewReader(f.Body)) //nolint:noctx // on purpose: the SDK is to add the handler's
	if err != nil {
		return err
	}
	for name, value := range f.Headers {
		req.Header.Set(name, value)
	}
	resp, err := c.Secrets.Fetch(req, f.Secrets...)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if resp.StatusCode != f.Status || string(body) != f.Answer {
		a.t.Errorf("the host answered %d %q", resp.StatusCode, body)
	}
	return err
}

func (a *author) store(c *Ctx, op *sdktest.KV) (string, error) {
	switch op.Op {
	case "get":
		e, err := c.KV.Get(c, op.Key)
		if err == nil && e.Version != op.Version {
			a.t.Errorf("kv %s is of the version %d, want %d", op.Key, e.Version, op.Version)
		}
		return string(e.Value), err
	case "put":
		return "", c.KV.Put(c, op.Key, []byte(op.Value), conditions(op)...)
	case "delete":
		return "", c.KV.Delete(c, op.Key, conditions(op)...)
	case "incr":
		sum, err := c.KV.Incr(c, op.Key, op.By)
		if err == nil && sum != op.Version {
			a.t.Errorf("kv %s counts %d, want %d", op.Key, sum, op.Version)
		}
		return "", err
	case "list":
		var got []string
		for e, err := range c.KV.All(c, op.Key) {
			if err != nil {
				return "", err
			}
			got = append(got, e.Key+"="+string(e.Value))
		}
		return strings.Join(got, " "), nil
	}
	return batch(c, op.Batch)
}

func batch(c *Ctx, asked []sdktest.KV) (string, error) {
	var ops []kv.Op
	for _, op := range asked {
		switch op.Op {
		case "get":
			ops = append(ops, kv.Read(op.Key))
		case "put":
			ops = append(ops, kv.Write(op.Key, json.RawMessage(op.Value), conditions(&op)...))
		default:
			ops = append(ops, kv.Remove(op.Key, conditions(&op)...))
		}
	}
	results, err := c.KV.Batch(c, ops...)
	var got []string
	for i, r := range results {
		switch {
		case r.Err != nil:
			got = append(got, r.Key+":"+codeOf(r.Err))
		case asked[i].Op == "get":
			got = append(got, r.Key+"="+string(r.Value))
		default:
			got = append(got, r.Key)
		}
	}
	return strings.Join(got, " "), err
}

func conditions(op *sdktest.KV) []kv.Option {
	var opts []kv.Option
	if op.TTLS > 0 {
		opts = append(opts, kv.TTL(time.Duration(op.TTLS)*time.Second))
	}
	if op.IfAbsent {
		opts = append(opts, kv.IfAbsent())
	}
	if op.IfVersion > 0 {
		opts = append(opts, kv.IfVersion(op.IfVersion))
	}
	return opts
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
