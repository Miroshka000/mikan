package app

import (
	"log/slog"
	"testing"
	"time"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tlscert"
)

// The panel's TLS answers its own names alone once it has a domain, and the name it answers
// at follows the domain whoever changed it: the settings page and the CLI write the settings,
// the follower takes them. A panel left with its address alone answers everyone again.
func TestAddressFollowerKeepsThePanelName(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	set := settings.New(st.Q)
	names := &tlscert.BySNI{Panel: &tlscert.Holder{}, Sub: &tlscert.Holder{}}
	a := &addressFollower{set: set, names: names, log: slog.New(slog.DiscardHandler), now: time.Now}
	write := func(key, value string) {
		t.Helper()
		if err := settings.Set(ctx, set, key, value); err != nil {
			t.Fatal(err)
		}
	}
	follow := func(want string) {
		t.Helper()
		if err := a.Check(ctx); err != nil {
			t.Fatal(err)
		}
		if got := names.PanelName(); got != want {
			t.Fatalf("the panel's name %q, want %q", got, want)
		}
	}
	write(settings.KeyPublicHost, "203.0.113.7")
	write(settings.KeyDomain, "a.example.com")
	// The start: the panel serves the address it read; the follower keeps it as followed.
	names.SetPanelName("a.example.com")
	follow("a.example.com")

	write(settings.KeyDomain, "B.example.com")
	follow("b.example.com")
	write(settings.KeyDomain, "")
	follow("")
	// From the address to a domain again.
	write(settings.KeyDomain, "c.example.com")
	follow("c.example.com")
}
