package app

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/panelapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// A request is queued, then the host woken: an install whose wake cannot be written is taken
// back out of the queue and leaves no approval, so the host never runs an install the admin
// was told failed.
func TestMarketplaceTakesBackARequestTheHostIsNotWokenFor(t *testing.T) {
	l := newSrcLab(t)
	update := filepath.Join(l.dir, "update")
	if err := os.RemoveAll(update); err != nil {
		t.Fatal(err)
	}
	// A file where the host's update directory goes: no wake can be written.
	if err := os.WriteFile(update, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	l.call(http.MethodPost, "/marketplace/telegram/install", approve("bot"), http.StatusInternalServerError)
	if _, ok := l.grant("telegram"); ok {
		t.Fatal("an install the host is not woken for left an approval")
	}
	if q := l.h.p.Addons.Pending(); len(q) != 0 {
		t.Fatalf("left in line for the host's next wake: %+v", q)
	}
	if err := os.Remove(update); err != nil {
		t.Fatal(err)
	}
	l.call(http.MethodPost, "/marketplace/telegram/install", approve("bot"), http.StatusAccepted)
	if q := l.h.p.Addons.Pending(); len(q) != 1 || q[0].ID != "telegram" {
		t.Fatalf("the host is not asked: %+v", q)
	}
}

// The host is asked first. One that cannot take the request changes nothing: an install
// leaves no approval behind, a removal leaves the addon its approval, store, place in the
// feed, grant keys and the bot. Once it has the request, the install's approval is saved,
// the bot asked for again with it, and the removal takes all of it away.
func TestMarketplaceAsksTheHostFirst(t *testing.T) {
	l := newSrcLab(t)
	ctx := context.Background()
	set := l.h.p.Settings
	queue := filepath.Join(l.dir, "addons", "requests")
	refuse := func(on bool) {
		t.Helper()
		// A file where the host's queue goes: no request can be written.
		if err := os.RemoveAll(queue); err != nil {
			t.Fatal(err)
		}
		if on {
			if err := os.WriteFile(queue, []byte("not a directory"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	setting := func(key string) any {
		t.Helper()
		v, ok, err := settings.Get[any](ctx, set, key)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return nil
		}
		return v
	}
	if err := settings.Set(ctx, set, panelapi.AutoBotKey, false); err != nil {
		t.Fatal(err)
	}

	refuse(true)
	l.call(http.MethodPost, "/marketplace/telegram/install", approve("bot"), http.StatusInternalServerError)
	if _, ok := l.grant("telegram"); ok {
		t.Fatal("an install the host never got left an approval")
	}
	if auto := setting(panelapi.AutoBotKey); auto != false {
		t.Fatalf("the bot was asked for by an install the host never got: %v", auto)
	}
	refuse(false)
	l.call(http.MethodPost, "/marketplace/telegram/install", approve("bot"), http.StatusAccepted)
	if _, ok := l.grant("telegram"); !ok {
		t.Fatal("no approval for the install the host got")
	}
	if auto := setting(panelapi.AutoBotKey); auto != true {
		t.Fatalf("the bot is not asked for again: %v", auto)
	}

	// The host ran it: it keeps a value, reads the feed, has a grant key and holds the bot.
	l.hostRan(map[string]addons.Installed{"telegram": {Version: "1.0.0", Digest: digestOf("a"), Protocol: 2, Kind: addons.KindBot, Status: "running"}})
	if err := domain.Seed(ctx, l.h.st, l.h.now); err != nil {
		t.Fatal(err)
	}
	tariffs, err := l.h.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return l.h.now }
	u, err := domain.NewUsers(l.h.st, domain.NewPool(l.h.st, clock), noChanges{}, clock).Create(ctx, domain.CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.h.st.Q.PutAddonValues(ctx, db.PutAddonValuesParams{AddonID: "telegram", Keys: []string{"k"}, Vals: [][]byte{[]byte("v")},
		Versions: []int64{1}, Expires: []int64{0}, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := l.h.st.Q.AckAddonEvents(ctx, db.AckAddonEventsParams{AddonID: "telegram", LastID: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if n, err := l.h.st.Q.ClaimAddonGrantKey(ctx, db.ClaimAddonGrantKeyParams{AddonID: "telegram", Key: "k", UserID: u.ID, CreatedAt: 1}); err != nil || n != 1 {
		t.Fatalf("claim: %d %v", n, err)
	}
	if err := settings.Set(ctx, set, panelapi.SlotKey, "telegram"); err != nil {
		t.Fatal(err)
	}
	kept := func() map[string]int {
		t.Helper()
		out := map[string]int{}
		for _, table := range []string{"addon_grants", "addon_kv", "addon_cursors", "addon_grant_keys"} {
			var n int
			if err := l.h.st.DB.QueryRowContext(ctx, "SELECT count(*) FROM "+table+" WHERE addon_id = 'telegram'").Scan(&n); err != nil {
				t.Fatal(err)
			}
			out[table] = n
		}
		return out
	}

	refuse(true)
	l.call(http.MethodPost, "/marketplace/telegram/remove", nil, http.StatusInternalServerError)
	for table, n := range kept() {
		if n != 1 {
			t.Errorf("%s after a removal the host never got: %d", table, n)
		}
	}
	if slot, auto := setting(panelapi.SlotKey), setting(panelapi.AutoBotKey); slot != "telegram" || auto != true {
		t.Fatalf("the bot after a removal the host never got: %v %v", slot, auto)
	}
	refuse(false)
	l.call(http.MethodPost, "/marketplace/telegram/remove", nil, http.StatusAccepted)
	for table, n := range kept() {
		if n != 0 {
			t.Errorf("%s after the removal: %d", table, n)
		}
	}
	if slot, auto := setting(panelapi.SlotKey), setting(panelapi.AutoBotKey); slot != "" || auto != false {
		t.Fatalf("the bot after the removal: %v %v", slot, auto)
	}
	if q := l.h.p.Addons.Pending(); len(q) != 1 || q[0].Action != "remove" || q[0].ID != "telegram" {
		t.Fatalf("the host is not asked: %+v", q)
	}
}
