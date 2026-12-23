package addon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/bot"
	"github.com/Miroshka000/mikan/sdk/addon-go/events"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/bundle"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/sdktest"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
	"github.com/Miroshka000/mikan/sdk/addon-go/secrets"
	"github.com/Miroshka000/mikan/sdk/addon-go/settings"
)

// runCase runs an App against the panel of c until all its steps are served, or until the App ends
// by itself, and gives what Run would.
func runCase(t *testing.T, c sdktest.Case, author func(*App)) error {
	t.Helper()
	bootstrap := filepath.Join(t.TempDir(), "bootstrap")
	var err error
	synctest.Test(t, func(t *testing.T) {
		panel, e := sdktest.NewPanel(c, bootstrap)
		if e != nil {
			t.Fatal(e)
		}
		raw, _ := manifestOf(t, c)
		a := newTestApp(panel, raw, WithBootstrapFile(bootstrap), WithLogger(slog.New(slog.DiscardHandler)))
		author(a)
		ctx, stop := context.WithTimeout(t.Context(), caseLimit)
		defer stop()
		go func() {
			if panel.Done(ctx) == nil && transport.Sleep(ctx, time.Second) == nil {
				stop()
			}
		}()
		err = a.run(ctx)
		for _, failure := range panel.Failures() {
			t.Error(failure)
		}
	})
	return err
}

func step(method, path string, body, reply any) sdktest.Step {
	return sdktest.Step{Expect: sdktest.Expect{Method: method, Path: path, Body: body}, Reply: sdktest.Reply{Body: reply}}
}

func pollOf(lane string, items ...any) sdktest.Step {
	return step("POST", "/api/v1/addon/inbox/poll", map[string]any{"lanes": []any{lane}}, map[string]any{"items": items})
}

func answerOf(lease string, body map[string]any) sdktest.Step {
	return step("POST", "/api/v1/addon/inbox/"+lease, body, map[string]any{})
}

// keyed has a step want the idempotency key given.
func keyed(s sdktest.Step, key string) sdktest.Step {
	s.Expect.Headers = map[string]*string{"Idempotency-Key": &key}
	return s
}

func TestEvents(t *testing.T) {
	event := func(id int, kind string, data any) map[string]any {
		return map[string]any{"id": id, "lease": "l_e", "lane": "events", "kind": "event", "deadline_ms": 60000,
			"body": map[string]any{"id": id, "type": kind, "v": 1, "at": "2026-12-13T19:40:07Z", "subject": map[string]any{"user": 1042}, "data": data}}
	}
	paid := map[string]any{"amount": map[string]any{"minor": 19900, "currency": "RUB", "exp": 2}, "method": "yookassa"}
	user := map[string]any{"id": 1042}
	c := sdktest.Case{
		Session: map[string]any{"inbox": map[string]any{"lanes": []any{"control", "events"}, "max_wait_ms": 25000},
			"grant": map[string]any{"rev": 7, "scopes": []any{map[string]any{"scope": "users:grant", "objects": "all"}}}}, // a call by the event alone takes no name (api.ErrKey)
		Steps: []sdktest.Step{
			pollOf("events", event(80, "payment.paid", 5), event(81, "payment.paid", paid), event(82, "user.of_3_9", nil),
				map[string]any{"id": 90, "lease": "l_e", "lane": "events", "kind": "gap", "deadline_ms": 60000, "body": map[string]any{"after": 82, "resume": 91}}),
			keyed(step("POST", "/api/v1/users/1042/extend", map[string]any{"days": 3.0}, user), "evt:81:0"),
			keyed(step("POST", "/api/v1/users/1042/extend", map[string]any{"days": 1.0}, user), "evt:81:bonus"),
			step("POST", "/api/v1/addon/inbox/ack", map[string]any{"upto": 90.0}, map[string]any{"upto": 90}),
		},
	}
	var gap events.Gap
	err := runCase(t, c, func(a *App) {
		On(a, events.PaymentPaid, func(c *Ctx, e events.Event[events.PaymentPaidData]) error {
			if _, err := c.API.Users.ExtendUser(c, e.Subject.User, api.ExtendInputBody{Days: new(int64(3))}); err != nil {
				return err
			}
			_, err := c.API.Users.ExtendUser(api.WithKey(c, "bonus"), e.Subject.User, api.ExtendInputBody{Days: new(int64(1))})
			return err
		})
		a.Gap(func(_ *Ctx, g events.Gap) error { gap = g; return nil })
	})
	if err != nil || gap.Resume != 91 {
		t.Errorf("Run gives %v, the gap is %+v", err, gap)
	}
}

