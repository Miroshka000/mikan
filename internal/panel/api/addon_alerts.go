package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3alerts"
	"mikan/internal/panel/addons/v3auth"
)

// What addons of protocol v3 tell the admin (spec §8.8): an addon sends an alert by its scope
// alerts:send, the admin reads it on the installation's card, and he says which addons' alerts go to
// his alert channels too. A support operator reads them and changes nothing: what is unread is the
// admin's own.

const (
	addonAlertsPath        = "/api/v1/addon/alerts"
	addonInstallAlertsPath = addonInstallPath + "/alerts"
)

type addonAlertInput struct {
	AddonHintLang
	Body struct {
		_     struct{} `additionalProperties:"true"`
		Level string   `json:"level" enum:"info,warn,error"`
		Text  string   `json:"text" minLength:"1" maxLength:"1000" doc:"Простой текст, до 1000 знаков. Управляющие и невидимые знаки панель убирает, ссылок из текста не делает"`
	}
}

// AddonAlertView is an alert of an addon. The text is plain: whoever shows it escapes it.
type AddonAlertView struct {
	ID     int64      `json:"id"`
	Level  string     `json:"level" enum:"info,warn,error"`
	Text   string     `json:"text" doc:"Слова аддона, простой текст, строки разделены \\n. Показывайте в рамке с именем аддона и без ссылок"`
	Hidden bool       `json:"hidden,omitempty" doc:"Текст скрыт: в нём могут быть данные подписчиков, а оператору поддержки их не показывают"`
	At     time.Time  `json:"at"`
	SeenAt *time.Time `json:"seen_at,omitempty" doc:"Нет — админ алерт ещё не видел"`
}

type addonAlertsOutput struct {
	Body struct {
		Out    bool             `json:"out" doc:"Алерты аддона уходят и в каналы алертов админа, иначе остаются в панели"`
		Alerts []AddonAlertView `json:"alerts" doc:"До 200 последних, новые сверху"`
	}
}

type addonAlertsSeenInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		Upto int64 `json:"upto" minimum:"1" doc:"id последнего показанного алерта: пришедшие позже останутся непрочитанными"`
	}
}

type addonAlertsOutInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		Out bool `json:"out" doc:"false — алерты аддона остаются в панели, и те, что ещё не ушли, тоже"`
	}
}

// AddonUnreadAlerts is how many alerts of an installation the admin has not seen.
type AddonUnreadAlerts struct {
	IID    string `json:"iid"`
	Unread int64  `json:"unread"`
}

type addonAlertsUnreadOutput struct {
	Body struct {
		Total    int64               `json:"total"`
		Installs []AddonUnreadAlerts `json:"installs" doc:"Только установки, у которых есть непрочитанные"`
	}
}

func (h *handlers) registerAddonAlerts() {
	huma.Register(h.api, huma.Operation{OperationID: "send-addon-alert", Method: http.MethodPost, Path: addonAlertsPath,
		Summary: "Отправить админу алерт",
		Description: "Только на слушателе аддонов. Админ видит алерт в панели с именем аддона, и панель передаёт его в каналы алертов, если админ не оставил алерты аддона только в панели: " +
			"не чаще раза в минуту на установку, остальные склеиваются в одно сообщение. Каналы не настроены — это не ошибка. Хранятся 200 последних алертов установки.",
		Tags: []string{"addon"}, Security: []map[string][]string{{}}, DefaultStatus: http.StatusNoContent}, h.sendAddonAlert)
	op := sessionOps(tagAddonsV3)
	huma.Register(h.api, op("count-addon-alerts", http.MethodGet, "/api/v1/addon-alerts/unread", "Непрочитанные алерты аддонов", 0), h.countAddonAlerts)
	huma.Register(h.api, op("list-addon-install-alerts", http.MethodGet, addonInstallAlertsPath, "Алерты аддона", 0), h.listAddonAlerts)
	huma.Register(h.api, op("mark-addon-install-alerts-seen", http.MethodPost, addonInstallAlertsPath+"/seen", "Отметить алерты аддона прочитанными", http.StatusNoContent), h.markAddonAlertsSeen)
	huma.Register(h.api, op("set-addon-install-alerts-out", http.MethodPut, addonInstallAlertsPath+"/out", "Отправлять ли алерты аддона в каналы алертов", http.StatusNoContent), h.setAddonAlertsOut)
}

func (h *handlers) sendAddonAlert(ctx context.Context, in *addonAlertInput) (*struct{}, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	err := h.d.AddonAlerts.Send(ctx, p.IID, v3alerts.Level(in.Body.Level), in.Body.Text)
	switch {
	case errors.Is(err, v3alerts.ErrInvalid): // the schema let it through: there is nothing to read in it
		return nil, fieldErr("body.text", "expected a text that can be read")
	case errors.Is(err, v3auth.ErrNotFound): // removed since the token was read: the next request says so too
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	return nil, err
}

func (h *handlers) countAddonAlerts(ctx context.Context, _ *struct{}) (*addonAlertsUnreadOutput, error) {
	rows, err := h.d.AddonAlerts.Unread(ctx)
	if err != nil {
		return nil, err
	}
	out := &addonAlertsUnreadOutput{}
	out.Body.Installs = make([]AddonUnreadAlerts, len(rows))
	for i, row := range rows {
		out.Body.Installs[i] = AddonUnreadAlerts{IID: row.Iid, Unread: row.Unread}
		out.Body.Total += row.Unread
	}
	return out, nil
}

func (h *handlers) listAddonAlerts(ctx context.Context, in *addonInstallInput) (*addonAlertsOutput, error) {
	alerts, toChannels, err := h.d.AddonAlerts.List(ctx, in.IID)
	if err != nil {
		return nil, answerRefusal(err)
	}
	hidden := hidesPeople(ctx)
	out := &addonAlertsOutput{}
	out.Body.Out, out.Body.Alerts = toChannels, make([]AddonAlertView, len(alerts))
	for i, a := range alerts {
		view := AddonAlertView{ID: a.ID, Level: a.Level, Text: a.Text, At: a.At.UTC(), SeenAt: timeOrNil(a.SeenAt)}
		if hidden {
			view.Text, view.Hidden = "", true
		}
		out.Body.Alerts[i] = view
	}
	return out, nil
}

func (h *handlers) markAddonAlertsSeen(ctx context.Context, in *addonAlertsSeenInput) (*struct{}, error) {
	if err := requireOwner(ctx, "upto"); err != nil {
		return nil, err
	}
	return nil, h.d.AddonAlerts.Seen(ctx, in.IID, in.Body.Upto)
}

func (h *handlers) setAddonAlertsOut(ctx context.Context, in *addonAlertsOutInput) (*struct{}, error) {
	if err := requireOwner(ctx, "out"); err != nil {
		return nil, err
	}
	return nil, answerRefusal(h.d.AddonAlerts.SetOut(ctx, in.IID, in.Body.Out, sessionOf(ctx).AdminID))
}
