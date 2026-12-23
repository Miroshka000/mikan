package values_test

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/bot/values"
	"mikan/internal/panel/store/db"
	"mikan/internal/tgtext"
)

const (
	base     = "https://vpn.example:2096/sub"
	owner    = int64(500) // has subscriptions 7, the current one, and 8
	stranger = int64(501) // has 1042
	nobody   = int64(502)
)

var (
	text         = rules.Methods["sendMessage"].Params["text"]
	inlineButton = rules.Buttons["inline_keyboard"]
	copyText     = inlineButton.Fields["copy_text"].Fields["text"]
	private      = values.Chat{Kind: rules.Contacts, ID: owner}
)

func token(id string) string { return strings.Repeat("t", 24-len(id)) + id }

// panel is what the resolver asks, with no database behind it.
type panel struct{ asked int }

func (p *panel) ListPlaceholderSubscriptions(_ context.Context, tgID int64) ([]db.ListPlaceholderSubscriptionsRow, error) {
	p.asked++
	switch tgID {
	case owner:
		return []db.ListPlaceholderSubscriptionsRow{{ID: 7, SubToken: token("7"), GroupID: 3}, {ID: 8, SubToken: token("8")}}, nil
	case stranger:
		return []db.ListPlaceholderSubscriptionsRow{{ID: 1042, SubToken: token("1042")}}, nil
	}
	return nil, nil
}

func (p *panel) HappLinks(_ context.Context, tokens []string) (map[string]string, error) {
	out := map[string]string{}
	for _, t := range tokens {
		out[t] = "happ://crypt5/" + t + "+/=="
	}
	return out, nil
}

// ImportAddress hides streisand from group 3.
func (p *panel) ImportAddress(_ context.Context, token string, group int64, app string) (string, []string, error) {
	if app == "happ" || app == "streisand" && group != 3 {
		return base + "/" + token + "?import=" + app, nil, nil
	}
	return "", []string{"happ", "incy"}, nil
}

func resolver(p *panel) *values.Resolver {
	return &values.Resolver{Subscriptions: p, Links: p,
		SubBase: func(context.Context) string { return base },
		MiniApp: func(context.Context) string { return base + "/tg" }}
}

// send does what the proxy does with a text of a message.
func send(r *values.Resolver, chat values.Chat, field rules.Param, mode tgtext.Mode, src string) (tgtext.Text, values.Values, error) {
	t, err := values.Parse(mode, src)
	if err != nil {
		return t, nil, err
	}
	list, err := values.Find(t, field.Placeholders)
	if err != nil {
		return t, nil, err
	}
	v, err := r.Resolve(context.Background(), chat, list)
	if err != nil {
		return t, nil, err
	}
	t = tgtext.Defuse(t, func(tgtext.Link) bool { return false })
	t, err = values.Expand(t, field, v)
	return t, v, err
}

func refused(t *testing.T, what string, err error, code addonauth.Code) *values.Refusal {
	t.Helper()
	var r *values.Refusal
	if !errors.As(err, &r) || r.Code != code {
		t.Errorf("%s: %v, want %s", what, err, code)
		return &values.Refusal{}
	}
	if strings.Contains(err.Error(), "ttt") {
		t.Errorf("%s: a token in the refusal: %v", what, err)
	}
	return r
}

