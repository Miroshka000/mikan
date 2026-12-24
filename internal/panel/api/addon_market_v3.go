package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/store"
)

// The addons of v3 the admin installs from the catalog, the registry of community addons and his
// sources (spec §2.4, §4.8): the window of consent of a version, and its approval, which installs it,
// updates an installation to it or rolls one back (v3install). The approval is the admin's own word:
// his session alone gives it, neither an API key nor a support operator.

const addonMarketPath = "/api/v1/marketplace/{ns}/{name}"

// AddonRefPath is the ref of an addon in the address of an operation.
type AddonRefPath struct {
	NS   string `path:"ns" pattern:"^[a-z0-9][a-z0-9-]{1,38}$" doc:"Пространство имён издателя: первая часть ref"`
	Name string `path:"name" pattern:"^[a-z][a-z0-9-]{1,31}$" doc:"Имя аддона: вторая часть ref"`
}

func (p AddonRefPath) ref() string { return p.NS + "/" + p.Name }

// AddonVersionPick is a version of an addon and where it is listed.
type AddonVersionPick struct {
	Version  string `json:"version,omitempty" query:"version" maxLength:"64" doc:"Версия; нет — последняя"`
	IID      string `json:"iid,omitempty" query:"iid" pattern:"^([a-z0-9-]{1,32})?$" doc:"Установка, которую обновить или откатить: версия берётся оттуда же, откуда установка. Нет — панель сама находит установку этого издателя, а если её нет, ставит новую"`
	From     string `json:"from,omitempty" query:"from" enum:"catalog,registry,source" doc:"Откуда взять версию. Нет — каталог, реестр, затем источники"`
	SourceID int64  `json:"source_id,omitempty" query:"source_id" minimum:"0" doc:"Источник, если from — source"`
}

type addonConsentInput struct {
	AddonRefPath
	AddonVersionPick
	Lang string `query:"lang" enum:"ru,en" default:"ru" doc:"Язык текстов окна"`
}

type addonConsentPreviewInput struct {
	AddonRefPath
	Lang string `query:"lang" enum:"ru,en" default:"ru" doc:"Язык текстов окна"`
	Body struct {
		AddonVersionPick
		Choices v3consent.ConsentChoices `json:"choices,omitempty" doc:"Что выбрал админ"`
	}
}

type addonConsentOutput struct{ Body v3consent.ConsentWindow }

type addonApproveInput struct {
	AddonRefPath
	Body struct {
		AddonVersionPick
		AddonApprovalBody
	}
}

// AddonApprovalBody is the admin's approval of a window of consent.
type AddonApprovalBody struct {
	ConsentSHA256 string                   `json:"consent_sha256" pattern:"^[0-9a-f]{64}$" doc:"Хэш из окна, которое видел админ. Окно с тех пор другое — 409 permissions_changed"`
	Choices       v3consent.ConsentChoices `json:"choices,omitempty" doc:"Выбор, с которым окно дало этот хэш"`
	Ack           bool                     `json:"ack,omitempty" doc:"Админ подтвердил, что код не проверен mikan (requires_ack)"`
	Password      string                   `json:"password,omitempty" maxLength:"256" doc:"Пароль админа, если окно его просит (requires_reauth)"`
	TOTP          string                   `json:"totp,omitempty" maxLength:"16" doc:"Код из приложения вместе с паролем, если включена 2FA"`
	TransferData  string                   `json:"transfer_data,omitempty" pattern:"^([a-z0-9-]{1,32})?$" doc:"id установки из previous окна, чьи данные передать аддону: он займёт её место с тем же id. Данные, которые остались от удалённой установки этого же аддона, тогда стираются"`
	DiscardData   bool                     `json:"discard_data,omitempty" doc:"Удалить прежние данные до первого запуска, если окно просит решения (previous.decide). Необратимо, даже если сервер затем не примет запрос"`
	TakeHolder    bool                     `json:"take_holder,omitempty" doc:"Забрать бота у нынешнего держателя, если аддон просит bot:holder. Без этого при другом держателе — 409 holder_taken"`
}

