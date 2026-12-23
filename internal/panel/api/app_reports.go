package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/logbuf"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subsrc"
	"mikan/internal/tgtext"
)

// The problem reports of mikan's own apps (subsrc/app_report.go): the subscriber's words and the
// app's logs, cleaned of secrets, on the user's card next to the request log and the devices;
// and how long they are kept and whether the admin is told of each. The words and the logs are
// the subscriber's: an API key of the read scope and a support operator who may not see the
// subscribers (hidesLinks) get the reports without them. An addon reads the words without the links and
// keys in them, and the logs only where its users.link:read covers the subscription.

// AppReportItem is a problem report as the user's card lists it.
type AppReportItem struct {
	ID         int64     `json:"id"`
	At         time.Time `json:"at"`
	App        string    `json:"app" doc:"Приложение и его версия из X-Mikan-App, например mikan/1.5.0"`
	Agent      string    `json:"agent" doc:"User-Agent"`
	IP         string    `json:"ip"`
	DeviceID   int64     `json:"device_id,omitempty" doc:"Привязанное устройство, с которого пришёл отчёт; 0 — не определено или уже отвязано"`
	DeviceName string    `json:"device_name,omitempty" doc:"Своё имя этого устройства, если админ или подписчик его задал"`
	OS         string    `json:"os"`
	OSVersion  string    `json:"os_version"`
	Model      string    `json:"model"`
	Text       string    `json:"text" doc:"Слова подписчика; пусто для ключа на чтение и поддержки без доступа к подписчикам"`
	LogsSize   int64     `json:"logs_size" doc:"Размер логов в байтах"`
	LogsCut    bool      `json:"logs_cut" doc:"Логи были длиннее и обрезаны: сохранён их конец"`
	Seen       bool      `json:"seen" doc:"Админ уже открывал отчёт"`
}

// AppReportView is one problem report whole: with the app's logs.
type AppReportView struct {
	AppReportItem
	Logs string `json:"logs" doc:"Логи приложения без секретов; пусто для ключа на чтение и поддержки без доступа к подписчикам"`
}

// AppReportSettings is how the panel takes problem reports.
type AppReportSettings struct {
	Days   int  `json:"days" minimum:"0" maximum:"90" doc:"Сколько дней хранятся отчёты о проблемах; 0 — приложения их не присылают"`
	Notify bool `json:"notify" doc:"Сообщать админу о каждом отчёте в чат уведомлений"`
}

type userAppReportsInput struct {
	ID    int64 `path:"id" minimum:"1"`
	Limit int   `query:"limit" minimum:"1" maximum:"100" default:"20"`
}

type userAppReportsOutput struct {
	Body struct {
		Days  int             `json:"days" doc:"Сколько дней хранятся отчёты; 0 — приём выключен"`
		Items []AppReportItem `json:"items" doc:"Новые сверху"`
	}
}

type appReportInput struct {
	ID int64 `path:"id" minimum:"1"`
}

type appReportOutput struct{ Body AppReportView }

type appReportSettingsOutput struct{ Body AppReportSettings }

type putAppReportSettingsInput struct{ Body AppReportSettings }

func (h *handlers) registerAppReports() {
	tags := []string{"users"}
	huma.Register(h.api, huma.Operation{OperationID: "user-app-reports", Method: http.MethodGet, Path: "/api/v1/users/{id}/app-reports",
		Summary: "Отчёты о проблемах из приложений пользователя", Tags: tags}, h.userAppReports)
	huma.Register(h.api, huma.Operation{OperationID: "get-app-report", Method: http.MethodGet, Path: "/api/v1/app-reports/{id}",
		Summary: "Отчёт о проблеме с логами приложения", Description: "Отмечает отчёт прочитанным, если его читает не аддон.", Tags: tags}, h.getAppReport)
	huma.Register(h.api, huma.Operation{OperationID: "delete-app-report", Method: http.MethodDelete, Path: "/api/v1/app-reports/{id}",
		Summary: "Удалить отчёт о проблеме", Tags: tags, DefaultStatus: http.StatusNoContent}, h.deleteAppReport)
	huma.Register(h.api, huma.Operation{OperationID: "get-app-report-settings", Method: http.MethodGet, Path: "/api/v1/settings/app-reports",
		Summary: "Приём отчётов о проблемах из приложений", Tags: []string{"settings"}}, h.getAppReportSettings)
	// Only the admin's session, as sub_log_days of PATCH /settings: a leaked key must not turn the
	// reports off, which deletes the kept ones too.
	huma.Register(h.api, huma.Operation{OperationID: "put-app-report-settings", Method: http.MethodPut, Path: "/api/v1/settings/app-reports",
		Summary: "Сохранить приём отчётов о проблемах", Tags: []string{"settings"}, Metadata: sessionOnly, Extensions: sessionOnlyExt}, h.putAppReportSettings)
}