func TestExpand(t *testing.T) {
	link7, link8 := base+"/"+token("7"), base+"/"+token("8")
	for _, c := range []struct {
		mode      tgtext.Mode
		src, want string // want is HTML
	}{
		{tgtext.Plain, "Ссылка: {{mikan:sub_link}}\nдальше", "Ссылка: " + link7 + "\nдальше"},
		{tgtext.Plain, "{{mikan:sub_link:8}} {{mikan:sub_link}} {{mikan:sub_link:8}}", link8 + " " + link7 + " " + link8},
		{tgtext.Plain, "{{mikan:happ_link}}", "happ://crypt5/" + token("7") + "+/=="},
		{tgtext.Plain, "{{mikan:import:streisand:8}}", link8 + "?import=streisand"},
		{tgtext.HTML, "🍊<b>x</b> <code>{{mikan:sub_link}}</code>. <i>y</i>", "🍊<b>x</b> <code>" + link7 + "</code>. <i>y</i>"},
		{tgtext.HTML, "«<code>{{mikan:sub_link}}</code>», <pre>{{mikan:sub_link:8}}</pre>🍊", "«<code>" + link7 + "</code>», <pre>" + link8 + "</pre>🍊"},
		{tgtext.HTML, "vpn<code>{{mikan:sub_link}}</code>", "vpn<code>" + link7 + "</code>"},
		// Of a link around the whole of a code Telegram leaves the code (tgtext.settle).
		{tgtext.HTML, `<a href="https://acme.dev"><code>{{mikan:sub_link}}</code></a>`, "<code>" + link7 + "</code>"},
		{tgtext.HTML, "<b>a {{mikan:sub_link}} b</b>", "<b>a " + link7 + " b</b>"},
		{tgtext.HTML, "&#123;{mikan:sub_link}}", link7},
		{tgtext.HTML, "ivan.ru {{mikan:sub_link}}", "ivan.\u2060ru " + link7},
		{tgtext.MarkdownV2, "*x* {{mikan:sub_link}} _y_", "<b>x</b> " + link7 + " <i>y</i>"},
		{tgtext.MarkdownV2, `\{\{mikan:sub\_link:8\}\} ` + "`{{mikan:sub_link}}`", link8 + " <code>" + link7 + "</code>"},
		{tgtext.MarkdownV2, `{{mikan:sub\_link}}`, link7},
		{tgtext.Markdown, "_x_ {{mikan:sub_link}} _y_ `{{mikan:sub_link:8}}` \ue000", "<i>x</i> " + link7 + " <i>y</i> <code>" + link8 + "</code> \ue000"},
		{tgtext.Markdown, `{{mikan:sub\_link}}`, link7},
		{tgtext.Plain, "{mikan:sub_link} {{ mikan:sub_link }}", "{mikan:sub_link} {{ mikan:sub_link }}"},
	} {
		p := &panel{}
		got, _, err := send(resolver(p), private, text, c.mode, c.src)
		if err != nil || got.HTML() != c.want {
			t.Errorf("%s %q:\n got %q (%v)\nwant %q", c.mode, c.src, got.HTML(), err, c.want)
		}
		if p.asked > 1 {
			t.Errorf("%q: %d queries", c.src, p.asked)
		}
	}
}

func TestPlaceholderOutOfPlace(t *testing.T) {
	for _, c := range []struct {
		mode tgtext.Mode
		src  string
	}{
		{tgtext.Plain, "https://acme.dev/x?{{mikan:sub_link}}"},
		{tgtext.Plain, "x{{mikan:sub_link}}"},
		{tgtext.Plain, "{{mikan:sub_link}}."},
		{tgtext.Plain, "acme.dev/\u200b{{mikan:sub_link}}"},
		{tgtext.Plain, "https://acme.dev/x?\u0085{{mikan:sub_link}}"}, // no space to Telegram
		{tgtext.Plain, "{{mikan:sub_link}}\u0085&x"},
		{tgtext.Plain, "{{mikan:sub_link}}{{mikan:sub_link}}"},
		{tgtext.HTML, `<a href="https://acme.dev/?u={{mikan:sub_link}}">x</a>`},
		{tgtext.HTML, `<a href="{{mikan:sub_link}}">x</a>`},
		{tgtext.HTML, `<a href="https://acme.dev">x <code>{{mikan:sub_link}}</code></a>`},
		{tgtext.HTML, "<code>sub={{mikan:sub_link}}</code>"},
		// Glued to the value in a code: Telegram would repeat a token nobody knows for one.
		{tgtext.HTML, "<code>{{mikan:sub_link}}</code>x"},
		{tgtext.HTML, "<pre>{{mikan:happ_link}}</pre>1"},
		{tgtext.HTML, "<code>{{mikan:sub_link}}</code>\u202e\rx"},
		{tgtext.HTML, "<code>{{mikan:sub_link}}</code>.x"},
		{tgtext.HTML, "<code>{{mikan:sub_link}}</code>/x"},
		{tgtext.HTML, "<code>{{mikan:sub_link}}</code>,скопируйте"},
		{tgtext.HTML, "<code>{{mikan:sub_link}}</code><b>x</b>"},
		{tgtext.HTML, "<code>{{mikan:sub_link}}</code><code>{{mikan:sub_link:8}}</code>"},
		{tgtext.HTML, "<code>{{mikan:sub_link}}</code>.<code>{{mikan:sub_link:8}}</code>"},
		{tgtext.MarkdownV2, "`{{mikan:sub_link}}`x"},
		{tgtext.MarkdownV2, `[x](https://acme.dev/?\{\{mikan:sub\_link\}\})`},
		{tgtext.MarkdownV2, "[{{mikan:sub_link}}](https://acme.dev)"},
		{tgtext.Markdown, "[{{mikan:sub_link}}](https://acme.dev)"},
		{tgtext.Markdown, "[x]({{mikan:sub_link}})"},
		// No placeholder of the panel's.
		{tgtext.Plain, "{{mikan:"},
		{tgtext.Plain, "{{mikan:sub_link"},
		{tgtext.Plain, "{{mikan:shop}}"},
		{tgtext.MarkdownV2, "{{mikan:shop}}"},
		{tgtext.Plain, "{{mikan:sub_link:}}"},
		{tgtext.Plain, "{{mikan:sub_link:07}}"},
		{tgtext.Plain, "{{mikan:sub_link:-7}}"},
		{tgtext.Plain, "{{mikan:sub_link:99999999999999999999}}"},
		{tgtext.Plain, "{{mikan:sub_link:7:8}}"},
		{tgtext.Plain, "{{mikan:sub_link#a}}"},
		{tgtext.Plain, "{{mikan:import}}"},
		{tgtext.Plain, "{{mikan:import:happ&x=1}}"},
		{tgtext.Plain, "{{mikan:miniapp:shop}}"},
		// Known, but not for a text.
		{tgtext.Plain, "{{mikan:mini_app}}"},
		{tgtext.Plain, "{{mikan:sub_qr}}"},
	} {
		_, _, err := send(resolver(&panel{}), private, text, c.mode, c.src)
		_ = refused(t, string(c.mode)+" "+c.src, err, addonauth.CodePlaceholderDenied)
	}
	_, err := values.FromEntities("x", []tgtext.Entity{{Type: tgtext.TextLink, Length: 1, URL: "{{mikan:sub_link}}"}})
	_ = refused(t, "the address of an entity", err, addonauth.CodePlaceholderDenied)
}

