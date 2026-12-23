package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/addonkv"
	"mikan/internal/panel/settings"
)

// How much one addon may keep in its own store (addonkv: /kv of Panel API v2, /api/v1/addon/kv
// of v3). 256 MiB by default; the admin may set another bound, or none at all past a warning:
// an addon that writes without end then fills the server's disk, and a big store bloats every
// backup (a backup to Telegram goes up to 50 MB). Only a session may change it.

type AddonStorageView struct {
	Unlimited  bool  `json:"unlimited" doc:"Без лимита: аддон может занять весь диск сервера"`
	LimitMiB   int64 `json:"limit_mib" doc:"Сколько МиБ один аддон может хранить; при unlimited не действует"`
	DefaultMiB int64 `json:"default_mib" doc:"Лимит по умолчанию"`
}

type addonStorageOutput struct{ Body AddonStorageView }

type addonStorageInput struct {
	Body struct {
		Unlimited bool  `json:"unlimited,omitempty"`
		LimitMiB  int64 `json:"limit_mib,omitempty" minimum:"1" maximum:"1048576" doc:"1 МиБ … 1 ТиБ; при unlimited не нужен"`
	}
}

func (h *handlers) registerAddonStorage() {
	op := func(id, method, summary string) huma.Operation {
		return sessionOps("addons")(id, method, "/api/v1/addon-storage", summary, 0)
	}
	huma.Register(h.api, op("get-addon-storage", http.MethodGet, "Сколько аддон может хранить в своём хранилище"), h.getAddonStorage)
	huma.Register(h.api, op("set-addon-storage", http.MethodPut, "Лимит хранилища аддона или без лимита"), h.setAddonStorage)
}

func (h *handlers) addonStorage(ctx context.Context) (AddonStorageView, error) {
	mib, unlimited, err := addonkv.LimitMiB(ctx, h.d.Settings)
	if unlimited {
		mib = addonkv.DefaultMiB // what the field offers when the bound is put back
	}
	return AddonStorageView{Unlimited: unlimited, LimitMiB: mib, DefaultMiB: addonkv.DefaultMiB}, err
}

func (h *handlers) getAddonStorage(ctx context.Context, _ *struct{}) (*addonStorageOutput, error) {
	v, err := h.addonStorage(ctx)
	if err != nil {
		return nil, err
	}
	return &addonStorageOutput{Body: v}, nil
}

func (h *handlers) setAddonStorage(ctx context.Context, in *addonStorageInput) (*addonStorageOutput, error) {
	mib := in.Body.LimitMiB
	switch {
	case in.Body.Unlimited:
		mib = 0
	case mib < 1:
		return nil, fieldErr("body.limit_mib", "limit_required")
	}
	if err := settings.Set(ctx, h.d.Settings, addonkv.LimitKey, mib); err != nil {
		return nil, err
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "addon.storage", "settings", addonkv.LimitKey, map[string]any{"limit_mib": mib, "unlimited": in.Body.Unlimited})
	return h.getAddonStorage(ctx, nil)
}