func (h *handlers) userAppReports(ctx context.Context, in *userAppReportsInput) (*userAppReportsOutput, error) {
	if _, err := h.d.Store.Q.GetUser(ctx, in.ID); errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("not_found")
	} else if err != nil {
		return nil, err
	}
	rows, err := h.d.Store.Q.ListAppReports(ctx, db.ListAppReportsParams{UserID: in.ID, Limit: int32(in.Limit)})
	if err != nil {
		return nil, err
	}
	out := &userAppReportsOutput{}
	out.Body.Days = subsrc.ReportDays(ctx, h.d.Settings)
	out.Body.Items = make([]AppReportItem, 0, len(rows))
	for _, r := range rows {
		out.Body.Items = append(out.Body.Items, appReportShown(ctx, AppReportItem{ID: r.ID, At: store.Time(r.At), App: r.App, Agent: r.Agent, IP: r.Ip,
			DeviceID: r.DeviceID.Int64, DeviceName: r.DeviceName, OS: r.Os, OSVersion: r.OsVersion, Model: r.Model, Text: r.Text,
			LogsSize: r.LogsSize, LogsCut: r.LogsCut, Seen: r.SeenAt.Valid}))
	}
	return out, nil
}

// getAppReport answers a report whole. Opening it is reading it: it is marked seen, unless the
// reader may not see the words (hidesLinks) or is an addon, which leaves it for the admin.
func (h *handlers) getAppReport(ctx context.Context, in *appReportInput) (*appReportOutput, error) {
	r, err := h.appReport(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	seen, logs := r.SeenAt.Valid, ""
	if p, addon := v3auth.PrincipalOf(ctx); addon {
		opens, err := h.addonOpensLink(ctx, p, r.UserID)
		if err != nil {
			return nil, err
		}
		if opens {
			logs = r.Logs
		}
	} else if !hidesLinks(ctx) {
		if err := h.d.Store.Q.MarkAppReportSeen(ctx, db.MarkAppReportSeenParams{ID: r.ID, SeenAt: sql.NullInt64{Int64: h.d.Now().Unix(), Valid: true}}); err != nil {
			return nil, err
		}
		seen, logs = true, r.Logs
	}
	return &appReportOutput{Body: AppReportView{AppReportItem: appReportShown(ctx, AppReportItem{ID: r.ID, At: store.Time(r.At), App: r.App, Agent: r.Agent, IP: r.Ip,
		DeviceID: r.DeviceID.Int64, DeviceName: r.DeviceName, OS: r.Os, OSVersion: r.OsVersion, Model: r.Model, Text: r.Text,
		LogsSize: int64(len(r.Logs)), LogsCut: r.LogsCut, Seen: seen}), Logs: logs}}, nil
}

func (h *handlers) deleteAppReport(ctx context.Context, in *appReportInput) (*struct{}, error) {
	r, err := h.appReport(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	if n, err := h.d.Store.Q.DeleteAppReport(ctx, r.ID); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, huma.Error404NotFound("not_found")
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "user.delete_app_report", "user", strconv.FormatInt(r.UserID, 10), map[string]any{"report": r.ID})
	return nil, nil
}

// appReport is the report id; 404 not_found when there is none.
func (h *handlers) appReport(ctx context.Context, id int64) (db.GetAppReportRow, error) {
	r, err := h.d.Store.Q.GetAppReport(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return r, huma.Error404NotFound("not_found")
	}
	return r, err
}

// appReportShown is the report as the reader may see it: without the subscriber's words for a
// key of the read scope and an operator who may not see the subscribers (the logs go with them,
// getAppReport), and without the device's own name for the latter, as the device list has it
// (maskPeople, which knows the device by its hwid). An addon has the words as reportWords leaves
// them, whatever its users.link:read.
func appReportShown(ctx context.Context, item AppReportItem) AppReportItem {
	if _, addon := v3auth.PrincipalOf(ctx); addon {
		item.Text = reportWords(item.Text)
	} else if hidesLinks(ctx) {
		item.Text = ""
	}
	if hidesPeople(ctx) {
		item.DeviceName = ""
	}
	return item
}

// reportWords are the subscriber's words for an addon: a link of any kind and what has the look of a
// key give way to logbuf.Mark. A subscriber may well have sent their own subscription along.
func reportWords(text string) string {
	var b strings.Builder
	end := 0
	for _, l := range tgtext.Links(tgtext.Text{Plain: text}) {
		if l.End <= end {
			continue
		}
		if l.Start >= end {
			b.WriteString(text[end:l.Start])
			b.WriteString(logbuf.Mark)
		}
		end = l.End
	}
	b.WriteString(text[end:])
	return logbuf.Redact(b.String())
}

func (h *handlers) getAppReportSettings(ctx context.Context, _ *struct{}) (*appReportSettingsOutput, error) {
	notify, err := h.d.Settings.On(ctx, settings.AppReportNotify)
	if err != nil {
		return nil, err
	}
	return &appReportSettingsOutput{Body: AppReportSettings{Days: subsrc.ReportDays(ctx, h.d.Settings), Notify: notify}}, nil
}

func (h *handlers) putAppReportSettings(ctx context.Context, in *putAppReportSettingsInput) (*appReportSettingsOutput, error) {
	b := in.Body
	err := h.d.Store.TxRC(ctx, func(q *db.Queries) error {
		set := settings.New(q)
		if err := settings.Set(ctx, set, settings.KeyAppReportDays, b.Days); err != nil {
			return err
		}
		return settings.Set(ctx, set, settings.KeyAppReportNotify, b.Notify)
	})
	if err != nil {
		return nil, err
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "settings.app_reports", "", "", map[string]any{"days": b.Days, "notify": b.Notify})
	return &appReportSettingsOutput{Body: b}, nil
}
