package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3trust"
)

// The admin's own addons of v3 (spec §2.5, §4.8, Р32): he uploads the manifest himself, signed or not,
// and approves it by the same window of consent as a version of the catalog. The manifest may be
// anybody's work, so it is held to every rule of a stranger's; what differs is that no index lists it.

// addonLocalBodyMax bounds a request with a manifest: its 64 KiB (manifest.MaxBytes) as a JSON string,
// up to six bytes for one, and the choices of the admin.
const addonLocalBodyMax = 512 << 10

// AddonLocalManifest is an addon of the admin's own as he uploads it.
type AddonLocalManifest struct {
	Manifest string `json:"manifest" minLength:"1" doc:"Файл mikan.addon.json как есть, до 64 КиБ: подпись и хэш считаются по его байтам"`
	Sig      string `json:"sig,omitempty" maxLength:"256" doc:"Файл mikan.addon.json.sig как есть. Без подписи ставится только local/<имя> без publisher"`
	IID      string `json:"iid,omitempty" pattern:"^([a-z0-9-]{1,32})?$" doc:"Установка, которую обновить или откатить; другого аддона — 404. Нет — панель сама находит установку этого ref и ключа, а если её нет, ставит новую"`
}

type addonLocalPreviewInput struct {
	Lang string `query:"lang" enum:"ru,en" default:"ru" doc:"Язык текстов окна"`
	Body struct {
		AddonLocalManifest
		Choices v3consent.ConsentChoices `json:"choices,omitempty" doc:"Что выбрал админ"`
	}
}

type addonLocalInstallInput struct {
	Body struct {
		AddonLocalManifest
		AddonApprovalBody
		TransferData string `json:"transfer_data,omitempty" pattern:"^([a-z0-9-]{1,32})?$" doc:"id удалённой установки, данные которой передать аддону"`
		DiscardData  bool   `json:"discard_data,omitempty" doc:"Удалить данные удалённой установки до первого запуска. Необратимо, даже если сервер затем не примет запрос"`
	}
}

// AddonLocalBuild is an image mikan addon build made on this server.
type AddonLocalBuild struct {
	Ref string `json:"ref" doc:"ref манифеста в каталоге: local/<имя>"`
	v3consent.ConsentBuild
	Manifest string `json:"manifest,omitempty" doc:"Манифест, по которому ставится образ: его принимают окно согласия и установка. Нет — файл манифеста не читается, образ нужно собрать заново"`
}

type addonBuildsOutput struct {
	Body struct {
		Builds []AddonLocalBuild `json:"builds" doc:"Сначала новые, не больше 32"`
	}
}

func (h *handlers) registerAddonLocal() {
	op := sessionOps(tagAddonsV3)
	preview := op("preview-local-addon", http.MethodPost, addonInstallsPath+"/consent", "Окно согласия на свой аддон v3", 0)
	preview.MaxBodyBytes = addonLocalBodyMax
	preview.Description = "Ничего не меняет: проверяет загруженный манифест и показывает, что он просит, а у установленного — что изменится. " +
		"Без подписи — только `local/<имя>`, иначе 403 `manifest_signature`; занятое пространство имён — 403 `ns_reserved`; манифест не по правилам — 422 `manifest_invalid`; право не для своих аддонов — 403 `tier_denied`."
	huma.Register(h.api, preview, h.previewLocalAddon)
	install := op("install-local-addon", http.MethodPost, addonInstallsPath, "Одобрить свой аддон v3: установить, обновить или откатить", 0)
	install.MaxBodyBytes = addonLocalBodyMax
	install.Description = "Одобряет ровно то, что показало окно с этим `consent_sha256`: другой манифест — 409 `permissions_changed`. Всегда с `ack`, уровень `crit` — с паролем и кодом 2FA. " +
		"Аддон без подписи не доказывает, что данные удалённой установки с тем же именем его: пока они хранятся, нужен `transfer_data` или `discard_data`, иначе 422 `addon_not_confirmed` у `body.transfer_data`, id установки — в `value`. " +
		"Аддон с `bot:holder` при другом держателе — 409 `holder_taken`, с `take_holder` он забирает бота. " +
		"Тот же образ с другим манифестом до доклада сервера — 409 `host_unknown` с `Retry-After`. " +
		"Пока панель переносит аддоны прежних протоколов — 409 `migration_pending` с `Retry-After`. Отвечает карточкой установки."
	huma.Register(h.api, install, h.installLocalAddon)
	builds := op("list-addon-builds", http.MethodGet, addonInstallsPath+"/builds", "Образы своих аддонов, собранные на сервере", 0)
	builds.Description = "Образы, которые собрала команда `mikan addon build` на этом сервере, с тем, из чего они собраны. Только им и процессам `external` режим разработчика даёт права не для своих аддонов."
	huma.Register(h.api, builds, h.listAddonBuilds)
}

