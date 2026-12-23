package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/uiserve"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

// The pages of an addon of protocol v3 in the admin panel (spec §8.6). The panel serves their files
// itself, to a sandboxed frame that has neither the admin's cookie nor a way out (uiserve). What the
// frame asks of its addon goes through the admin panel's own window to the operations here, and on
// to the addon as an item of its inbox (addon_page_call.go). Only a session opens a page: an API key
// has none to show.
//
// An addon answers its page by its own grant, whoever asks. So a support operator, whose level holds
// him everywhere else, opens only the pages of an addon whose grant is no wider than that level
// (supportOpensPages).

const (
	addonPagesPath    = "/api/v1/addon-installs/{iid}/pages"
	addonPageLeftPath = addonPagesPath + "/{page}/left"
)

// Who opens a page, as its addon is told.
const (
	pageRoleOwner   = "owner"
	pageRoleSupport = "support"
)

// AddonPages are what the admin panel opens the pages of addons v3 by, beside their bundles and their
// inbox in AddonGate, which is there then too; nil in Deps: it has none.
type AddonPages struct {
	Installs v3auth.InstallStore
	Frames   *uiserve.Pages
	Handles  *v3store.Handles
}

type addonPagesInput struct {
	IID string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	// host is where the admin panel is open: the frame's address goes by it.
	host string
}

func (in *addonPagesInput) Resolve(ctx huma.Context) []error {
	in.host = ctx.Host()
	return nil
}

// AddonPageEntry is a page of an addon.
type AddonPageEntry struct {
	ID    string     `json:"id"`
	Title AddonWords `json:"title"`
	Nav   bool       `json:"nav" doc:"Страница стоит в меню админки"`
}

// AddonPagesView is what the admin panel opens the pages of an addon by.
type AddonPagesView struct {
	Name            AddonWords       `json:"name" doc:"Название аддона из манифеста: с ним панель показывает диалоги страницы"`
	Pages           []AddonPageEntry `json:"pages"`
	Ready           bool             `json:"ready" doc:"Кадр можно открывать: аддон работает по своим правам, и файлы страниц у панели есть. false — аддон остановлен, приостановлен или ещё не загрузил страницы"`
	FrameURL        string           `json:"frame_url,omitempty" doc:"Адрес кадра, пока ready: один на все страницы, свою страницу кадр узнаёт из сообщения init. На домене аддонов — адрес целиком, на запасном пути — путь от корня адреса, на котором открыта админка"`
	RecommendDomain bool             `json:"recommend_domain" doc:"У аддонов нет домена с доверенным сертификатом, и страницы открываются на адресе самой панели: стоит предложить админу завести домен"`
	Links           []string         `json:"links" doc:"Хосты, ссылки на которые страница может открыть (open_external): contributes.bot.links манифеста"`
	Role            string           `json:"role" enum:"owner,support" doc:"Кем аддон видит открывшего страницу: админом или оператором поддержки. То же приходит аддону в caller.role"`
}

type addonPagesOutput struct{ Body AddonPagesView }

// AddonPageInput names a page of an addon.
type AddonPageInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Page string `path:"page" pattern:"^[a-z][a-z0-9-]{0,31}$" doc:"id страницы из списка страниц аддона"`
}

func (h *handlers) registerAddonPagesV3() {
	h.registerAddonMenu()
	pages := sessionOps(tagAddonsV3)("get-addon-pages", http.MethodGet, addonPagesPath, "Страницы аддона в админке и адрес их кадра", 0)
	pages.Description = "Нет такой установки, у неё нет страниц или она на протоколе v1 или v2 — 404 `addon_no_pages`. " +
		"Оператор поддержки видит страницы, только если права аддона не шире его уровня: на уровне view — без областей, которые что-то меняют; " +
		"без расширенного режима — без областей, операции которых открывает только он (`pages:write`, `traffic-control:write`), и без полей `pii` и `credential`; " +
		"без доступа к подписчикам — тоже без этих полей. Аддон, который ходит в чужой сервис с секретом админа (секрет с `hosts` или `oauth2` либо с `delivery: value`), " +
		"открывается только с уровня change в расширенном режиме. Иначе 403 `support_denied`."
	huma.Register(h.api, pages, h.getAddonPages)
	h.registerAddonPageCall()
	left := addonPageOp("report-addon-page-left", addonPageLeftPath, "Кадр аддона ушёл со своей страницы: запись в журнал", http.StatusNoContent)
	left.Description = "Админка сообщает, что документ в кадре сменился не по её воле: кадр она уже сняла."
	huma.Register(h.api, left, h.reportAddonPageLeft)
}

