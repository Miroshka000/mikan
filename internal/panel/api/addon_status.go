package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/db"
)

// What an addon reports of itself (spec §12.4): that something it needs does not work, or that it
// does again. The admin sees it on the card of the installation, which counts as degraded
// meanwhile. The words are the addon's own, taken within the limits of inbox.yaml problems.

const addonStatusPath = "/api/v1/addon/status"

// statusReportsLimit names the rate of the reports in a refusal (rate_limited's value): it is the
// panel's own, no budget of budgets.yaml.
const statusReportsLimit = "status_reports"

type addonStatusInput struct {
	AddonHintLang
	Body struct {
		_       struct{}          `additionalProperties:"true"`
		Status  string            `json:"status" doc:"degraded — у аддона что-то не работает, ok — всё работает"`
		Code    string            `json:"code,omitempty" doc:"Код беды, свой у аддона: a-z, 0-9, «_» и «.», до 64 знаков. У degraded обязателен"`
		Message map[string]string `json:"message,omitempty" maxProperties:"64" doc:"Текст для админа на ru и en, до 500 знаков; другие языки панель не читает"`
	}
}

func (h *handlers) registerAddonStatus() {
	huma.Register(h.api, huma.Operation{OperationID: "report-addon-status", Method: http.MethodPost, Path: addonStatusPath,
		Summary: "Сообщить админу о состоянии аддона",
		Description: "Только на слушателе аддонов. Админ видит отчёт на карточке аддона, пока не придёт следующий или не начнётся новая эпоха. " +
			"Не чаще раза в 10 секунд, иначе 429 `rate_limited` со значением `status_reports`. Поле сверх пределов справочника очереди — 422 `problems_invalid` с указателем на него. Тело — до 16 КиБ, больше — 413 `body_too_large`.",
		Tags: []string{"addon"}, Security: []map[string][]string{{}}, DefaultStatus: http.StatusNoContent, MaxBodyBytes: addonShortBodyMax}, h.reportAddonStatus)
}

func (h *handlers) reportAddonStatus(ctx context.Context, in *addonStatusInput) (*struct{}, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	report, err := inbox.ReportOf(in.Body.Status, in.Body.Code, in.Body.Message, h.d.Now())
	if err != nil {
		return nil, localized(err, in.lang)
	}
	err = h.d.Store.TxRC(ctx, func(q *db.Queries) error {
		noted, unnoted, err := h.d.AddonGate.Runtimes.SaveReport(ctx, q, p.IID, p.Epoch, report)
		if err != nil || !noted {
			return err
		}
		details := map[string]any{"status": report.Status, "code": report.Code}
		if unnoted > 0 {
			details["changes_not_noted"] = unnoted
		}
		return audit.Write(ctx, q, report.At, audit.Entry{Action: "addon.status", TargetType: "addon", TargetID: p.IID, IP: clientOf(ctx).IP,
			Details: withAuditActor(details, addonAuditActor(p))})
	})
	if errors.Is(err, v3auth.ErrReportTooSoon) {
		return nil, localized(v3auth.RateLimited(statusReportsLimit, v3auth.ReportEvery), in.lang)
	}
	if err != nil {
		return nil, err
	}
	return &struct{}{}, nil
}
