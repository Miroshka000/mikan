package subsrc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/subpage"
)

// An address given to a message opens: the import page takes the same apps.
func TestImportAddressOpens(t *testing.T) {
	e := newImportEnv(t)
	ctx := context.Background()
	const group = 5
	e.cfg.Appearance = map[int64]domain.GroupAppearance{group: {Page: true}}
	for _, app := range subpage.ImportApps(subpage.PageApps{}, nil) {
		address, _, err := e.h.ImportAddress(ctx, e.u.SubToken, group, app.ID)
		if err != nil || address != importBase+"/"+e.u.SubToken+"?import="+app.ID {
			t.Errorf("%s: %q %v", app.ID, address, err)
			continue
		}
		if w := e.get(strings.TrimPrefix(address, importBase)); w.Code != http.StatusOK {
			t.Errorf("%s: %d", address, w.Code)
		}
	}
	address, apps, err := e.h.ImportAddress(ctx, e.u.SubToken, group, "nope")
	if err != nil || address != "" || !slices.Contains(apps, "happ") {
		t.Errorf("an unknown app: %q %q %v", address, apps, err)
	}
}

func TestHappLinksOfAMessage(t *testing.T) {
	e := newImportEnv(t)
	tokens := []string{e.u.SubToken}
	got := func() string {
		t.Helper()
		links, err := e.h.HappLinks(context.Background(), tokens)
		if err != nil {
			t.Fatal(err)
		}
		return links[e.u.SubToken]
	}
	if link := got(); link != "happ://add/"+importBase+"/"+e.u.SubToken {
		t.Errorf("without a crypt link: %q", link)
	}
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer service.Close()
	e.h.happ.API = service.URL
	e.cfg.HappCrypt = HappCryptAPI
	if link := got(); !strings.HasPrefix(link, "happ://crypt5/") || strings.Contains(link, e.u.SubToken) {
		t.Errorf("a crypt link with the service down: %q", link)
	}
	e.cfg.SubBase = ""
	if _, err := e.h.HappLinks(context.Background(), tokens); err == nil {
		t.Error("a link without an address of subscriptions")
	}
}
