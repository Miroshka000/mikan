package v3migrate

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/release"
)

// The panel takes the numbers of a repository from the signed index of the registry of v2 alone, and only
// for an id that was the repository's when the admin approved the addon (§16.7). Whatever is wrong with the
// index leaves them unknown, and it is read for nothing else.
func TestRepositoriesOfTheRegistryV2AreLearnt(t *testing.T) {
	w := newMoveWorld(t)
	key := v3trusttest.Key("registry of v2")
	const listed = `{"addons": [{"id": "shop", "repo_id": 5, "owner_id": 9, "added_at": 100}]}`
	w.botOfV2("shop", "bot")
	w.exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, source_kind, state, state_reason, created_at, updated_at)
		VALUES ('shop', 'acme/shop', 'community', 2, '2.0.2', '', 'registry', 'stopped', 'protocol_removed', 1, 1)`)
	for _, c := range []struct{ name, index, context, want string }{
		{"signed for another document", listed, release.CatalogContext, "- -"},
		{"not JSON", `{"addons": [`, "", "- -"},
		{"larger than it may be", listed + strings.Repeat(" ", registryV2Max), "", "- -"},
		{"not published", "", "", "- -"},
		{"without the addon", strings.Replace(listed, "shop", "stop", 1), "", "- -"},
		{"listed twice", strings.Replace(listed, "}]", `}, {"id": "shop", "repo_id": 6, "owner_id": 9, "added_at": 1}]`, 1), "", "- -"},
		{"another repository took the id later", strings.Replace(listed, "100", "101", 1), "", "- -"},
		{"no word of when", strings.Replace(listed, `, "added_at": 100`, "", 1), "", "- -"},
		{"the owner is not told", strings.Replace(listed, `, "owner_id": 9`, "", 1), "", "5 -"},
		{"another repository since", strings.Replace(listed, "5", "6", 1), "", "5 -"},
		{"the owner is told later", listed, "", "5 9"},
		{"known already", "never read", "", "5 9"},
	} {
		if c.context == "" {
			c.context = release.CommunityContext
		}
		asked := 0
		NewIdentities(IdentitiesDeps{Q: w.st.Q, URL: "index.json", Key: v3trusttest.Public(key), Log: slog.New(slog.DiscardHandler), Now: settingsNow,
			Fetch: func(_ context.Context, url string, limit int64) ([]byte, int, error) {
				asked++
				body := []byte(c.index)
				if url == "index.json"+release.SigSuffix {
					body = []byte(release.SignIn(c.context, body, key))
				}
				switch {
				case c.index == "":
					return nil, http.StatusNotFound, nil
				case int64(len(body)) > limit:
					return nil, http.StatusOK, addons.ErrSourceTooLarge
				}
				return body, http.StatusOK, nil
			}}).Fill(t.Context())
		want(t, c.name, w.text(`SELECT COALESCE(repo_id::TEXT, '-') || ' ' || COALESCE(owner_id::TEXT, '-') FROM addon_installs WHERE iid = 'shop'`), c.want)
		if (asked == 0) != (c.name == "known already") {
			t.Errorf("%s: the network was asked %d times", c.name, asked)
		}
	}
}
