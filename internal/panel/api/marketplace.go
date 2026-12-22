package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/panelapi"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// The marketplace of addons of protocol 2: bots, pages and the rest (the payment adapters
// have addons.go). Installing one is approving what it may do through the panel's API for
// addons: the admin sees the permissions and approves exactly them, and an update asking
// for more waits for a new approval. Only a session may do it. The entries come from the
// signed catalog, from the registry of community addons (community.go) and from the
// third-party sources the admin added (addon_sources.go); the latter two are marked unofficial
// everywhere, and an install or an update of one takes the admin's word that they accept the
// risk.

// Where an unofficial addon comes from.
const (
	originSource    = "source"
	originCommunity = "community"
)

// MarketOrigin is where an unofficial entry or addon comes from: a source the admin added, or
// the registry of community addons.
type MarketOrigin struct {
	Kind    string `json:"kind" enum:"source,community" doc:"source — источник, который добавил админ; community — реестр аддонов сообщества"`
	ID      int64  `json:"id" doc:"Источник (source); 0 у реестра"`
	Title   string `json:"title" doc:"Название источника или владелец/репозиторий автора"`
	Repo    string `json:"repo,omitempty" doc:"Репозиторий автора (community)"`
	Signed  bool   `json:"signed" doc:"Подписан закреплённым ключом автора; без подписи тот, кто управляет адресом, управляет и обновлениями"`
	Revoked string `json:"revoked,omitempty" doc:"mikan убрал аддон из реестра, причина: ставить и обновлять нельзя, установленный лучше удалить"`
}

type MarketEntry struct {
	ID          string            `json:"id"`
	Name        map[string]string `json:"name" doc:"Название по языкам"`
	Description map[string]string `json:"description"`
	Version     string            `json:"version"`
	Kind        string            `json:"kind" enum:"bot,ui,generic"`
	Mode        string            `json:"mode" enum:"http,client"`
	Permissions []string          `json:"permissions" doc:"Что аддон просит: это и одобряет админ при установке"`
	Homepage    string            `json:"homepage"`
	Installed   bool              `json:"installed"`
	Update      bool              `json:"update" doc:"Установлен, а в каталоге или источнике другая сборка"`
	Wider       bool              `json:"wider" doc:"Сборка просит больше прав, чем одобрено: обновление ждёт нового одобрения"`
	Origin      *MarketOrigin     `json:"origin,omitempty" doc:"Откуда неофициальный аддон; нет у аддона подписанного каталога"`
	Image       string            `json:"image,omitempty" doc:"Образ неофициальной записи: админ видит, что именно будет запущено на сервере; у записи подписанного каталога пусто"`
	Digest      string            `json:"digest,omitempty" doc:"Дайджест образа неофициальной записи"`
	// What is running now, for an update of an unofficial addon: the admin sees what changes.
	InstalledVersion string `json:"installed_version,omitempty" doc:"Одобренная версия установленного неофициального аддона"`
	InstalledDigest  string `json:"installed_digest,omitempty" doc:"Дайджест установленного неофициального аддона"`
	Stars            int    `json:"stars,omitempty" doc:"Звёзды репозитория автора (community)"`
	Downloads        int    `json:"downloads,omitempty" doc:"Сколько раз скачан образ, по странице пакета на GitHub, с точностью до двух знаков (community)"`
	UpdatedAt        int64  `json:"updated_at,omitempty" doc:"Когда реестр увидел эту сборку, unix (community)"`
	Fingerprint      string `json:"fingerprint,omitempty" doc:"Отпечаток ключа автора, которым подписан релиз (community)"`
	KeyChanged       bool   `json:"key_changed,omitempty" doc:"Релиз подписан не тем ключом, что при установке: обновление ждёт, пока админ сверит и примет новый ключ"`
}

