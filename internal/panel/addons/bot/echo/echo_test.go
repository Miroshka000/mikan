package echo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	addonspec "mikan/spec/addons"

	"mikan/internal/panel/panelimport"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgtext"
)

// The secrets of the panel of these tests. The old panel's secret and the token it signed are
// from panelimport's tests.
const (
	token         = "Ab3dEf6hIj9kLm2nOp5qRs8t"
	oldToken      = "Remna_short-uuid"
	shortToken    = "ivan"
	marzbanSecret = "s3cr3t-key-from-jwt-table"
	marzbanToken  = "aXZhbl9wZXRyb3YsMTc1OTQwMDAwMAUGNuNGBJks"
	link          = "https://sub.example.com/s3cret-path/" + token
	happ          = "happ://crypt5/AAbb+/cc=="
	panelPhoto    = "AQADpanel"
)

var codeKey = []byte("0123456789abcdef0123456789abcdef")

// linkCode is a code of the panel's, long expired.
var linkCode = tgate.LinkCode(codeKey, 1042, time.Unix(1_700_000_000, 0))

func isLinkCode(word string) bool {
	_, err := tgate.ParseLinkCode(codeKey, word, time.Now())
	return err == nil || errors.Is(err, tgate.ErrLinkExpired)
}

// panel stands in for the database and the ledger, and counts what it is asked.
type panel struct {
	seen           map[Message]bool
	asks, ledgered int
}

func (p *panel) EchoSecrets(_ context.Context, arg db.EchoSecretsParams) ([]db.EchoSecretsRow, error) {
	p.asks++
	rows := []db.EchoSecretsRow{
		{Source: fromSettings, Name: settings.KeyLegacySubPath, Value: `"api/sub"`},
		{Source: fromSettings, Name: settings.KeyLegacySubKind, Value: `"` + string(panelimport.Marzban) + `"`},
		{Source: fromSettings, Name: settings.KeyLegacySubSecret, Value: `"` + marzbanSecret + `"`},
	}
	for source, secrets := range map[string][]string{fromUsers: {token}, fromLegacy: {oldToken, shortToken, "ivan p"}} {
		for _, s := range secrets {
			if slices.Contains(arg.Words, s) {
				rows = append(rows, db.EchoSecretsRow{Source: source, Value: s})
			}
		}
	}
	if slices.Contains(arg.Files, panelPhoto) {
		rows = append(rows, db.EchoSecretsRow{Source: fromMedia, Value: panelPhoto})
	}
	return rows, nil
}

func (p *panel) Known(_ context.Context, _ string, messages []Message) (map[Message]bool, error) {
	p.ledgered++
	return p.seen, nil
}

func newTest() (*Redactor, *panel) {
	p := &panel{seen: map[Message]bool{{Chat: 7, ID: 1}: true}}
	return New(Deps{Secrets: p, Ledger: p, LinkCode: isLinkCode}), p
}

func update(t *testing.T, raw string) string {
	t.Helper()
	r, _ := newTest()
	out, err := r.Updates(context.Background(), "iid", [][]byte{[]byte(raw)})
	if err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return string(out[0])
}

func answer(t *testing.T, raw string, known ...Known) string {
	t.Helper()
	r, _ := newTest()
	out, err := r.Answer(context.Background(), "iid", known, []byte(raw))
	if err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return string(out)
}