// addonPageOp is an operation of a page by POST. It changes nothing of the panel's by itself, so a
// support operator of any level gets to its handler, which decides whether he may on the very addon
// (supportOpensPages).
func addonPageOp(id, path, summary string, status int) huma.Operation {
	op := sessionOps(tagAddonsV3)(id, http.MethodPost, path, summary, status)
	op.Metadata = withEntries(op.Metadata, supportDiagnostic)
	return op
}

func (h *handlers) getAddonPages(ctx context.Context, in *addonPagesInput) (*addonPagesOutput, error) {
	inst, m, err := h.openAddonPages(ctx, in.IID)
	if err != nil {
		return nil, err
	}
	frames, texts := h.d.AddonPages.Frames, spec.TextsOf(m)
	view := AddonPagesView{Name: addonWords(texts.Name), Pages: make([]AddonPageEntry, 0, len(m.Contributes.UI.Pages)),
		RecommendDomain: len(frames.FrameSources()) == 0, Links: linkHosts(m), Role: pageRole(ctx)}
	for _, p := range m.Contributes.UI.Pages {
		view.Pages = append(view.Pages, AddonPageEntry{ID: p.ID, Title: addonWords(texts.Pages[p.ID]), Nav: p.Nav})
	}
	if inst.Live(h.d.Now()) {
		if view.Ready, err = h.d.AddonGate.UIBundles.Have(ctx, inst.IID, inst.Grant.UIBundle); err != nil {
			return nil, err
		}
	}
	if view.Ready {
		if view.FrameURL, err = frames.FrameURL(ctx, inst.IID, inst.Grant.UIBundle, in.host); err != nil {
			return nil, err
		}
	}
	return &addonPagesOutput{Body: view}, nil
}

// reportAddonPageLeft writes that the document of a page's frame changed by no doing of the admin
// panel's (§8.6): a page that leaves its signed bundle is worth the admin's look.
func (h *handlers) reportAddonPageLeft(ctx context.Context, in *AddonPageInput) (*struct{}, error) {
	if _, err := h.openAddonPage(ctx, in.IID, in.Page); err != nil {
		return nil, err
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "addon.page_left", "addon", in.IID, map[string]any{"page": in.Page})
	return nil, nil
}

// openAddonPage is openAddonPages for one of the pages: 404 for one the addon has not.
func (h *handlers) openAddonPage(ctx context.Context, iid, page string) (v3auth.Install, error) {
	inst, m, err := h.openAddonPages(ctx, iid)
	if err != nil {
		return v3auth.Install{}, err
	}
	if !slices.ContainsFunc(m.Contributes.UI.Pages, func(p manifest.Page) bool { return p.ID == page }) {
		return v3auth.Install{}, errNoAddonPages()
	}
	return inst, nil
}

// openAddonPages is the installation iid with the manifest of the build whose grant is in force,
// which has pages, for whoever may open them: 404 without such an installation or pages, 403
// support_denied for an operator they are closed to. The grant is read anew each time, so what
// narrows or widens it holds from the next request.
func (h *handlers) openAddonPages(ctx context.Context, iid string) (v3auth.Install, *manifest.Manifest, error) {
	if h.d.AddonPages == nil {
		return v3auth.Install{}, nil, errNoAddonPages()
	}
	inst, err := h.d.AddonPages.Installs.InstallByIID(ctx, iid)
	switch {
	case errors.Is(err, v3auth.ErrNotFound), err == nil && inst.Grant == nil: // no grant: removed, or never approved
		return v3auth.Install{}, nil, errNoAddonPages()
	case err != nil:
		return v3auth.Install{}, nil, err
	}
	if g, operator := supportGrantOf(ctx); operator && !h.supportOpensPages(g, inst.Grant.Permissions) {
		return v3auth.Install{}, nil, huma.Error403Forbidden(string(addonauth.CodeSupportDenied))
	}
	if inst.Grant.UIBundle == "" {
		return v3auth.Install{}, nil, errNoAddonPages()
	}
	m, err := h.addonManifest(ctx, iid, inst.Grant.ManifestSHA256)
	if err != nil {
		return v3auth.Install{}, nil, err
	}
	if m.Contributes.UI == nil || len(m.Contributes.UI.Pages) == 0 {
		return v3auth.Install{}, nil, errNoAddonPages()
	}
	if g, operator := supportGrantOf(ctx); operator && !supportOpensSecrets(g, m) {
		return v3auth.Install{}, nil, huma.Error403Forbidden(string(addonauth.CodeSupportDenied))
	}
	return inst, m, nil
}

// readManifest is what manifest.Parse makes of a manifest: the manifest or its refusal.
type readManifest struct {
	manifest *manifest.Manifest
	refused  *manifest.Error
}