type MarketInstalled struct {
	ID      string        `json:"id"`
	Version string        `json:"version" doc:"Одобренная версия у аддона из источника; пусто у аддона админа без источника: версию знает только каталог"`
	Kind    string        `json:"kind" enum:"bot,ui,generic"`
	Mode    string        `json:"mode" enum:"http,client"`
	Source  string        `json:"source" enum:"official,custom,external" doc:"official — из подписанного каталога; custom — образ из источника или, у старых установок, свой образ админа; external — свой процесс админа; mikan неофициальные не проверял"`
	Origin  *MarketOrigin `json:"origin,omitempty" doc:"Откуда поставлен аддон (custom): источник или реестр сообщества"`
	Image   string        `json:"image,omitempty" doc:"Образ неофициального аддона (custom)"`
	Digest  string        `json:"digest,omitempty" doc:"Дайджест образа неофициального аддона (custom)"`
	URL     string        `json:"url,omitempty" doc:"Адрес внешнего аддона (external); пусто у клиента панели"`
	MemMB   int           `json:"mem_mb,omitempty" doc:"Память контейнера, МБ; 0 — по умолчанию 128"`
	Status  string        `json:"status" enum:"running"`
	Granted []string      `json:"granted" doc:"Одобренные права"`
}

type MarketView struct {
	Catalog        []MarketEntry     `json:"catalog" doc:"Подписанный каталог и записи источников, которые админ добавил"`
	CatalogError   string            `json:"catalog_error,omitempty" doc:"catalog_unavailable — каталог не загрузился"`
	Community      []MarketEntry     `json:"community" doc:"Реестр аддонов сообщества: сторонние авторы, mikan их код не проверял"`
	CommunityError string            `json:"community_error,omitempty" doc:"community_unavailable — реестр не загрузился"`
	Installed      []MarketInstalled `json:"installed"`
	Queue          []AddonRequest    `json:"queue,omitempty" doc:"Все заявки, которые сервер ещё не взял, по порядку"`
	Last           *AddonResult      `json:"last,omitempty" doc:"Как сервер выполнил последнюю заявку"`
	Supported      bool              `json:"supported" doc:"Панель видит каталог данных сервера; иначе ставить аддоны нельзя"`
	HostReady      bool              `json:"host_ready" doc:"mikan на сервере умеет аддоны протокола 2; иначе сначала обновить сервер"`
}

type marketOutput struct{ Body MarketView }

// marketExternalInput is the developer mode: a process of the admin's own on a loopback port.
type marketExternalInput struct {
	Body struct {
		ID          string   `json:"id" maxLength:"32" doc:"Имя аддона: a-z, 0-9 и дефис, не из каталога и не из источника"`
		URL         string   `json:"url,omitempty" maxLength:"64" doc:"http://127.0.0.1:<порт>; клиенту панели (mode client) можно не указывать"`
		Kind        string   `json:"kind" enum:"bot,ui,generic"`
		Mode        string   `json:"mode" enum:"http,client" doc:"http — аддон отвечает панели на /v2/*; client — только сам ходит в панель"`
		Permissions []string `json:"permissions" maxItems:"16" doc:"Права, которые админ даёт аддону"`
		Confirm     bool     `json:"confirm" doc:"Админ подтвердил, что доверяет этому коду: mikan его не проверял"`
	}
}

type marketInstallInput struct {
	AddonIDInput
	Body struct {
		Permissions []string `json:"permissions" doc:"Права, которые админ видел и одобрил: ровно те, что просит сборка"`
		Ack         bool     `json:"ack,omitempty" doc:"Админ подтвердил, что ставит или обновляет неофициальный аддон на свой риск: без этого такая установка и обновление не проходят"`
		AcceptKey   string   `json:"accept_key,omitempty" maxLength:"64" pattern:"^[0-9a-f:]*$" doc:"Отпечаток нового ключа автора, который админ сверил (после author_key_changed)"`
	}
}

func (h *handlers) registerMarketplace() {
	op := sessionOps("addons")
	huma.Register(h.api, op("list-marketplace", http.MethodGet, "/api/v1/marketplace", "Маркетплейс аддонов: боты, страницы и прочее", 0), h.listMarketplace)
	huma.Register(h.api, op("install-marketplace", http.MethodPost, "/api/v1/marketplace/{id}/install", "Одобрить права и установить или обновить аддон каталога или источника: заявка серверу", http.StatusAccepted), h.installMarketplace)
	huma.Register(h.api, op("install-external-addon", http.MethodPost, "/api/v1/marketplace/external", "Режим разработчика: подключить свой процесс на 127.0.0.1, без проверки mikan", http.StatusAccepted), h.installExternal)
	huma.Register(h.api, op("remove-marketplace", http.MethodPost, "/api/v1/marketplace/{id}/remove", "Удалить аддон и отозвать его права: заявка серверу", http.StatusAccepted), h.removeMarketplace)
}

