package subsrc

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/textutil"
)

// Problem reports of mikan's own apps (POST /<token>/app/report): the subscriber's words and the
// app's logs, which the admin reads on the user's card. They are kept DefaultReportDays unless
// the admin says otherwise (settings.KeyAppReportDays), at most MaxReportDays; 0 turns them off.
const (
	DefaultReportDays = 30
	MaxReportDays     = 90
	// What one report may hold: the body as sent, the subscriber's words in letters (cut past
	// it), and the logs in bytes (their end is kept past it, from a line's start).
	maxReportBody  = 512 << 10
	maxReportText  = 4000
	maxReportLogs  = 256 << 10
	reportsPerHour = 3  // a subscription's, its devices together
	reportsPerDay  = 10 // the same, in the last 24 hours
	// reportTriesPerHour is how many reports of a subscription the panel reads in an hour, kept
	// or not: past it the body is not read at all. What is kept is the database's count; this
	// keeps a flood from being read and cleaned first.
	reportTriesPerHour = reportsPerDay
	// reportsAtOnce is how many reports the panel reads and cleans at one time, every
	// subscription's together: one takes a few MB while it is worked on. One more waits
	// reportBusyWait seconds.
	reportsAtOnce  = 4
	reportBusyWait = 60
	// reportsKept is how many reports a subscription keeps, its newest: as many as the client's
	// card lists. reportsSize is the words and logs all of them keep together (PruneReports):
	// past it the oldest go, whoever sent them.
	reportsKept = 20
	reportsSize = 256 << 20
	// maxReportField is how many letters of each of the app's headers a report keeps.
	maxReportField = 256
)

// reportLimits are the reports a subscription may send in a window, its devices together.
var reportLimits = []struct {
	reports int64
	window  time.Duration
}{{reportsPerHour, time.Hour}, {reportsPerDay, 24 * time.Hour}}

// ReportDays is how many days problem reports are kept; 0: the apps send none.
func ReportDays(ctx context.Context, set *settings.Settings) int {
	days, ok, err := settings.Get[int](ctx, set, settings.KeyAppReportDays)
	if err != nil || !ok || days < 0 || days > MaxReportDays {
		return DefaultReportDays
	}
	return days
}

// PruneReports forgets the reports older than the retention; with reports off, every one of them:
// the admin who turned them off wants them gone. Past reportsSize all together, the oldest go too.
func PruneReports(ctx context.Context, q *db.Queries, set *settings.Settings, now time.Time) (int64, error) {
	old, err := q.PruneAppReports(ctx, now.AddDate(0, 0, -ReportDays(ctx, set)).Unix())
	if err != nil {
		return old, err
	}
	over, err := q.PruneAppReportsOver(ctx, reportsSize)
	return old + over, err
}

// SetReportNotice tells the admin of every problem report the apps send (the panel's alerts);
// without it nobody is told.
func (h *Handler) SetReportNotice(f func(ctx context.Context, u db.User, r db.AppReport)) {
	h.ownApps.notice = f
}

// reportInput is a problem report as the app sends it.
type reportInput struct {
	Text string `json:"text"`
	Logs string `json:"logs"`
}

// appReport answers POST report: the report is cleaned of secrets (redact.go) and cut, kept with
// the device it came from, and the admin is told; 201 {"id": n}.
func (h *Handler) appReport(w http.ResponseWriter, r *http.Request, c appCall) {
	ctx := r.Context()
	cfg, err := h.cfg(ctx)
	if err != nil {
		h.reportFailed(w, c, err)
		return
	}
	if cfg.ReportDays == 0 {
		appFail(w, http.StatusForbidden, "reports_off")
		return
	}
	done, ok := h.reportTurn(w, c)
	if !ok {
		return
	}
	defer done()
	var in reportInput
	if !readAppBody(w, r, maxReportBody, &in) {
		return
	}
	text, logs := strings.TrimSpace(redactControl(in.Text)), redactControl(in.Logs)
	if text == "" && strings.TrimSpace(logs) == "" {
		appFail(w, http.StatusUnprocessableEntity, "report_empty")
		return
	}
	row, wait, err := h.reportSave(r, c, text, logs)
	switch {
	case err != nil:
		h.reportFailed(w, c, err)
	case wait > 0:
		reportLater(w, wait)
	default:
		if h.ownApps.notice != nil {
			h.ownApps.notice(context.WithoutCancel(ctx), c.u, row)
		}
		h.log.Info("subs: a problem report came", "user", c.u.ID, "report", row.ID)
		appJSON(w, http.StatusCreated, map[string]int64{"id": row.ID})
	}
}

// reportTurn lets a report of c's subscription be read: false has answered 429 report_later,
// past reportTriesPerHour of the subscription (until the next try) or while reportsAtOnce
// reports are worked on (reportBusyWait). done gives the place back.
func (h *Handler) reportTurn(w http.ResponseWriter, c appCall) (done func(), ok bool) {
	ok, wait, _ := h.ownApps.reportTries.Reserve("user:"+strconv.FormatInt(c.u.ID, 10), h.now())
	if !ok {
		reportLater(w, int((wait+time.Second-1)/time.Second))
		return nil, false
	}
	select {
	case h.ownApps.reportSlots <- struct{}{}:
		return func() { <-h.ownApps.reportSlots }, true
	default:
		reportLater(w, reportBusyWait)
		return nil, false
	}
}

