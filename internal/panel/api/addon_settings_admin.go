package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3settings"
)

// The settings of an addon of protocol v3 as its admin fills them in (spec §3.3, §12.5): the form of
// the manifest, what is saved in it, a save the addon looks at first, and the button «Check». Only the
// admin's own session saves or asks the addon: what he enters opens hosts to the addon and is handed
// to its process. A support operator reads the form.

const (
	addonInstallSettingsPath = "/api/v1/addon-installs/{iid}/settings"
	addonInstallCheckPath    = "/api/v1/addon-installs/{iid}/check"
	// addonSettingsBodyMax bounds a save: the addon gets the values whole, before the save and at each
	// read of them.
	addonSettingsBodyMax = 256 << 10
	// settingCode comes before the code of a problem of a value in an answer (manifest.Problem,
	// v3settings.Problem): the codes are plain words, and the admin panel has one list of texts for all
	// of its API.
	settingCode = "setting_"
)

// AddonProblemView is what an addon says of a field of its settings.
type AddonProblemView struct {
	Field   string     `json:"field,omitempty" doc:"Поле настроек; нет — о форме целиком"`
	Code    string     `json:"code"`
	Message AddonWords `json:"message" doc:"Слова аддона. Пусто для оператора поддержки, которому не показывают подписчиков"`
}

func problemViews(problems []v3auth.AddonProblem) []AddonProblemView {
	views := make([]AddonProblemView, len(problems))
	for i, p := range problems {
		views[i] = AddonProblemView{Field: p.Field, Code: p.Code, Message: addonWords(p.Message)}
	}
	return views
}

// hideProblemWords leaves of problems their fields and codes (AddonHealthView.hideWords).
func hideProblemWords(problems []AddonProblemView) {
	for i := range problems {
		problems[i].Message = AddonWords{}
	}
}

// AddonHostApproval is what the admin confirms as he enters a host the addon has not.
type AddonHostApproval struct {
	Danger         string `json:"danger" enum:"low,sens,crit" doc:"Опасность всех прав аддона вместе с выходом на новый хост"`
	RequiresReauth bool   `json:"requires_reauth" doc:"Сохранение с новым хостом идёт с паролем и кодом 2FA, если она включена"`
}

// AddonSavedSettings is a save of the form of an addon.
type AddonSavedSettings struct {
	Rev      int64              `json:"rev" doc:"Номер сохранения, растёт с каждым. 0 — ничего не сохранено"`
	Verified string             `json:"verified" enum:"ok,unchecked,forced" doc:"ok — аддон принял значения, unchecked — не проверил: не ответил, не работает или сам дал сбой, forced — сохранены поверх его проблем"`
	Problems []AddonProblemView `json:"problems" doc:"Проблемы аддона, поверх которых значения сохранены (forced)"`
	SavedAt  *time.Time         `json:"saved_at,omitempty"`
}

func savedView(saved v3auth.SavedSettings) AddonSavedSettings {
	view := AddonSavedSettings{Rev: saved.Rev, Verified: string(saved.Verified), Problems: problemViews(saved.Problems)}
	if !saved.SavedAt.IsZero() {
		at := saved.SavedAt.UTC()
		view.SavedAt = &at
	}
	return view
}

// AddonSettingsView is the form of an addon with what is saved in it.
type AddonSettingsView struct {
	Form json.RawMessage `json:"form" doc:"settings манифеста работающей версии: поля в порядке автора, подписи очищены. null — формы нет, есть только секреты. Значения enum и default даны как есть: показывайте их изолированно"`
	AddonSavedSettings
	Values       AddonFormValues            `json:"values" doc:"Сохранённые значения. Значения, которое не подходит под форму работающей версии, здесь нет: поле заполняют заново"`
	Secrets      map[string]AddonSecretMark `json:"secrets" doc:"Секреты манифеста по имени: только признак и время, значения нет"`
	HostApproval *AddonHostApproval         `json:"host_approval,omitempty" doc:"Есть, если в форме есть поля, хост которых открывается аддону (x-mikan-egress) или ссылкам бота (x-mikan-links)"`
}

type addonSettingsViewOutput struct{ Body AddonSettingsView }

type addonSettingsSaveInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		Values       AddonFormValues `json:"values" doc:"Все поля формы. Поле, которое админ оставил пустым, не передаётся"`
		Rev          int64           `json:"rev" minimum:"0" doc:"rev из ответа GET: сохранили с тех пор ещё раз — 409 settings_changed"`
		ApproveHosts []string        `json:"approve_hosts,omitempty" doc:"Новые хосты, которые админ одобряет: имена из ответа host_not_approved"`
		Force        bool            `json:"force,omitempty" doc:"Сохранить поверх проблем аддона. Проверки панели это не отменяет"`
		Password     string          `json:"password,omitempty" maxLength:"256" doc:"Новый хост при host_approval.requires_reauth: пароль админа"`
		TOTP         string          `json:"totp,omitempty" maxLength:"16" doc:"Там же: код из приложения, если включена 2FA"`
	}
}

type addonSettingsSaveOutput struct{ Body AddonSavedSettings }

type addonCheckOutput struct {
	Body struct {
		Status   string             `json:"status" enum:"ok,warn,fail" doc:"Итог: ok — всё работает, warn — работает с оговоркой, fail — не работает"`
		Problems []AddonProblemView `json:"problems"`
		At       *time.Time         `json:"at,omitempty" doc:"Когда аддон ответил. Нет поля — проверка у аддона сорвалась, её код в problems, и на карточке остаётся прежний итог"`
	}
}

func (h *handlers) registerAddonInstallSettings() {
	op := sessionOps(tagAddonsV3)
	read := op("get-addon-install-settings", http.MethodGet, addonInstallSettingsPath, "Настройки аддона: форма и сохранённые значения", 0)
	read.Description = "Форма — работающей версии аддона. У аддона нет ни формы, ни секретов — 404 `addon_no_settings`."
	huma.Register(h.api, read, h.getAddonInstallSettings)
	save := op("update-addon-install-settings", http.MethodPut, addonInstallSettingsPath, "Сохранить настройки аддона", 0)
	save.MaxBodyBytes = addonSettingsBodyMax
	save.Description = "Сначала значения проверяет панель: тип и пределы поля, объект панели, хост — 422 с кодом `setting_…` у поля. Ключ, токен или ссылка подписки в значении — 403 `admin_credential_refused`. " +
		"Хост, которого у аддона ещё не было, открывается только после одобрения: без него 422 `host_not_approved` у поля, имя хоста — в `value`. " +
		"Затем значения смотрит сам аддон, до 30 секунд. Его проблемы — 422 `addon_problem` у полей, слова аддона в `value`: значения не сохранены, `force` сохраняет их всё равно. " +
		"Аддон не ответил — значения сохраняются с `verified: unchecked`."
	huma.Register(h.api, save, h.saveAddonInstallSettings)
	check := op("check-addon-install", http.MethodPost, addonInstallCheckPath, "Проверить аддон с его настройками", 0)
	check.Description = "Аддон сам проверяет, работает ли он с сохранёнными настройками, до 30 секунд. Аддон не забирает работу — 503 `addon_unavailable` с `Retry-After`, " +
		"взял и не ответил — 504 `addon_timeout`. Последний итог виден на карточке аддона."
	huma.Register(h.api, check, h.checkAddonInstall)
}

func (h *handlers) getAddonInstallSettings(ctx context.Context, in *addonInstallInput) (*addonSettingsViewOutput, error) {
	read, err := h.d.AddonSettings.Read(ctx, in.IID)
	if err != nil {
		return nil, settingsRefusal(err)
	}
	view := AddonSettingsView{Form: read.Form, AddonSavedSettings: savedView(read.Saved), Values: read.Saved.Values, Secrets: map[string]AddonSecretMark{}}
	if read.HostDanger > 0 {
		view.HostApproval = &AddonHostApproval{Danger: read.HostDanger.String(), RequiresReauth: read.HostDanger >= spec.DangerCrit}
	}
	if maskedHere(ctx) { // the form is its author's, and a field of it may be named telegram
		view.Values = maskObject(view.Values, "values")
		hideProblemWords(view.Problems)
	}
	return &addonSettingsViewOutput{Body: view}, nil
}

