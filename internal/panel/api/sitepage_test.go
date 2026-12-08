package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"mikan/internal/frontpage"
	"mikan/internal/panel/settings"
)

// The copy of the first page in one file is bounded in bytes, as a node's state carries it:
// one over the bound, in letters of two bytes too, is refused with a code of its own, which
// the builder answers by taking pictures out of the copy.
func TestSitePageCopyOverTheBound(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) { d.Nodes = nil })
	head := "<!DOCTYPE html><html><head><title>Bakery</title></head><body>"
	for name, html := range map[string]string{
		"a MiB of letters":       head + strings.Repeat("x", frontpage.MaxCustom),
		"a MiB of two-byte ones": head + strings.Repeat("ж", frontpage.MaxCustom/2),
	} {
		req, err := json.Marshal(map[string]string{"doc": "{}", "html": html})
		if err != nil {
			t.Fatal(err)
		}
		code, body := f.send(http.MethodPut, "/api/v1/settings/site-page", string(req))
		var p routingProblem
		_ = json.Unmarshal([]byte(body), &p)
		if code != http.StatusUnprocessableEntity || len(p.Errors) != 1 || p.Errors[0].Location != "body.html" || p.Errors[0].Message != "site_html_too_large" {
			t.Errorf("%s: %d %.300s", name, code, body)
		}
	}
	if frontpage.Page(frontpage.Custom) != nil {
		t.Fatal("a refused page was kept")
	}
}

// A copy of exactly the bound is the builder's to send: it counts bytes as the panel does, so
// the bound itself must pass.
func TestSitePageCopyOfTheBoundIsSaved(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) { d.Nodes = nil })
	t.Cleanup(func() { frontpage.SetCustom(nil); frontpage.SetSite(nil) })
	head, tail := "<!DOCTYPE html><html><head><title>Bakery</title></head><body>", "</body></html>"
	for name, letter := range map[string]string{"letters": "x", "two-byte ones": "ж"} {
		fill := frontpage.MaxCustom - len(head) - len(tail)
		html := head + strings.Repeat(letter, fill/len(letter)) + strings.Repeat("x", fill%len(letter)) + tail
		if len(html) != frontpage.MaxCustom {
			t.Fatalf("%s: the copy is %d bytes", name, len(html))
		}
		req, err := json.Marshal(map[string]string{"doc": "{}", "html": html})
		if err != nil {
			t.Fatal(err)
		}
		if code, body := f.send(http.MethodPut, "/api/v1/settings/site-page", string(req)); code != http.StatusOK {
			t.Fatalf("%s: %d %.300s", name, code, body)
		}
		if got := frontpage.Page(frontpage.Custom); len(got) != frontpage.MaxCustom {
			t.Fatalf("%s: the page shown is %d bytes", name, len(got))
		}
	}
}

// The site is saved whole or not at all: a write that fails leaves the document and the
// page that were there.
func TestSitePageSavedWhole(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t, false, func(d *Deps) { d.Nodes = nil })
	set := settings.New(f.st)
	page := "<!DOCTYPE html><html lang=\"en\"><head><title>Bakery on the corner</title></head><body><h1>Fresh bread</h1></body></html>"
	for key, v := range map[string]string{settings.KeySiteDoc: `{"v":1}`, settings.KeySiteHTML: page} {
		if err := settings.Set(ctx, set, key, v); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.deps.Store.DB.ExecContext(ctx, `
CREATE FUNCTION refuse_site_files() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.key = 'site_files' THEN RAISE EXCEPTION 'site_files refused'; END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER refuse_site_files BEFORE INSERT OR UPDATE ON settings FOR EACH ROW EXECUTE FUNCTION refuse_site_files();`); err != nil {
		t.Fatal(err)
	}
	req, err := json.Marshal(map[string]string{"doc": `{"v":2}`, "html": strings.Replace(page, "Fresh bread", "Rye today", 1)})
	if err != nil {
		t.Fatal(err)
	}
	if code, body := f.send(http.MethodPut, "/api/v1/settings/site-page", string(req)); code != http.StatusInternalServerError {
		t.Fatalf("the files could not be written: %d %s", code, body)
	}
	for key, want := range map[string]string{settings.KeySiteDoc: `{"v":1}`, settings.KeySiteHTML: page} {
		if got, err := set.String(ctx, key); err != nil || got != want {
			t.Errorf("%s after a failed save: %q %v", key, got, err)
		}
	}
	if frontpage.Page(frontpage.Custom) != nil {
		t.Fatal("a site that failed to save is shown")
	}
}
