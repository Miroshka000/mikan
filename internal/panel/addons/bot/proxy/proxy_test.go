package proxy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/links"
	"mikan/internal/panel/addons/bot/proxy"
	"mikan/internal/panel/addons/bot/values"
	"mikan/internal/panel/store/db"
	"mikan/internal/tgtext"
)

const (
	base  = "https://vpn.example:2096/sub"
	owner = int64(500) // has subscriptions 7, the current one, and 8
	bot   = "https://t.me/service_bot"
	iid   = "ins_1"

	jsonBody = "application/json"
	formBody = "application/x-www-form-urlencoded"
)

func token(id string) string { return strings.Repeat("t", 24-len(id)) + id }

// page is an address panel lets in, with nothing in it programs read in two ways.
var page = regexp.MustCompile(`^https://(?:ok|OK)\.example(?:/[A-Za-z0-9./?=_%-]*(?:#[a-z]*)?)?$`)

// panel stands for the policy of links and for what the values are read from. It lets in the pages of
// ok.example, the recipient and, for the answer to a press, the bot.
type panel struct{}

func (panel) Check(_ context.Context, raw string, use links.Use) (string, error) {
	switch {
	case use == links.UseCallback:
		if raw == bot {
			return raw, nil
		}
	case raw == "ok.example", raw == "tg://user?id=500":
		return raw, nil
	case page.MatchString(raw):
		return "https://ok.example" + raw[len("https://ok.example"):], nil
	}
	return "", &links.Denied{Host: "evil.example"}
}

func (p panel) CheckLink(ctx context.Context, l tgtext.Link) (string, error) {
	return p.Check(ctx, l.URL, links.UseLink)
}

func (panel) ListPlaceholderSubscriptions(_ context.Context, tgID int64) ([]db.ListPlaceholderSubscriptionsRow, error) {
	if tgID != owner {
		return nil, nil
	}
	return []db.ListPlaceholderSubscriptionsRow{{ID: 7, SubToken: token("7")}, {ID: 8, SubToken: token("8")}}, nil
}

func (panel) HappLinks(_ context.Context, tokens []string) (map[string]string, error) {
	out := map[string]string{}
	for _, t := range tokens {
		out[t] = "happ://crypt5/" + t
	}
	return out, nil
}

func (panel) ImportAddress(_ context.Context, token string, _ int64, app string) (string, []string, error) {
	return base + "/" + token + "?import=" + app, nil, nil
}

func checks() proxy.Checks {
	return proxy.Checks{
		Links: func(context.Context, links.Chat) (proxy.Policy, error) { return panel{}, nil },
		Values: &values.Resolver{
			Subscriptions: panel{}, Links: panel{},
			SubBase: func(context.Context) string { return base },
			MiniApp: func(context.Context) string { return base + "/tg" },
		},
	}
}