// asJSON is s as a JSON string.
func asJSON(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// What a string may hide, and what is left of it, the same in whatever field it is.
func TestSecretsInAString(t *testing.T) {
	bad := linkCode[:37] + "_"
	if isLinkCode(bad) {
		bad = linkCode[:37] + "A"
	}
	base64Link := base64.StdEncoding.EncodeToString([]byte(link))
	for _, c := range []struct{ name, in, want string }{
		{"address", "Ваша ссылка: " + link + ".", "Ваша ссылка: {{mikan:sub_link}}."},
		{"address glued to a word", "Ссылка:" + link + "»", "Ссылка:{{mikan:sub_link}}»"},
		{"another host and path", "http://203.0.113.7:8443/x/" + token + "/clash?a=1#Имя", "{{mikan:sub_link}}"},
		{"no scheme", "sub.example.com/p/" + token, "{{mikan:sub_link}}"},
		{"token alone", "код " + token + ", да", "код {{mikan:sub_link}}, да"},
		{"in a markup", "_" + token + "_", "_{{mikan:sub_link}}_"},
		{"import page", link + "?import=v2raytun", "{{mikan:import:v2raytun}}"},
		{"app's link", "clash://install-config?url=" + url.QueryEscape(link) + "&name=x", "{{mikan:sub_link}}"},
		{"encoded twice", "https://go.example/?u=" + url.QueryEscape(url.QueryEscape(link)), "{{mikan:sub_link}}"},
		{"base64", "sub://" + base64Link + "#x", "{{mikan:sub_link}}"},
		{"base64 without padding or scheme", strings.TrimRight(base64Link, "="), "{{mikan:sub_link}}"},
		{"base64 of the other alphabet", "sub://" + base64.RawURLEncoding.EncodeToString([]byte("??>>"+link)), "{{mikan:sub_link}}"},
		{"JSON in a string", `{"u":"` + strings.ReplaceAll(link, "/", `\/`) + `"}`, `{"u":"{{mikan:sub_link}}"}`},
		{"happ", "вот " + happ + " .", "вот {{mikan:happ_link}} ."},
		{"happ escaped", url.QueryEscape("HAPP://crypt5/abc"), "{{mikan:happ_link}}"},
		{"imported", "https://old.example/api/sub/" + oldToken + "/mihomo", "{{mikan:sub_link}}"},
		{"imported, short", "https://old.example/api/sub/" + shortToken, "{{mikan:sub_link}}"},
		{"imported, with a space", "https://old.example/api/sub/ivan%20p", "{{mikan:sub_link}}"},
		{"imported, signed", "https://old.example/sub/" + marzbanToken + "/", "{{mikan:sub_link}}"},
		{"code of /start", "/start " + linkCode, "/start"},
		{"code of /start@bot", "/start@acme_bot   " + linkCode + " ок", "/start@acme_bot ок"},
		{"code in a link", "https://t.me/acme_bot?start=" + linkCode, "/start"},
		{"code in a link without a scheme", "жми t.me/acme_bot?start=" + linkCode, "жми /start"},
		{"code in tg://", "tg://resolve?domain=acme_bot&start=" + linkCode, "/start"},
		{"code alone", linkCode, "/start"},
		{"code glued to a word", "x_" + linkCode, "/start"},
		{"code escaped", "https://go.example/?u=t.me%2Facme_bot%3Fstart%3D" + linkCode, "/start"},
		{"two", link + " и " + linkCode, "{{mikan:sub_link}} и /start"},

		{"a word of 24 that is no token", "Zb3dEf6hIj9kLm2nOp5qRs8t", "Zb3dEf6hIj9kLm2nOp5qRs8t"},
		{"a word of 38 with another signature", "/start " + bad, "/start " + bad},
		{"a short imported token anywhere else", "ivan https://old.example/ivan", "ivan https://old.example/ivan"},
		{"an ordinary text", "Привет! https://acme.dev/a?b=c%20d <b>&", "Привет! https://acme.dev/a?b=c%20d <b>&"},
	} {
		in, want := asJSON(t, c.in), asJSON(t, c.want)
		if c.in == c.want {
			raw := `{"a": ` + in + ` }`
			if got := update(t, raw); got != raw {
				t.Errorf("%s: %s, want it untouched", c.name, got)
			}
			continue
		}
		var got struct{ A string }
		if err := json.Unmarshal([]byte(update(t, `{"a":`+in+`}`)), &got); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got.A != c.want {
			t.Errorf("%s: %q, want %s", c.name, got.A, want)
		}
	}
}

// Wherever Telegram may put a value, in a field nobody has heard of too, it is cut out.
func TestEveryField(t *testing.T) {
	for _, shape := range []string{
		`{"ok":true,"result":{"text":%}}`,
		`{"ok":true,"result":{"caption":%}}`,
		`{"ok":true,"result":{"text":"a","entities":[{"type":"text_link","offset":0,"length":1,"url":%}]}}`,
		`{"ok":true,"result":{"reply_markup":{"inline_keyboard":[[{"text":%,"url":%},{"web_app":{"url":%}},{"copy_text":{"text":%}}]]}}}`,
		`{"ok":true,"result":{"reply_to_message":{"chat":{"id":7},"message_id":1,"text":%},"quote":{"text":%,"position":0}}}`,
		`{"ok":true,"result":{"external_reply":{"chat":{"id":7},"message_id":1,"giveaway":{"prize_description":%}}}}`,
		`{"ok":true,"result":{"forward_origin":{"type":"hidden_user","sender_user_name":%}}}`,
		`{"ok":true,"result":{"pinned_message":{"chat":{"id":7},"message_id":1,"text":%}}}`,
		`{"ok":true,"result":{"bio":%,"description":%}}`,
		`{"ok":false,"error_code":400,"description":%}`,
		`{"update_id":1,"message":{"web_app_data":{"data":%,"button_text":%}}}`,
		`{"update_id":1,"inline_query":{"query":%}}`,
		`{"update_id":1,"callback_query":{"data":%,"message":{"reply_to_message":{"chat":{"id":7},"message_id":1,"text":%}}}}`,
		`{"update_id":1,"of_2030":[[{"nobody":{"knows":[1,%]}}]]}`,
		`{%:1}`,
		`%`,
	} {
		for _, secret := range []string{link, happ, "/start " + linkCode, "clash://x?url=" + url.QueryEscape(link)} {
			raw := strings.ReplaceAll(shape, "%", asJSON(t, secret))
			want := map[string]string{link: placeholderLink, happ: placeholderHapp, "/start " + linkCode: startCommand}[secret]
			if want == "" {
				want = placeholderLink
			}
			wanted := strings.ReplaceAll(shape, "%", asJSON(t, want))
			if got := update(t, raw); got != wanted {
				t.Errorf("%s\n got %s\nwant %s", raw, got, wanted)
			}
			if got := answer(t, raw); got != wanted {
				t.Errorf("answer %s\n got %s\nwant %s", raw, got, wanted)
			}
		}
	}
}

// What the call put in goes back to the placeholder it came from, the longest value first.
func TestKnownValues(t *testing.T) {
	known := []Known{
		{"", "{{mikan:none}}"},
		{link, "{{mikan:sub_link:1042}}"},
		{link + "?import=happ", "{{mikan:import:happ:1042}}"},
		{"https://panel.example.com/tg", "{{mikan:mini_app}}"},
	}
	got := answer(t, `{"text":"`+link+` тут","url":"`+link+`?import=happ","web_app":"https://panel.example.com/tg#pay"}`, known...)
	want := `{"text":"{{mikan:sub_link:1042}} тут","url":"{{mikan:import:happ:1042}}","web_app":"{{mikan:mini_app}}#pay"}`
	if got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}

// Numbers, their form and the order of fields stay, also next to a string that is cut.
func TestTheRestStays(t *testing.T) {
	got := answer(t, `{ "z":9007199254740993, "a":1.50e+3,"n":null,"b":[true,false,{}],"s":"\u0041\/<&>","t":"`+link+`"}`)
	want := `{"z":9007199254740993,"a":1.50e+3,"n":null,"b":[true,false,{}],"s":"\u0041\/<&>","t":"{{mikan:sub_link}}"}`
	if got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}

func TestEntitiesFollowTheText(t *testing.T) {
	type entity struct {
		Type           string
		Offset, Length int
	}
	// The emoji is two units; what Telegram made a link of was a placeholder.
	const before, after = "🍊 тут: ", " и всё"
	at, end := tgtext.Len(before), tgtext.Len(before)+len(link)
	entities, err := json.Marshal([]map[string]any{
		{"type": "bold", "offset": 0, "length": 2},
		{"type": "url", "offset": at, "length": len(link)},
		{"type": "code", "offset": at, "length": len(link)},
		{"type": "italic", "offset": end + 1, "length": 1},
		{"type": "spoiler", "offset": at + 8, "length": 4},
	})
	if err != nil {
		t.Fatal(err)
	}
	size := len(placeholderLink)
	want := []entity{{"bold", 0, 2}, {"code", at, size}, {"italic", at + size + 1, 1}}
	for _, c := range []struct{ text, entities string }{{"text", "entities"}, {"caption", "caption_entities"}, {"question", "question_entities"}} {
		var got map[string]json.RawMessage
		raw := `{"` + c.text + `":"` + before + link + after + `","` + c.entities + `":` + string(entities) + `}`
		if err := json.Unmarshal([]byte(update(t, raw)), &got); err != nil {
			t.Fatal(err)
		}
		var left []entity
		if err := json.Unmarshal(got[c.entities], &left); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(left, want) {
			t.Errorf("%s: %+v, want %+v", c.text, left, want)
		}
	}
}

// The addon reads its own text without what Defuse put in, and everybody else's as it is.
func TestOwnTextIsUndefused(t *testing.T) {
	const fused, plain = "PRO.\u2060VIP да", "PRO.VIP да"
	entities := `,"entities":[{"type":"bold","offset":9,"length":2}]`
	moved := `,"entities":[{"type":"bold","offset":8,"length":2}]`
	bot := `"from":{"is_bot":true},`
	for _, c := range []struct{ name, got, want string }{
		{"answer", answer(t, `{"result":{"text":"`+fused+`"`+entities+`}}`), `{"result":{"text":"` + plain + `"` + moved + `}}`},
		{"album", answer(t, `{"result":[{"caption":"`+fused+`"}]}`), `{"result":[{"caption":"` + plain + `"}]}`},
		{"button pressed", update(t, `{"message":{`+bot+`"text":"`+fused+`"}}`), `{"message":{` + bot + `"text":"` + plain + `"}}`},
		{"subscriber", update(t, `{"message":{"from":{"is_bot":false},"text":"`+fused+`"}}`), `{"message":{"from":{"is_bot":false},"text":"` + fused + `"}}`},
		{
			"quote of the bot's",
			update(t, `{"reply_to_message":{"chat":{"id":7},"message_id":1,`+bot+`"text":"`+fused+`"},"quote":{"text":"VIP да","position":5}}`),
			`{"reply_to_message":{"chat":{"id":7},"message_id":1,` + bot + `"text":"` + plain + `"},"quote":{"text":"VIP да","position":4}}`,
		},
	} {
		if c.got != c.want {
			t.Errorf("%s: %s\nwant %s", c.name, c.got, c.want)
		}
	}
}

// Another message comes with one only when the ledger knows it.
func TestQuotedMessages(t *testing.T) {
	const (
		ours   = `{"chat":{"id":7},"message_id":1,"text":"a"}`
		others = `{"chat":{"id":7},"message_id":2,"text":"чужое"}`
		quote  = `,"quote":{"text":"a","position":0}`
	)
	for _, c := range []struct{ name, in, want string }{
		{"known", `{"reply_to_message":` + ours + quote + `}`, `{"reply_to_message":` + ours + quote + `}`},
		{"unknown", `{"text":"b","reply_to_message":` + others + quote + `}`, `{"text":"b"}`},
		{"in another chat", `{"external_reply":{"chat":{"id":8},"message_id":1}` + quote + `}`, `{}`},
		{"from a private chat", `{"external_reply":{"origin":{"type":"user"}}` + quote + `}`, `{}`},
		{"a quote alone", `{"text":"b"` + quote + `}`, `{"text":"b"}`},
		{"deeper", `{"callback_query":{"message":{"message_id":1,"reply_to_message":` + others + `}}}`, `{"callback_query":{"message":{"message_id":1}}}`},
		{"in a known one", `{"reply_to_message":{"chat":{"id":7},"message_id":1,"reply_to_message":` + others + `}}`, `{"reply_to_message":{"chat":{"id":7},"message_id":1}}`},
		{"pinned, known", `{"pinned_message":` + ours + `}`, `{"pinned_message":` + ours + `}`},
		{"pinned, unknown", `{"pinned_message":` + others + `}`, `{"pinned_message":{"chat":{"id":7},"message_id":2,"date":0}}`},
	} {
		if got := update(t, c.in); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// A quote may begin or end inside an address: the piece of the token in it goes with it.
func TestQuoteOfAPieceOfAnAddress(t *testing.T) {
	source := func(text string) string {
		return `{"reply_to_message":{"chat":{"id":7},"message_id":1,"text":"` + text + `"}`
	}
	for _, c := range []struct{ name, in, want string }{
		{
			"a piece of the token",
			source("вот "+link+" да") + `,"quote":{"text":"` + link[:len(link)-5] + `","position":4}}`,
			source("вот "+placeholderLink+" да") + `}`,
		},
		{
			"a piece of a text changed since",
			source("другое") + `,"quote":{"text":"` + link[:len(link)-5] + `","position":0}}`,
			source("другое") + `}`,
		},
		{
			"the rest of the text",
			source(link+" да") + `,"quote":{"text":"да","position":61}}`,
			source(placeholderLink+" да") + `,"quote":{"text":"да","position":19}}`,
		},
	} {
		if got := update(t, c.in); got != c.want {
			t.Errorf("%s: %s\nwant %s", c.name, got, c.want)
		}
	}
}

func TestPanelMediaLosesItsIDs(t *testing.T) {
	got := update(t, `{"photo":[{"file_id":"secret","file_unique_id":"`+panelPhoto+`","width":90},{"file_id":"b","file_unique_id":"c"}]}`)
	want := `{"photo":[{"width":90,"mikan_media":"sub_qr"},{"file_id":"b","file_unique_id":"c"}]}`
	if got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}

// The names of fields and the mark are the contract's.
func TestFieldsAreTheContracts(t *testing.T) {
	contract, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	r := contract.BotMethods.Redaction
	if m := r.PanelMedia; !slices.Equal(m.Strip, []string{fieldFileID, fieldFileUnique}) || m.Marker != fieldMedia {
		t.Errorf("panel_media: %+v", m)
	}
	if got := r.ReplyContext.Fields; !slices.Equal(got, []string{fieldReply, fieldExternal, fieldQuote}) {
		t.Errorf("reply_context: %v", got)
	}
}

func TestUnreadableIsNotPassedOn(t *testing.T) {
	r, _ := newTest()
	for _, raw := range []string{"", "<html>" + link, `{"a":1} {"b":2}`, `{"a":`, "{\"a\":\"\xff\"}"} {
		out, err := r.Answer(context.Background(), "iid", nil, []byte(raw))
		if !errors.Is(err, ErrUnreadable) || out != nil {
			t.Errorf("%q: %q, %v", raw, out, err)
		}
	}
}

// A batch asks the database and the ledger once each.
func TestBatchAsksOnce(t *testing.T) {
	r, p := newTest()
	batch := make([][]byte, 100)
	for i := range batch {
		batch[i] = []byte(`{"message":{"text":"` + link + `","reply_to_message":{"chat":{"id":7},"message_id":1}}}`)
	}
	out, err := r.Updates(context.Background(), "iid", batch)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(batch) || strings.Contains(string(slices.Concat(out...)), token) {
		t.Fatalf("%d updates of %d, or a token in them", len(out), len(batch))
	}
	if p.asks != 1 || p.ledgered != 1 {
		t.Fatalf("the database was asked %d times, the ledger %d", p.asks, p.ledgered)
	}
}

// Words past the bound are cut out unasked: a token behind padding does not pass.
func TestWordsPastTheBound(t *testing.T) {
	var b strings.Builder
	for i := range maxCandidates {
		b.WriteString("word_of_padding_" + string(rune('a'+i%26)) + strings.Repeat("x", i/26) + " ")
	}
	if got := update(t, `{"text":"`+b.String()+token+`"}`); strings.Contains(got, token) {
		t.Fatal("the token is left")
	}
}

func TestDescription(t *testing.T) {
	r, _ := newTest()
	for in, want := range map[string]string{
		`Post "` + link + `": EOF`:                      `Post "{{mikan:sub_link}}": EOF`,
		"wrong URL https://h.example/s/" + oldToken:     "wrong URL {{mikan:sub_link}}",
		"code " + linkCode:                              "code /start",
		"Bad Request: REPLY_MARKUP_INVALID, message_id": "Bad Request: REPLY_MARKUP_INVALID, message_id",
	} {
		if got := r.Description(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