// By an event alone the panel makes the change and tells nothing of the object (manifest.mdx).
func TestGrantByAnEvent(t *testing.T) {
	c := sdktest.Case{
		Session: map[string]any{"inbox": map[string]any{"lanes": []any{"events"}, "max_wait_ms": 25000},
			"grant": map[string]any{"rev": 7, "scopes": []any{map[string]any{"scope": "users:grant", "objects": "event"}}}},
		Steps: []sdktest.Step{
			pollOf("events", eventItem(81)),
			keyed(step("POST", "/api/v1/users/1042/extend", map[string]any{"days": 3.0}, nil), "evt:81:0"),
			step("POST", "/api/v1/addon/inbox/ack", map[string]any{"upto": 81.0}, map[string]any{"upto": 81}),
		},
	}
	c.Steps[1].Reply.Status = http.StatusNoContent
	handled := 0
	if err := runCase(t, c, func(a *App) {
		On(a, events.PaymentPaid, func(c *Ctx, e events.Event[events.PaymentPaidData]) error {
			handled++
			user, err := c.API.Users.ExtendUser(c, e.Subject.User, api.ExtendInputBody{Days: new(int64(3))})
			if user != nil {
				t.Errorf("a subscription out of no answer: %+v", user)
			}
			return err
		})
	}); err != nil || handled != 1 {
		t.Errorf("Run gives %v, the event is handled %d times", err, handled)
	}
}

// An event nobody has looked at is not passed over, however long the panel does not give the settings.
func TestEventsWaitForTheSettings(t *testing.T) {
	const deliveries = 12 // over the tries of an event that fails
	c := sdktest.Case{
		Session: map[string]any{"inbox": map[string]any{"lanes": []any{"events"}, "max_wait_ms": 25000}},
		Steps: []sdktest.Step{
			pollOf("events", eventItem(81)),
			step("GET", "/api/v1/addon/settings", nil, map[string]any{"status": 403, "detail": "forbidden"}),
			step("POST", "/api/v1/addon/status", map[string]any{"status": "degraded", "code": "events_waiting"}, nil),
			step("POST", "/api/v1/addon/inbox/ack", map[string]any{"upto": 81.0}, map[string]any{"upto": 81}),
			step("POST", "/api/v1/addon/status", map[string]any{"status": "ok"}, nil),
		},
	}
	c.Steps[0].Times, c.Steps[1].Times, c.Steps[1].Reply.Status = deliveries, deliveries-1, http.StatusForbidden
	c.Steps[2].Reply.Status, c.Steps[4].Reply.Status = http.StatusNoContent, http.StatusNoContent
	c.Steps[4].Times = 2 // the first report of a run, and this trouble over
	handled := 0
	if err := runCase(t, c, func(a *App) {
		On(a, events.PaymentPaid, func(*Ctx, events.Event[events.PaymentPaidData]) error { handled++; return nil })
	}); err != nil || handled != 1 {
		t.Errorf("Run gives %v, the event is handled %d times", err, handled)
	}
}

func eventItem(id int) map[string]any {
	return map[string]any{"id": id, "lease": "l_e", "lane": "events", "kind": "event", "deadline_ms": 60000,
		"body": map[string]any{"id": id, "type": "payment.paid", "v": 1, "at": "2026-12-13T19:40:07Z", "subject": map[string]any{"user": 1042}, "data": map[string]any{}}}
}

