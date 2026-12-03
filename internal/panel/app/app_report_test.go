package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/internal/sub/apps"
)

// MikanApp's problem report through the subscription's link, end to end: kept cleaned of the
// subscription's token and keys and of the device's id, with the bound device it came from; the
// admin is told in the alerts' chat, once while the notice waits, and not at all with the switch
// off.
func TestAppReportOverHTTP(t *testing.T) {
	// Telegram does not answer: the notices wait in the alerts' queue, where the test reads them.
	h := newHarness(t, func(o *Options) { o.TelegramAPI = "http://127.0.0.1:1" })
	ctx := context.Background()
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	set := settings.New(h.st.Q)
	for k, v := range map[string]any{tgate.KeyToken: "123:abc", tgate.KeyEnabled: true, tgate.KeyInfraAdminChat: int64(777)} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	tariffs, err := h.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	subscription := func(name string) db.User {
		u, err := h.p.users.Create(ctx, domain.CreateInput{Name: name, TariffID: tariffs[1].ID})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	const hwid = "phone-0123456789"
	u := subscription("Ivan")
	own, err := h.st.Q.GetSlot(ctx, u.SlotID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	phone, err := h.p.devices.Bind(ctx, u, domain.DeviceInfo{HWID: hwid, OS: "Android"}, false)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := h.st.Q.GetBoundDevice(ctx, db.GetBoundDeviceParams{UserID: u.ID, Hwid: hwid})
	if err != nil {
		t.Fatal(err)
	}
	app := map[string]string{apps.OwnHeader: "mikan/1.5.0", "X-Hwid": hwid, "User-Agent": "mihomo/1.19.32 Mikan/1.5.0", "X-Device-Os": "Android", "X-Ver-Os": "15",
		"X-Device-Model": "Pixel 8"}
	report := func(u db.User, text, logs string, hdr map[string]string) int64 {
		t.Helper()
		resp, body := h.do(http.MethodPost, "/"+subPath+"/"+u.SubToken+"/app/report", map[string]string{"text": text, "logs": logs}, hdr)
		var out struct {
			ID int64 `json:"id"`
		}
		if resp.StatusCode != http.StatusCreated || json.Unmarshal(body, &out) != nil || out.ID == 0 {
			t.Fatalf("a report of %s: %d %s", u.Name, resp.StatusCode, body)
		}
		return out.ID
	}
	// notices are the texts the alerts' queue holds for the reports of a subscription (the
	// queue is in the alerts' state, which infraalerts keeps under "monitor").
	notices := func(userID int64) []string {
		t.Helper()
		raw, err := h.st.Q.GetInfrastructureAlertState(ctx, "monitor")
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			t.Fatal(err)
		}
		var st struct {
			Pending []struct{ Key, Text string } `json:"pending"`
		}
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, d := range st.Pending {
			if d.Key == "notice/report/"+strconv.FormatInt(userID, 10) {
				out = append(out, d.Text)
			}
		}
		return out
	}
	// The notice goes out after the answer: it waits for the alerts' round.
	waitNotice := func(userID int64) []string {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if out := notices(userID); len(out) > 0 || time.Now().After(deadline) {
				return out
			}
		}
	}

	if resp, _ := h.do(http.MethodPost, "/"+subPath+"/"+u.SubToken+"/app/report", map[string]string{"text": "down"}, map[string]string{"User-Agent": "curl/8"}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a report without the app's header: %d", resp.StatusCode)
	}
	logs := strings.Join([]string{
		"GET https://vpn.example.com/" + subPath + "/" + u.SubToken + " 200",
		"proxy DE vless://" + phone.Uuid + "@203.0.113.5:443?security=reality",
		"trojan " + own.Secret + " / " + phone.Secret + " / " + own.Uuid,
		"password: hunter2hunter2",
		"X-Hwid: " + hwid,
		"dial tcp 203.0.113.5:443: i/o timeout",
	}, "\n")
	id := report(u, "Не подключается с утра\nвторая строка "+u.SubToken, logs, app)
	row, err := h.st.Q.GetAppReport(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	kept := row.Text + "\n" + row.Logs
	for _, secret := range []string{u.SubToken, own.Uuid, own.Secret, phone.Uuid, phone.Secret, "hunter2hunter2", hwid} {
		if strings.Contains(kept, secret) {
			t.Errorf("%q is kept:\n%s", secret, kept)
		}
	}
	if !strings.Contains(row.Logs, "dial tcp 203.0.113.5:443: i/o timeout") || !strings.Contains(row.Logs, "@203.0.113.5:443?security=reality") {
		t.Errorf("too much is gone:\n%s", row.Logs)
	}
	if row.DeviceID != (sql.NullInt64{Int64: bound.ID, Valid: true}) || row.UserID != u.ID || row.App != "mikan/1.5.0" || row.Agent != "mihomo/1.19.32 Mikan/1.5.0" ||
		row.Os != "Android" || row.OsVersion != "15" || row.Model != "Pixel 8" || row.Ip != "127.0.0.1" || row.At != h.now.Unix() || row.LogsCut || row.SeenAt.Valid {
		t.Errorf("the row: %+v", row)
	}

	told := waitNotice(u.ID)
	if len(told) != 1 {
		t.Fatalf("notices of the report: %q", told)
	}
	if want := "🆘 <b>Сообщение о проблеме</b>\nIvan · mikan/1.5.0\nНе подключается с утра\nПрочитать: Клиенты, Ivan, Сообщения о проблемах."; told[0] != want {
		t.Errorf("the notice:\n%s\nwant\n%s", told[0], want)
	}
	// While it waits a second report adds none; another subscription's has a notice of its own.
	report(u, "still down", "", app)
	other := subscription("Anna")
	if _, err := h.st.DB.ExecContext(ctx, "UPDATE users SET name = '' WHERE id = $1", other.ID); err != nil {
		t.Fatal(err)
	}
	report(other, "", "core: dial failed", app)
	if told := waitNotice(other.ID); len(told) != 1 || !strings.Contains(told[0], "#"+strconv.FormatInt(other.ID, 10)+" · mikan/1.5.0\nПрочитать") {
		t.Errorf("a report without words of a subscription without a name: %q", told)
	}
	if told := notices(u.ID); len(told) != 1 {
		t.Errorf("one notice of a subscription waits at a time: %q", told)
	}

	// With the switch off the admin is not told.
	if err := settings.Set(ctx, set, settings.KeyAppReportNotify, false); err != nil {
		t.Fatal(err)
	}
	quiet := subscription("Olga")
	report(quiet, "down", "", app)
	if told := notices(quiet.ID); len(told) != 0 {
		t.Errorf("told with the switch off: %q", told)
	}
}

// The housekeeping forgets the reports older than their retention, and every one of them once
// the admin turns reports off.
func TestAppReportsPruned(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	tariffs, err := h.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, err := h.p.users.Create(ctx, domain.CreateInput{Name: "Ivan", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour
	for _, age := range []time.Duration{31 * day, 29 * day, 8 * day, time.Minute} {
		if _, err := h.st.Q.AddAppReport(ctx, db.AddAppReportParams{UserID: u.ID, At: h.now.Add(-age).Unix(), App: "mikan/1.5.0", Text: "down"}); err != nil {
			t.Fatal(err)
		}
	}
	left := func() int64 {
		t.Helper()
		n, err := h.st.Q.CountAppReportsSince(ctx, db.CountAppReportsSinceParams{UserID: u.ID, At: 0})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	set := settings.New(h.st.Q)
	for _, c := range []struct {
		days any // nil: never set
		left int64
	}{{nil, 3}, {7, 1}, {0, 0}} {
		if c.days != nil {
			if err := settings.Set(ctx, set, settings.KeyAppReportDays, c.days); err != nil {
				t.Fatal(err)
			}
		}
		h.p.maintain(ctx)
		if n := left(); n != c.left {
			t.Errorf("kept %v days: %d reports left, want %d", c.days, n, c.left)
		}
	}
}