// granted is the addon's approved permissions; nil when it has no grant.
func (h *handlers) granted(ctx context.Context, id string) ([]string, error) {
	perms, _, err := h.grant(ctx, id)
	return perms, err
}

// grant is the addon's approved permissions and the version they were approved for; nil and
// "" when it has no grant.
func (h *handlers) grant(ctx context.Context, id string) (perms []string, version string, err error) {
	perms, version, err = addons.LoadGrant(ctx, h.d.Store.Q, id)
	if errors.Is(err, addons.ErrNoGrant) {
		return nil, "", nil
	}
	return perms, version, err
}

// marketEntry is an entry as the marketplace lists it: a running addon of this very source
// (nil for the official catalog) is installed, and one with another build is an update.
func marketEntry(e addons.Entry, origin *MarketOrigin, a addons.Installed, here bool, granted []string) MarketEntry {
	me := MarketEntry{ID: e.ID, Name: e.Name, Description: e.Description, Version: e.Version, Kind: e.Kind, Mode: e.Mode,
		Permissions: listOrEmpty(e.Permissions), Homepage: e.Homepage, Installed: here, Update: here && a.Digest != e.Digest,
		Wider: here && !addons.Covers(granted, e.Permissions), Origin: origin}
	if origin != nil {
		me.Image, me.Digest = e.Image, e.Digest
		if here {
			me.InstalledDigest = a.Digest
		}
	}
	return me
}

func (h *handlers) marketView(ctx context.Context) (MarketView, error) {
	v := MarketView{Catalog: []MarketEntry{}, Community: []MarketEntry{}, Installed: []MarketInstalled{}}
	m := h.d.Addons
	if m == nil {
		return v, nil
	}
	st, err := m.State()
	if err != nil {
		return v, err
	}
	v.Supported, v.HostReady = m.Supported(), st.HostVersion != ""
	v.Queue, v.Last = requestSummary(m, st)
	installed := map[string]addons.Installed{}
	for id, a := range st.Adapters {
		if a.KindOf() != addons.KindPayment {
			installed[id] = a
		}
	}
	// The catalog and the registry at once; the sources after them, judged with the ids the
	// registry lists.
	var (
		official *addons.Catalog
		comm     *addons.Community
		wg       sync.WaitGroup
	)
	wg.Go(func() { official = h.officialCatalog(ctx) })
	wg.Go(func() { comm = h.community(ctx) })
	wg.Wait()
	if official == nil {
		v.CatalogError = "catalog_unavailable"
	}
	if comm == nil {
		v.CommunityError = "community_unavailable"
	}
	rows, err := h.communityRows(ctx)
	if err != nil {
		return v, err
	}
	board, err := h.sourceBoard(ctx, st, official, true)
	if err != nil {
		return v, err
	}
	grants := map[string][]string{}
	versions := map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(installed)) {
		a := installed[id]
		perms, version, err := h.grant(ctx, id)
		if err != nil {
			return v, err
		}
		grants[id], versions[id] = perms, version
		mi := MarketInstalled{ID: id, Version: a.Version, Kind: a.KindOf(), Mode: a.ModeOf(), Source: a.SourceOf(), MemMB: a.MemMB, Status: a.Status, Granted: listOrEmpty(perms)}
		// Where an addon of the admin's own comes from is all there is to tell it by: nothing
		// signed names it.
		switch mi.Source {
		case addons.SourceCustom:
			mi.Image, mi.Digest = a.Image, a.Digest
			if s, ok := board.originOf(id); ok {
				mi.Origin, mi.Version = board.mark(s), version
				if comm != nil {
					if r, out := comm.RevokedFor("", s.Url); out {
						mi.Origin.Revoked = revokedText(r)
					}
				}
			} else if row, ok := rows[id]; ok {
				mi.Origin, mi.Version = communityMark(row.Repo, row.Key, comm, id), version
			}
		case addons.SourceExternal:
			if a.Listen != "" {
				mi.URL = "http://" + a.Listen
			}
		}
		v.Installed = append(v.Installed, mi)
	}
	if official == nil {
		// Sources and the registry are judged against the catalog, so they show only while it
		// is there.
		return v, nil
	}
	for _, e := range official.Adapters {
		if e.Kind == addons.KindPayment {
			continue
		}
		a, ok := installed[e.ID]
		// An addon of the admin's own under an id the catalog took later is not this one.
		ok = ok && a.SourceOf() == addons.SourceOfficial
		v.Catalog = append(v.Catalog, marketEntry(e, nil, a, ok, grants[e.ID]))
	}
	for _, s := range board.list {
		for _, e := range board.entriesOf(s) {
			a, ok := installed[e.ID]
			here := ok && a.SourceOf() == addons.SourceCustom && board.origins[e.ID] == s.ID
			me := marketEntry(e, board.mark(s), a, here, grants[e.ID])
			if here {
				me.InstalledVersion = versions[e.ID]
			}
			if comm != nil {
				if r, out := comm.RevokedFor("", s.Url); out {
					me.Origin.Revoked = revokedText(r)
				}
			}
			v.Catalog = append(v.Catalog, me)
		}
	}
	if comm == nil {
		return v, nil
	}
	for _, c := range comm.Addons {
		if slices.ContainsFunc(official.Adapters, func(e addons.Entry) bool { return e.ID == c.ID }) {
			continue
		}
		a, ok := installed[c.ID]
		row, ours := rows[c.ID]
		here := ok && ours && a.SourceOf() == addons.SourceCustom
		// An id another addon holds (a source's, the admin's own) is not offered from here.
		if owner, held := board.owners[c.ID]; held && !here && (owner != 0 || ok) {
			continue
		}
		me := marketEntry(c.Entry, communityMark(c.Repo, c.Key, comm, c.ID), a, here, grants[c.ID])
		me.Stars, me.Downloads, me.UpdatedAt, me.Fingerprint = c.Stars, c.Downloads, c.UpdatedAt, addons.Fingerprint(c.Key)
		if here {
			me.InstalledVersion = versions[c.ID]
			me.KeyChanged = row.Key != c.Key
		}
		v.Community = append(v.Community, me)
	}
	return v, nil
}

func listOrEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (h *handlers) listMarketplace(ctx context.Context, _ *struct{}) (*marketOutput, error) {
	v, err := h.marketView(ctx)
	if err != nil {
		return nil, err
	}
	return &marketOutput{Body: v}, nil
}

// installMarketplace asks the host and then records the approval: a host that cannot take the
// request leaves the approval and the addon's origin as they were, and the addon never runs
// with permissions the admin has not seen (until the approval is in, it has what it had). The
// entry is the signed catalog's, the one a source holds under that id, or the registry of
// community addons'; an unofficial one runs as an image by its digest on the bridge network,
// and is installed or updated only with the admin's word that they take the risk (ack).
func (h *handlers) installMarketplace(ctx context.Context, in *marketInstallInput) (*marketOutput, error) {
	st, err := h.addonHost()
	if err != nil {
		return nil, err
	}
	p, err := h.pickInstall(ctx, st, in.ID, in.Body.AcceptKey)
	if err != nil {
		return nil, err
	}
	if err := h.marketInstallAllowed(ctx, st, p, in.Body.Permissions, in.Body.Ack); err != nil {
		return nil, err
	}
	req, details := p.request()
	if err := h.ask(ctx, req, details); err != nil {
		return nil, err
	}
	// The host has the request now: the approval is saved even if the admin's call is gone.
	if err := h.approveMarket(context.WithoutCancel(ctx), p, sessionOf(ctx).AdminID); err != nil {
		// The source was removed while the install was on its way: the image the host runs
		// has no approval and shows as the admin's own, to remove.
		if store.IsForeignKey(err) {
			return nil, huma.Error404NotFound("source_unknown")
		}
		return nil, fmt.Errorf("addon %s: the host has the install, its approval is not saved: %w", p.e.ID, err)
	}
	return h.listMarketplace(ctx, nil)
}

// installPick is the entry an install takes and where it comes from: a source (src), the
// registry of community addons (comm), or neither for the signed catalog.
type installPick struct {
	e    addons.Entry
	src  *db.AddonSource
	comm *addons.CommunityAddon
}

// unofficial: code mikan has not looked at.
func (p installPick) unofficial() bool { return p.src != nil || p.comm != nil }

