package subsrc

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"mikan/internal/panel/auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/sub/apps"
)

// reportHwid is the bound phone's id the reports of reportEnv come from.
const reportHwid = "phone-0123456789"

// reportEnv is a subscription with a slot of its own and a bound phone, behind the endpoints of
// the apps. days is the retention the panel's config says; notices are what the admin was told.
type reportEnv struct {
	t       *testing.T
	st      *store.Store
	h       *Handler
	u       db.User
	device  db.BoundDevice
	keys    []string // the uuid and the secret of the subscription's slot, then of the phone's
	now     time.Time
	days    int
	notices []db.AppReport
}

func newReportEnv(t *testing.T) *reportEnv {
	t.Helper()
	ctx := context.Background()
	e := &reportEnv{t: t, st: openStore(t), now: time.Unix(1_800_000_000, 0), days: DefaultReportDays}
	e.u = newUser(t, e.st, 7)
	slot := func(name, uuid, secret string) int64 {
		var id int64
		if err := e.st.DB.QueryRowContext(ctx, "INSERT INTO slots (name, uuid, secret, state, created_at) VALUES ($1, $2, $3, 'assigned', 1) RETURNING id",
			name, uuid, secret).Scan(&id); err != nil {
			t.Fatal(err)
		}
		e.keys = append(e.keys, uuid, secret)
		return id
	}
	own := slot("s000001", "0f2e4c6a-1b3d-4e5f-8a9b-0c1d2e3f4a5b", "OwnSecretOwnSecretOwnSecret01234")
	if err := e.st.Q.SetUserSlot(ctx, db.SetUserSlotParams{SlotID: sql.NullInt64{Int64: own, Valid: true}, UpdatedAt: 1, ID: e.u.ID}); err != nil {
		t.Fatal(err)
	}
	phone := slot("s000002", "9a8b7c6d-5e4f-4a3b-9c2d-1e0f9a8b7c6d", "PhoneSecretPhoneSecretPhone01234")
	var err error
	if e.device, err = e.st.Q.CreateBoundDevice(ctx, db.CreateBoundDeviceParams{UserID: e.u.ID, Hwid: reportHwid, SlotID: phone, Os: "Android", CreatedAt: 1, LastSeen: 1}); err != nil {
		t.Fatal(err)
	}
	e.h = NewHandler(e.st, func(context.Context) (Config, error) { return Config{ReportDays: e.days}, nil }, nil, func() time.Time { return e.now }, nil, false)
	e.h.SetReportNotice(func(_ context.Context, _ db.User, r db.AppReport) { e.notices = append(e.notices, r) })
	return e
}

// request is a report of the subscription as MikanApp on the phone sends it; hdr sets more
// headers or replaces them, "" drops one.
func (e *reportEnv) request(body string, hdr map[string]string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/"+e.u.SubToken+"/app/report", strings.NewReader(body))
	for k, v := range map[string]string{"Content-Type": "application/json", apps.OwnHeader: "mikan/1.5.0", "X-Hwid": reportHwid,
		"User-Agent": "mihomo/1.19.32 Mikan/1.5.0", "X-Device-Os": "Android", "X-Ver-Os": "15", "X-Device-Model": "Pixel 8"} {
		req.Header.Set(k, v)
	}
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	return req
}

func (e *reportEnv) send(body string, hdr map[string]string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, e.request(body, hdr))
	return rec
}

