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
