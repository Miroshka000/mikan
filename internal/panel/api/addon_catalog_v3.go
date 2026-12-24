package api

import (
	"context"
	"net/http"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3trust"
)

// What the catalog, the registry of community addons and the admin's sources offer for addons of v3
// (spec §2.4, §2.7), as signed: what may be installed is told by the window of consent.

type addonCatalogInput struct {
	Ref string `query:"ref" maxLength:"72" doc:"Один аддон: панель дочитает его версии и издателя. Без ref они есть только у тех, кого уже открывали"`
}

type addonCatalogOutput struct{ Body AddonCatalogView }

// AddonCatalogView is what can be installed, with how fresh it is.
type AddonCatalogView struct {
	Now    time.Time          `json:"now" doc:"Часы сервера: если они сбиты, хороший каталог выглядит просроченным"`
	Places []AddonPlaceView   `json:"places" doc:"Каталог, реестр, затем источники"`
	Addons []AddonCatalogItem `json:"addons"`
	Off    *AddonsOffView     `json:"off,omitempty" doc:"Аддоны v3 на этой панели выключены: places и addons пусты"`
}

// AddonsOffView is why the panel runs no addons of v3.
type AddonsOffView struct {
	Code string `json:"code,omitempty" doc:"Чего серверу не хватает: no_nft — команды nft, no_nf_tables — nf_tables в ядре, no_bridge_family — семейства bridge в nf_tables, no_seccomp — seccomp у Docker, no_systemd — systemd. Новый хост может назвать и другое. Нет — их выключил админ, или эта версия mikan их ещё не включает"`
}

// AddonPlaceView is a place addons come from.
type AddonPlaceView struct {
	Kind     string     `json:"kind" enum:"catalog,registry,source"`
	SourceID int64      `json:"source_id,omitempty"`
	Title    string     `json:"title,omitempty" doc:"Название источника"`
	State    string     `json:"state" enum:"fresh,stale,absent,unread" doc:"stale — срок вышел: ставить и обновлять нельзя, установленное работает; absent — здесь ещё нет аддонов v3; unread — ещё не прочитан"`
	Document string     `json:"document,omitempty" doc:"Что просрочено, если state — stale"`
	Until    *time.Time `json:"until,omitempty" doc:"До какого времени действует"`
	ReadAt   *time.Time `json:"read_at,omitempty" doc:"Когда читали в последний раз"`
	Error    string     `json:"error,omitempty" doc:"Почему не прочитан в последний раз; прежний действует до своего срока"`
}

// AddonCatalogItem is an addon a place offers.
type AddonCatalogItem struct {
	Kind        string          `json:"kind" enum:"catalog,registry,source"`
	SourceID    int64           `json:"source_id,omitempty"`
	Ref         string          `json:"ref"`
	Tier        string          `json:"tier" enum:"official,verified,community"`
	Name        AddonWords      `json:"name" doc:"Слова автора"`
	Description AddonWords      `json:"description" doc:"Слова автора"`
	Version     string          `json:"version" doc:"Последняя версия"`
	Against     *AddonAgainst   `json:"against,omitempty" doc:"Почему последнюю версию нельзя ставить"`
	Details     *AddonVersions  `json:"details,omitempty" doc:"Издатель и версии; нет — аддон ещё не открывали (ref)"`
	Installed   []AddonOwnBrief `json:"installed" doc:"Установки этого аддона отсюда"`
}

// AddonAgainst is what the documents of trust say against a version.
type AddonAgainst struct {
	Code           string `json:"code" enum:"addon_revoked,publisher_revoked,version_unsafe"`
	By             string `json:"by" enum:"catalog,registry,source"`
	Note           string `json:"note,omitempty" doc:"Причина, как она записана в документе"`
	MinSafeVersion string `json:"min_safe_version,omitempty"`
}

// AddonVersions is the doc of an addon.
type AddonVersions struct {
	PublisherFP    string             `json:"publisher_fp" doc:"Отпечаток нынешнего ключа издателя"`
	Repo           string             `json:"repo,omitempty"`
	MinSafeVersion string             `json:"min_safe_version,omitempty" doc:"Версии ниже ставить нельзя"`
	Versions       []AddonVersionView `json:"versions" doc:"От новых к старым"`
}

// AddonVersionView is a version of an addon.
type AddonVersionView struct {
	Version     string    `json:"version"`
	PublishedAt time.Time `json:"published_at"`
	Revoked     bool      `json:"revoked" doc:"Версию отозвали"`
	Reason      string    `json:"reason,omitempty" doc:"Почему отозвали"`
	Unsafe      bool      `json:"unsafe" doc:"Версия ниже min_safe_version"`
}

// AddonOwnBrief is an installation of an addon of the catalog.
type AddonOwnBrief struct {
	IID     string `json:"iid"`
	Version string `json:"version"`
}

