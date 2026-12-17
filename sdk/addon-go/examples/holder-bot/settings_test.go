package main

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakePanel answers the handshake and GET /api/v1/addon/settings with the
// values saved at the moment, and records the answers to inbox items.
type fakePanel struct {
	t       *testing.T
	mu      sync.Mutex
	saved   botSettings
	reads   int
	answers []itemReply
}

func newFakePanel(t *testing.T, saved botSettings) *fakePanel {
	return &fakePanel{t: t, saved: saved}
}

func (p *fakePanel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == sessionPath:
		p.writeJSON(w, map[string]any{"token": "mat_test", "expires_in": 900})
	case r.Method == http.MethodGet && r.URL.Path == settingsPath:
		p.writeJSON(w, p.read())
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/addon/inbox/"):
		var answer itemReply
		if err := json.NewDecoder(r.Body).Decode(&answer); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		p.record(answer)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func (p *fakePanel) read() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reads++
	return map[string]any{"values": p.saved, "rev": p.reads, "verified": "ok"}
}

func (p *fakePanel) record(answer itemReply) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answers = append(p.answers, answer)
}

func (p *fakePanel) save(s botSettings) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.saved = s
}

func (p *fakePanel) state() (reads int, answers []itemReply) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reads, append([]itemReply(nil), p.answers...)
}

func (p *fakePanel) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		p.t.Errorf("fake panel: write the answer: %v", err)
	}
}

func newTestBot(t *testing.T, panel *fakePanel) *bot {
	t.Helper()
	srv := httptest.NewServer(panel)
	t.Cleanup(srv.Close)
	s := newSession(srv.URL, srv.Client(), "mab_test", manifestIdentity{Ref: "local/holder-bot", Version: "0.1.0"})
	return &bot{
		log:      slog.New(slog.DiscardHandler),
		session:  s,
		panel:    newPanelClient(srv.URL, srv.Client(), s),
		settings: &settingsStore{},
		chats:    &staffChats{},
	}
}

// configure only proposes values: the admin may still change them or save
// others by force, so the bot keeps the saved ones until settings.changed.
func TestConfigureKeepsSavedSettings(t *testing.T) {
	panel := newFakePanel(t, botSettings{Welcome: "saved"})
	b := newTestBot(t, panel)
	if err := b.reloadSettings(t.Context()); err != nil {
		t.Fatal(err)
	}

	item := inboxItem{Lease: "l_cfg", Lane: laneControl, Kind: "configure",
		Body: json.RawMessage(`{"settings": {"welcome": "proposed"}, "secrets_set": []}`)}
	if err := b.handleControl(t.Context(), []inboxItem{item}); err != nil {
		t.Fatal(err)
	}

	_, answers := panel.state()
	if len(answers) != 1 || !answers[0].OK {
		t.Fatalf("answers = %+v, want one ok answer", answers)
	}
	if verdict, _ := answers[0].Result.(map[string]any); verdict["ok"] != true {
		t.Errorf("result = %v, want the values accepted", answers[0].Result)
	}
	if got := b.settings.get().Welcome; got != "saved" {
		t.Errorf("welcome after configure = %q, want the saved %q", got, "saved")
	}
}

// settings.changed follows every save, forced and unchecked ones included:
// the bot reads the saved values again instead of trusting configure.
func TestSettingsChangedReadsSavedSettings(t *testing.T) {
	panel := newFakePanel(t, botSettings{Welcome: "old"})
	b := newTestBot(t, panel)
	if err := b.reloadSettings(t.Context()); err != nil {
		t.Fatal(err)
	}
	panel.save(botSettings{Welcome: "forced"})

	item := inboxItem{Lease: "l_set", Lane: laneControl, Kind: "settings.changed", Body: json.RawMessage(`{"rev": 2}`)}
	if err := b.handleControl(t.Context(), []inboxItem{item}); err != nil {
		t.Fatal(err)
	}

	reads, answers := panel.state()
	if reads != 2 {
		t.Errorf("settings reads = %d, want 2: one at start, one after settings.changed", reads)
	}
	if len(answers) != 1 || !answers[0].OK {
		t.Fatalf("answers = %+v, want one ok answer", answers)
	}
	if got := b.settings.get().Welcome; got != "forced" {
		t.Errorf("welcome after settings.changed = %q, want %q", got, "forced")
	}
}
