package uiserve

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
)

// headers are exactly the headers of an answer, as flat writes them.
func headers(want map[string]string) string {
	h := http.Header{}
	for name, value := range want {
		h.Set(name, value)
	}
	return flat(h)
}

// A frame of the admin panel gets the page and what the page loads on the fallback path, each
// with exactly these headers (§8.6): the sandbox and the closed policy with every file, in
// place of the panel's own X-Frame-Options: DENY and Cross-Origin-Opener-Policy. The page is
// asked for anew each time it opens; what it loads never changes at its address.
func TestFallbackServesAFrameItsFiles(t *testing.T) {
	w := newWorld(t)
	file := func(contentType, data, cache string) string {
		return headers(map[string]string{
			"Accept-Ranges":               "bytes",
			"Access-Control-Allow-Origin": "*",
			"Cache-Control":               cache,
			"Content-Length":              strconv.Itoa(len(data)),
			"Content-Security-Policy": "sandbox allow-scripts; default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
				"font-src 'self'; connect-src 'none'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'",
			"Content-Type":                 contentType,
			"Cross-Origin-Resource-Policy": "cross-origin",
			"ETag":                         `"` + sha256Hex(data) + `"`,
			"Permissions-Policy":           "camera=(), microphone=(), geolocation=(), payment=(), usb=()",
			"Referrer-Policy":              "no-referrer",
			"Vary":                         "Sec-Fetch-Dest, Sec-Fetch-Site",
			"X-Content-Type-Options":       "nosniff",
			"X-Frame-Options":              "SAMEORIGIN",
		})
	}
	for _, c := range []struct{ path, dest, contentType, data, cache string }{
		{"index.html", "iframe", "text/html; charset=utf-8", page, "no-store"},
		{"assets/app.js", "script", "text/javascript; charset=utf-8", script, "public, max-age=31536000, immutable"},
	} {
		got := w.get(w.file(c.path), c.dest)
		if got.Code != http.StatusOK || got.Body.String() != c.data {
			t.Errorf("%s: %d %q", c.path, got.Code, got.Body.String())
		}
		if want := file(c.contentType, c.data, c.cache); flat(got.Header()) != want {
			t.Errorf("%s: headers\n%s\nwant\n%s", c.path, flat(got.Header()), want)
		}
	}
}

// On the fallback path, the panel's own origin, a page goes to a frame alone and any other file
// to what a page loads: scripts, styles, pictures and fonts. A tab opened at the address, a
// worker, a fetch and a client that says nothing of the kind meet an unknown path.
func TestFallbackAnswersByTheDestination(t *testing.T) {
	w := newWorld(t)
	served := map[string][]string{
		"index.html":     {"iframe"},
		"help/faq.html":  {"iframe"},
		"assets/app.js":  {"script", "style", "image", "font"},
		"assets/app.css": {"script", "style", "image", "font"},
		"logo.svg":       {"script", "style", "image", "font"},
		"inter.woff2":    {"script", "style", "image", "font"},
		"data.json":      {"script", "style", "image", "font"},
	}
	for path, dests := range served {
		for _, dest := range []string{"iframe", "script", "style", "image", "font", "document", "frame", "embed", "object", "worker", "sharedworker",
			"serviceworker", "audio", "video", "manifest", "empty", "IFRAME", "nonsense", ""} {
			got, want := w.get(w.file(path), dest), slices.Contains(dests, dest)
			switch {
			case want && got.Code != http.StatusOK:
				t.Errorf("%s to %q: %d, want it served", path, dest, got.Code)
			case !want:
				w.unknown(path+" to "+dest, got)
			}
		}
	}
}

// What a page loads goes to the page alone, whose origin the sandbox makes its own: a page of
// the panel's meets an unknown path. The admin panel's policy runs any script of the panel's
// origin, so markup that got into it could run an addon's there.
func TestFallbackGivesThePanelNoScript(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct{ path, dest string }{{"assets/app.js", "script"}, {"assets/app.css", "style"}, {"logo.svg", "image"}, {"inter.woff2", "font"}} {
		for site, served := range map[string]bool{"cross-site": true, "same-origin": false, "none": false, "": false} {
			got := w.get(w.file(c.path), c.dest, "Sec-Fetch-Site", site)
			if served && got.Code != http.StatusOK {
				t.Errorf("%s to a %s page: %d", c.path, site, got.Code)
			}
			if !served {
				w.unknown(c.path+" to a page of "+site, got)
			}
		}
	}
}