// A loop is told to stop with the intake, and what it has begun of an update it may finish.
func TestLoopStops(t *testing.T) {
	stopItem := map[string]any{"id": "it_1", "lease": "l_1", "lane": "control", "kind": "stop", "deadline_ms": 10000, "body": map[string]any{"reason": "admin"}}
	for name, asked := range map[string]bool{"SIGTERM": false, "the panel asks": true} {
		t.Run(name, func(t *testing.T) {
			c := sdktest.Case{Steps: []sdktest.Step{step("GET", "/api/v1/addon/kv/later", nil, "value")}}
			c.Steps[0].Reply.Headers = map[string]string{"ETag": `"1"`}
			if asked {
				c.Steps = append(c.Steps, pollOf("control", stopItem), answerOf("l_1", map[string]any{"ok": true}))
				c.Steps[1].AtMS = []int64{1000, 2000} // the loop has begun by then
			}
			var stopped time.Duration
			err := runCase(t, c, func(a *App) {
				a.Go("updates", func(loop *Ctx) error {
					update, err := a.FromUpdate(json.RawMessage(`{"update_id": 1}`))
					if err != nil {
						return err
					}
					if !asked {
						if _, err := update.KV.Get(update, "later"); err != nil {
							return err
						}
					}
					<-loop.Done()
					began := time.Now()
					time.Sleep(3 * time.Second)
					if update.Err() != nil {
						t.Error("the context of an update ended with the loop's")
					}
					if asked {
						_, err = update.KV.Get(update, "later")
					}
					stopped = time.Since(began)
					return err
				})
			})
			if err != nil || stopped != 3*time.Second {
				t.Errorf("Run gives %v, the loop took %v to stop", err, stopped)
			}
		})
	}
}

func TestLoopFails(t *testing.T) {
	broken := errors.New("the bot is gone")
	for name, loop := range map[string]func(*Ctx) error{
		"an error": func(*Ctx) error { return broken },
		"a panic":  func(*Ctx) error { panic(broken) },
	} {
		c := sdktest.Case{Steps: []sdktest.Step{pollOf("control")}}
		err := runCase(t, c, func(a *App) {
			a.Go("done", func(*Ctx) error { return nil })
			a.Go("updates", func(c *Ctx) error { time.Sleep(100 * time.Millisecond); return loop(c) })
		})
		if err == nil || !strings.Contains(err.Error(), "updates") || !strings.Contains(err.Error(), broken.Error()) {
			t.Errorf("%s: Run gives %v", name, err)
		}
	}
}

func TestSecretIsNotPrinted(t *testing.T) {
	const secret = "wss_4f1c"
	check := map[string]any{"id": "it_1", "lease": "l_1", "lane": "control", "kind": "check", "deadline_ms": 30000, "body": map[string]any{}}
	c := sdktest.Case{Steps: []sdktest.Step{
		step("GET", "/api/v1/addon/settings", nil, map[string]any{"values": map[string]any{}, "secrets": map[string]any{"partner_token": map[string]any{"set": true}}}),
		pollOf("control", check),
		step("GET", "/api/v1/addon/secrets/partner_token", nil, map[string]any{"value": secret}),
		step("POST", "/api/v1/addon/secrets/partner_token/hmac", map[string]any{"data_base64": "YQ==", "alg": "hmac-sha256"}, map[string]any{"mac": "7c1e"}),
		answerOf("l_1", map[string]any{"ok": true}),
	}}
	err := runCase(t, c, func(a *App) {
		a.Check(func(c *Ctx) settings.Status {
			v, err := c.Secrets.Value(c, "partner_token")
			if err != nil || v.Reveal() != secret {
				t.Errorf("the value is not the secret: %v", err)
			}
			if mac, err := c.Secrets.Sign(c, "partner_token", "hmac-sha256", []byte("a")); err != nil || mac != "7c1e" {
				t.Errorf("the signature is %q, %v", mac, err)
			}
			if !c.Settings.SecretSet("partner_token") || c.Settings.SecretSet("other") {
				t.Error("SecretSet does not tell which secrets are set")
			}
			var journal bytes.Buffer
			slog.New(slog.NewJSONHandler(&journal, nil)).Info("a", "v", v, "in", struct{ V secrets.Value }{v})
			slog.New(slog.NewTextHandler(&journal, nil)).Info("a", "v", v)
			raw, err := json.Marshal(map[string]any{"v": v})
			if printed := fmt.Sprintf("%v %+v %#v %s %q %x", v, v, v, v, v, v) + journal.String() + string(raw); err != nil || strings.Contains(printed, secret) {
				t.Errorf("the secret is printed: %s", printed)
			}
			return settings.Status{}
		})
	})
	if err != nil {
		t.Error(err)
	}
}

