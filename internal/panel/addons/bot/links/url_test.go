package links

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/settings"
	"mikan/internal/tgtext"
)

func TestParse(t *testing.T) {
	for raw, want := range map[string]string{
		"https://acme.dev":                      "https://acme.dev",
		"HTTPS://Acme.DEV:8443/A?b=C#d":         "https://acme.dev:8443/A?b=C#d",
		"acme.dev/x":                            "http://acme.dev/x",
		"https://acme.dev?a=https://evil.dev/":  "https://acme.dev/?a=https://evil.dev/",
		"https://acme.dev#a#b":                  "https://acme.dev/#a%23b",
		"https://acme.dev/%2f\"<":               "https://acme.dev/%2f%22%3C",
		"https://acme.dev/тариф":                "https://acme.dev/%D1%82%D0%B0%D1%80%D0%B8%D1%84",
		"https://acme.dev/@evil.dev":            "https://acme.dev/@evil.dev",
		"https://xn--e1afmkfd.xn--p1ai/":        "https://xn--e1afmkfd.xn--p1ai/",
		"https:/evil.dev":                       "",
		"https:evil.dev":                        "",
		"//evil.dev":                            "",
		"https:///evil.dev":                     "",
		"https://acme.dev\\@evil.dev":           "",
		"https://acme.dev@evil.dev":             "",
		"https://acme.dev:443@evil.dev":         "",
		"https://acme.dev,evil.dev":             "",
		"https://ev%0ail.dev":                   "",
		"https://ev\nil.dev":                    "",
		"https://evil.dev.":                     "",
		"https://evil\u3002dev":                 "",
		"https://acme\u200b.dev":                "",
		"https://127.0.0.1":                     "",
		"https://[::1]/":                        "",
		"https://2130706433":                    "",
		"https://0x7f.1":                        "",
		"https://acme.dev:":                     "",
		"https://acme.dev:0443":                 "",
		"https://acme.dev:65536":                "",
		"https://acme.dev/a b":                  "",
		"https://acme.dev/a\\b":                 "",
		"https://acme.dev/a\u2060b":             "",
		"https://acme.dev/%zz":                  "",
		"https://acme.dev/\xff":                 "",
		" https://acme.dev":                     "",
		"javascript:alert(1)":                   "",
		"data:text/html,x":                      "",
		"intent://evil.dev#Intent;end":          "",
		"ftp://acme.dev/":                       "",
		"clash://install-config?url=https://a.": "",
	} {
		a, ok := parse(raw)
		if got := a.String(); ok != (want != "") || ok && got != want {
			t.Errorf("%q: %q (%v), want %q", raw, got, ok, want)
		}
	}
}

// webHost reads the host of an address the way the URL standard of browsers does (WHATWG), as far
// as it matters where the address leads: what it drops and which marks end what.
func webHost(s string) string {
	s = strings.TrimFunc(s, func(r rune) bool { return r <= ' ' })
	s = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(s)
	_, rest, _ := strings.Cut(s, ":")
	rest = strings.TrimLeft(rest, `/\`)
	if i := strings.IndexAny(rest, `/\?#`); i >= 0 {
		rest = rest[:i]
	}
	rest = rest[strings.LastIndexByte(rest, '@')+1:]
	host, _, _ := strings.Cut(rest, ":")
	if plain, err := url.PathUnescape(host); err == nil {
		host = plain
	}
	return strings.ToLower(host)
}

// fixed is a policy with nothing left to read.
func fixed() *Policy {
	p := &Policy{
		panel:  []settings.Endpoint{{Host: "panel.acme.dev", Port: 443}, {Host: "sub.acme.dev", Port: 8443}},
		closed: []string{"addons.acme.dev", "xn--bcher-kva.acme.dev"},
		hosts:  []string{"addons.acme.dev", "shop.acme.dev"},
		names:  names{bot: "acme_bot", support: "acme_help", chats: []string{"acme_chat"}},
		to:     42, exact: map[string]string{},
	}
	p.add("https://pay.dev/i/7?k=V", "tg://resolve?domain=acme_news", "https://bücher.acme.dev/help", "https://xn--bcher-kva.acme.dev/help")
	return p
}

