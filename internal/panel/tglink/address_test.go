package tglink

import (
	"testing"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// Tokens made by Marzban's and PasarGuard's own code with this secret (as in panelimport).
const (
	legacySecret = "s3cr3t-key-from-jwt-table"
	marzbanToken = "aXZhbl9wZXRyb3YsMTc1OTQwMDAwMAUGNuNGBJks"                           // name:ivan_petrov, made at 1759400000
	pasarToken   = "djMsNDIsMTc1OTQwMDAwMA.fa-02Knno9F0qsz39WtypLtudEubWHfKFrYoyF8skR4" // id:42
	remnaToken   = "k3Lm9PqRs2TuVw4x"
)

// The addresses of the panel the users came from lead to their subscriptions as they do over HTTP:
// the same tokens, the same suffixes, nothing else. The panel's own go on working beside them.
func TestUserOfAddress(t *testing.T) {
	w := newWorld(t)
	own := w.user("own")
	legacy := func(name, token, source string, notBefore int64) db.User {
		u := w.user(name)
		w.must(w.st.Q.AddLegacySubToken(w.ctx, db.AddLegacySubTokenParams{Token: token, UserID: u.ID, Source: source, NotBefore: notBefore}))
		return u
	}
	ivan := legacy("ivan_petrov", "name:ivan_petrov", "marzban", 1759400000)
	pg := legacy("pg_user", "id:42", "pasarguard", 0)
	rema := legacy("rema", remnaToken, "remnawave", 0)
	forged := marzbanToken[:len(marzbanToken)-1] + "A"
	for _, c := range []struct {
		path, kind, secret string // how the old links are set up
		url                string
		want               int64
	}{
		// Remnawave: the short UUID as it is, with the client types it puts after it.
		{"api/sub", "", "", "/api/sub/" + remnaToken, rema.ID},
		{"api/sub", "", "", "/api/sub/" + remnaToken + "/mihomo", rema.ID},
		{"api/sub", "", "", "/api/sub/" + remnaToken + "x", 0},
		{"api/sub", "", "", "/sub/" + remnaToken, 0},
		{"api/sub", "", "", "/api/sub//" + remnaToken, 0}, // the router turns it away too
		{"api/sub", "", "", "/api/sub/" + marzbanToken, 0},
		// Marzban: signed, checked with the old panel's secret.
		{"sub", "marzban", legacySecret, "/sub/" + marzbanToken, ivan.ID},
		{"sub", "marzban", legacySecret, "/sub/" + marzbanToken + "/clash", ivan.ID},
		{"sub", "marzban", legacySecret, "/sub/" + marzbanToken + "/", ivan.ID},
		{"sub", "marzban", legacySecret, "/sub/" + forged, 0},
		{"sub", "marzban", "another secret", "/sub/" + marzbanToken, 0},
		{"sub", "marzban", "", "/sub/" + marzbanToken, 0},
		// PasarGuard: the id inside the token, in a format that is not Marzban's.
		{"sub", "pasarguard", legacySecret, "/sub/" + pasarToken + "/v2ray", pg.ID},
		{"sub", "marzban", legacySecret, "/sub/" + pasarToken, 0},
		// Old links off: nothing of theirs is taken, not even a token that is on file.
		{"", "", "", "/api/sub/" + remnaToken, 0},
		{"", "", "", "/sub/" + remnaToken, 0},
		// The panel's own.
		{"", "", "", "/sub/" + own.SubToken, own.ID},
		{"sub", "marzban", legacySecret, "/sub/" + own.SubToken + "/info", own.ID},
		{"", "", "", "/sub/" + own.SubToken[:20], 0},
		{"", "", "", "/some/page", 0},
		{"", "", "", "", 0},
	} {
		for k, v := range map[string]string{settings.KeyLegacySubPath: c.path, settings.KeyLegacySubKind: c.kind, settings.KeyLegacySubSecret: c.secret} {
			w.must(nil, settings.Set(w.ctx, w.set, k, v))
		}
		got, ok, err := w.links.UserOfAddress(w.ctx, c.url)
		if err != nil || got != c.want || ok != (c.want != 0) {
			t.Errorf("%s of %q (%s): %d, %v, %v, want %d", c.url, c.path, c.kind, got, ok, err, c.want)
		}
	}
	w.must(nil, settings.Set(w.ctx, w.set, settings.KeyLegacySubPath, "sub"))
	w.must(nil, settings.Set(w.ctx, w.set, settings.KeyLegacySubKind, "marzban"))
	w.must(nil, settings.Set(w.ctx, w.set, settings.KeyLegacySubSecret, legacySecret))
	refused := func(why string) {
		t.Helper()
		if _, ok, err := w.links.UserOfAddress(w.ctx, "/sub/"+marzbanToken); ok || err != nil {
			t.Errorf("%s: %v, %v", why, ok, err)
		}
	}
	// A token made before the user was is refused as the old panel refuses it.
	w.must(nil, w.st.Q.DeleteLegacySubTokensOf(w.ctx, ivan.ID))
	w.must(w.st.Q.AddLegacySubToken(w.ctx, db.AddLegacySubTokenParams{Token: "name:ivan_petrov", UserID: ivan.ID, Source: "marzban", NotBefore: 1759400001}))
	refused("a token older than its user")
	w.must(nil, w.st.Q.DeleteLegacySubTokensOf(w.ctx, ivan.ID))
	w.must(w.st.Q.AddLegacySubToken(w.ctx, db.AddLegacySubTokenParams{Token: "name:ivan_petrov", UserID: ivan.ID, Source: "marzban"}))
	w.must(w.users.Reissue(w.ctx, ivan.ID))
	refused("a reissue stops the old links")
}
