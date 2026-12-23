package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"time"

	"mikan/internal/panel/addons/uiserve"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3settings"
	"mikan/internal/panel/api"
)

// addonAPIPrefix is what the addon listener serves: the panel's /api/v1 and nothing else of
// the admin's side (spec §6.1).
const addonAPIPrefix = "/api/v1/"

// addonListenerShutdown is how long the requests in flight get when the panel stops.
const addonListenerShutdown = 5 * time.Second

// addonUIDir is the folder of the files of the addons' page bundles in the data directory
// (§8.6: data/panel/addons/v3/ui on the host), each by the sha256 of its contents.
const addonUIDir = "addons/v3/ui"

// addonListener serves the API's handler to addons on addr: the very handlers of /api/v1,
// with the request marked so that the API's middleware takes the addon's branch. A browser's
// request (Origin) is refused, and a Host other than the listener's answers 421, so a page
// that rebinds a name to the bridge reaches nothing (as the listener of Panel API v2 does). A panic of
// the API is answered 500 (answerPanics).
func addonListener(addr netip.AddrPort, api http.Handler, log *slog.Logger) http.Handler {
	api = answerPanics(api, log)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browser requests are refused", http.StatusForbidden)
			return
		}
		if !sameEndpoint(r.Host, addr) {
			http.Error(w, "misdirected request", http.StatusMisdirectedRequest)
			return
		}
		if !strings.HasPrefix(r.URL.Path, addonAPIPrefix) {
			http.NotFound(w, r)
			return
		}
		api.ServeHTTP(w, r.WithContext(v3auth.WithAddonListener(r.Context())))
	})
}

// sameEndpoint: host is the listener's own address and port, whichever spelling of the address
// the client kept ([0:0:0:0:0:0:0:1] for [::1]). A name never is, so DNS rebinding reaches
// nothing.
func sameEndpoint(host string, addr netip.AddrPort) bool {
	got, err := netip.ParseAddrPort(host)
	return err == nil && got.Addr().Unmap() == addr.Addr().Unmap() && got.Port() == addr.Port()
}

// serveAddonListener runs the addon listener on addr until ctx ends; addr "" is off. Then it has
// closePolls end the polls of the addons' inbox before it waits for the requests in flight: a
// poll waits up to 25 seconds for an item, longer than a stop gives.
func serveAddonListener(ctx context.Context, addr string, api http.Handler, log *slog.Logger, closePolls func()) error {
	if addr == "" {
		return nil
	}
	endpoint, err := netip.ParseAddrPort(addr)
	if err != nil {
		return fmt.Errorf("addon listener %s: %w", addr, err)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("addon listener %s: %w", addr, err)
	}
	srv := httpServer(addonListener(endpoint, api, log))
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("addon listener %s: %w", addr, err)
	case <-ctx.Done():
	}
	closePolls()
	// ctx is done: the requests in flight get their time from a context that outlives it.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), addonListenerShutdown)
	defer cancel()
	return srv.Shutdown(sctx)
}

// addonsV3 wires what the addon listener checks an addon of protocol v3 against (spec §5, §6):
// its tokens and rate, the objects of its grant, the idempotency keys and budgets of its
// mutations, and the inbox its work comes through. The host of addons v3 tells the panel what it
// runs through Panel.AddonHost, and hears of every handshake. The grants change through
// Panel.AddonGrants; its hooks tell what is outside the database of a change once it commits
// (addonHooks), each part once it runs: a suspension ends in the database first, which every
// request and handshake reads.
func (w *wiring) addonsV3() {
	st, now := w.st, w.o.Now
	limiter := v3auth.NewLimiter()
	w.p.AddonHost = v3store.NewHostTable()
	installs := v3store.NewInstalls(st.Q, w.p.AddonHost)
	w.addonHost(installs)
	feed, runtimes := v3store.NewFeed(st), v3store.NewRuntimes(st.Q)
	objects := v3auth.NewObjectResolver(v3auth.ObjectStores{
		Access: v3store.NewObjectAccess(st.Q), Subscriptions: v3store.NewSubscriptions(st.Q, now),
		Events: feed, Chats: v3store.ClosedChats{},
	}, now)
	grantees := w.addonInbox(feed, objects, runtimes)
	w.p.AddonGrants = v3store.NewGrants(w.p.addonHooks(), w.p.AddonHost, now)
	w.deps.AddonGrants = w.p.AddonGrants
	w.deps.AddonSettings = v3settings.New(st, w.p.AddonGrants, w.p.AddonControl, now)
	w.deps.AddonInstalls = w.addonInstalls()
	w.p.AddonTokens = v3auth.NewTokens(installs, w.p.AddonGrants, v3store.NewTokens(st), v3store.NewInteractions(st.Q), limiter, now)
	grantees.Tokens = w.p.AddonTokens
	if w.p.addonV3Host != nil {
		w.p.AddonTokens.ObserveHandshakes(w.p.addonV3Host)
	}
	w.deps.AddonGate = &api.AddonGate{
		Tokens: w.p.AddonTokens, Limits: limiter, Objects: objects,
		Idempotency: v3store.Idempotency{}, Budgets: v3store.Budgets{}, Tx: st.Tx,
		Inbox: w.p.AddonInbox, Runtimes: runtimes,
	}
	if w.o.DataDir != "" {
		w.p.addonUI = v3store.NewUIBundles(st, filepath.Join(w.o.DataDir, addonUIDir), now)
		w.deps.AddonGate.UIBundles = w.p.addonUI
		if w.o.AddonsV3 {
			w.p.frames = uiserve.New(uiserve.Deps{Installs: installs, Bundles: w.p.addonUI, Secrets: w.set, Origins: w.o.addonsOrigins(), Log: w.o.Log, Now: now})
			w.deps.AddonPages = &api.AddonPages{Installs: installs, Frames: w.p.frames, Handles: v3store.NewHandles(st.Q)}
		}
	}
	w.addonSecrets()
}
