package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// The owner's developer mode (spec §2.8): for 7 days the admin's own process, a local addon with
// the runtime external, may hold what is otherwise for official and verified addons alone. The
// admin's own session turns it on with the password and a code of 2FA, and extends it the same way.
// Off, by his word, with his 2FA or by its term, it suspends the grants approved in it.

// tagAddonsV3 is the tag of the admin's operations with addons of protocol v3.
const tagAddonsV3 = "addons-v3"

type addonDevModeInput struct {
	Body struct {
		Password string `json:"password" minLength:"1" maxLength:"256" doc:"Пароль админа"`
		TOTP     string `json:"totp,omitempty" maxLength:"16" doc:"Код 2FA из приложения. Без включённой 2FA режима нет: 403 totp_required"`
	}
}

type addonDevModeOutput struct {
	Body struct {
		Until time.Time `json:"until" doc:"Когда режим выключится сам: через 7 дней после включения или последнего продления"`
	}
}

// addonDevModeOff is what turning the mode off did.
type addonDevModeOff struct {
	Suspended  []string `json:"suspended" doc:"Установки, права которых одобрены в режиме: они приостановлены, вернёт их только новое одобрение в режиме"`
	NotStopped []string `json:"not_stopped" doc:"Те из них, которые сервер не подтвердил остановленными: права у них уже отобраны, но процесс может ещё работать"`
}

type addonDevModeOffOutput struct{ Body addonDevModeOff }

func (h *handlers) registerAddonDevMode() {
	op := sessionOps(tagAddonsV3)
	on := op("enable-addon-dev-mode", http.MethodPut, "/api/v1/addon-dev-mode", "Включить или продлить режим разработчика аддонов", 0)
	on.Description = "На 7 дней от запроса, с паролем и кодом 2FA; без включённой 2FA — 403 `totp_required`. В режиме свой аддон (`local` с рантаймом `external`) " +
		"может получить области, которые иначе есть только у официальных и проверенных. Продление до конца срока продлевает и права, одобренные в режиме; " +
		"приостановленные возвращает только новое одобрение. Без аддонов v3 на панели — 409 `addons_v3_off`."
	huma.Register(h.api, on, h.enableAddonDevMode)
	off := op("disable-addon-dev-mode", http.MethodDelete, "/api/v1/addon-dev-mode", "Выключить режим разработчика аддонов", 0)
	off.Description = "Права, одобренные в режиме, приостанавливаются сразу. Пароль не нужен: прав становится меньше. То же происходит, когда админ выключает 2FA или срок режима истёк."
	huma.Register(h.api, off, h.disableAddonDevMode)
}

func (h *handlers) enableAddonDevMode(ctx context.Context, in *addonDevModeInput) (*addonDevModeOutput, error) {
	if err := requireOwner(ctx, "password"); err != nil {
		return nil, err
	}
	if err := h.addonsV3Here(); err != nil {
		return nil, err
	}
	admin, err := h.d.Store.Q.GetAdmin(ctx, sessionOf(ctx).AdminID)
	if err != nil {
		return nil, err
	}
	if !admin.TotpSecret.Valid {
		return nil, errTOTPRequired()
	}
	if err := h.reauth(ctx, admin, in.Body.Password, strings.TrimSpace(in.Body.TOTP)); err != nil {
		return nil, err
	}
	out := &addonDevModeOutput{}
	err = h.d.Store.Tx(ctx, func(q *db.Queries) error {
		until, err := h.d.AddonGrants.TurnOnDevMode(ctx, q, devModeChange(ctx, admin))
		out.Body.Until = until.UTC()
		return err
	})
	switch {
	case errors.Is(err, v3auth.ErrNoTOTP): // turned off since it was read above
		return nil, errTOTPRequired()
	case err != nil:
		return nil, err
	}
	return out, nil
}

func (h *handlers) disableAddonDevMode(ctx context.Context, _ *struct{}) (*addonDevModeOffOutput, error) {
	if err := requireOwner(ctx, "until"); err != nil {
		return nil, err
	}
	admin, err := h.d.Store.Q.GetAdmin(ctx, sessionOf(ctx).AdminID)
	if err != nil {
		return nil, err
	}
	var ended []v3store.EndedDevGrant
	err = h.d.Store.Tx(ctx, func(q *db.Queries) error {
		var err error
		ended, err = h.d.AddonGrants.TurnOffDevMode(ctx, q, devModeChange(ctx, admin))
		return err
	})
	if err != nil {
		return nil, err
	}
	out := &addonDevModeOffOutput{Body: addonDevModeOff{Suspended: make([]string, 0, len(ended)), NotStopped: h.afterDevModeEnd(ctx, ended)}}
	for _, e := range ended {
		out.Body.Suspended = append(out.Body.Suspended, e.IID)
	}
	return out, nil
}

// afterDevModeEnd tells the inbox and the host of the installations a mode's end suspended, once
// its transaction committed, and gives those the host did not stop, never nil: the grants are
// suspended all the same, so that is a warning.
func (h *handlers) afterDevModeEnd(ctx context.Context, ended []v3store.EndedDevGrant) []string {
	failed, err := h.d.AddonGrants.AfterDevModeEnd(ctx, ended)
	if err != nil {
		h.d.Log.Warn("addons not stopped at the end of the developer mode", "addons", failed, "err", err)
	}
	if failed == nil {
		return []string{}
	}
	return failed
}

// devModeChange is a turn of his developer mode by the admin of the request.
func devModeChange(ctx context.Context, admin db.Admin) v3auth.DevModeChange {
	return v3auth.DevModeChange{Admin: admin.ID, Login: admin.Username, By: admin.ID, IP: clientOf(ctx).IP}
}

func errTOTPRequired() error { return huma.Error403Forbidden("totp_required") }

// addonsV3Here refuses to give an addon of protocol v3 anything on a panel that runs none
// (Deps.AddonsV3). Taking away is never refused.
func (h *handlers) addonsV3Here() error {
	if h.d.AddonsV3 {
		return nil
	}
	return huma.Error409Conflict("addons_v3_off")
}