// pickInstall finds the entry an install of id takes: the signed catalog's, the one a source
// holds under that id, or the registry's (acceptKey: the author's new key the admin checked).
func (h *handlers) pickInstall(ctx context.Context, st addons.State, id, acceptKey string) (installPick, error) {
	c, err := h.catalog(ctx)
	if err != nil {
		return installPick{}, huma.Error502BadGateway("catalog_unavailable")
	}
	if slices.ContainsFunc(c.Adapters, func(x addons.Entry) bool { return x.ID == id }) {
		e, err := h.installEntry(ctx, st, id, false)
		return installPick{e: e}, err
	}
	e, src, err := h.installSourceEntry(ctx, st, c, id)
	if !errors.Is(err, errNotASource) {
		return installPick{e: e, src: src}, err
	}
	board, err := h.sourceBoard(ctx, st, &c, false)
	if err != nil {
		return installPick{}, err
	}
	a, err := h.installCommunityEntry(ctx, st, board, id, acceptKey)
	if err != nil {
		return installPick{}, err
	}
	return installPick{e: a.Entry, comm: &a}, nil
}

// marketInstallAllowed refuses an install the admin cannot approve as it stands.
func (h *handlers) marketInstallAllowed(ctx context.Context, st addons.State, p installPick, perms []string, ack bool) error {
	// The admin approves what they were shown; an entry that changed in between is shown
	// again rather than approved blindly.
	if !addons.SamePermissions(perms, p.e.Permissions) {
		return huma.Error409Conflict("permissions_changed")
	}
	// Code mikan has not looked at, at every install and every update: the admin says so, and
	// a support operator only in the extended mode (such an addon may be given the
	// subscribers, and it stays after the grant).
	if p.unofficial() {
		if err := requireSession(ctx, "ack"); err != nil {
			return err
		}
		if !ack {
			return fieldErr("body.ack", "addon_not_confirmed")
		}
	}
	// A permission the host does not know yet would make it drop the addon: mikan update first.
	if !addons.HostTakes(st.HostVersion, p.e.Permissions) {
		return huma.Error409Conflict("host_outdated")
	}
	if err := h.freeOfV3(ctx, p.e.ID); err != nil {
		return err
	}
	if queued(h.d.Addons, p.e.ID) {
		return huma.Error409Conflict("addon_busy")
	}
	if !p.unofficial() {
		return nil
	}
	// The root host pulls the image right after: where its registry leads is looked at now,
	// not when the source was read.
	if err := addons.CheckRegistry(ctx, p.e.Image, h.d.Resolve); err != nil {
		return sourceErr(err)
	}
	return nil
}

// request is the host's request for the install, and what the audit keeps of it.
func (p installPick) request() (addons.Request, map[string]any) {
	e := p.e
	req := addons.Request{Action: "install", ID: e.ID}
	details := map[string]any{"version": e.Version, "digest": e.Digest, "permissions": e.Permissions}
	if p.unofficial() {
		req = addons.Request{Action: "install", ID: e.ID, Source: addons.SourceCustom, Image: e.Image, Digest: e.Digest,
			Kind: e.Kind, Mode: e.Mode, Permissions: e.Permissions, MemMB: e.Resources.MemMB}
		details["source"], details["image"], details["ack"] = addons.SourceCustom, e.Image, true
	}
	switch {
	case p.src != nil:
		details["source_id"], details["source_url"] = p.src.ID, p.src.Url
	case p.comm != nil:
		details["origin"], details["repo"], details["fingerprint"] = originCommunity, p.comm.Repo, addons.Fingerprint(p.comm.Key)
	}
	return req, details
}

// approveMarket saves the approval of an install the host has, on one transaction: the
// grant, where the addon comes from, and for a bot of the catalog the admin asking for a bot
// again (the official one is handed the bot once it runs, as on a fresh panel; an unofficial
// bot is not the official one).
func (h *handlers) approveMarket(ctx context.Context, p installPick, admin int64) error {
	e := p.e
	return h.d.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.UpsertAddonGrant(ctx, db.UpsertAddonGrantParams{AddonID: e.ID, Version: e.Version,
			Permissions: addons.EncodePermissions(e.Permissions), ApprovedBy: sql.NullInt64{Int64: admin, Valid: true}, ApprovedAt: h.d.Now().Unix()}); err != nil {
			return err
		}
		if err := marketOrigin(ctx, q, e.ID, p.src, p.comm); err != nil {
			return err
		}
		if e.Kind != addons.KindBot || p.unofficial() {
			return nil
		}
		return settings.Set(ctx, settings.New(q), panelapi.AutoBotKey, true)
	})
}