// The panel's frame alone opens a page. One that a page goes to by itself, whose origin is opaque,
// is an unknown path: the panel gives the bridge to the first document that loads in the frame, and
// a page could put another addon's there before its own has loaded.
func TestFallbackOpensAPageToThePanelAlone(t *testing.T) {
	w := newWorld(t)
	for _, path := range []string{"index.html", "help/faq.html"} {
		if got := w.get(w.file(path), "iframe", "Sec-Fetch-Site", "same-origin"); got.Code != http.StatusOK {
			t.Errorf("%s opened by the panel: %d", path, got.Code)
		}
		for _, site := range []string{"cross-site", "same-site"} {
			w.unknown(path+" opened by a "+site+" page", w.get(w.file(path), "iframe", "Sec-Fetch-Site", site))
		}
	}
}

// An address the panel did not make is an unknown path like any other, for a frame too, and no
// store is asked of it: neither an installation nor a bundle can be guessed at.
func TestFallbackAnswersNothingButItsAddresses(t *testing.T) {
	w := newWorld(t)
	w.bundles.add("shop", testBundle, "index.html", "text/html; charset=utf-8", page)
	entry := w.file("index.html")
	k, rest, _ := strings.Cut(strings.TrimPrefix(entry, "/_a/"), "/")
	other := "A" + k[1:]
	if other == k {
		other = "B" + k[1:]
	}
	hash := strings.TrimPrefix(testBundle, "sha256:")
	for _, path := range []string{
		"/_a/" + rest, "/_a//" + rest, "/_a/" + other + "/" + rest, "/_a/" + k[:len(k)-1] + "/" + rest, "/_a/" + k + "A/" + rest,
		"/_a/" + k + "=/" + rest, "/_a/" + k + "/shop/" + hash + "/index.html", "/_a/" + k + "/subs/" + strings.Repeat("0", 64) + "/index.html",
		"/_a/" + k + "/subs/" + strings.ToUpper(hash) + "/index.html", "/_a/" + k + "/subs/" + testBundle + "/index.html",
		"/_a/" + k + "/subs/index.html", "/_a/" + k + "/" + hash + "/subs/index.html", "/_a", "/_a/", "/_a/" + k, "/_a/" + k + "/subs/" + hash,
		"/_A/" + k + "/" + rest, "/x" + entry, "/ui/" + rest,
	} {
		w.unknown(path, w.get(path, "iframe"))
	}
	// Nor of a name no archive has, at the address of a bundle.
	for _, path := range []string{"", "%00", "index.html%00", "%ff%fe", "a%0ab", "a%20b.html", strings.Repeat("a", 257)} {
		w.unknown("the file "+path, w.get(w.file(path), "iframe"))
	}
	if w.installs.asked != 0 || w.bundles.asked != 0 {
		t.Errorf("the installations asked %d times, the bundles %d", w.installs.asked, w.bundles.asked)
	}
	for _, path := range []string{"missing.html", "index.html/", "assets", "assets/", "help", "INDEX.HTML", strings.Repeat("a", 256)} {
		w.unknown("the file "+path, w.get(w.file(path), "iframe"))
	}
	if w.log.Len() != 0 {
		t.Errorf("logged: %s", w.log.String())
	}
}

// The files are the running build's while it acts by its grant (v3auth.Install.Live) and its
// manifest names the bundle: from the request after a suspension, a stop or an update they are
// an unknown path, with a copy in the browser to compare with or without, and they are back
// with the grant.
func TestFallbackFollowsTheGrant(t *testing.T) {
	grant := func(change func(*v3auth.GrantRecord)) func(*world) { return func(w *world) { w.grant(change) } }
	install := func(change func(*v3auth.Install)) func(*world) {
		return func(w *world) { w.installs.Update(testIID, change) }
	}
	for name, change := range map[string]func(*world){
		"suspended":                 grant(func(g *v3auth.GrantRecord) { g.State, g.Reason = v3auth.GrantSuspended, v3auth.SuspendAdmin }),
		"past the developer mode":   grant(func(g *v3auth.GrantRecord) { g.DevUntil = time.Unix(1_800_000_000, 0) }),
		"a grant of another build":  grant(func(g *v3auth.GrantRecord) { g.Digest = "sha256:other" }),
		"updated to another bundle": grant(func(g *v3auth.GrantRecord) { g.UIBundle = "sha256:" + strings.Repeat("7b", 32) }),
		"updated to no pages":       grant(func(g *v3auth.GrantRecord) { g.UIBundle = "" }),
		"not approved":              install(func(i *v3auth.Install) { i.Grant = nil }),
		"stopped":                   install(func(i *v3auth.Install) { i.State = v3auth.InstallStopped }),
		"not run by the host":       install(func(i *v3auth.Install) { i.RunningDigest = "" }),
		"deleted":                   func(w *world) { w.installs.Delete(testIID) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			before, err := w.installs.InstallByIID(t.Context(), testIID)
			if err != nil {
				t.Fatal(err)
			}
			address, etag := w.file("assets/app.js"), `"`+sha256Hex(script)+`"`
			if got := w.get(address, "script"); got.Code != http.StatusOK {
				t.Fatalf("before: %d", got.Code)
			}
			change(w)
			w.unknown("the file", w.get(address, "script"))
			w.unknown("the file the browser has", w.get(address, "script", "If-None-Match", etag))
			w.unknown("the page", w.get(w.file("index.html"), "iframe"))
			w.installs.Put(before)
			if got := w.get(address, "script"); got.Code != http.StatusOK {
				t.Errorf("once the grant is back: %d", got.Code)
			}
		})
	}
}

