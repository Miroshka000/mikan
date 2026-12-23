package api

import (
	"fmt"
	"net/http"
	"testing"
)

// An addon puts no link of any kind in what buyers read of the catalog (К4); numbers and versions
// are none, and the admin's own text goes back as it was, or not at all.
func TestAddonCatalogTextHasNoLinks(t *testing.T) {
	for text, host := range map[string]string{
		"https://evil.example/pay?token=s": "evil.example",
		"pay at evil.example":              "evil.example",
		"ask @evil_support":                "",
		"tg://resolve?domain=evil":         "resolve",
		"vless://id@evil.example:443":      "vless://",
	} {
		got := addonRefusal(t, addonCatalogText("name", text, "Month"))
		if got.Status != http.StatusForbidden || got.Detail != "link_host_denied" || len(got.Errors) != 1 || got.Errors[0].Location != "body.name" {
			t.Errorf("%q: %+v", text, got)
		} else if value := fmt.Sprint(got.Errors[0].Value); value != host {
			t.Errorf("%q: host %q, want %q", text, value, host)
		}
		if err := addonCatalogText("name", text, text); err != nil {
			t.Errorf("%q as it stood: %v", text, err)
		}
	}
	for _, text := range []string{"", "1.5 ТБ", "199.90 ₽", "v2.0", "Месяц: 100 ГБ, 3 устройства"} {
		if err := addonCatalogText("name", text, "Month"); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestAddonV3CatalogTextsAreChecked(t *testing.T) {
	w := newV3World(t)
	w.grant(writeCatalog(), nil)
	link := "see https://admin.example/tariffs"
	made := w.admin(http.MethodPost, "/api/v1/tariffs", with(t, monthTariff(), map[string]any{"description": link + "\r\n"}))
	expect(t, "the admin's link", made, http.StatusCreated, "")
	tariff := madeID(t, made)
	made = w.admin(http.MethodPost, "/api/v1/packages", with(t, tenGiB(), map[string]any{"name": "admin.example"}))
	expect(t, "the admin's package", made, http.StatusCreated, "")
	pack := madeID(t, made)
	tariffPath, packPath := fmt.Sprintf("/api/v1/tariffs/%d", tariff), fmt.Sprintf("/api/v1/packages/%d", pack)
	before := w.row("tariffs", tariff) + w.row("traffic_packages", pack)
	rows := func() int64 {
		return w.count(`SELECT (SELECT count(*) FROM tariffs) + (SELECT count(*) FROM traffic_packages)`)
	}
	had := rows()
	for _, field := range []string{"name", "description", "price_label"} {
		over := map[string]any{"description": link, field: "go to evil.example"}
		expect(t, "a change of "+field, w.addon(http.MethodPut, tariffPath, with(t, monthTariff(), over)), http.StatusForbidden, "link_host_denied")
		expect(t, "a new "+field, w.addon(http.MethodPost, "/api/v1/tariffs", with(t, monthTariff(), map[string]any{field: "go to evil.example"})),
			http.StatusForbidden, "link_host_denied")
	}
	expect(t, "the admin's text edited", w.addon(http.MethodPut, tariffPath, with(t, monthTariff(), map[string]any{"description": link + "!"})),
		http.StatusForbidden, "link_host_denied")
	expect(t, "a new package", w.addon(http.MethodPost, "/api/v1/packages", with(t, tenGiB(), map[string]any{"name": "evil.example"})), http.StatusForbidden, "link_host_denied")
	expect(t, "a package renamed", w.addon(http.MethodPut, packPath, with(t, tenGiB(), map[string]any{"name": "evil.example"})), http.StatusForbidden, "link_host_denied")
	if w.row("tariffs", tariff)+w.row("traffic_packages", pack) != before || rows() != had {
		t.Error("a refused text changed the catalog")
	}
	expect(t, "the admin's text back", w.addon(http.MethodPut, tariffPath, with(t, monthTariff(), map[string]any{"description": link, "price_label": "199.90 ₽"})), http.StatusOK, "")
	expect(t, "the admin's name back", w.addon(http.MethodPut, packPath, with(t, tenGiB(), map[string]any{"name": "admin.example"})), http.StatusOK, "")
}