// What the author has mistaken Run tells before it asks the panel for anything.
func TestMistakes(t *testing.T) {
	raw, _ := manifestOf(t, sdktest.Case{Manifest: map[string]any{"settings": nil, "secrets": map[string]any{}}})
	raw = bytes.Replace(raw, []byte(`"settings":null,`), nil, 1)
	none := func(*Ctx, *Item) (any, error) { return nil, nil }
	for want, author := range map[string]func(*App){
		"no kind":           func(a *App) { a.Handle("evnet", none) },
		"answers stop":      func(a *App) { a.Handle("stop", none) },
		"two handlers":      func(a *App) { a.Handle("check", none); a.Handle("check", none) },
		"no settings":       func(a *App) { a.Check(func(*Ctx) settings.Status { return settings.Status{} }) },
		"no contributes.ui": func(a *App) { a.PageRPC(http.NotFoundHandler()) },
		"does not have it": func(a *App) {
			On(a, events.UserCreated, func(*Ctx, events.Event[events.UserCreatedData]) error { return nil })
		},
		"others by On": func(a *App) {
			a.Handle("event", none)
			On(a, events.PaymentPaid, func(*Ctx, events.Event[events.PaymentPaidData]) error { return nil })
		},
	} {
		a := newTestApp(nil, raw, WithLogger(slog.New(slog.DiscardHandler)))
		var stderr bytes.Buffer
		a.stderr = &stderr
		author(a)
		if err := a.Run(t.Context()); err == nil || !strings.Contains(err.Error(), want) || !strings.HasPrefix(stderr.String(), "mikan: ") {
			t.Errorf("Run gives %v and prints %q, want %q", err, &stderr, want)
		}
		if err := a.Run(t.Context()); err == nil || !strings.Contains(err.Error(), "once") {
			t.Errorf("the second Run gives %v", err)
		}
	}
}

func TestManifestBesideTheProgram(t *testing.T) {
	raw, files := manifestOf(t, sdktest.Case{Handlers: map[string][]sdktest.Action{kindPageCall: nil}})
	raw = bytes.TrimSpace(raw)
	pages, _ := fs.ReadFile(files, bundle.ArchiveFile)
	a := New()
	a.options.dirs = []fs.FS{fstest.MapFS{}, fstest.MapFS{bundle.ManifestFile: {Data: raw}, bundle.ArchiveFile: {Data: pages}}}
	m, err := a.options.readManifest()
	if err != nil || m.Ref != "acme/referrals" {
		t.Fatalf("the manifest is %+v, %v", m, err)
	}
	a.options.dirs = []fs.FS{fstest.MapFS{}}
	if _, err := a.options.readManifest(); err == nil || !strings.Contains(err.Error(), "not beside the program") {
		t.Errorf("without the file: %v", err)
	}
}

