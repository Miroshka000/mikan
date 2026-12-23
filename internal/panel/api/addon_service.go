package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/model"
	"mikan/internal/panel/settings"
)

// What an addon is told of the service itself (addon_api.yaml, get-service).

// AddonServiceView is the service as the addons know it.
type AddonServiceView struct {
	Brand            string      `json:"brand" doc:"Название сервиса"`
	SupportURL       *string     `json:"support_url" doc:"Адрес поддержки; null — не задан"`
	DeviceBinding    bool        `json:"device_binding" doc:"Панель привязывает устройства подписчиков"`
	Langs            []spec.Lang `json:"langs" doc:"Языки панели"`
	SubscriptionsMax int         `json:"subscriptions_max" doc:"Сколько подписок может быть у одного аккаунта"`
}

type addonServiceOutput struct{ Body AddonServiceView }

func (h *handlers) registerAddonService() {
	huma.Register(h.api, huma.Operation{OperationID: "get-service", Method: http.MethodGet, Path: "/api/v1/service", Summary: "Сервис",
		Description: "Только на слушателе аддонов.", Tags: []string{"addon"}, Security: []map[string][]string{{}}}, h.addonService)
}

func (h *handlers) addonService(ctx context.Context, _ *struct{}) (*addonServiceOutput, error) {
	binding, err := h.d.Settings.On(ctx, settings.DeviceBinding)
	if err != nil {
		return nil, err
	}
	out := &addonServiceOutput{Body: AddonServiceView{Brand: h.d.Telegram.Brand(ctx), DeviceBinding: binding,
		Langs: []spec.Lang{spec.LangRu, spec.LangEn}, SubscriptionsMax: model.MaxLinks}}
	if url := h.d.Telegram.SupportURL(ctx); url != "" {
		out.Body.SupportURL = &url
	}
	return out, nil
}