func (h *handlers) registerAddonMarketV3() {
	op := sessionOps(tagAddonsV3)
	h.registerAddonCatalog()
	see := op("get-addon-consent", http.MethodGet, addonMarketPath+"/consent", "Окно согласия на версию аддона v3", 0)
	see.Description = "Что просит версия, что она меняет в правах установленной и чем опасна. Права берутся из подписанного манифеста, а не из запроса. " +
		"Отозванная версия — 409 `addon_revoked`, отозванный ключ издателя — 409 `publisher_revoked`, версия ниже безопасной — 409 `version_unsafe`, просроченный каталог — 503 `catalog_stale`."
	huma.Register(h.api, see, h.getAddonConsent)
	preview := op("preview-addon-consent", http.MethodPost, addonMarketPath+"/consent", "То же окно с выбором админа", 0)
	preview.Description = "Ничего не меняет: показывает, какими станут права и хэш с этим выбором. Выбор только сужает: лишнее — 422 у поля в `body.choices`."
	huma.Register(h.api, preview, h.previewAddonConsent)
	approve := op("install-addon-version", http.MethodPost, addonMarketPath+"/install", "Одобрить версию аддона v3: установить, обновить или откатить", 0)
	approve.Description = "Одобряет ровно то, что показало окно с этим `consent_sha256`. Обновление и откат начинают работать, когда новая сборка пройдёт рукопожатие, до этого работает прежняя. " +
		"Код не от mikan — только с `ack`, иначе 422 `addon_not_confirmed`; уровень `crit` — с паролем и кодом 2FA. Держатель бота один: 409 `holder_taken`, а с `take_holder` бота получает этот аддон. " +
		"Официальный платёжный адаптер получает настройки и ключи, оставшиеся от его версии на протоколе v1; без мастер-ключа панели — 503 `secrets_unavailable`. " +
		"`transfer_data` ставит версию на место остановленного аддона v1 или v2 либо того же аддона с другим ключом издателя: данные остаются, прежние права, сессии и секреты стираются. Установку, которую окно не даёт передать, — 422 у `body.transfer_data`. " +
		"Пока панель переносит аддоны прежних протоколов или чистит данные выбранного — 409 `migration_pending` с `Retry-After`. " +
		"Сервер не принял запрос — одобрение отменяется целиком; только аддон, занявший место прежнего издателя, остаётся ждать нового согласия (`pending_consent`). Отвечает карточкой установки."
	huma.Register(h.api, approve, h.installAddonVersion)
}

func (h *handlers) getAddonConsent(ctx context.Context, in *addonConsentInput) (*addonConsentOutput, error) {
	return h.addonConsent(ctx, in.ref(), in.AddonVersionPick, v3consent.ConsentChoices{}, in.Lang)
}

func (h *handlers) previewAddonConsent(ctx context.Context, in *addonConsentPreviewInput) (*addonConsentOutput, error) {
	if err := requireOwner(ctx, "choices"); err != nil {
		return nil, err
	}
	return h.addonConsent(ctx, in.ref(), in.Body.AddonVersionPick, in.Body.Choices, in.Lang)
}

func (h *handlers) addonConsent(ctx context.Context, ref string, pick AddonVersionPick, choices v3consent.ConsentChoices, lang string) (*addonConsentOutput, error) {
	r, err := h.pickedVersion(ctx, ref, pick)
	if err != nil {
		return nil, err
	}
	r.Choices = choices
	w, err := h.d.AddonInstaller.Window(ctx, r, spec.Lang(lang))
	if err != nil {
		return nil, h.approvalErr(err)
	}
	return &addonConsentOutput{Body: w}, nil
}

func (h *handlers) installAddonVersion(ctx context.Context, in *addonApproveInput) (*addonInstallOutput, error) {
	if err := h.mayRunAddon(ctx, "consent_sha256"); err != nil {
		return nil, err
	}
	r, err := h.pickedVersion(ctx, in.ref(), in.Body.AddonVersionPick)
	if err != nil {
		return nil, err
	}
	return h.approveAddon(ctx, r, in.Body.AddonApprovalBody)
}

// approveAddon carries out the admin's approval of r and answers with the installation.
func (h *handlers) approveAddon(ctx context.Context, r v3install.Request, a AddonApprovalBody) (*addonInstallOutput, error) {
	r.Choices = a.Choices
	done, err := h.d.AddonInstaller.Install(ctx, v3install.Order{Request: r, ConsentSHA256: a.ConsentSHA256, Ack: a.Ack,
		Kept: v3install.KeptData{Transfer: a.TransferData, Discard: a.DiscardData}, TakeHolder: a.TakeHolder,
		Confirm: func(ctx context.Context, danger spec.Danger) error {
			return h.confirmDanger(ctx, danger, a.Password, a.TOTP)
		}})
	if a.TakeHolder {
		h.tellAddons() // the holder before lost the bot, or got it back when the host refused
	}
	if err != nil {
		return nil, h.approvalErr(err)
	}
	if done.Slot == v3auth.SlotCurrent {
		h.tellAddons() // the build that runs may have another grant now
	}
	return h.getAddonInstall(context.WithoutCancel(ctx), &addonInstallInput{IID: done.IID})
}

