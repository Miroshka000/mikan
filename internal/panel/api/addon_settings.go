package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3secrets"
)

// The settings of an addon of protocol v3 as the addon itself reads them (spec §12.5): what its admin
// saved in the form of its manifest. The admin's side is in addon_settings_admin.go.

// AddonFormValues are the values of an addon's form by field, their numbers as they are written: a
// float64 holds no id past 2^53.
type AddonFormValues map[string]any

func (v *AddonFormValues) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	return dec.Decode((*map[string]any)(v))
}

// AddonSecretMark is all that is told of a secret of an addon: never the value.
type AddonSecretMark struct {
	Set   bool       `json:"set" doc:"Админ ввёл значение, и панель может его расшифровать"`
	SetAt *time.Time `json:"set_at,omitempty" doc:"Когда ввёл. Есть только при set: true"`
}

func secretMarks(secrets map[string]v3secrets.Status) map[string]AddonSecretMark {
	marks := make(map[string]AddonSecretMark, len(secrets))
	for name, status := range secrets {
		if status.State == v3secrets.StateSet {
			marks[name] = AddonSecretMark{Set: true, SetAt: utcTime(status.SetAt)}
		} else {
			marks[name] = AddonSecretMark{}
		}
	}
	return marks
}

// utcTime is t for an answer, nil for none.
func utcTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}

type addonSettingsOutput struct {
	Body struct {
		Values   AddonFormValues            `json:"values" doc:"Значения полей с типами из манифеста. Поля, которое админ не заполнил или которое не подходит под форму этой версии, здесь нет"`
		Secrets  map[string]AddonSecretMark `json:"secrets" doc:"Секреты манифеста по имени: только признак и время"`
		Rev      int64                      `json:"rev" doc:"Номер сохранения формы, растёт с каждым. 0 — админ ещё ничего не сохранял"`
		Verified string                     `json:"verified" enum:"ok,unchecked,forced" doc:"ok — аддон принял значения, unchecked — не проверил, forced — админ сохранил их поверх проблем"`
	}
}

func (h *handlers) registerAddonSettings() {
	huma.Register(h.api, huma.Operation{OperationID: "get-addon-settings", Method: http.MethodGet, Path: "/api/v1/addon/settings",
		Summary: "Настройки аддона",
		Description: "Только на слушателе аддонов: то, что админ сохранил в форме настроек. После каждого сохранения приходит элемент `settings.changed`. " +
			"Пока админ ничего не сохранил, `values` пуст, а `rev` — 0: `default` из манифеста подставляет форма, а не этот ответ.",
		Tags: []string{"addon"}, Security: []map[string][]string{{}}}, h.getAddonSettings)
	h.registerAddonInstallSettings()
}

func (h *handlers) getAddonSettings(ctx context.Context, in *struct{ AddonHintLang }) (*addonSettingsOutput, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	running, err := h.d.AddonSettings.Running(ctx, p.IID)
	if errors.Is(err, v3auth.ErrNotFound) { // removed since the token was read: the next request says so too
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	if err != nil {
		return nil, err
	}
	out := &addonSettingsOutput{}
	out.Body.Values, out.Body.Secrets = running.Values, secretMarks(running.Secrets)
	out.Body.Rev, out.Body.Verified = running.Rev, string(running.Verified)
	return out, nil
}