// The files are read alone: HEAD gives the headers of a file without it, a part and a copy the
// browser has are answered as such, anything but a read is refused, and that only at an address
// the panel made and to what it serves a file.
func TestFallbackMethods(t *testing.T) {
	w := newWorld(t)
	address := w.file("assets/app.js")
	whole := w.get(address, "script")
	if head := w.send(http.MethodHead, address, "script"); head.Code != http.StatusOK || head.Body.String() != "" || flat(head.Header()) != flat(whole.Header()) {
		t.Errorf("HEAD: %d %q\n%s", head.Code, head.Body.String(), flat(head.Header()))
	}
	same := w.get(address, "script", "If-None-Match", whole.Header().Get("ETag"))
	if same.Code != http.StatusNotModified || same.Body.String() != "" || same.Header().Get("Content-Security-Policy") != whole.Header().Get("Content-Security-Policy") ||
		same.Header().Get("Cache-Control") != whole.Header().Get("Cache-Control") {
		t.Errorf("the copy the browser has: %d %q\n%s", same.Code, same.Body.String(), flat(same.Header()))
	}
	if other := w.get(address, "script", "If-None-Match", `"`+sha256Hex("other")+`"`); other.Code != http.StatusOK || other.Body.String() != script {
		t.Errorf("another copy: %d %q", other.Code, other.Body.String())
	}
	if part := w.get(address, "script", "Range", "bytes=0-5"); part.Code != http.StatusPartialContent || part.Body.String() != script[:6] {
		t.Errorf("a part: %d %q", part.Code, part.Body.String())
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodOptions, "PROPFIND"} {
		got := w.send(method, w.file("index.html"), "iframe")
		if got.Code != http.StatusMethodNotAllowed || got.Header().Get("Allow") != "GET, HEAD" || strings.Contains(got.Body.String(), page) {
			t.Errorf("%s: %d %q\n%s", method, got.Code, got.Body.String(), flat(got.Header()))
		}
		w.unknown(method+" by a client that is no frame", w.send(method, w.file("index.html"), ""))
		w.unknown(method+" at another address", w.send(method, "/_a/k/subs/"+strings.Repeat("0", 64)+"/index.html", "iframe"))
	}
}

// A store that fails is no missing page: the frame gets an error no cache keeps, which says
// nothing of what failed, and the log has it.
func TestFallbackFailure(t *testing.T) {
	w := newWorld(t)
	address := w.file("index.html")
	w.bundles.err = errors.New("connection refused")
	got := w.get(address, "iframe")
	if got.Code != http.StatusInternalServerError || strings.Contains(got.Body.String(), "refused") || got.Header().Get("Cache-Control") != "no-store" ||
		got.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("%d %q\n%s", got.Code, got.Body.String(), flat(got.Header()))
	}
	if log := w.log.String(); !strings.Contains(log, "connection refused") || !strings.Contains(log, "iid=subs") {
		t.Errorf("logged: %q", log)
	}
	// A browser that went away ends what is read for it, which is no failure.
	w.log.Reset()
	w.bundles.err = context.Canceled
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	r := httptest.NewRequestWithContext(gone, http.MethodGet, address, nil)
	r.Header.Set("Sec-Fetch-Dest", "iframe")
	w.panel.ServeHTTP(httptest.NewRecorder(), r)
	if w.log.Len() != 0 {
		t.Errorf("logged of a browser that went away: %s", w.log.String())
	}
}