func TestBotAPI(t *testing.T) {
	bootstrap := filepath.Join(t.TempDir(), "bootstrap")
	token := filepath.Join(filepath.Dir(bootstrap), "bot_token")
	t.Setenv("MIKAN_BOT_API", "")
	a := newTestApp(nil, nil, WithBootstrapFile(bootstrap), WithLogger(slog.New(slog.DiscardHandler)))
	if base, got := a.BotAPI(); base != "" || got != "" {
		t.Errorf("without a token it is %q %q", base, got)
	}
	if err := os.WriteFile(token, []byte("7:mbt_test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if base, got := a.BotAPI(); base != "http://"+panelAddress || got != "7:mbt_test" {
		t.Errorf("it is %q %q", base, got)
	}
	t.Setenv("MIKAN_BOT_API", "http://10.7.0.17:2000/")
	if base, _ := a.BotAPI(); base != "http://10.7.0.17:2000" {
		t.Errorf("the address of the environment is %q", base)
	}
	if _, err := a.FromUpdate(json.RawMessage(`{"update_id": 1}`)); err == nil {
		t.Error("FromUpdate works before Run")
	}
	if _, err := bot.ParseUpdate(json.RawMessage(`{"message": {}}`)); err == nil {
		t.Error("an update without an id is taken")
	}
}

func TestSelfCheck(t *testing.T) {
	raw, _ := manifestOf(t, sdktest.Case{})
	var out, faults bytes.Buffer
	if selfCheck(raw, []string{"-v"}, &out, &faults) || SelfCheck(raw) || out.Len()+faults.Len() > 0 {
		t.Errorf("without the flag it prints %q %q", &out, &faults)
	}
	const want = `{"ref":"acme/referrals","version":"1.4.0","addon_api":">=3.0 <4"}` + "\n"
	if !selfCheck(raw, []string{"-v", selfCheckFlag}, &out, &faults) || out.String() != want || faults.Len() > 0 {
		t.Errorf("it prints %q %q, want %q", &out, &faults, want)
	}
	out.Reset()
	if !selfCheck([]byte(`{}`), []string{selfCheckFlag}, &out, &faults) || out.Len() > 0 || faults.Len() == 0 {
		t.Errorf("a manifest that is none gives %q %q", &out, &faults)
	}
}

func TestJournalHasNoCredentials(t *testing.T) {
	const token = "7:mbt_secret"
	var out bytes.Buffer
	log := New(WithLogger(slog.New(slog.NewTextHandler(&out, nil)))).options.log
	cause := errors.New("Get http://10.7.0.17/bot" + token + "/getMe")
	log.With("base", token).WithGroup("g").Info("the token "+token, "err", cause, slog.Group("in", "raw", []byte(token), "json", json.RawMessage(token)),
		"struct", struct{ T string }{token}, "count", 3)
	if text := out.String(); strings.Contains(text, "mbt_") || !strings.Contains(text, "g.count=3") {
		t.Errorf("the journal is %s", text)
	}
	out.Reset()
	type bot struct{ Token string }
	log = New(WithLogger(slog.New(slog.NewJSONHandler(&out, nil)))).options.log
	log.Info("started", "pointer", struct{ Bot *bot }{&bot{token}}, "map", map[string]*bot{"a": {token}}, "list", []*bot{{token}},
		"clean", struct{ Bot *bot }{&bot{"none"}}, "panics", panics{})
	if text := out.String(); strings.Contains(text, "mbt_") || !strings.Contains(text, `"clean":{"Bot":{"Token":"none"}}`) {
		t.Errorf("the journal in JSON is %s", text)
	}
}

type panics struct{}

func (panics) MarshalJSON() ([]byte, error) { panic("a field that is nil") }

// The answer of a page's handler is bounded, and what announces it is not taken for it.
func TestRecorder(t *testing.T) {
	w := &recorder{header: http.Header{}}
	w.WriteHeader(http.StatusEarlyHints)
	w.WriteHeader(http.StatusCreated)
	if _, err := w.Write(make([]byte, 1<<20)); err != nil || w.status != http.StatusCreated {
		t.Errorf("the status is %d, %v", w.status, err)
	}
	if _, err := w.Write([]byte("a")); err == nil || !w.over || w.body.Len() != 1<<20 {
		t.Error("the answer has no bound")
	}
	if FromRequest(&http.Request{}) != nil {
		t.Error("a request of nobody has a Ctx")
	}
}

func TestHas(t *testing.T) {
	c := sdktest.Case{Steps: []sdktest.Step{step("GET", "/api/v1/addon/kv/k", nil, "v")}}
	c.Steps[0].Reply.Headers = map[string]string{"ETag": `"1"`}
	if err := runCase(t, c, func(a *App) {
		a.Go("once", func(c *Ctx) error {
			if !c.Has("inbox.batch") || c.Has("relay") {
				t.Error("Has does not go by the handshake")
			}
			_, err := c.KV.Get(c, "k")
			return err
		})
	}); err != nil {
		t.Error(err)
	}
}