// Whatever the policy gives, net/url and a browser read one host in it, and that is one the
// policy names. What was asked about, read by a browser, is the same place.
func FuzzURL(f *testing.F) {
	for _, s := range []string{
		"https://shop.acme.dev/a?b#c", "HTTP://PANEL.acme.dev", "https://shop.acme.dev\\@evil.dev", "https://shop.acme.dev@evil.dev",
		"https://sub.acme.dev:8443/tg#promocodes", "https://ev%0ail.dev", "https:\\\\evil.dev", "t.me/acme_bot?start=x", "tg://user?id=42",
		"https://pay.dev/i/7?k=V", "https://shop.acme.dev:443:80/", "https://shop.acme.dev#@evil.dev/", "tg:resolve?domain=acme_news", "@acme_chat",
	} {
		f.Add(s)
	}
	known := []string{"panel.acme.dev", "sub.acme.dev", "shop.acme.dev", "t.me", "telegram.me", "pay.dev"}
	f.Fuzz(func(t *testing.T, raw string) {
		clean, err := fixed().Check(context.Background(), raw, UseLink)
		if err != nil || strings.HasPrefix(clean, "@") || strings.HasPrefix(clean, "tg://") {
			return
		}
		u, err := url.Parse(clean)
		if err != nil || u.User != nil || u.Scheme != "https" {
			t.Fatalf("%q gave %q: %v", raw, clean, err)
		}
		if host := u.Hostname(); host != webHost(clean) || !slices.Contains(known, host) {
			t.Fatalf("%q gave %q: %q to net/url, %q to a browser", raw, clean, host, webHost(clean))
		}
		asked := tgtext.Clean(raw) // as Telegram has it, whatever is asked
		if scheme, _, found := strings.Cut(strings.ToLower(asked), "://"); found && (scheme == "http" || scheme == "https") && webHost(asked) != u.Hostname() {
			t.Fatalf("%q gave %q, and a browser goes to %q", raw, clean, webHost(asked))
		}
	})
}

// check asks p and tells a refusal from a failure.
func check(t *testing.T, p *Policy, raw string, use Use) string {
	t.Helper()
	clean, err := p.Check(context.Background(), raw, use)
	var refusal *Denied
	if err != nil && !errors.As(err, &refusal) {
		t.Fatalf("%q: %v", raw, err)
	}
	return clean
}

func TestRules(t *testing.T) {
	for _, c := range []struct {
		raw  string
		use  Use
		want string // "" is a refusal
	}{
		{"https://shop.acme.dev/x", UseLink, "https://shop.acme.dev/x"},
		{"https://shop.acme.dev/x", UseMedia, "https://shop.acme.dev/x"},
		{"https://shop.acme.dev:8443/x", UsePreview, "https://shop.acme.dev:8443/x"},
		{"https://a.shop.acme.dev/x", UseLink, ""},
		{"http://shop.acme.dev/x", UseLink, ""},
		{"https://evil.dev/x", UseMedia, ""},
		// The panel's own, by the scheme and the port it has.
		{"http://panel.acme.dev/a", UseLink, "https://panel.acme.dev/a"},
		{"panel.acme.dev", UseLink, "https://panel.acme.dev"},
		{"https://panel.acme.dev:444/a", UseLink, ""},
		{"https://sub.acme.dev/a", UseLink, ""},
		{"https://sub.acme.dev:8443/tg#promocodes", UseLink, "https://sub.acme.dev:8443/tg#promocodes"},
		{"https://sub.acme.dev:8443/tg#tgWebAppData=x", UseLink, ""},
		{"https://sub.acme.dev:8443/tg#a&b=c", UseLink, ""},
		{"https://sub.acme.dev:8443/tg#%3Fx", UseLink, ""},
		{"https://sub.acme.dev:8443/tg#", UseLink, ""},
		{"https://sub.acme.dev:8443/tg#a?tgWebAppData=x", UseLink, ""},
		{"https://addons.acme.dev/ui/subs/", UseLink, ""},
		{"https://addons.acme.dev/ui/subs/", UseMedia, ""},
		{"https://addons.acme.dev/ui/subs/", UsePreview, ""},
		{"https://bücher.acme.dev/help", UseLink, ""},
		{"https://xn--bcher-kva.acme.dev/help", UseLink, ""},
		// Telegram.
		{"https://t.me/Acme_Bot", UseLink, "https://t.me/Acme_Bot"},
		{"t.me/acme_bot?start=ref_7", UseLink, "https://t.me/acme_bot?start=ref_7"},
		{"https://telegram.me/acme_bot?startapp", UseLink, "https://telegram.me/acme_bot?startapp"},
		{"https://t.me/acme_bot?startgroup=x", UseLink, ""},
		{"https://t.me/acme_bot?start=x&y=z", UseLink, ""},
		{"https://t.me/acme_bot_fake", UseLink, ""},
		{"https://t.me/acme_bot/app", UseLink, ""},
		{"https://t.me/share/url?url=https://evil.dev", UseLink, ""},
		{"https://t.me/+AbCdEf", UseLink, ""},
		{"https://t.me/addlist/AbC", UseLink, ""},
		{"https://acme_bot.t.me/", UseLink, ""},
		{"https://telegram.dog/acme_bot", UseLink, ""},
		{"https://t.me/$AbC", UseLink, ""},
		{"https://t.me/", UseLink, ""},
		{"https://t.me/acme_help", UseLink, "https://t.me/acme_help"},
		{"https://t.me/acme_help?text=x", UseLink, ""},
		{"https://t.me/acme_chat/12", UseLink, "https://t.me/acme_chat/12"},
		{"https://t.me/acme_chat/12", UseMedia, ""},
		{"@Acme_Chat", UseLink, "@Acme_Chat"},
		{"@acme_fake", UseLink, ""},
		{"tg://user?id=42", UseLink, "tg://user?id=42"},
		{"tg://user?id=43", UseLink, ""},
		{"tg://user?id=42", UseMedia, ""},
		{"tg://resolve?domain=acme_bot", UseLink, ""},
		// As a whole.
		{"tg://resolve?domain=acme_news", UseLink, "tg://resolve?domain=acme_news"},
		{"tg://resolve?domain=acme_news", UsePreview, ""},
		{"https://PAY.dev/i/7?k=V", UseLink, "https://pay.dev/i/7?k=V"},
		{"https://pay.dev/i/7?k=v", UseLink, ""},
		{"https://pay.dev/i/7?k=V&x=1", UseLink, ""},
		{"https://pay.dev/i/", UseLink, ""},
		// Apps.
		{"clash://install-config?url=https://shop.acme.dev/p.yaml", UseLink, ""},
		{"happ://add/https://shop.acme.dev", UseLink, ""},
		{"v2raytun://import/x", UseLink, ""},
		{"vless://id@shop.acme.dev:443", UseLink, ""},
		{"javascript:alert(1)", UseLink, ""},
		{"", UseLink, ""},
		{"https://shop.acme.dev/" + strings.Repeat("a", maxAddress), UseLink, ""},
		// An answer to a press opens the bot alone.
		{"https://t.me/acme_bot?start=x", UseCallback, "https://t.me/acme_bot?start=x"},
		{"https://t.me/acme_help", UseCallback, ""},
		{"https://shop.acme.dev/x", UseCallback, ""},
		{"https://pay.dev/i/7?k=V", UseCallback, ""},
	} {
		if got := check(t, fixed(), c.raw, c.use); got != c.want {
			t.Errorf("%s %q: %q, want %q", c.use, c.raw, got, c.want)
		}
	}
}