func (h *handlers) registerAddonCatalog() {
	op := sessionOps(tagAddonsV3)("list-addon-catalog", http.MethodGet, "/api/v1/addon-catalog", "Аддоны v3 в каталоге, реестре и источниках", 0)
	op.Description = "Список из подписанных индексов и их свежесть. Просроченный индекс виден, но ставить из него нельзя. На панели без аддонов v3 список пуст, а `off` говорит почему."
	huma.Register(h.api, op, h.listAddonCatalog)
}

func (h *handlers) listAddonCatalog(ctx context.Context, in *addonCatalogInput) (*addonCatalogOutput, error) {
	if !h.d.AddonsV3 {
		return h.addonsOff(), nil
	}
	if in.Ref != "" {
		if _, err := h.d.AddonIndex.Snapshot(ctx, in.Ref); err != nil {
			return nil, err
		}
	}
	entries, fresh, err := h.d.AddonIndex.List(ctx)
	if err != nil {
		return nil, err
	}
	sources, err := h.d.Store.Q.ListAddonSources(ctx)
	if err != nil {
		return nil, err
	}
	titles := make(map[int64]string, len(sources))
	for _, s := range sources {
		titles[s.ID] = s.Title
	}
	own, err := h.addonOwn(ctx)
	if err != nil {
		return nil, err
	}
	out := &addonCatalogOutput{Body: AddonCatalogView{Now: fresh.Now.UTC(), Places: make([]AddonPlaceView, 0, len(fresh.Places)), Addons: []AddonCatalogItem{}}}
	for _, p := range fresh.Places {
		out.Body.Places = append(out.Body.Places, placeView(p, titles[p.SourceID]))
	}
	for _, e := range entries {
		if in.Ref == "" || e.Ref == in.Ref {
			out.Body.Addons = append(out.Body.Addons, catalogItem(e, own[addonAt{e.Place, e.Ref}]))
		}
	}
	return out, nil
}

// addonsOff is the catalog of a panel without addons v3: nothing, and what the server lacks for them.
func (h *handlers) addonsOff() *addonCatalogOutput {
	off := &AddonsOffView{}
	if h.d.AddonsV3Off != nil {
		off.Code = h.d.AddonsV3Off()
	}
	return &addonCatalogOutput{Body: AddonCatalogView{Now: h.d.Now().UTC(), Places: []AddonPlaceView{}, Addons: []AddonCatalogItem{}, Off: off}}
}

// addonAt is an addon of a place.
type addonAt struct {
	v3index.Place
	ref string
}

// addonOwn are the installations by the addon they are of.
func (h *handlers) addonOwn(ctx context.Context) (map[addonAt][]AddonOwnBrief, error) {
	cards, err := h.d.AddonGrants.Cards(ctx, h.d.Store.Q)
	if err != nil {
		return nil, err
	}
	own := map[addonAt][]AddonOwnBrief{}
	for _, card := range cards {
		inst := card.Install
		at := addonAt{v3index.Place{Kind: inst.SourceKind, SourceID: inst.SourceID}, inst.Ref}
		own[at] = append(own[at], AddonOwnBrief{IID: inst.IID, Version: inst.Version})
	}
	return own, nil
}

func placeView(p v3index.PlaceFreshness, title string) AddonPlaceView {
	v := AddonPlaceView{Kind: string(p.Kind), SourceID: p.SourceID, Title: title, State: string(p.State), Document: p.Document,
		Until: timeOrNil(p.Until), ReadAt: timeOrNil(p.ReadAt)}
	switch {
	case p.Err == nil:
	case p.Kind == v3auth.SourceThirdParty:
		v.Error = v3index.SourceCode(p.Err)
	default:
		v.Error = "catalog_unavailable"
	}
	return v
}

func catalogItem(e v3index.Entry, own []AddonOwnBrief) AddonCatalogItem {
	item := AddonCatalogItem{Kind: string(e.Kind), SourceID: e.SourceID, Ref: e.Ref, Tier: string(e.Tier), Name: addonWords(e.Name),
		Description: addonWords(e.Description), Version: e.Version, Against: against(e.Decision), Installed: append([]AddonOwnBrief{}, own...)}
	if e.Doc == nil {
		return item
	}
	item.Details = &AddonVersions{PublisherFP: addontrust.Fingerprint(e.Doc.Key), Repo: e.Doc.Repo, MinSafeVersion: e.Doc.MinSafeVersion,
		Versions: make([]AddonVersionView, 0, len(e.Doc.Versions))}
	for _, v := range e.Doc.NewestFirst() {
		revoked, is := e.Doc.Revoked[v.Version]
		item.Details.Versions = append(item.Details.Versions, AddonVersionView{Version: v.Version, PublishedAt: v.PublishedAt.UTC(), Revoked: is,
			Reason: revoked.Reason, Unsafe: e.Doc.Unsafe(v.Version)})
	}
	return item
}

func against(d v3trust.Decision) *AddonAgainst {
	if d.Reason == "" {
		return nil
	}
	return &AddonAgainst{Code: string(suspensionCodes[d.Reason]), By: string(d.By), Note: d.Note, MinSafeVersion: d.MinSafeVersion}
}
