package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
)

// startSDK runs an adapter made with the SDK, which keeps to the rate of an installation, until the test
// ends. It opens invoices as payAdapter does and refuses every notification by itself, as the official
// adapters do with one from an address that is not their provider's.
func (w *payWorld) startSDK() {
	w.t.Helper()
	var manifest []byte
	if err := w.st.DB.QueryRowContext(w.t.Context(), `SELECT m.body FROM addon_manifests m JOIN addon_installs i ON i.manifest_sha256 = m.sha256`).Scan(&manifest); err != nil {
		w.t.Fatal(err)
	}
	bootstrap := filepath.Join(w.t.TempDir(), "bootstrap")
	if err := os.WriteFile(bootstrap, []byte(shopBootstrap()), 0o600); err != nil {
		w.t.Fatal(err)
	}
	listener := addonListener([]netip.AddrPort{netip.MustParseAddrPort(shopListener)}, w.p.addonsAPI, w.options.Log)
	panel := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		r.Host, r.RemoteAddr = shopListener, shopPeer+":40000"
		listener.ServeHTTP(rw, r)
	}))
	w.t.Cleanup(panel.Close)

	app := addon.New(addon.WithManifest(manifest), addon.WithPanel(panel.URL), addon.WithBootstrapFile(bootstrap),
		addon.WithLogger(slog.New(slog.NewTextHandler(w.t.Output(), &slog.HandlerOptions{Level: slog.LevelError}))))
	app.Handle("payment.check", func(*addon.Ctx, *addon.Item) (any, error) { return map[string]any{"ok": true}, nil })
	app.Handle("payment.webhook", func(*addon.Ctx, *addon.Item) (any, error) {
		return nil, addon.Fail("bad_request", false, errors.New("not the provider's address"))
	})
	app.Handle("payment.invoice", w.openInvoice)
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- app.Run(ctx) }()
	w.t.Cleanup(func() {
		stop()
		if err := <-ended; err != nil {
			w.t.Errorf("the adapter ended with %v", err)
		}
	})
	w.until("the adapter's poll", func() bool { return w.p.AddonInbox.Live(shopIID, shopLane) })
}

func (w *payWorld) openInvoice(c *addon.Ctx, it *addon.Item) (any, error) {
	var asked payItem
	if err := json.Unmarshal(it.Body, &asked.Body); err != nil {
		return nil, err
	}
	order, err := json.Marshal(providerInvoice{ID: "yk-" + strconv.FormatInt(asked.Body.PaymentID, 10), Amount: asked.Body.Amount.Minor, Currency: asked.Body.Amount.Currency})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(c, http.MethodPost, fmt.Sprintf("https://%s:%d/payments", providerHost, w.provider.port), bytes.NewReader(order))
	if err != nil {
		return nil, err
	}
	resp, err := c.Secrets.Fetch(req, "secret_key")
	if err != nil {
		return nil, addon.Fail("provider_unavailable", true, err)
	}
	defer resp.Body.Close()
	var made providerInvoice
	if err := json.NewDecoder(resp.Body).Decode(&made); err != nil {
		return nil, addon.Fail("provider_unavailable", true, err)
	}
	return map[string]any{"external_id": made.ID, "pay_url": checkoutPage + made.ID}, nil
}

// Somebody who knows the address of the notifications sends forged ones without end, each refused at
// once: the adapter still has requests left to open a buyer's invoice.
func TestForgedNotificationsLeaveTheAdapterRequestsForBuyers(t *testing.T) {
	const every, soon = time.Second / 30, 10 * time.Second
	w := newPayWorld(t)
	w.startSDK()
	w.enable()

	ctx, stop := context.WithCancel(t.Context())
	var flood sync.WaitGroup
	defer flood.Wait()
	defer stop()
	flood.Go(func() {
		tick := time.NewTicker(every)
		defer tick.Stop()
		for ctx.Err() == nil {
			flood.Go(func() { w.notify("yk-0", senderIP, nil) })
			<-tick.C
		}
	})
	time.Sleep(3 * time.Second) // the flood takes what it can
	began := time.Now()
	w.buy(555)
	if waited := time.Since(began); waited > soon {
		t.Errorf("the invoice opened in %v", waited)
	}
}