// sent is text as the proxy sends it, with the addresses the policy gives (package proxy); ok is false
// when one is refused, or loses its link.
func sent(t *testing.T, p *Policy, text tgtext.Text) (out tgtext.Text, ok bool) {
	t.Helper()
	var at []tgtext.Replacement
	for _, l := range tgtext.Links(text) {
		clean, err := p.CheckLink(context.Background(), l)
		var refusal *Denied
		if errors.As(err, &refusal) {
			return tgtext.Text{}, false
		}
		if err != nil {
			t.Fatal(err)
		}
		if l.Kind == tgtext.LinkScheme && clean != l.URL {
			at = append(at, tgtext.Replacement{Start: l.Start, End: l.End, With: clean})
		}
	}
	return text.Splice(at), true
}

// What an addon hides behind an address the policy allows is seen: Links and Check together, as a
// message goes through them. A bot reads the text of its message, and code is what a tap copies.
func TestLinksOfText(t *testing.T) {
	const (
		panel, app, pay, shop = "panel.acme.dev/tg#promocodes", "https://sub.acme.dev:8443/tg#promocodes", "https://pay.dev/i/7?k=V", "https://shop.acme.dev"
		data                  = "&tgWebAppData=x"
	)
	refused := func(text tgtext.Text) bool {
		_, ok := sent(t, fixed(), text)
		return !ok
	}
	for _, plain := range []string{panel, app, pay, shop, "(" + pay + "), " + app + ".", shop + "/x—y", shop + "/@acme_chat", "tg://resolve?domain=acme_news", "(tg://resolve?domain=acme_news)."} {
		if refused(tgtext.Text{Plain: plain}) {
			t.Errorf("%q is refused", plain)
		}
	}
	var hidden []string
	for _, mark := range []string{"\u200d", "\u200c", "\u2014", "\u00ad", "\ufe0f", "\u007f", "\u0085"} {
		hidden = append(hidden, panel+mark+data, app+mark+data, pay+mark+"&k=HERS", "tg://resolve?domain=acme_news"+mark+"&domain=evil", shop+"/x"+mark+"@evil_bot", shop+"/x"+mark+"evil.dev")
	}
	hidden = append(hidden, "/panel.acme.dev/@evil_bot", "1."+shop+"/@evil_bot", "1."+shop+"/x#sale@evil_bot", "1."+shop+"/x?ivan@evil.dev", panel+"_"+shop+"/"+data,
		"panel.acme.dev?@,evil.dev/login", "panel.acme.dev?@&evil.dev", "panel.acme.dev?x@1,1.2.3.4", "panel.acme.dev:443#@1.2.3.4/x", "panel.acme.dev?@,t.me/evil_bot?start=x",
		"1."+shop+"/x?tg://resolve?domain=evil_bot&start=x", "1."+shop+"/xTG://join?invite=x", "tg://resolve?domain=acme_news)&domain=evil_bot", "tg://resolve?domain=acme_news]&domain=evil_bot",
		"1."+shop+"/x?tg://user?id=42)&id=43", shop+"\u007f@1.0x020304/x", shop+"\u0085@1.0x020304/x", "100\u200b1.2.3.4/x", "100\u00ad1.2.3.4/x")
	for _, plain := range hidden {
		if !refused(tgtext.Text{Plain: plain}) {
			t.Errorf("%q passes", plain)
		}
	}
	for _, src := range []string{"<b>!</b> https<code>://SHOP.acme.dev</code>@evil.dev/x", "http<code>://panel.acme.dev</code>@evil.dev/x", "http<code>://" + panel + "</code>" + data,
		"<code>https</code>://shop.acme.dev<code>@evil.dev/x</code>", "https<code>://shop.acm</code>e.dev", "1.https<code>://SHOP.acme.dev/@evil_bot</code>"} {
		text, err := tgtext.Parse(tgtext.HTML, src)
		if err != nil {
			t.Fatal(err)
		}
		if out, ok := sent(t, fixed(), text); ok {
			t.Errorf("%q passes as %q", src, out.HTML())
		}
	}
	whole, err := tgtext.Parse(tgtext.HTML, "https<code>://SHOP.acme.dev/x</code>, "+shop)
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := sent(t, fixed(), whole); out.HTML() != shop+"/x, "+shop {
		t.Errorf("%q is sent as %q", whole.HTML(), out.HTML())
	}
	for _, plain := range []string{shop + "\u200b@evil.dev/x", shop + "\u007f@evil.dev/x", shop + "\u0085@evil.dev/x", shop + "\u00a0@evil.dev/x", shop + "/x\u200b@evil.dev/x", app + ")" + data, pay + ")&k=HERS", pay + "\"&k=HERS", pay + "\u200b&k=HERS"} {
		if !refused(tgtext.Text{Plain: plain, Entities: []tgtext.Entity{{Type: tgtext.Code, Length: tgtext.Len(plain)}}}) {
			t.Errorf("%q passes in code", plain)
		}
		if !slices.ContainsFunc(tgtext.CopiedLinks(plain), func(l tgtext.Link) bool { return check(t, fixed(), l.URL, UseLink) == "" }) {
			t.Errorf("%q passes in copy_text", plain)
		}
	}
}