// stored is the report the answer rec names.
func (e *reportEnv) stored(rec *httptest.ResponseRecorder) db.GetAppReportRow {
	e.t.Helper()
	var out struct {
		ID int64 `json:"id"`
	}
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.ID == 0 {
		e.t.Fatalf("a report: %d %s", rec.Code, rec.Body)
	}
	row, err := e.st.Q.GetAppReport(context.Background(), out.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return row
}

func reportBody(text, logs string) string {
	raw, _ := json.Marshal(map[string]string{"text": text, "logs": logs})
	return string(raw)
}

// A report is kept cleaned of the subscription's token and keys, the device's id and whatever
// looks like a key, with the device it came from and the app's headers; the admin is told of
// the row as kept, and the end of the request does not cancel the telling.
func TestAppReportKeepsItCleaned(t *testing.T) {
	e := newReportEnv(t)
	token := e.u.SubToken
	logs := strings.Join([]string{
		"fetch https://vpn.example.com/s3cr3t/" + token + " 200",
		"proxy DE uuid " + e.keys[0] + " secret " + e.keys[1],
		"phone keys " + e.keys[2] + " / " + e.keys[3],
		"another 2F1B9F0E-1111-4222-8333-444455556666",
		"    password: hunter2hunter2",
		`{"uuid":"not-a-uuid-at-all","name":"DE"}`,
		"GET /api?token=abcdefabcdef&page=2",
		"Authorization: Bearer abcdefghijkl",
		"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n-----END PRIVATE KEY-----",
		"device " + reportHwid + " asks",
		"import https://other.example.com/sub/ZyXwVuTsRqPoNmLkJiHgFeDc",
		"dial tcp 203.0.113.5:443: i/o timeout",
	}, "\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.h.SetReportNotice(func(ctx context.Context, _ db.User, r db.AppReport) {
		cancel() // the request is over by the time the notice goes out
		if ctx.Err() != nil {
			t.Error("the request's end cancels the notice")
		}
		e.notices = append(e.notices, r)
	})
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, e.request(reportBody("  VPN is down since morning, my link ends "+token+"  ", logs), nil).WithContext(ctx))
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Content-Type") != "application/json" {
		t.Errorf("headers: %v", rec.Header())
	}
	row := e.stored(rec)
	kept := row.Text + "\n" + row.Logs
	for _, secret := range append([]string{token, "2F1B9F0E-1111-4222-8333-444455556666", "hunter2hunter2", "not-a-uuid-at-all", "abcdefabcdef", "abcdefghijkl",
		"MIIEvQ", reportHwid, "ZyXwVuTsRqPoNmLkJiHgFeDc"}, e.keys...) {
		if strings.Contains(kept, secret) {
			t.Errorf("%q is kept:\n%s", secret, kept)
		}
	}
	for _, line := range []string{"dial tcp 203.0.113.5:443: i/o timeout", "GET /api?token=•••&page=2", `{"uuid":"•••","name":"DE"}`, "https://other.example.com/sub/•••"} {
		if !strings.Contains(row.Logs, line) {
			t.Errorf("%q is lost:\n%s", line, row.Logs)
		}
	}
	want := db.GetAppReportRow{ID: row.ID, UserID: e.u.ID, DeviceID: sql.NullInt64{Int64: e.device.ID, Valid: true}, At: e.now.Unix(), App: "mikan/1.5.0",
		Agent: "mihomo/1.19.32 Mikan/1.5.0", Ip: "192.0.2.1", Os: "Android", OsVersion: "15", Model: "Pixel 8", Text: "VPN is down since morning, my link ends •••",
		Logs: row.Logs}
	if row != want {
		t.Errorf("the row:\n%+v\nwant\n%+v", row, want)
	}
	if len(e.notices) != 1 {
		t.Fatalf("notices: %d", len(e.notices))
	}
	if n := e.notices[0]; n.ID != row.ID || n.UserID != e.u.ID || n.Text != row.Text || n.Logs != row.Logs || n.DeviceID != row.DeviceID || n.App != row.App || n.At != row.At {
		t.Errorf("the notice is not of the row kept: %+v", n)
	}
}

// A report names its device only by an id bound to the subscription: none sent, one binding
// would not take, or one of no device of it, is no device.
func TestAppReportWithoutItsDevice(t *testing.T) {
	e := newReportEnv(t)
	for _, hwid := range []string{"", "phone", "tablet-0123456789"} {
		row := e.stored(e.send(reportBody("down", ""), map[string]string{"X-Hwid": hwid}))
		if row.DeviceID.Valid {
			t.Errorf("X-Hwid %q: device %d", hwid, row.DeviceID.Int64)
		}
	}
}