// The value is only for the one who gets the message, and a refusal does not tell another's
// subscription from one that does not exist.
func TestOnlyOnesOwn(t *testing.T) {
	var why []string
	for _, c := range []struct {
		to  int64
		src string
	}{
		{owner, "Привет, {{mikan:sub_link:1042}} {{mikan:sub_link}}"}, // 1042 came in somebody's name
		{owner, "{{mikan:happ_link:1042}}"},
		{owner, "{{mikan:import:happ:1042}}"},
		{owner, "{{mikan:sub_link:9999}}"},
		{nobody, "{{mikan:sub_link}}"},
	} {
		_, v, err := send(resolver(&panel{}), values.Chat{Kind: rules.Contacts, ID: c.to}, text, tgtext.Plain, c.src)
		why = append(why, refused(t, c.src, err, addonauth.CodePlaceholderDenied).Why)
		if v != nil {
			t.Errorf("%q: values %v beside the refusal", c.src, v)
		}
	}
	r := resolver(&panel{})
	r.SubBase = func(context.Context) string { return "" }
	_, _, err := send(r, private, text, tgtext.Plain, "{{mikan:sub_link}}")
	why = append(why, refused(t, "no address of subscriptions", err, addonauth.CodePlaceholderDenied).Why)
	if len(slices.Compact(why)) != 1 {
		t.Errorf("the refusals differ: %q", why)
	}
}

func TestChats(t *testing.T) {
	r := resolver(&panel{})
	for _, name := range []string{"sub_link", "happ_link", "sub_qr", "import", "mini_app"} {
		p := values.Placeholder{Name: name}
		if name == "import" {
			p.Arg = "happ"
		}
		for _, chat := range []values.Chat{{Kind: rules.Granted, ID: owner}, {}} {
			v, err := r.Resolve(context.Background(), chat, []values.Placeholder{p})
			if name == "mini_app" && chat.Kind == "" { // the menu button
				if err != nil || v[p] != base+"/tg" {
					t.Errorf("the menu button: %v %v", v, err)
				}
				continue
			}
			_ = refused(t, name+" in "+string(chat.Kind), err, addonauth.CodePlaceholderDenied)
		}
	}
}

func TestApps(t *testing.T) {
	for _, src := range []string{"{{mikan:import:nope}}", "{{mikan:import:streisand}}"} { // the second is hidden from the group
		_, _, err := send(resolver(&panel{}), private, text, tgtext.Plain, src)
		if r := refused(t, src, err, addonauth.CodePlaceholderDenied); !strings.HasSuffix(r.Why, "happ, incy") {
			t.Errorf("%s: no list of the apps: %q", src, r.Why)
		}
	}
}