// Many links in one address take no time to speak of: a few milliseconds, and ten times that with -race
// on. When each of them had the whole address read again it was seconds.
func TestTimeOfLinks(t *testing.T) {
	const size, limit, rounds = tgtext.MaxSource, 500 * time.Millisecond, 5
	for _, c := range []struct{ start, piece string }{
		{"a.example/", "@ab"}, {"a.example/", "@ab,"}, {"a.example/", "a@b.cc,"}, {"https://a.example/", "@ab"}, {"", "a.bc?@"}, {"", "a.bc/\u200b,"}, {"", "a.bc/@ab "},
	} {
		text, best := tgtext.Text{Plain: c.start + strings.Repeat(c.piece, (size-len(c.start))/len(c.piece))}, time.Hour
		for round := 0; round < rounds && best > limit; round++ {
			policy, begun := fixed(), time.Now()
			tgtext.Defuse(text, func(l tgtext.Link) bool {
				_, err := policy.CheckLink(context.Background(), l)
				return err == nil
			})
			best = min(best, time.Since(begun))
		}
		if best > limit {
			t.Errorf("%q and many %q take %v", c.start, c.piece, best)
		}
	}
}

// A refusal names the host or the scheme, never the rest: an address may have a token in it.
func TestDeniedHost(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Evil.dev/sub/secret": "evil.dev", "https://u:secret@evil.dev/": "evil.dev", "clash://install-config?url=secret": "clash://", "@somebody": "", "secret": "",
	} {
		_, err := fixed().Check(context.Background(), raw, UseLink)
		var refusal *Denied
		if !errors.As(err, &refusal) || refusal.Host != want {
			t.Errorf("%q: %v, want %q", raw, err, want)
		}
	}
}