// marketOrigin keeps where the addon comes from, one row at most: a source, the registry of
// community addons, or neither (the catalog, the admin's own process). A row left by an
// install that never happened must not make this one a source's or the registry's.
func marketOrigin(ctx context.Context, q *db.Queries, id string, src *db.AddonSource, comm *addons.CommunityAddon) error {
	if comm != nil {
		if err := q.DeleteAddonOrigin(ctx, id); err != nil {
			return err
		}
		return q.UpsertAddonCommunity(ctx, db.UpsertAddonCommunityParams{AddonID: id, Repo: comm.Repo, Key: comm.Key})
	}
	if err := q.DeleteAddonCommunity(ctx, id); err != nil {
		return err
	}
	if src != nil {
		return q.UpsertAddonOrigin(ctx, db.UpsertAddonOriginParams{AddonID: id, SourceID: src.ID})
	}
	return q.DeleteAddonOrigin(ctx, id)
}

// externalGrantVersion is the grant's version of a process of the admin's own: no build
// stands behind it.
const externalGrantVersion = "external"

// installExternal is the developer mode: a process of the admin's own on a loopback port, no
// container. Only a session may, and only with the admin's word that they trust the code.
// Its id may not be one the catalog or a source has, so it never passes for another addon
// (the switch to the bot addon looks for "telegram").
func (h *handlers) installExternal(ctx context.Context, in *marketExternalInput) (*marketOutput, error) {
	// The operation is session only; this is the same refusal again, should its mark be lost.
	if err := requireSession(ctx, "source"); err != nil {
		return nil, err
	}
	b := in.Body
	r := addons.Request{Action: "install", ID: b.ID, Source: addons.SourceExternal, URL: b.URL, Kind: b.Kind, Mode: b.Mode, Permissions: b.Permissions}
	if err := externalRequestErr(r, b.Confirm); err != nil {
		return nil, err
	}
	st, err := h.addonHost()
	if err != nil {
		return nil, err
	}
	if err := h.externalInstallAllowed(ctx, st, r); err != nil {
		return nil, err
	}
	// Where the code comes from and what it may do; nothing here is a secret. The host first,
	// as for installMarketplace.
	if err := h.ask(ctx, r, map[string]any{"source": addons.SourceExternal, "url": r.URL, "kind": b.Kind, "mode": b.Mode, "permissions": listOrEmpty(b.Permissions)}); err != nil {
		return nil, err
	}
	admin, bg := sessionOf(ctx).AdminID, context.WithoutCancel(ctx)
	if err := h.d.Store.Tx(bg, func(q *db.Queries) error {
		if err := q.UpsertAddonGrant(bg, db.UpsertAddonGrantParams{AddonID: b.ID, Version: externalGrantVersion,
			Permissions: addons.EncodePermissions(b.Permissions), ApprovedBy: sql.NullInt64{Int64: admin, Valid: true}, ApprovedAt: h.d.Now().Unix()}); err != nil {
			return err
		}
		return marketOrigin(bg, q, b.ID, nil, nil)
	}); err != nil {
		return nil, fmt.Errorf("addon %s: the host has the install, its approval is not saved: %w", b.ID, err)
	}
	return h.listMarketplace(ctx, nil)
}

// externalRequestErr refuses the fields of an external addon the host would not take, all
// of them at once, and the admin's missing word (confirm).
func externalRequestErr(r addons.Request, confirm bool) error {
	var bad []error
	if !addons.ValidID(r.ID) {
		bad = append(bad, fieldDetail("body.id", "addon_id_invalid", nil))
	}
	if !addons.ValidURL(r.URL) && (r.URL != "" || r.Mode != addons.ModeClient) {
		bad = append(bad, fieldDetail("body.url", "addon_url_invalid", nil))
	}
	seen := map[string]bool{}
	for _, p := range r.Permissions {
		if seen[p] || !slices.Contains(addons.Permissions, p) {
			bad = append(bad, fieldDetail("body.permissions", "addon_permissions_invalid", p))
			break
		}
		seen[p] = true
	}
	if !confirm {
		bad = append(bad, fieldDetail("body.confirm", "addon_not_confirmed", nil))
	}
	if len(bad) > 0 {
		return fieldErrs(bad...)
	}
	if !r.Valid() {
		// What the fields above let through and the host would still refuse.
		return refusal("addon_request_invalid")
	}
	return nil
}

