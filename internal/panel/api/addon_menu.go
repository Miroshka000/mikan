package api

import (
	"context"
	"net/http"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// The pages of addons v3 in the menu of the admin panel (spec §8.6): those a manifest puts there with
// nav, of every addon at once, as the menu is on every screen.

const addonMenuPath = "/api/v1/addon-menu"

// AddonMenuPage is a page of an addon in the menu.
type AddonMenuPage struct {
	IID   string     `json:"iid"`
	Page  string     `json:"page" doc:"id страницы"`
	Name  AddonWords `json:"name" doc:"Название аддона из манифеста"`
	Title AddonWords `json:"title" doc:"Название страницы из манифеста"`
}

type addonMenuOutput struct{ Body []AddonMenuPage }

func (h *handlers) registerAddonMenu() {
	menu := sessionOps(tagAddonsV3)("list-addon-menu", http.MethodGet, addonMenuPath, "Страницы аддонов в меню админки", 0)
	menu.Description = "Страницы с `nav` из манифестов работающих аддонов v3. Приостановленного и остановленного аддона здесь нет. " +
		"Оператор поддержки видит только страницы, которые может открыть (`get-addon-pages`)."
	huma.Register(h.api, menu, h.listAddonMenu)
}

func (h *handlers) listAddonMenu(ctx context.Context, _ *struct{}) (*addonMenuOutput, error) {
	out := &addonMenuOutput{Body: []AddonMenuPage{}}
	if h.d.AddonPages == nil {
		return out, nil
	}
	addons, err := v3store.Menu(ctx, h.d.Store.Q, h.d.Now())
	if err != nil {
		return nil, err
	}
	g, operator := supportGrantOf(ctx)
	for _, addon := range addons {
		if operator && !h.supportOpensPages(g, addon.Permissions) {
			continue
		}
		m, err := manifest.Parse(addon.Manifest)
		if err != nil {
			// An earlier panel approved what this one refuses: the page itself says so once it is
			// opened (addonManifest), and the menu of the others is not lost for it.
			continue
		}
		if operator && !supportOpensSecrets(g, m) {
			continue
		}
		out.Body = append(out.Body, menuPages(addon.IID, m)...)
	}
	return out, nil
}

// menuPages are the pages of iid that m puts into the menu, in its order.
func menuPages(iid string, m *manifest.Manifest) []AddonMenuPage {
	if m.Contributes.UI == nil {
		return nil
	}
	texts := spec.TextsOf(m)
	var pages []AddonMenuPage
	for _, p := range m.Contributes.UI.Pages {
		if p.Nav {
			pages = append(pages, AddonMenuPage{IID: iid, Page: p.ID, Name: addonWords(texts.Name), Title: addonWords(texts.Pages[p.ID])})
		}
	}
	return pages
}