func (h *handlers) listAddonBuilds(ctx context.Context, _ *struct{}) (*addonBuildsOutput, error) {
	if err := requireOwner(ctx, "builds"); err != nil {
		return nil, err
	}
	if err := h.addonsV3Here(); err != nil {
		return nil, err
	}
	out := &addonBuildsOutput{}
	out.Body.Builds = []AddonLocalBuild{}
	if h.d.AddonInstalls.Builds == nil {
		return out, nil
	}
	for _, b := range h.d.AddonInstalls.Builds.Builds() {
		manifest, err := h.d.AddonInstalls.Builds.BuiltManifest(b.ImageID)
		if err != nil {
			h.d.Log.Warn("addons v3: a build is listed without its manifest", "image", b.ImageID, "err", err)
		}
		out.Body.Builds = append(out.Body.Builds, AddonLocalBuild{Ref: b.Ref, ConsentBuild: v3install.ConsentBuild(b), Manifest: manifest})
	}
	return out, nil
}

func (h *handlers) previewLocalAddon(ctx context.Context, in *addonLocalPreviewInput) (*addonConsentOutput, error) {
	if err := requireOwner(ctx, "manifest"); err != nil {
		return nil, err
	}
	r, err := h.localVersion(ctx, in.Body.AddonLocalManifest)
	if err != nil {
		return nil, err
	}
	r.Choices = in.Body.Choices
	w, err := h.d.AddonInstaller.Window(ctx, r, spec.Lang(in.Lang))
	if err != nil {
		return nil, h.approvalErr(err)
	}
	return &addonConsentOutput{Body: w}, nil
}

func (h *handlers) installLocalAddon(ctx context.Context, in *addonLocalInstallInput) (*addonInstallOutput, error) {
	if err := h.mayRunAddon(ctx, "consent_sha256"); err != nil {
		return nil, err
	}
	r, err := h.localVersion(ctx, in.Body.AddonLocalManifest)
	if err != nil {
		return nil, err
	}
	return h.approveAddon(ctx, r, in.Body.AddonApprovalBody, v3install.KeptData{Transfer: in.Body.TransferData, Discard: in.Body.DiscardData})
}

// localVersion is the version the uploaded manifest is, held to the rules of the admin's own (Р32), with
// the indexes that judge it: the catalog may have revoked its key or its ref.
func (h *handlers) localVersion(ctx context.Context, up AddonLocalManifest) (v3install.Request, error) {
	if err := h.addonsV3Here(); err != nil {
		return v3install.Request{}, err
	}
	v, err := v3trust.LinkLocal([]byte(up.Manifest), []byte(up.Sig))
	if err != nil {
		return v3install.Request{}, answerRefusal(err)
	}
	indexes, err := h.d.AddonIndex.Snapshot(ctx, v.Ref)
	if err != nil {
		return v3install.Request{}, err
	}
	return v3install.Request{Version: v, Indexes: indexes, IID: up.IID, By: sessionOf(ctx).AdminID}, nil
}

// keptDataErr refuses an approval that does not say what becomes of the data of a removed installation,
// named in the value, or that speaks of data there are not.
func keptDataErr(e *v3install.KeptDataError) error {
	switch {
	case e.IID != "":
		return fieldErrValue("body.transfer_data", "addon_not_confirmed", e.IID)
	case e.Asked.Transfer != "":
		return fieldErr("body.transfer_data", "choice_invalid")
	}
	return fieldErr("body.discard_data", "choice_invalid")
}