func parser(t testing.TB) *proxy.Parser {
	t.Helper()
	p, err := proxy.NewParser(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func post(contentType, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "http://panel/bot1:mbt_x/method", strings.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	return r
}

// sent is what Telegram gets of a call: its parameters as a form has them, and its files.
type sent struct {
	*proxy.Outgoing
	fields map[string]string
	files  map[string]file
}

type file struct{ name, contentType, content string }

func send(t testing.TB, p *proxy.Parser, method string, r *http.Request) (sent, error) {
	t.Helper()
	call, err := p.Parse(iid, method, r)
	if err != nil {
		return sent{}, err
	}
	defer func() {
		if err := call.Close(); err != nil {
			t.Error(err)
		}
	}()
	out, err := call.Check(context.Background(), checks())
	if err != nil {
		return sent{}, err
	}
	return read(t, out), nil
}

func read(t testing.TB, out *proxy.Outgoing) sent {
	t.Helper()
	body, err := io.ReadAll(out.Body.Reader())
	if err != nil || int64(len(body)) != out.Body.Size() {
		t.Fatalf("read %d bytes of %d: %v", len(body), out.Body.Size(), err)
	}
	s := sent{Outgoing: out, fields: map[string]string{}, files: map[string]file{}}
	contentType, params, err := mime.ParseMediaType(out.ContentType)
	if err != nil {
		t.Fatal(err)
	}
	if contentType == jsonBody {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			t.Fatal(err)
		}
		for name, raw := range fields {
			var text string
			if json.Unmarshal(raw, &text) != nil {
				text = string(raw)
			}
			s.fields[name] = text
		}
		return s
	}
	parts := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	for {
		part, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			return s
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(part)
		if err != nil {
			t.Fatal(err)
		}
		if part.FileName() == "" {
			s.fields[part.FormName()] = string(content)
			continue
		}
		s.files[part.FormName()] = file{part.FileName(), part.Header.Get("Content-Type"), string(content)}
	}
}

// refused checks that err is a refusal with text in its hint; code is "" for one in Telegram's words.
func refused(t *testing.T, name string, err error, status int, code addonauth.Code, text string) {
	t.Helper()
	var r *proxy.Refusal
	if !errors.As(err, &r) || r.Status != status || r.Code != code || !strings.Contains(r.Hint, text) {
		t.Errorf("%s: %v, want %d %s %q", name, err, status, code, text)
	}
}

// One request reads the same however it came, and Telegram gets it written anew.
func TestEveryFormOfARequest(t *testing.T) {
	p := parser(t)
	markup := `{"inline_keyboard":[[{"text":"a","callback_data":"x"}]]}`
	form := url.Values{"chat_id": {"500"}, "text": {"<b>hi</b>"}, "parse_mode": {"html"}, "protect_content": {"True"}, "reply_markup": {markup}}.Encode()
	var multi bytes.Buffer
	w := multipart.NewWriter(&multi)
	for name, value := range map[string]string{"chat_id": "500", "text": "<b>hi</b>", "parse_mode": "HTML", "protect_content": "1", "reply_markup": markup} {
		_ = w.WriteField(name, value)
	}
	_ = w.Close()
	inAddress := httptest.NewRequest(http.MethodGet, "http://panel/bot1:mbt_x/sendMessage?"+form, nil)
	for name, r := range map[string]*http.Request{
		"JSON":         post(jsonBody, `{"chat_id":500,"text":"<b>hi</b>","parse_mode":"HTML","protect_content":true,"reply_markup":`+markup+`,"entities":null}`),
		"JSON in JSON": post(jsonBody, `{"chat_id":"500","text":"<b>hi</b>","parse_mode":"HTML","protect_content":true,"reply_markup":`+string(must(json.Marshal(markup)))+`}`),
		"a form":       post(formBody, form),
		"multipart":    post(w.FormDataContentType(), multi.String()),
		"the address":  inAddress,
		"the address and body": func() *http.Request {
			r := post(jsonBody, `{"chat_id":500}`)
			r.URL.RawQuery = strings.Replace(form, "chat_id=500&", "", 1)
			return r
		}(),
	} {
		got, err := send(t, p, "sendMessage", r)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		want := map[string]string{
			"chat_id": "500", "text": "hi", "entities": `[{"type":"bold","offset":0,"length":2}]`, "protect_content": "true",
			"reply_markup": markupOf(t, markup),
		}
		got.fields["reply_markup"] = markupOf(t, got.fields["reply_markup"])
		if len(got.fields) != len(want) {
			t.Errorf("%s: %v", name, got.fields)
		}
		for field, value := range want {
			if got.fields[field] != value {
				t.Errorf("%s: %s = %s, want %s", name, field, got.fields[field], value)
			}
		}
		if got.Chat != 500 || got.Makes != 1 {
			t.Errorf("%s: %+v", name, got.Target)
		}
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// markupOf writes JSON one way.
func markupOf(t *testing.T, raw string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("%q: %v", raw, err)
	}
	return string(must(json.Marshal(v)))
}

// A parameter given twice is refused: the checks would see one, Telegram might take the other.
func TestParamsGivenTwice(t *testing.T) {
	p := parser(t)
	evil := `{"inline_keyboard":[[{"text":"a","web_app":{"url":"https://evil.example"}}]]}`
	safe := `{"inline_keyboard":[[{"text":"a","callback_data":"x"}]]}`
	var multi bytes.Buffer
	w := multipart.NewWriter(&multi)
	_ = w.WriteField("chat_id", "500")
	_ = w.WriteField("reply_markup", safe)
	_ = w.WriteField("reply_markup", evil)
	_ = w.Close()
	var file bytes.Buffer
	fw := multipart.NewWriter(&file)
	_ = fw.WriteField("photo", "AgAC")
	part, _ := fw.CreateFormFile("photo", "a.png")
	_, _ = part.Write([]byte("png"))
	_ = fw.Close()
	both := post(jsonBody, `{"chat_id":500,"reply_markup":`+evil+`}`)
	both.URL.RawQuery = "reply_markup=" + url.QueryEscape(safe)
	for name, c := range map[string]struct {
		r    *http.Request
		text string
	}{
		"a form":            {post(formBody, "chat_id=500&reply_markup="+url.QueryEscape(safe)+"&reply_markup="+url.QueryEscape(evil)), "given twice"},
		"JSON":              {post(jsonBody, `{"chat_id":500,"reply_markup":`+safe+`,"reply_markup":`+evil+`}`), "repeated"},
		"JSON, deeper":      {post(jsonBody, `{"chat_id":500,"reply_markup":{"inline_keyboard":[[{"text":"a","text":"b"}]]}}`), "repeated"},
		"JSON in a form":    {post(formBody, "chat_id=500&reply_markup="+url.QueryEscape(`{"inline_keyboard":[],"inline_keyboard":[]}`)), "repeated"},
		"multipart":         {post(w.FormDataContentType(), multi.String()), "given twice"},
		"a file and a word": {post(fw.FormDataContentType(), file.String()), "given twice"},
		"address and body":  {both, "given twice"},
	} {
		_, err := send(t, p, "sendMessage", c.r)
		refused(t, name, err, http.StatusBadRequest, "", c.text)
	}
}

func TestBodiesOutOfBounds(t *testing.T) {
	p := parser(t)
	var cut bytes.Buffer
	w := multipart.NewWriter(&cut)
	_ = w.WriteField("chat_id", "500")
	var fields bytes.Buffer
	fw := multipart.NewWriter(&fields)
	_ = fw.WriteField("text", strings.Repeat("a", 1<<20+1))
	_ = fw.Close()
	var many bytes.Buffer
	mw := multipart.NewWriter(&many)
	for i := range 101 {
		_ = mw.WriteField(strings.Repeat("a", i+1), "")
	}
	_ = mw.Close()
	deep := func(levels int) string { return strings.Repeat("[", levels) + strings.Repeat("]", levels) }
	for name, c := range map[string]struct {
		r      *http.Request
		status int
		text   string
	}{
		"JSON over 1 MiB":        {post(jsonBody, `{"text":"`+strings.Repeat("a", 1<<20)+`"}`), 413, "Request Entity Too Large"},
		"multipart over 1 MiB":   {post(fw.FormDataContentType(), fields.String()), 413, "Request Entity Too Large"},
		"a file over the limit":  {upload(t, map[string]string{"chat_id": "500"}, map[string]string{"photo": strings.Repeat("a", 52<<20)}), 413, "Request Entity Too Large"},
		"JSON of 33 levels":      {post(jsonBody, `{"a":`+deep(32)+`}`), 400, "nested deeper"},
		"33 levels in a form":    {post(formBody, "chat_id=500&reply_markup="+url.QueryEscape(deep(33))), 400, "nested deeper"},
		"JSON cut short":         {post(jsonBody, `{"chat_id":500`), 400, "cannot be read"},
		"no object":              {post(jsonBody, `[1]`), 400, "not a JSON object"},
		"multipart cut short":    {post(w.FormDataContentType(), cut.String()), 400, "cannot be read"},
		"multipart, no boundary": {post("multipart/form-data", "x"), 400, "no boundary"},
		"too many parts":         {post(mw.FormDataContentType(), many.String()), 400, "parts"},
		"another content type":   {post("text/plain", "chat_id=500"), 400, "content type"},
	} {
		_, err := send(t, p, "sendMessage", c.r)
		refused(t, name, err, c.status, "", c.text)
	}
}

// upload is a multipart request: each file is in a part of its own, named as the key says.
func upload(t testing.TB, fields, files map[string]string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for name, value := range fields {
		_ = w.WriteField(name, value)
	}
	for name, content := range files {
		part, err := w.CreateFormFile(name, `C:\Users\anna\`+name+".png")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte(content))
	}
	_ = w.Close()
	return post(w.FormDataContentType(), body.String())
}

func TestFiles(t *testing.T) {
	p := parser(t)
	got, err := send(t, p, "sendPhoto", upload(t, map[string]string{"chat_id": "500"}, map[string]string{"photo": "one"}))
	if err != nil {
		t.Fatal(err)
	}
	if want := (file{"photo.png", "application/octet-stream", "one"}); got.fields["photo"] != "attach://f0" || got.files["f0"] != want || len(got.files) != 1 {
		t.Errorf("a part named as the parameter: %v %v", got.fields, got.files)
	}

	r := upload(t, map[string]string{"chat_id": "500"}, map[string]string{"document": "one"})
	raw := string(must(io.ReadAll(r.Body)))
	got, err = send(t, p, "sendDocument", post(r.Header.Get("Content-Type"), strings.Replace(raw, "document.png", "a\u202egnp.exe", 1)))
	if err != nil || got.files["f0"].name != "agnp.exe" {
		t.Errorf("a name that turns its end around: %v %v", got.files, err)
	}

	album := `[{"type":"video","media":"attach://a","thumbnail":"attach://b"},{"type":"photo","media":"attach://c"},{"type":"photo","media":"AgAC"}]`
	got, err = send(t, p, "sendMediaGroup", upload(t, map[string]string{"chat_id": "500", "media": album}, map[string]string{"a": "video", "b": "thumb", "c": "photo"}))
	if err != nil {
		t.Fatal(err)
	}
	var items []map[string]string
	if err := json.Unmarshal([]byte(got.fields["media"]), &items); err != nil {
		t.Fatal(err)
	}
	of := func(value string) string { return got.files[strings.TrimPrefix(value, "attach://")].content }
	if of(items[0]["media"]) != "video" || of(items[0]["thumbnail"]) != "thumb" || of(items[1]["media"]) != "photo" || items[2]["media"] != "AgAC" {
		t.Errorf("an album: %v %v", items, got.files)
	}
	if got.Makes != 3 || len(got.FileIDs) != 1 || got.FileIDs[0] != "AgAC" {
		t.Errorf("an album: %+v", got.Target)
	}

	for name, c := range map[string]struct {
		method        string
		fields, files map[string]string
	}{
		"a file in no parameter":        {"sendPhoto", map[string]string{"chat_id": "500", "photo": "AgAC"}, map[string]string{"x": "1"}},
		"a parameter without its file":  {"sendPhoto", map[string]string{"chat_id": "500", "photo": "attach://y"}, map[string]string{"x": "1"}},
		"a file for a text":             {"sendMessage", map[string]string{"chat_id": "500"}, map[string]string{"text": "1"}},
		"the id of a file as a preview": {"sendDocument", map[string]string{"chat_id": "500", "document": "AgAC", "thumbnail": "AgAC"}, map[string]string{}},
	} {
		_, err := send(t, p, c.method, upload(t, c.fields, c.files))
		refused(t, name, err, http.StatusForbidden, addonauth.CodeBotMethodDenied, "")
	}
}

// The files are on the disk while the call is in progress, and what a panel left there goes at its start.
func TestFilesOfACallGoWithIt(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/call-old", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := proxy.NewParser(dir)
	if err != nil {
		t.Fatal(err)
	}
	count := func() int {
		left, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(left)
	}
	if count() != 0 {
		t.Error("the folder is not empty at the start")
	}
	call, err := p.Parse(iid, "sendPhoto", upload(t, map[string]string{"chat_id": "500"}, map[string]string{"photo": "one"}))
	if err != nil {
		t.Fatal(err)
	}
	out, err := call.Check(context.Background(), checks())
	if err != nil {
		t.Fatal(err)
	}
	// Telegram asked to wait: the call is tried again with the same body.
	if first, second := read(t, out), read(t, out); first.files["f0"].content != "one" || second.files["f0"].content != "one" {
		t.Error("the body does not read twice")
	}
	if count() != 1 {
		t.Error("the files are not on the disk")
	}
	if err := call.Close(); err != nil || count() != 0 {
		t.Errorf("%d files left: %v", count(), err)
	}
	if _, err := p.Parse(iid, "sendPhoto", upload(t, map[string]string{"chat_id": "@x"}, map[string]string{"photo": "one"})); err == nil || count() != 0 {
		t.Errorf("%d files left of a refused call: %v", count(), err)
	}
}

// An installation has two calls with files at once, the third waits.
func TestCallsWithFilesWaitTheirTurn(t *testing.T) {
	p := parser(t)
	photo := func(ctx context.Context, iid string) (*proxy.Call, error) {
		return p.Parse(iid, "sendPhoto", upload(t, map[string]string{"chat_id": "500"}, map[string]string{"photo": "one"}).WithContext(ctx))
	}
	var calls []*proxy.Call
	for range 2 {
		call, err := photo(context.Background(), iid)
		if err != nil {
			t.Fatal(err)
		}
		calls = append(calls, call)
	}
	suspended := errors.New("suspended")
	ctx, stop := context.WithCancelCause(context.Background())
	stop(suspended)
	if _, err := photo(ctx, iid); !errors.Is(err, suspended) {
		t.Errorf("a third call: %v", err)
	}
	other, err := photo(context.Background(), "ins_2")
	if err != nil {
		t.Errorf("another installation: %v", err)
	}
	got := make(chan error, 1)
	go func() {
		call, err := photo(context.Background(), iid)
		if err == nil {
			err = call.Close()
		}
		got <- err
	}()
	if err := errors.Join(calls[0].Close(), <-got, calls[1].Close(), other.Close()); err != nil {
		t.Error(err)
	}
}

// Large calls are decoded one at a time, whatever form they come in: a MiB of JSON takes some fifty of
// memory. The turn is over once the call is made for Telegram, before it waits for its chat.
func TestLargeCallsWaitTheirTurn(t *testing.T) {
	p := parser(t)
	long := `{"inline_keyboard":[[{"text":"a","callback_data":"b"}]]` + strings.Repeat(" ", 17<<10) + "}"
	large := map[string]func() *http.Request{
		"JSON": func() *http.Request { return post(jsonBody, `{"chat_id":500,"text":"a","reply_markup":`+long+`}`) },
		"a form": func() *http.Request {
			return post("application/x-www-form-urlencoded", "chat_id=500&text=a&reply_markup="+url.QueryEscape(long))
		},
		"multipart": func() *http.Request {
			return upload(t, map[string]string{"chat_id": "500", "text": "a", "reply_markup": long}, nil)
		},
		"the address": func() *http.Request {
			r := post(jsonBody, "")
			r.URL.RawQuery = "chat_id=500&text=a&reply_markup=" + url.QueryEscape(long)
			return r
		},
	}
	for name, request := range large {
		first, err := p.Parse(iid, "sendMessage", request())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		suspended := errors.New("suspended")
		ctx, stop := context.WithTimeoutCause(context.Background(), 50*time.Millisecond, suspended)
		if beside, err := p.Parse(iid, "sendMessage", request().WithContext(ctx)); !errors.Is(err, suspended) {
			t.Errorf("%s: a second one beside it: %v", name, err)
			if beside != nil {
				_ = beside.Close()
			}
		}
		stop()
		short, err := p.Parse(iid, "sendMessage", post(jsonBody, `{"chat_id":500,"text":"hi"}`))
		if err != nil {
			t.Fatalf("%s: a short one beside it: %v", name, err)
		}
		if _, err := short.Check(context.Background(), checks()); err != nil {
			t.Errorf("%s: a short one beside it: %v", name, err)
		}
		if _, err := first.Check(context.Background(), checks()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		second, err := p.Parse(iid, "sendMessage", request())
		if err != nil {
			t.Fatalf("%s: after the first: %v", name, err)
		}
		if err := errors.Join(first.Close(), second.Close(), short.Close()); err != nil {
			t.Error(err)
		}
	}
	_, err := p.Parse(iid, "getUpdates", post(jsonBody, `{"timeout":1`+strings.Repeat(" ", 17<<10)+"}"))
	refused(t, "a large getUpdates", err, http.StatusRequestEntityTooLarge, "", "Request Entity Too Large")
}

func TestQRCode(t *testing.T) {
	p := parser(t)
	got, err := send(t, p, "sendPhoto", post(jsonBody, `{"chat_id":500,"photo":"{{mikan:sub_qr}}","caption":"{{mikan:sub_link:8}}"}`))
	if err != nil {
		t.Fatal(err)
	}
	picture := got.files[strings.TrimPrefix(got.fields["photo"], "attach://")]
	if picture.contentType != "image/png" || !strings.HasPrefix(picture.content, "\x89PNG") {
		t.Errorf("the picture is %q %q", picture.name, picture.contentType)
	}
	// The current subscription is named: its picture is known by it.
	if len(got.QR) != 1 || got.QR[0] != (proxy.Picture{User: 7}) {
		t.Errorf("QR = %v", got.QR)
	}
	if got.fields["caption"] != base+"/"+token("8") || len(got.Known) != 1 || got.Known[0].Placeholder != "{{mikan:sub_link:8}}" {
		t.Errorf("caption %q, known %v", got.fields["caption"], got.Known)
	}
	got, err = send(t, p, "sendMediaGroup", post(jsonBody, `{"chat_id":500,"media":[{"type":"photo","media":"AgAC"},{"type":"photo","media":"{{mikan:sub_qr:8}}"}]}`))
	if err != nil || len(got.QR) != 1 || got.QR[0] != (proxy.Picture{User: 8, Message: 1}) {
		t.Errorf("in an album: %v %v", got.QR, err)
	}
	_, err = send(t, p, "sendPhoto", post(jsonBody, `{"chat_id":501,"photo":"{{mikan:sub_qr}}"}`))
	refused(t, "an account without a subscription", err, http.StatusForbidden, addonauth.CodePlaceholderDenied, "")
}

func TestRefusalIsInTheShapeOfTheBotAPI(t *testing.T) {
	r := proxy.Refuse(addonauth.CodeRateLimited, "wait")
	r.RetryAfter = 3
	w := httptest.NewRecorder()
	r.Write(w)
	want := `{"ok":false,"error_code":429,"description":"rate_limited: wait","parameters":{"retry_after":3}}` + "\n"
	if w.Code != 429 || w.Body.String() != want || w.Header().Get("Content-Type") != jsonBody {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