// pickedVersion is the version of ref the admin picked, its chain of trust checked.
func (h *handlers) pickedVersion(ctx context.Context, ref string, pick AddonVersionPick) (v3install.Request, error) {
	if err := h.addonsV3Here(); err != nil {
		return v3install.Request{}, err
	}
	var from []v3index.Place
	switch {
	case pick.IID != "":
		card, err := h.addonCard(ctx, pick.IID)
		if err != nil {
			return v3install.Request{}, err
		}
		if card.Install.Ref != ref {
			return v3install.Request{}, answerRefusal(v3auth.ErrNotFound)
		}
		from = []v3index.Place{{Kind: card.Install.SourceKind, SourceID: card.Install.SourceID}}
	case pick.From != "":
		from = []v3index.Place{{Kind: v3auth.SourceKind(pick.From), SourceID: pick.SourceID}}
	}
	found, err := h.d.AddonIndex.Lookup(ctx, ref, pick.Version, from...)
	if err != nil {
		return v3install.Request{}, h.lookupErr(err, len(from) > 0 && from[0].Kind == v3auth.SourceThirdParty)
	}
	return v3install.Request{Version: found.Verified, Indexes: found.Indexes, IID: pick.IID, By: sessionOf(ctx).AdminID}, nil
}

// lookupErr answers for a version that was not found: 404 for one nobody lists, the refusal of its
// chain, and 502 when what lists it could not be read; of a source, with what is wrong with it.
func (h *handlers) lookupErr(err error, source bool) error {
	if errors.Is(err, v3trust.ErrNotListed) {
		return huma.Error404NotFound("addon_unknown")
	}
	if status, _ := giveRefusal(err); status != 0 {
		return answerRefusal(err)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	h.d.Log.Warn("addons v3: a version could not be read", "err", err)
	if code := v3index.SourceCode(err); source && code != "" {
		return huma.Error502BadGateway(code)
	}
	return huma.Error502BadGateway("catalog_unavailable")
}

// approvalErr is what the window of consent and its approval are refused with.
func (h *handlers) approvalErr(err error) error {
	var choice *v3consent.ChoiceError
	var elsewhere *v3install.ElsewhereError
	var installed *v3store.InstalledError
	var kept *v3install.KeptDataError
	switch {
	case errors.As(err, &choice):
		return fieldErr("body.choices."+choice.Field, choice.Code)
	case errors.As(err, &elsewhere):
		return addonInstalledErr(elsewhere.IID)
	case errors.As(err, &installed):
		return addonInstalledErr(installed.IID)
	case errors.Is(err, v3install.ErrNotAcknowledged):
		return fieldErr("body.ack", "addon_not_confirmed")
	case errors.As(err, &kept):
		return keptDataErr(kept)
	case errors.Is(err, v3store.ErrIIDTaken):
		return huma.Error409Conflict("addon_id_taken")
	case errors.Is(err, v3secrets.ErrUnavailable): // the keys of the adapter of v1 have nowhere to go
		return huma.Error503ServiceUnavailable(string(addonauth.CodeSecretsUnavailable))
	case errors.Is(err, addons.ErrSourceAddress), errors.Is(err, addons.ErrSourceUnreachable):
		return sourceErr(err)
	case errors.Is(err, v3trust.ErrIncomplete):
		return huma.Error502BadGateway("catalog_unavailable")
	case errors.Is(err, v3install.ErrHostFailed):
		h.d.Log.Error("the host did not take the approval of an addon", "err", err)
		return huma.Error500InternalServerError("host_failed")
	case store.IsForeignKey(err): // the source was removed meanwhile
		return huma.Error404NotFound("source_unknown")
	}
	return answerRefusal(err)
}

func addonInstalledErr(iid string) error {
	return huma.Error409Conflict("addon_installed", &huma.ErrorDetail{Location: "iid", Message: "addon_installed", Value: iid})
}
