package api

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/storetest"
)

// A setting the panel cannot read fails the settings' read, whichever it is: the page never
// shows a value it did not read as if it were empty.
func TestSettingsReadSaysWhatItCannotRead(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := domain.Seed(ctx, st, now); err != nil {
		t.Fatal(err)
	}
	set := settings.New(st.Q)
	h := &handlers{d: Deps{Store: st, Settings: set, Now: func() time.Time { return now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	if _, err := h.getSettings(ctx, nil); err != nil {
		t.Fatalf("a panel as installed: %v", err)
	}
	for _, key := range []string{settings.KeyBrand, settings.KeyInactiveText, settings.KeySiteTemplate} {
		// A number where a text belongs, as nothing the panel writes would leave it.
		if err := settings.Set(ctx, set, key, 7); err != nil {
			t.Fatal(err)
		}
		if _, err := h.getSettings(ctx, nil); err == nil {
			t.Errorf("%s unreadable: the settings read without an error", key)
		}
		if err := settings.Set(ctx, set, key, ""); err != nil {
			t.Fatal(err)
		}
	}
}
