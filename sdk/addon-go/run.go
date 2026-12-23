package addon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/runner"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

const (
	// The limits of a request out of the addon, whose whole time is the caller's to bound.
	dialTimeout   = 10 * time.Second
	answerTimeout = 30 * time.Second

	// loopPauseMax bounds the pause before a loop is started again without the settings.
	loopPauseMax = 30 * time.Second
)

// noSettingsMessage is what the admin reads while the events wait for the settings.
var noSettingsMessage = map[string]string{
	"ru": "Аддон не может прочитать свои настройки: события ждут, пока это не пройдёт",
	"en": "The addon cannot read its settings: the events wait until it can",
}

// run is one Run of an App.
type run struct {
	manifest *manifest.Manifest
	log      *slog.Logger
	session  *session.Session
	client   *api.Client
	runner   *runner.Runner
	settings *settingsStore
	net      *http.Client
	// handling is the context of what is handled outside of the items; set before the App is live.
	handling context.Context
}

// assemble makes the run of a, or tells every mistake the author has made.
func (a *App) assemble() (*run, error) {
	o := &a.options
	m, err := o.readManifest()
	if err != nil {
		return nil, err
	}
	if err := errors.Join(append(a.faults, a.misplaced(m)...)...); err != nil {
		return nil, err
	}
	pages, err := o.readBundle(m)
	if err != nil {
		return nil, err
	}
	h, err := transport.NewHTTP(o.panel, o.network)
	if err != nil {
		return nil, err
	}
	config := session.Config{SDK: session.GoSDK(), Ref: m.Ref, Version: m.Version, Features: contract.PanelFeatures, BootstrapFile: o.bootstrap, Log: o.log}
	if pages != nil {
		config.UIBundle = pages.SHA256
	}
	r := &run{manifest: m, log: o.log, session: session.New(h, config), net: outside()}
	t := transport.New(h, r.session)
	r.client = api.New(t, r.session, o.log)
	r.settings = newSettingsStore(m, r.client)
	contained := session.Contained(o.bootstrap)
	if contained && opensHosts(m) && os.Getenv("HTTPS_PROXY") == "" {
		o.log.Warn("HTTPS_PROXY is not set: the addon has no way out of its container to the hosts of egress")
	}
	r.runner, err = runner.New(r.session, t, r.handlers(a), runner.Options{Log: o.log, Bundle: pages, Contained: contained, Loops: r.loops(a),
		Started: func(handling context.Context) {
			r.handling = handling
			a.live.Store(r)
		}})
	return r, err
}

// misplaced are the handlers of what the manifest does not ask for: nothing would ever come to them.
func (a *App) misplaced(m *manifest.Manifest) []error {
	var faults []error
	for _, kind := range []string{kindConfigure, kindCheck, kindSettingsChanged} {
		if a.handlers[kind] != nil && !hasForm(m) {
			faults = append(faults, fmt.Errorf("there is a handler of %s, and the manifest has no settings", kind))
		}
	}
	if a.handlers[kindPageCall] != nil && m.Contributes.UI == nil {
		faults = append(faults, errors.New("there is a handler of the pages' calls, and the manifest has no contributes.ui"))
	}
	if a.handlers[kindEvent] != nil && len(a.events) > 0 {
		faults = append(faults, errors.New("the events have a handler by Handle, which takes all of them, and others by On"))
	}
	for _, name := range sortedKeys(a.events) {
		if m.Contributes.Events == nil || !slices.Contains(m.Contributes.Events.Subscribe, name) {
			faults = append(faults, fmt.Errorf("there is a handler of %s, and contributes.events.subscribe of the manifest does not have it", name))
		}
	}
	return faults
}

func hasForm(m *manifest.Manifest) bool { return m.Settings != nil || len(m.Secrets) > 0 }

func opensHosts(m *manifest.Manifest) bool {
	if len(m.Egress) > 0 {
		return true
	}
	for _, field := range m.Settings.All() {
		if field.Egress {
			return true
		}
	}
	return false
}

// outside is the client for the hosts of egress: through the proxy of the environment, which is the
// only way out of a container.
func outside() *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: dialTimeout}).DialContext,
		TLSHandshakeTimeout:   dialTimeout,
		ResponseHeaderTimeout: answerTimeout,
		IdleConnTimeout:       answerTimeout,
		ForceAttemptHTTP2:     true,
	}}
}

// handlers are those of a for the runner. The change of the settings is always taken, so that the
// handlers after it have the new ones.
func (r *run) handlers(a *App) map[string]runner.Handler {
	out := map[string]runner.Handler{}
	for kind, h := range a.handlers {
		out[kind] = r.handler(h)
	}
	if len(a.events) > 0 {
		out[kindEvent] = r.handler(eventOf(a.events))
	}
	if hasForm(r.manifest) {
		h := a.handlers[kindSettingsChanged]
		if h == nil {
			h = func(*Ctx, *Item) (any, error) { return struct{}{}, nil }
		}
		taken := r.handler(h)
		out[kindSettingsChanged] = func(ctx context.Context, it *runner.Item) (any, error) {
			r.settings.forget()
			return taken(ctx, it)
		}
	}
	return out
}

func (r *run) handler(h handler) runner.Handler {
	return func(ctx context.Context, it *runner.Item) (any, error) {
		c, err := r.context(ctx, r.log.With("kind", it.Kind, "item", it.ID))
		if err != nil {
			return nil, &runner.Unseen{Message: noSettingsMessage, Err: triedAgain(err)}
		}
		c.describe(it)
		return h(c, &Item{ID: it.ID, Seq: it.Seq, Lane: it.Lane, Kind: it.Kind, Ctx: it.Ctx, Body: it.Body})
	}
}

func (r *run) loops(a *App) []func(context.Context) error {
	var out []func(context.Context) error
	for _, l := range a.loops {
		out = append(out, func(ctx context.Context) error { return r.loop(ctx, l) })
	}
	return out
}

// loop is one of the author's loops. It waits for the settings for as long as the panel does not
// give them: nothing is wrong with the addon then.
func (r *run) loop(ctx context.Context, l loop) (err error) {
	defer func() {
		if p := recover(); p != nil {
			r.log.Error("a loop panicked", "loop", l.name, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			err = fmt.Errorf("%s panicked: %s", l.name, redact.Text(fmt.Sprint(p)))
		}
	}()
	log := r.log.With("loop", l.name)
	pauses := transport.Backoff{Max: loopPauseMax}
	for {
		c, err := r.context(ctx, log)
		if err == nil {
			c.Settings = r.settings.current()
			if err := l.run(c); err != nil {
				return fmt.Errorf("%s: %w", l.name, err)
			}
			return nil
		}
		log.Warn("a loop waits for the settings", "reason", err)
		if transport.Sleep(ctx, pauses.Next()) != nil {
			return nil
		}
	}
}