func (h *handlers) saveAddonInstallSettings(ctx context.Context, in *addonSettingsSaveInput) (*addonSettingsSaveOutput, error) {
	if err := requireOwner(ctx, "values"); err != nil {
		return nil, err
	}
	if err := h.addonsV3Here(); err != nil {
		return nil, err
	}
	change, err := h.d.AddonSettings.Propose(ctx, v3settings.Proposal{IID: in.IID, Rev: in.Body.Rev, Values: in.Body.Values, ApprovedHosts: in.Body.ApproveHosts})
	if err != nil {
		return nil, settingsRefusal(err)
	}
	if err := h.confirmDanger(ctx, change.Danger, in.Body.Password, in.Body.TOTP); err != nil {
		return nil, err
	}
	saved, err := h.d.AddonSettings.Save(ctx, change, sessionOf(ctx).AdminID, in.Body.Force)
	if err != nil {
		return nil, settingsRefusal(err)
	}
	return &addonSettingsSaveOutput{Body: savedView(saved)}, nil
}

func (h *handlers) checkAddonInstall(ctx context.Context, in *addonInstallInput) (*addonCheckOutput, error) {
	if err := requireOwner(ctx, "check"); err != nil {
		return nil, err
	}
	out := &addonCheckOutput{}
	outcome, err := h.d.AddonSettings.Check(ctx, in.IID)
	var failed *inbox.AnswerError
	switch {
	case errors.Is(err, inbox.ErrUnavailable):
		return nil, errAddonUnavailable()
	case errors.Is(err, inbox.ErrTimeout):
		return nil, huma.Error504GatewayTimeout(string(addonauth.CodeAddonTimeout))
	case errors.As(err, &failed):
		out.Body.Status, out.Body.Problems = string(v3auth.CheckFail), []AddonProblemView{{Code: failed.Code}}
		return out, nil
	case err != nil:
		return nil, settingsRefusal(err)
	}
	at := outcome.At.UTC()
	out.Body.Status, out.Body.Problems, out.Body.At = string(outcome.Status), problemViews(outcome.Problems), &at
	return out, nil
}

// settingsRefusal is a refusal of the settings as the admin's API answers it, any other error as it
// is. What is wrong with a value stands at its place in the body, and is told by its code: the value
// itself never comes back.
func settingsRefusal(err error) error {
	var problems *v3settings.ProblemsError
	var credential *v3settings.CredentialError
	var hosts *v3settings.HostsError
	var refused *v3settings.RefusedError
	switch {
	case errors.Is(err, v3settings.ErrNoSettings):
		return huma.Error404NotFound("addon_no_settings")
	case errors.Is(err, v3auth.ErrSettingsChanged), errors.Is(err, v3auth.ErrStale):
		return huma.Error409Conflict("settings_changed")
	case errors.As(err, &credential):
		found := credential.Found
		found.Path = strings.TrimPrefix(valueAt(found.Path), "body.")
		return credentialRefusal(&found)
	case errors.As(err, &problems):
		return fieldErrs(fieldDetails(problems.Problems, func(p v3settings.Problem) *huma.ErrorDetail {
			d := fieldDetail(valueAt(p.Path), settingCode+p.Code, nil)
			if p.Host != "" {
				d.Value = p.Host
			}
			return d
		})...)
	case errors.As(err, &hosts):
		return fieldErrs(fieldDetails(hosts.Hosts, func(o manifest.OpenedHost) *huma.ErrorDetail {
			return fieldDetail(valueAt(o.Field), "host_not_approved", o.Host)
		})...)
	case errors.As(err, &refused):
		if len(refused.Problems) == 0 {
			return fieldErr(valueAt(""), "addon_problem")
		}
		return fieldErrs(fieldDetails(problemViews(refused.Problems), func(p AddonProblemView) *huma.ErrorDetail {
			return fieldDetail(valueAt(p.Field), "addon_problem", p)
		})...)
	}
	return answerRefusal(err)
}

// fieldDetails is of each of items, for fieldErrs.
func fieldDetails[T any](items []T, of func(T) *huma.ErrorDetail) []error {
	out := make([]error, len(items))
	for i, item := range items {
		out[i] = of(item)
	}
	return out
}

// valueAt is the location of a value of the form by its path among the values, "" for all of them.
func valueAt(path string) string {
	switch {
	case path == "":
		return "body.values"
	case strings.HasPrefix(path, "["):
		return "body.values" + path
	}
	return "body.values." + path
}