// reportLater answers 429 report_later: the app may send the report in wait seconds, with
// Retry-After the same.
func reportLater(w http.ResponseWriter, wait int) {
	w.Header().Set("Retry-After", strconv.Itoa(wait))
	appJSON(w, http.StatusTooManyRequests, map[string]any{"code": "report_later", "retry_after": wait})
}

// reportSave keeps the report of c unless its subscription is past its limits: wait > 0, as
// reportWait. They are counted before the cleaning too, so a subscription past them costs none.
func (h *Handler) reportSave(r *http.Request, c appCall, text, logs string) (row db.AppReport, wait int, err error) {
	ctx, now := r.Context(), h.now()
	if wait, err = reportWait(ctx, h.st.Q, c.u.ID, now); err != nil || wait > 0 {
		return row, wait, err
	}
	if row, err = h.reportRow(r, c, text, logs, now); err != nil {
		return row, 0, err
	}
	wait, err = h.reportKeep(ctx, &row, now)
	return row, wait, err
}

// reportWait counts the reports of the subscription in each window of reportLimits up to now: 0
// lets one more through; past a limit, the most it may have to wait, in seconds (the window).
func reportWait(ctx context.Context, q *db.Queries, userID int64, now time.Time) (int, error) {
	for _, limit := range reportLimits {
		n, err := q.CountAppReportsSince(ctx, db.CountAppReportsSinceParams{UserID: userID, At: now.Add(-limit.window).Unix()})
		if err != nil {
			return 0, err
		}
		if n >= limit.reports {
			return int(limit.window / time.Second), nil
		}
	}
	return 0, nil
}

// reportRow is the report of c as it is kept: the words (trimmed already) and the logs cleaned of
// the subscription's secrets and of whatever looks like one, then cut; the bound device it came
// from; the app's headers.
func (h *Handler) reportRow(r *http.Request, c appCall, text, logs string, now time.Time) (db.AppReport, error) {
	ctx := r.Context()
	keys, err := h.st.Q.ListUserKeys(ctx, c.u.ID)
	if err != nil {
		return db.AppReport{}, err
	}
	secrets := []string{c.u.SubToken, c.hwid}
	for _, k := range keys {
		secrets = append(secrets, k.Uuid, k.Secret)
	}
	row := db.AppReport{UserID: c.u.ID, At: now.Unix(), App: c.own.String(), Agent: reportField(r.UserAgent()), Ip: reportField(h.clientIP(r)),
		Os: reportField(r.Header.Get("X-Device-Os")), OsVersion: reportField(r.Header.Get("X-Ver-Os")), Model: reportField(r.Header.Get("X-Device-Model")),
		Text: textutil.ClipRunes(redact(text, secrets), maxReportText)}
	row.Logs, row.LogsCut = reportTail(redact(logs, secrets))
	// The device by its id, as binding keeps it (no id: the shared place of the apps without
	// one, which names no device); none (binding off, an id not bound here): no device.
	if domain.ValidHWID(c.hwid) {
		d, err := h.st.Q.GetBoundDevice(ctx, db.GetBoundDeviceParams{UserID: c.u.ID, Hwid: c.hwid})
		switch {
		case err == nil:
			row.DeviceID = sql.NullInt64{Int64: d.ID, Valid: true}
		case !errors.Is(err, sql.ErrNoRows):
			return db.AppReport{}, err
		}
	}
	return row, nil
}

// reportKeep keeps row unless its subscription is past its limits (wait > 0, as reportWait): the
// count and the insert hold the subscription's lock together, so that reports sent at once cannot
// all pass it. The subscription's reports past reportsKept go, the oldest first.
func (h *Handler) reportKeep(ctx context.Context, row *db.AppReport, now time.Time) (wait int, err error) {
	err = h.st.TxRC(ctx, func(q *db.Queries) error {
		if err := q.LockAppReports(ctx, row.UserID); err != nil {
			return err
		}
		var err error
		if wait, err = reportWait(ctx, q, row.UserID, now); err != nil || wait > 0 {
			return err
		}
		if row.ID, err = q.AddAppReport(ctx, db.AddAppReportParams{UserID: row.UserID, DeviceID: row.DeviceID, At: row.At, App: row.App, Agent: row.Agent,
			Ip: row.Ip, Os: row.Os, OsVersion: row.OsVersion, Model: row.Model, Text: row.Text, Logs: row.Logs, LogsCut: row.LogsCut}); err != nil {
			return err
		}
		_, err = q.TrimAppReports(ctx, db.TrimAppReportsParams{UserID: row.UserID, Keep: reportsKept})
		return err
	})
	return wait, err
}

// reportField is a header's value as a report keeps it: text, at most maxReportField letters.
func reportField(v string) string {
	return textutil.ClipRunes(strings.TrimSpace(redactControl(v)), maxReportField)
}

// reportFailed answers the panel's own failure: the app may send the report again later.
func (h *Handler) reportFailed(w http.ResponseWriter, c appCall, err error) {
	h.log.Error("subs: a problem report was not taken", "user", c.u.ID, "err", err)
	appFail(w, http.StatusInternalServerError, "internal")
}
