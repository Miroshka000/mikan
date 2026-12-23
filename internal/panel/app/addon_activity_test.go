package app

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store/db"
)

// counted are the reads and the refusals of iid the database has, a line each.
func (w *botWorld) counted(iid string) string {
	w.t.Helper()
	var rows string
	w.must(w.st.DB.QueryRowContext(w.ctx, `SELECT COALESCE(string_agg(concat_ws(' ', kind, what, detail, calls, objects), E'\n' ORDER BY kind, what COLLATE "C", detail), '')
		FROM addon_activity WHERE iid = $1`, iid).Scan(&rows))
	return rows
}

// Whatever part of the panel gives an addon personal data or refuses it tells the one count of the panel:
// the API, the events and the Bot API of the holder. A part that is not wired to it counts nothing and
// says nothing of it, so the admin would read that the addon read nobody's data (§6.9).
func TestPanelCountsWhatAddonsRead(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	bot, anna, boris := w.holder(communityBot), w.person("anna"), w.person("boris")
	hers := bot.hears(anna, "/start")
	bot.calls(hers.Mikan.Interaction, http.MethodGet, userPath(1), nil).want(t, "her subscription", http.StatusOK, "")
	denied := func() {
		t.Helper()
		bot.calls(hers.Mikan.Interaction, http.MethodGet, userPath(2), nil).want(t, "another's subscription", http.StatusNotFound, "object_denied")
	}
	denied()
	w.must(w.st.Tx(w.ctx, func(q *db.Queries) error {
		return feed.Emit(w.ctx, q, w.clock(), events.UserExpiring, 2, boris.ID, events.Notice{Days: 3, ExpiresAt: w.one(`SELECT expires_at FROM users WHERE id = 2`)}, "")
	}))
	bot.noticed()

	const reads = "read bot:holder bot_contacts 1 1\nread bot:notices bot_contacts 1 1\nread users:read subject 1 1\n"
	written := func(by, want string) {
		t.Helper()
		if got := w.counted(communityBot); got != want {
			t.Errorf("written by %s:\n%s\nwant\n%s", by, got, want)
		}
	}
	w.p.addonServer(nil).over()
	written("the listener as it ends", reads+"refused object_denied get-user 1 0")
	denied()
	w.stop()
	written("the stop of the panel", reads+"refused object_denied get-user 2 0")

	// The worker by itself, which writes every minute and once more as it ends.
	w.p.addonActivity.Refused(communityBot, "get-user", http.StatusNotFound, string(addonauth.CodeObjectDenied))
	over, cancel := context.WithCancel(w.ctx)
	cancel()
	runAll(over, w.p.addonV3Workers...)
	written("the worker", reads+"refused object_denied get-user 3 0")
	if rest := w.counted(officialBot); strings.TrimSpace(rest) != "" {
		t.Errorf("the other addon has %s", rest)
	}
}