// addonManifest is the manifest the grant of iid names, to be read alone. It is parsed once: that
// takes up to a tenth of a second of a processor, and a page calls its addon as often as it likes.
// One an earlier panel approved may be refused by the rules of this one: the admin reads the code
// of the refusal.
func (h *handlers) addonManifest(ctx context.Context, iid, sha256 string) (*manifest.Manifest, error) {
	read, err := h.pageManifests.Get(ctx, iid, sha256, func(ctx context.Context) (readManifest, error) {
		body, err := h.d.Store.Q.GetAddonGrantManifest(ctx, sha256)
		if err != nil {
			return readManifest{}, fmt.Errorf("the manifest %s of an addon's grant: %w", sha256, err)
		}
		m, err := manifest.Parse(body)
		var refused *manifest.Error
		if errors.As(err, &refused) {
			return readManifest{refused: refused}, nil
		}
		return readManifest{manifest: m}, err
	})
	if err != nil {
		return nil, err
	}
	if read.refused != nil {
		return nil, answerRefusal(spec.ParseRefusal(read.refused))
	}
	return read.manifest, nil
}

// linkHosts are the hosts of contributes.bot.links, never nil.
func linkHosts(m *manifest.Manifest) []string {
	if bot := m.Contributes.Bot; bot != nil && bot.Links != nil {
		return bot.Links
	}
	return []string{}
}

// pageRole is who opens a page of an addon, as the addon is told.
func pageRole(ctx context.Context) string {
	if _, operator := supportGrantOf(ctx); operator {
		return pageRoleSupport
	}
	return pageRoleOwner
}

// supportOpensPages: a support operator with the access g may open the pages of an addon with
// grant, which answers them by it (§8.6). The grant is no wider than what the panel lets him do
// himself. At the level view nothing in it changes anything. Without the extended mode it has no
// scope of what waits for that mode, neither people nor credentials; and it has neither of the last
// two for an operator the admin did not let see the subscribers, whose links are hidden from him
// with their names (hidesLinks). A scope the contract has not is closed.
func (h *handlers) supportOpensPages(g db.SupportGrant, grant addonauth.Grant) bool {
	var waiting map[string]bool
	if !g.Extended {
		waiting = h.extendedScopes()
	}
	for scope, permission := range grant {
		s, known := spec.Scopes[scope]
		if !known || waiting[scope] || !support.Writes(g.Level) && spec.ScopeMutates(scope) {
			return false
		}
		classes := append([]addonauth.FieldClass{addonauth.FieldClass(s.BaseFields)}, permission.Fields...)
		personal := slices.Contains(classes, addonauth.ClassPII) || slices.Contains(classes, addonauth.ClassCredential)
		if personal && !(g.Extended && g.ShowPeople) {
			return false
		}
	}
	return true
}

// supportOpensSecrets: a support operator with the access g may open the pages of an addon that has the
// secrets of m (actsByAdminsSecret).
func supportOpensSecrets(g db.SupportGrant, m *manifest.Manifest) bool {
	return !actsByAdminsSecret(m) || support.Writes(g.Level) && g.Extended
}

// actsByAdminsSecret: the addon reaches a service of the admin's with a secret of his, which the panel
// sends to the secret's hosts or gives the addon whole. No scope of the grant says so, while a page
// of the addon may do there whatever the admin can: it takes the level that changes and the extended
// mode. A secret that only signs or checks (hmac, verify) stays in the panel and opens nothing.
func actsByAdminsSecret(m *manifest.Manifest) bool {
	for _, s := range m.Secrets {
		if len(s.Hosts) > 0 || s.OAuth2 != nil || s.Delivery == manifest.DeliveryValue {
			return true
		}
	}
	return false
}

// extendedScopes are the scopes some operation of which an operator of any level reaches in the
// extended mode alone: by them an addon writes the page every subscriber opens, or the routing.
func (h *handlers) extendedScopes() map[string]bool {
	out := map[string]bool{}
	for _, path := range h.api.OpenAPI().Paths {
		for _, op := range []*huma.Operation{path.Get, path.Post, path.Put, path.Patch, path.Delete} {
			if op == nil {
				continue
			}
			mark, _ := op.Metadata[addonMarkKey].(addonauth.Mark)
			_, refusal := supportGate(op, mutates(op.Method), db.SupportGrant{Level: support.LevelTerminal})
			if mark.Scope != "" && refusal == "support_extended" {
				out[mark.Scope] = true
			}
		}
	}
	return out
}

func errNoAddonPages() error { return huma.Error404NotFound("addon_no_pages") }
