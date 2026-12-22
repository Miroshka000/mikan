package v3settings

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

var poller = inbox.Grantee{Principal: v3auth.Principal{IID: iid}, Lanes: []string{"control"}}

// pollers reads every credential as the addon's.
type pollers struct{}

func (pollers) Grantee(context.Context, inbox.Credential) (inbox.Grantee, error) { return poller, nil }

// laneAddon is the addon of the world as it polls the control lane of a running panel: it answers
// each kind of item with what answers has, and gives what it got as kind and body.
type laneAddon struct {
	t       *testing.T
	d       *inbox.Dispatcher
	answers map[string]string
	got     chan string
}

// newLaneAddon runs the control lane over w's database and an addon at it, once its first poll waits.
func newLaneAddon(w *world) *laneAddon {
	w.t.Helper()
	a := &laneAddon{t: w.t, d: inbox.New(inbox.SystemClock{}, pollers{}, nil), got: make(chan string, 16),
		answers: map[string]string{"settings.changed": `{}`, "grant.changed": `{}`}}
	control := inbox.NewControl(a.d, v3store.NewRuntimes(w.st.Q), inbox.SystemClock{}, slog.New(slog.DiscardHandler))
	w.settings.addon = control
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan struct{}, 2)
	go func() { control.Run(ctx); over <- struct{}{} }()
	go func() { a.serve(); over <- struct{}{} }()
	w.t.Cleanup(func() {
		a.d.Close()
		cancel()
		<-over
		<-over
	})
	for !a.d.Live(iid, "control") {
		time.Sleep(time.Millisecond)
	}
	return a
}

// serve polls until the panel's inbox closes.
func (a *laneAddon) serve() {
	for {
		items, err := a.d.Poll(context.Background(), inbox.PollRequest{Grantee: poller, ReadAt: time.Now(),
			Credential: inbox.Credential{Token: "mat_test", Peer: netip.IPv6Loopback()}, Lanes: []string{"control"}, Max: 8, Wait: 20 * time.Second})
		if err != nil || len(items) == 0 {
			return
		}
		for _, item := range items {
			answer := inbox.Answer{OK: true, Result: json.RawMessage(a.answers[item.Kind])}
			if err := a.d.Answer(iid, item.Lease, answer); err != nil {
				a.t.Errorf("answer %s: %v", item.Kind, err)
			}
			a.got <- item.Kind + " " + string(item.Body)
		}
	}
}

// wants fails the test unless the addon got items, in any order, and nothing before them.
func (a *laneAddon) wants(items ...string) {
	a.t.Helper()
	missing := map[string]bool{}
	for _, item := range items {
		missing[item] = true
	}
	for len(missing) > 0 {
		select {
		case item := <-a.got:
			if !missing[item] {
				a.t.Fatalf("the addon got %s, want %v", item, missing)
			}
			delete(missing, item)
		case <-time.After(20 * time.Second):
			a.t.Fatalf("the addon did not get %v", missing)
		}
	}
}

// The settings go over the addon's own lane (§12.3, §12.5): it looks at the values, and hears of the
// save, and of the grant a new host raised, by itself.
func TestSettingsOverTheControlLane(t *testing.T) {
	w := newWorld(t, daysField+","+crmField)
	a := newLaneAddon(w)
	a.answers["configure"] = `{"ok": false, "problems": [{"field": "days", "code": "too_big", "message": {"en": "At most 14"}}]}`
	a.answers["check"] = `{"status": "warn", "problems": [{"code": "slow"}]}`
	const configure = `configure {"settings":{"crm":"crm.acme.dev","days":20},"secrets_set":[]}`

	var refused *RefusedError
	if _, err := w.save(`{"days": 20, "crm": "crm.acme.dev"}`, false, "crm.acme.dev"); !errors.As(err, &refused) || refused.Problems[0].Message["en"] != "At most 14" {
		t.Fatalf("refused: %v", err)
	}
	a.wants(configure)
	saved, err := w.save(`{"days": 20, "crm": "crm.acme.dev"}`, true, "crm.acme.dev")
	if err != nil || saved.Verified != v3auth.VerifiedForced || saved.GrantRev != 8 {
		t.Fatalf("forced: %+v, %v", saved, err)
	}
	a.wants(configure)
	a.wants(`settings.changed {"rev":1}`, `grant.changed {"rev":8}`)

	if got, err := w.settings.Check(t.Context(), iid); err != nil || got.Status != v3auth.CheckWarn || got.Problems[0].Code != "slow" {
		t.Errorf("the check: %+v, %v", got, err)
	}
	a.wants(`check {}`)
}
