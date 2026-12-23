package subsrc

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"html/template"
	"net/http"
	"slices"
	"strings"

	"mikan/internal/panel/server"
	"mikan/internal/panel/subpage"
	"mikan/internal/sub/serve"
	"mikan/internal/textutil"
)

// importParam names the app an import link leads to: "/<token>?import=<app>". It is a query
// and no path of its own, since a mikan-sub in front of the panel passes on the paths it knows
// alone (subrelay.Allowed), while it passes any query as it is.
const importParam = "import"

// isImport says whether r is for the import page, not for the subscription at its address.
func isImport(r *http.Request) bool {
	return r.URL.RawQuery != "" && r.URL.Query().Has(importParam)
}

// importPage is what importHTML is filled with.
type importPage struct {
	Lang    string
	Words   importWords
	Brand   string
	Name    string       // the subscription's own
	Link    template.URL // opens the app with the subscription
	Address string       // the subscription's: its page in a browser
	Nonce   string
}

// importWords are the page's words in one language.
type importWords struct{ Title, Hint, Open, Page string }

// importWordsOf are the words of the page of app in the language lang.
func importWordsOf(lang, app string) importWords {
	return textutil.ByLang(lang,
		importWords{Title: "Открываем " + app, Hint: "Если приложение не открылось само, нажмите кнопку. Приложение должно быть установлено.", Open: "Открыть в " + app, Page: "Страница подписки"},
		importWords{Title: "Opening " + app, Hint: "If the app did not open by itself, tap the button. The app has to be installed.", Open: "Open in " + app, Page: "Subscription page"})
}

// importHTML is the page in one file. The template escapes what it is given for where it stands,
// and the script takes the link off the button, so nothing of the subscription is in it.
var importHTML = template.Must(template.New("import").Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<meta name="referrer" content="no-referrer">
<meta name="description" content="{{.Brand}}">
<title>{{.Words.Title}}</title>
<style nonce="{{.Nonce}}">
:root{color-scheme:light dark}
body{margin:0;min-height:100vh;display:grid;place-items:center;font:16px/1.5 system-ui,sans-serif;background:Canvas;color:CanvasText}
main{box-sizing:border-box;width:100%;max-width:26rem;padding:1.5rem;overflow-wrap:anywhere}
h1{margin:0 0 .25rem;font-size:1.375rem;line-height:1.3}
p{margin:0 0 1rem}
a{color:inherit}
#open{display:block;margin:1.25rem 0;padding:.75rem 1rem;border-radius:.625rem;background:CanvasText;color:Canvas;text-align:center;text-decoration:none;font-weight:600}
</style>
</head>
<body>
<main>
<h1>{{.Words.Title}}</h1>
<p>{{if .Brand}}{{.Brand}} · {{end}}{{.Name}}</p>
<p>{{.Words.Hint}}</p>
<a id="open" href="{{.Link}}">{{.Words.Open}}</a>
<a href="{{.Address}}">{{.Words.Page}}</a>
</main>
<script nonce="{{.Nonce}}">location.href = document.getElementById("open").href;</script>
</body>
</html>
`))

// importApp answers "/<token>?import=<app>": a page that opens the app with the subscription,
// for where only an https address may stand (a button of a Telegram message). It serves no
// profile, so it takes no place of a device and is no fetch of the subscription. An unknown
// token, an unknown app and one the page does not offer are the same 404.
func (h *Handler) importApp(w http.ResponseWriter, r *http.Request, token string) {
	ctx := r.Context()
	u, err := h.st.Q.GetUserBySubToken(ctx, token)
	if errors.Is(err, sql.ErrNoRows) {
		server.NotFound(w)
		return
	}
	if err != nil {
		h.importFailed(w, err)
		return
	}
	cfg, err := h.cfg(ctx)
	if err != nil {
		h.importFailed(w, err)
		return
	}
	sub, err := h.subscriptionOf(ctx, u, cfg)
	if err != nil {
		h.importFailed(w, err)
		return
	}
	app, ok := h.importedApp(ctx, sub.cfg.Config, r.URL.Query().Get(importParam))
	if !ok {
		server.NotFound(w)
		return
	}
	address := serve.PageURL(r)
	if sub.cfg.SubBase != "" {
		address = sub.cfg.SubBase + "/" + u.SubToken
	}
	link, err := h.importLink(ctx, sub, app, address)
	if err != nil {
		h.importFailed(w, err)
		return
	}
	lang := importLang(r, sub.cfg.Lang)
	//nolint:gosec // G203: a built-in app's link (subpage.presets) or Happ's, which begins with happ://crypt; nobody's text is its scheme.
	h.sendImport(w, importPage{Lang: lang, Words: importWordsOf(lang, app.Name), Brand: sub.cfg.Brand, Name: u.Name, Link: template.URL(link), Address: address, Nonce: rand.Text()})
}

// importFailed answers an import the panel failed on, and logs why.
func (h *Handler) importFailed(w http.ResponseWriter, err error) {
	h.warn("import", "subscription: the import page was not made", "err", err)
	internalError(w)
}

// importedApp is the app of id among those a subscriber served by cfg may import into, by the
// page they see (cfg.Page): without the admin's pages, and when the page's settings do not
// read, the default one, as publicOf shows it.
func (h *Handler) importedApp(ctx context.Context, cfg serve.Config, id string) (subpage.ImportApp, bool) {
	apps := h.importApps(ctx, cfg)
	i := slices.IndexFunc(apps, func(a subpage.ImportApp) bool { return a.ID == id })
	if i < 0 {
		return subpage.ImportApp{}, false
	}
	return apps[i], true
}

// importApps are the apps importedApp chooses from.
func (h *Handler) importApps(ctx context.Context, cfg serve.Config) []subpage.ImportApp {
	page := subpage.Default()
	if h.pages != nil {
		var err error
		if page, err = h.pages.PageOf(ctx, cfg.Page); err != nil {
			h.warn("import-page", "subscription page: its settings were not read, the import page takes the default page's apps", "err", err)
		}
	}
	return subpage.ImportApps(page.Apps, cfg.Responses.BlockedIDs())
}

// importLink is the link that opens app with sub, whose address is address: Happ's crypt link
// when the panel hides the address by one. A crypt link that is not made is a failure, not a
// reason to show the address the admin chose to hide.
func (h *Handler) importLink(ctx context.Context, sub *subscription, app subpage.ImportApp, address string) (string, error) {
	if app.Crypt {
		if link, err := h.happLink(ctx, sub.cfg, sub.u.SubToken); link != "" || err != nil {
			return link, err
		}
	}
	return subpage.ImportLink(app, address, sub.cfg.Brand), nil
}

// importLang is the language of the page for r, as the subscription page picks its own
// (web/src/i18n): the panel's when it is set, otherwise Russian for a browser that reads it.
func importLang(r *http.Request, panel string) string {
	if panel == "ru" || panel == "en" {
		return panel
	}
	for tag := range strings.SplitSeq(r.Header.Get("Accept-Language"), ",") {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(tag)), "ru") {
			return "ru"
		}
	}
	return "en"
}

// sendImport sends the page p. Its address holds the token, so nothing keeps it or tells it to
// another site; no script runs but the page's own, and nothing is loaded from anywhere.
func (h *Handler) sendImport(w http.ResponseWriter, p importPage) {
	var body bytes.Buffer
	if err := importHTML.Execute(&body, p); err != nil {
		h.importFailed(w, err)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Cache-Control", "no-store")
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+p.Nonce+"'; style-src 'nonce-"+p.Nonce+"'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	_, _ = w.Write(body.Bytes())
}