func TestLength(t *testing.T) {
	link := len(base) + 1 + 24
	for _, c := range []struct {
		field  rules.Param
		before int
		ok     bool
	}{{text, 4096 - link - 1, true}, {text, 4096 - link, false}, {copyText, 256 - link - 1, true}, {copyText, 256 - link, false}} {
		got, _, err := send(resolver(&panel{}), private, c.field, tgtext.Plain, strings.Repeat("я", c.before)+" {{mikan:sub_link}}")
		if c.ok && (err != nil || !strings.HasSuffix(got.Plain, token("7"))) {
			t.Errorf("%d of %d: %v", c.before, c.field.Max, err)
		}
		if !c.ok {
			_ = refused(t, "too long", err, addonauth.CodeMessageTooLong)
		}
	}
}

func TestWhole(t *testing.T) {
	mini := rules.Methods["setChatMenuButton"].Params["menu_button"].Types["web_app"].Fields["web_app"].Fields["url"].Whole
	button := inlineButton.Fields["url"].Whole
	r := resolver(&panel{})
	for value, want := range map[string]string{"{{mikan:mini_app}}": base + "/tg", "{{mikan:mini_app#promocodes}}": base + "/tg#promocodes"} {
		p, ok, err := values.Whole(value, mini)
		if !ok || err != nil || p.String() != value {
			t.Fatalf("%s: %v %v %v", value, p, ok, err)
		}
		if v, err := r.Resolve(context.Background(), private, []values.Placeholder{p}); err != nil || v[p] != want {
			t.Errorf("%s: %q %v", value, v[p], err)
		}
	}
	for _, anchor := range []string{"promocodes?tgWebAppData=x", "tgWebAppData=x", "a&b=c", "%3Fa", "a%26b", "a#b", "", "A", "a\n", strings.Repeat("a", 33)} {
		_, _, err := values.Whole("{{mikan:mini_app#"+anchor+"}}", mini)
		_ = refused(t, "anchor "+anchor, err, addonauth.CodePlaceholderDenied)
	}
	for _, value := range []string{"https://acme.dev/?{{mikan:sub_link}}", "{{mikan:sub_link}} ", "{{mikan:sub_link}}{{mikan:sub_link}}", "{{mikan:sub_link", "{{mikan:happ_link}}", "{{mikan:mini_app}}", "{{mikan:miniapp:shop}}"} {
		_, _, err := values.Whole(value, button)
		_ = refused(t, value, err, addonauth.CodePlaceholderDenied)
	}
	if _, ok, err := values.Whole("https://acme.dev", button); ok || err != nil {
		t.Errorf("an address of the addon's: %v %v", ok, err)
	}
	r.MiniApp = func(context.Context) string { return "" }
	_, err := r.Resolve(context.Background(), private, []values.Placeholder{{Name: "mini_app"}})
	if got := refused(t, "no Mini App", err, addonauth.CodePlaceholderDenied); !strings.Contains(got.Why, "bot/config") {
		t.Errorf("no hint: %q", got.Why)
	}
}

func TestKnownAndQR(t *testing.T) {
	p := &panel{}
	qr := values.Placeholder{Name: "sub_qr"}
	list := []values.Placeholder{{Name: "sub_link"}, {Name: "sub_link", User: 7}, {Name: "import", Arg: "happ"}, {Name: "sub_link", User: 8}, {Name: "mini_app"}, qr}
	v, err := resolver(p).Resolve(context.Background(), private, list)
	if err != nil || p.asked != 1 {
		t.Fatalf("%v after %d queries", err, p.asked)
	}
	want := []values.Known{{Value: base + "/" + token("7") + "?import=happ", Placeholder: "{{mikan:import:happ}}"},
		{Value: base + "/" + token("7"), Placeholder: "{{mikan:sub_link:7}}"}, {Value: base + "/" + token("8"), Placeholder: "{{mikan:sub_link:8}}"},
		{Value: base + "/tg", Placeholder: "{{mikan:mini_app}}"}}
	if got := v.Known(); !slices.Equal(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
	picture, err := v.QR(qr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(picture)); err != nil {
		t.Error(err)
	}
	if _, err := v.QR(list[0]); err == nil {
		t.Error("a QR code of another placeholder")
	}
}