// externalInstallAllowed refuses an external addon the host cannot run now or whose id
// another addon has: the catalog's, a source's or the registry's, or another program's.
func (h *handlers) externalInstallAllowed(ctx context.Context, st addons.State, r addons.Request) error {
	if !addons.HostTakes(st.HostVersion, r.Permissions) {
		return huma.Error409Conflict("host_outdated")
	}
	// Without the catalog the id cannot be checked against it: refused rather than guessed.
	c, err := h.catalog(ctx)
	if err != nil {
		return huma.Error502BadGateway("catalog_unavailable")
	}
	if slices.ContainsFunc(c.Adapters, func(e addons.Entry) bool { return e.ID == r.ID }) {
		return fieldErr("body.id", "addon_id_taken")
	}
	// Another program under this id (a payment adapter, an addon of a source) goes first: an
	// install over it would take over its tokens.
	if a, ok := st.Adapters[r.ID]; ok && a.SourceOf() != addons.SourceExternal {
		return fieldErr("body.id", "addon_id_taken")
	}
	board, err := h.sourceBoard(ctx, st, &c, false)
	if err != nil {
		return err
	}
	if _, held := board.owners[r.ID]; held || communityIDs(h.community(ctx))[r.ID] {
		return fieldErr("body.id", "addon_id_taken")
	}
	if err := h.freeOfV3(ctx, r.ID); err != nil {
		return err
	}
	if queued(h.d.Addons, r.ID) {
		return huma.Error409Conflict("addon_busy")
	}
	return nil
}

// removeMarketplace asks the host first: one that cannot take the request (addons_unavailable,
// addon_busy, a queue that cannot be written) leaves the addon running with all it had. Once
// the host has the request, the approval goes at once, in this same call: the addon loses the
// panel's API without waiting for the host to stop it.
func (h *handlers) removeMarketplace(ctx context.Context, in *AddonIDInput) (*marketOutput, error) {
	st, err := h.addonState()
	if err != nil {
		return nil, err
	}
	a, ok := st.Adapters[in.ID]
	if !ok || a.KindOf() == addons.KindPayment {
		return nil, huma.Error404NotFound("addon_not_installed")
	}
	if queued(h.d.Addons, in.ID) {
		return nil, huma.Error409Conflict("addon_busy")
	}
	if err := h.ask(ctx, addons.Request{Action: "remove", ID: in.ID}, nil); err != nil {
		return nil, err
	}
	// The host has the request now: the addon is forgotten even if the admin's call is gone.
	if err := h.forgetAddon(context.WithoutCancel(ctx), in.ID, a.KindOf() == addons.KindBot); err != nil {
		return nil, fmt.Errorf("addon %s: the host has the removal, its approval and data are not cleared: %w", in.ID, err)
	}
	return h.listMarketplace(ctx, nil)
}

// forgetAddon takes an addon's approval back, and its store, its place in the feed and its
// grant keys with it: another addon installed later under the same id starts with nothing of
// this one's (a grant key of the old one would answer the new one with the old result). A bot
// frees the slot, and the panel does not put the official bot back by itself
// (app/botaddon.go) until the admin asks for a bot again.
func (h *handlers) forgetAddon(ctx context.Context, id string, bot bool) error {
	return h.d.Store.Tx(ctx, func(q *db.Queries) error {
		for _, del := range []func(context.Context, string) error{q.DeleteAddonGrant, q.DeleteAddonOrigin, q.DeleteAddonCommunity,
			q.DeleteAddonData, q.DeleteAddonCursor, q.DeleteAddonGrantKeys} {
			if err := del(ctx, id); err != nil {
				return err
			}
		}
		if !bot {
			return nil
		}
		set := settings.New(q)
		if slot, _, err := settings.Get[string](ctx, set, panelapi.SlotKey); err != nil {
			return err
		} else if slot == id {
			if err := settings.Set(ctx, set, panelapi.SlotKey, ""); err != nil {
				return err
			}
		}
		return settings.Set(ctx, set, panelapi.AutoBotKey, false)
	})
}

// queued: a request for the addon still waits for the host; the grant is not touched under
// it, so the approval and the request the host takes never disagree.
func queued(m *addons.Manager, id string) bool {
	return slices.ContainsFunc(m.Pending(), func(r addons.Request) bool { return r.ID == id })
}