// What is not a report is refused before anything is kept or anyone told: reports off, a body
// that is not JSON or too large, nothing in it. A request that is no app's is the ordinary 404.
func TestAppReportRefusals(t *testing.T) {
	e := newReportEnv(t)
	code := func(rec *httptest.ResponseRecorder) string {
		var out struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.Code
	}
	e.days = 0
	if rec := e.send(reportBody("down", ""), nil); rec.Code != http.StatusForbidden || code(rec) != "reports_off" {
		t.Errorf("reports off: %d %s", rec.Code, rec.Body)
	}
	e.days = DefaultReportDays
	for _, c := range []struct {
		name   string
		body   string
		hdr    map[string]string
		status int
		code   string
	}{
		{"not JSON's type", reportBody("down", ""), map[string]string{"Content-Type": "text/plain"}, http.StatusBadRequest, "bad_request"},
		{"no type", reportBody("down", ""), map[string]string{"Content-Type": ""}, http.StatusBadRequest, "bad_request"},
		{"not JSON", "text=down", nil, http.StatusBadRequest, "bad_request"},
		{"text not a string", `{"text": 5}`, nil, http.StatusBadRequest, "bad_request"},
		{"too large", reportBody("down", strings.Repeat("a", maxReportBody)), nil, http.StatusRequestEntityTooLarge, "too_large"},
		{"empty", reportBody("  \n", "\n\t "), nil, http.StatusUnprocessableEntity, "report_empty"},
		{"nothing but control characters", reportBody("\x00\x01", "\x1b"), nil, http.StatusUnprocessableEntity, "report_empty"},
		{"no fields", `{}`, nil, http.StatusUnprocessableEntity, "report_empty"},
	} {
		if rec := e.send(c.body, c.hdr); rec.Code != c.status || code(rec) != c.code {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	for name, hdr := range map[string]map[string]string{"no app": {apps.OwnHeader: ""}, "a browser's app": {apps.OwnHeader: "chrome/120"},
		"from another site": {"Sec-Fetch-Site": "cross-site"}} {
		if rec := e.send(reportBody("down", ""), hdr); rec.Code != http.StatusNotFound || code(rec) != "" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+e.u.SubToken+"/app/report", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET report: %d", rec.Code)
	}
	n, err := e.st.Q.CountAppReportsSince(context.Background(), db.CountAppReportsSinceParams{UserID: e.u.ID, At: 0})
	if err != nil || n != 0 || len(e.notices) != 0 {
		t.Fatalf("refused reports are kept: %d %v, %d notices", n, err, len(e.notices))
	}
}

// A subscription sends three reports an hour and ten a day, its devices together; past either
// it is told to come back when the window has surely moved on.
func TestAppReportLimits(t *testing.T) {
	e := newReportEnv(t)
	start := e.now
	send := func() *httptest.ResponseRecorder { return e.send(reportBody("down", ""), nil) }
	later := func(rec *httptest.ResponseRecorder, wait int) {
		t.Helper()
		var out struct {
			Code       string `json:"code"`
			RetryAfter int    `json:"retry_after"`
		}
		if rec.Code != http.StatusTooManyRequests || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Code != "report_later" || out.RetryAfter != wait ||
			rec.Header().Get("Retry-After") != fmt.Sprint(wait) {
			t.Fatalf("past the limit: %d %s %v", rec.Code, rec.Body, rec.Header())
		}
	}
	for i := range reportsPerHour {
		e.now = start.Add(time.Duration(i) * time.Minute)
		e.stored(send())
	}
	e.now = start.Add(reportsPerHour * time.Minute)
	later(send(), 3600)
	// Another device of the subscription counts with the first.
	later(e.send(reportBody("down", ""), map[string]string{"X-Hwid": "tablet-0123456789"}), 3600)
	e.now = start.Add(time.Hour + reportsPerHour*time.Minute)
	e.stored(send())
	// Every 25 minutes the hour holds two at most: the day's limit is what stops them.
	for sent := reportsPerHour + 1; sent < reportsPerDay; sent++ {
		e.now = e.now.Add(25 * time.Minute)
		e.stored(send())
	}
	e.now = e.now.Add(25 * time.Minute)
	later(send(), 86400)
	if len(e.notices) != reportsPerDay {
		t.Errorf("notices: %d, want one per report kept", len(e.notices))
	}
}

// Reports a subscription sends at once pass its limits no more than one after another would: the
// count and the keeping hold the subscription's lock together.
func TestAppReportLimitsHoldTogether(t *testing.T) {
	e := newReportEnv(t)
	const sent = 20
	// Past the gates of the panel's memory, which hold a flood back before the database does.
	e.h.ownApps.reportTries = auth.NewLimiter(sent+1, time.Hour, time.Hour, time.Hour)
	e.h.ownApps.reportSlots = make(chan struct{}, sent)
	e.h.SetReportNotice(func(context.Context, db.User, db.AppReport) {})
	codes := make(chan int, sent)
	var wg sync.WaitGroup
	for range sent {
		wg.Go(func() { codes <- e.send(reportBody("down", "core: dial failed"), nil).Code })
	}
	wg.Wait()
	close(codes)
	kept := 0
	for code := range codes {
		switch code {
		case http.StatusCreated:
			kept++
		case http.StatusTooManyRequests:
		default:
			t.Errorf("a report sent with the others: %d", code)
		}
	}
	n, err := e.st.Q.CountAppReportsSince(context.Background(), db.CountAppReportsSinceParams{UserID: e.u.ID, At: 0})
	if err != nil || kept != reportsPerHour || n != reportsPerHour {
		t.Fatalf("%d sent at once: %d answered kept, %d kept %v; the limit is %d", sent, kept, n, err, reportsPerHour)
	}
}

// reportBodyRead is a report's body that tells whether it was read.
type reportBodyRead struct {
	r    io.Reader
	read *bool
}

func (b reportBodyRead) Read(p []byte) (int, error) {
	*b.read = true
	return b.r.Read(p)
}

// A flood is turned away before its body is read: while reportsAtOnce reports are worked on,
// whoever sent them, and past reportTriesPerHour tries of a subscription in an hour, kept or not.
func TestAppReportTurns(t *testing.T) {
	e := newReportEnv(t)
	send := func() (*httptest.ResponseRecorder, bool) {
		read := false
		req := e.request("", nil)
		req.Body = io.NopCloser(reportBodyRead{r: strings.NewReader(reportBody("down", "")), read: &read})
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec, read
	}
	later := func(rec *httptest.ResponseRecorder) int {
		t.Helper()
		var out struct {
			Code       string `json:"code"`
			RetryAfter int    `json:"retry_after"`
		}
		if rec.Code != http.StatusTooManyRequests || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Code != "report_later" ||
			rec.Header().Get("Retry-After") != fmt.Sprint(out.RetryAfter) {
			t.Fatalf("turned away: %d %s %v", rec.Code, rec.Body, rec.Header())
		}
		return out.RetryAfter
	}

	for range reportsAtOnce {
		e.h.ownApps.reportSlots <- struct{}{}
	}
	if rec, read := send(); later(rec) != reportBusyWait || read {
		t.Fatalf("while %d reports are worked on: %s, body read %v", reportsAtOnce, rec.Body, read)
	}
	for range reportsAtOnce {
		<-e.h.ownApps.reportSlots
	}
	for try := 2; try <= reportTriesPerHour; try++ {
		rec, read := send()
		if !read || rec.Code != http.StatusCreated && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("try %d: %d %s, body read %v", try, rec.Code, rec.Body, read)
		}
	}
	if rec, read := send(); later(rec) <= 0 || later(rec) > 3600 || read {
		t.Fatalf("try %d in an hour: %s, body read %v", reportTriesPerHour+1, rec.Body, read)
	}
	if len(e.h.ownApps.reportSlots) != 0 {
		t.Fatalf("places left taken: %d", len(e.h.ownApps.reportSlots))
	}
}

// A subscription keeps its newest reportsKept reports: a new one takes the place of the oldest,
// another subscription's stay.
func TestAppReportsKeptPerSubscription(t *testing.T) {
	e := newReportEnv(t)
	ctx := context.Background()
	other := newUser(t, e.st, 8)
	add := func(u db.User, at time.Time) int64 {
		t.Helper()
		id, err := e.st.Q.AddAppReport(ctx, db.AddAppReportParams{UserID: u.ID, At: at.Unix(), App: "mikan/1.5.0", Text: "down"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	var older []int64 // the oldest first
	for i := range reportsKept {
		older = append(older, add(e.u, e.now.Add(-7*24*time.Hour+time.Duration(i)*time.Hour)))
	}
	add(other, e.now.Add(-30*24*time.Hour))
	newest := e.stored(e.send(reportBody("down", ""), nil))
	list, err := e.st.Q.ListAppReports(ctx, db.ListAppReportsParams{UserID: e.u.ID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var kept []int64
	for _, r := range list {
		kept = append(kept, r.ID)
	}
	want := []int64{newest.ID}
	for i := len(older) - 1; i >= 1; i-- {
		want = append(want, older[i])
	}
	if !slices.Equal(kept, want) {
		t.Errorf("kept %v, want %v", kept, want)
	}
	if n, err := e.st.Q.CountAppReportsSince(ctx, db.CountAppReportsSinceParams{UserID: other.ID, At: 0}); err != nil || n != 1 {
		t.Errorf("another subscription's: %d %v", n, err)
	}
}

// All the reports together keep their words and logs within a size: past it the oldest go,
// whoever sent them.
func TestAppReportsPrunedToTheirSize(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	a, b := newUser(t, st, 1), newUser(t, st, 2)
	add := func(u db.User, at int64, logs string) int64 {
		t.Helper()
		id, err := st.Q.AddAppReport(ctx, db.AddAppReportParams{UserID: u.ID, At: at, App: "mikan/1.5.0", Text: "down", Logs: logs})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	add(a, 100, strings.Repeat("x", 600))
	middle := add(b, 200, strings.Repeat("y", 300))
	newest := add(a, 300, strings.Repeat("z", 300))
	// 304 bytes each for the two newest: 608 within 700, the oldest past it.
	for _, want := range []int64{1, 0} {
		if n, err := st.Q.PruneAppReportsOver(ctx, 700); err != nil || n != want {
			t.Fatalf("pruned %d %v, want %d", n, err, want)
		}
	}
	for _, id := range []int64{middle, newest} {
		if _, err := st.Q.GetAppReport(ctx, id); err != nil {
			t.Errorf("report %d: %v", id, err)
		}
	}
}

// Past their bounds the words keep their first maxReportText letters, the logs their end from a
// line's start, each header its first maxReportField letters, made text.
func TestAppReportCuts(t *testing.T) {
	e := newReportEnv(t)
	var logs strings.Builder
	for i := 0; logs.Len() < maxReportLogs+10_000; i++ {
		fmt.Fprintf(&logs, "line %06d of the core\n", i)
	}
	row := e.stored(e.send(reportBody(strings.Repeat("я", maxReportText+500), logs.String()),
		map[string]string{"User-Agent": strings.Repeat("ü", maxReportField+44), "X-Device-Model": "Pixel \xff 8"}))
	if n := utf8.RuneCountInString(row.Text); n != maxReportText {
		t.Errorf("the words: %d letters", n)
	}
	if !row.LogsCut || len(row.Logs) > maxReportLogs || !strings.HasPrefix(row.Logs, "line ") || !strings.HasSuffix(logs.String(), row.Logs) {
		t.Errorf("the logs: cut %v, %d bytes, start %q", row.LogsCut, len(row.Logs), row.Logs[:20])
	}
	if n := utf8.RuneCountInString(row.Agent); n != maxReportField || row.Model != "Pixel � 8" {
		t.Errorf("the headers: %d letters, model %q", n, row.Model)
	}
}
