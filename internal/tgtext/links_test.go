package tgtext

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

func never(Link) bool { return false }

func automatics(links []Link) []Link {
	return slices.DeleteFunc(slices.Clone(links), func(l Link) bool { return !l.automatic() })
}

func TestLinks(t *testing.T) {
	raw, err := os.ReadFile("testdata/telegram/autolink.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		sample
		Links []string `json:"links"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		text, err := c.read()
		if err != nil {
			t.Fatalf("%q: %v", c.Text, err)
		}
		if c.Plain != nil && text.Plain != *c.Plain {
			t.Errorf("%q: text %q, want %q", c.Text, text.Plain, *c.Plain)
		}
		got := []string{}
		for _, l := range Links(text) {
			got = append(got, string(l.Kind)+" "+l.URL)
			if author := l.Kind == LinkText || l.Kind == LinkAccount; !author && text.Plain[l.Start:l.End] != l.URL {
				t.Errorf("%q: %+v is not where it says", c.Text, l)
			}
		}
		if !slices.Equal(got, c.Links) {
			t.Errorf("%q: links\n  %q\nwant\n  %q", c.Text, got, c.Links)
		}
		defusesRight(t, text)
	}
}

// Outer is there for one who knows the address around a link: where Telegram makes a link of that one.
func TestOuter(t *testing.T) {
	const site = "https://a.example/@name"
	for plain, want := range map[string]string{
		site: site, "см. (" + site + ")": site, "\u201c" + site: site, "a.example/@name": "a.example/@name", "@name": "",
		"1." + site: "", "/a.example/@name": "", "a.example/x—" + site: "", site + "\u200b_x": "",
		"a.example?u@b.example/@name": "a.example?u@b.example/@name", "канал:" + site: site, "a b, [(" + site: site, "a.b/(" + site: "", "v1.2/(" + site: "", "/a.b/," + site: "", "a.b\u201c" + site: "", "x?(" + site: "", "x@(" + site: "",
	} {
		links := Links(Text{Plain: plain})
		if got := links[len(links)-1]; got.Outer != want || !strings.HasPrefix(got.URL, "@name") {
			t.Errorf("%q: %+v, want the outer one %q", plain, got, want)
		}
	}
}

func TestDefuse(t *testing.T) {
	for name, c := range map[string]struct{ html, want string }{
		"a name and a tariff": {"<b>ivan.example</b>: PRO.VIP, @vasya", "<b>ivan.\u2060example</b>: PRO.\u2060VIP, @\u2060vasya"},
		"every dot of it":     {"a.b.example/c.php?u=d.example.", "a.\u2060b.\u2060example/c.\u2060php?u=d.\u2060example."},
		"what is allowed":     {"ours.example/x ours.example.evil.example @ours_bot", "ours.example/x ours.\u2060example.\u2060evil.\u2060example @ours_bot"},
		"a scheme, a link, code": {`https://evil.example/x.php <a href="https://evil.example/">x</a> <code>a.example</code>`,
			`https://evil.example/x.php <a href="https://evil.example/">x</a> <code>a.example</code>`},
		"on the edge of a style":    {"<b>acme.</b><i>example</i>", "<b>acme.</b>\u2060<i>example</i>"},
		"a name in what is allowed": {"/ours.example/@evil_bot ours.example/@ours_bot", "/ours.\u2060example/@\u2060evil_bot ours.example/@ours_bot"},
		"a site behind a dash":      {"ours.example/x—evil.example", "ours.\u2060example/x—evil.\u2060example"},
		"a name in an address":      {"1.https://ours.example/@evil_bot", "1.https://ours.example/@evil_bot"},
		"a host before a scheme":    {"123.tg://user?id=42", "123.\u2060tg://user?id=42"},
		"a joiner of the author":    {"5.\u2060 x@\u2060\u2060", "5.\u2060\u2060 x@\u2060\u2060\u2060"},
	} {
		text, err := Parse(HTML, c.html)
		if err != nil {
			t.Fatal(err)
		}
		ours := func(l Link) bool { return strings.HasPrefix(l.URL, "ours.example/") || l.URL == "@ours_bot" }
		if got := Defuse(text, ours).HTML(); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// defusesRight: nothing is left for Telegram to make a link of, and Undefuse gives the text back.
func defusesRight(t *testing.T, text Text) {
	t.Helper()
	defused := Defuse(text, never)
	if left := automatics(Links(defused)); len(left) > 0 {
		t.Fatalf("%q defused is %q, and has %+v", text.Plain, defused.Plain, left)
	}
	for _, l := range addresses(text) {
		if l.Kind == LinkScheme && (strings.Contains(l.URL, ".\u2060") || strings.Contains(l.URL, "@\u2060")) {
			return // left as it was, joiner and all
		}
	}
	if back := Undefuse(defused.Plain); back != text.Plain {
		t.Fatalf("%q defused is %q, and back %q", text.Plain, defused.Plain, back)
	}
}

// The search of the test, with nothing of autolink.go: one expression for each kind of address.
var (
	plainScheme  = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://`)
	plainHost    = regexp.MustCompile(`[\pL\pN_~-]\.\pL[\pL\pM]`)
	plainIPv4    = regexp.MustCompile(`\b[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\b`)
	plainMention = regexp.MustCompile(`@[A-Za-z0-9_]{2}`)
	plainApp     = regexp.MustCompile(`(?i)(?:tg|ton|tonsite)://`)
	// A host behind an "@" that a "?" stands before and no "/": to Telegram the "?" is in the name of a user.
	plainNamed = regexp.MustCompile(`(?:^|[\pZ\n<>"«»])[^/\pZ\n()\[\]{}<>"'\x60«»]*[?#][^/\pZ\n()\[\]{}<>"'\x60«»]*@[^/\pZ\n()\[\]{}<>"'\x60«»@?#]*?(?:[\pL\pN_~-]\.\pL[\pL\pM]|\b[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\b)`)
)

// findsAll: whatever the simple search sees, in the text as it is and without the invisible
// characters, is in one of our links. In the text as it is a name is in one of its own or before the
// path of another, and a link to an app of Telegram's own is never in the path of another alone.
func findsAll(t *testing.T, text Text) {
	t.Helper()
	links := Links(text)
	schemes := slices.DeleteFunc(slices.Clone(links), func(l Link) bool { return l.Kind != LinkScheme })
	colons := map[int]bool{} // of the schemes of those
	for _, l := range schemes {
		if i := strings.Index(l.URL, "://"); i >= 0 {
			colons[l.Start+i] = true
		}
	}
	in := func(links []Link, from, to int) bool {
		return slices.ContainsFunc(links, func(l Link) bool {
			return l.Kind != LinkText && l.Kind != LinkAccount && l.Start <= from && to <= l.End
		})
	}
	named := func(from, to int) bool {
		return slices.ContainsFunc(links, func(l Link) bool { return l.holdsName(from, to) })
	}
	open := []byte(text.Plain) // with spaces for code
	for i, r := range text.Ranges() {
		if isCode(text.Entities[i].Type) {
			copy(open[r.Start:r.End], strings.Repeat(" ", r.End-r.Start))
		}
	}
	for _, joined := range []bool{false, true} {
		whole, at := seen(text.Plain, joined)
		for _, m := range plainScheme.FindAllStringIndex(whole, -1) {
			// The name may be the end of an address in the code before, which is copied apart.
			name, colon := at[m[1]-4], at[m[1]-3]
			if !in(schemes, colon, colon+1) && !in(schemes, name, name+1) {
				t.Fatalf("%q: %q is passed over: %+v", text.Plain, whole[m[0]:m[1]], links)
			}
		}
		bare, at := seen(string(open), joined)
		for _, m := range plainApp.FindAllStringIndex(bare, -1) {
			if !joined && !colons[at[m[1]-3]] {
				t.Fatalf("%q: %q is in the path of another: %+v", text.Plain, bare[m[0]:m[1]], links)
			}
		}
		for _, m := range plainNamed.FindAllStringIndex(bare, -1) {
			if to := at[m[1]-1] + 1; !joined && !in(schemes, to-1, to) && !named(to-1, to) {
				t.Fatalf("%q: the host in %q is in the path of another: %+v", text.Plain, bare[m[0]:m[1]], links)
			}
		}
		for _, kind := range []*regexp.Regexp{plainHost, plainIPv4, plainMention} {
			for _, m := range kind.FindAllStringIndex(bare, -1) {
				from, to := at[m[0]], at[m[1]-1]+1
				found := in(links, to-1, to) // "1.ht" of "1.https://…" begins before the link
				switch {
				case joined: // where something invisible ends an address the match may go past it
					found = found || in(links, from, from+1)
				case kind == plainMention:
					found = named(from, to)
				}
				if !found {
					t.Fatalf("%q: %q is passed over: %+v", text.Plain, bare[m[0]:m[1]], links)
				}
			}
		}
	}
}

// holdsName: the piece of the text, an @name or an e-mail, is not passed over with this link: it is
// one of its own, or its "@" stands in this one before a path, where nobody allows an "@".
func (l Link) holdsName(from, to int) bool {
	if from < l.Start || l.End <= from {
		return false
	}
	switch l.Kind {
	case LinkMention, LinkInside:
		return to <= l.End
	case LinkEmail:
		return true
	case LinkURL, LinkScheme:
		return l.beforePath(from)
	}
	return false
}

// beforePath: the place in the text is in the link and before its path.
func (l Link) beforePath(from int) bool {
	if from < l.Start || l.End <= from {
		return false
	}
	slashes := 0 // of the scheme, still to come
	if l.Kind == LinkScheme {
		slashes = len("//")
	}
	for _, r := range l.URL[:from-l.Start] {
		if r == '/' && slashes > 0 {
			slashes--
		} else if r == '/' || r == '?' || r == '#' {
			return false
		}
	}
	return true
}

// seen is s without the format characters, or as it is, and where each byte of it was. The mark
// of Defuse stays.
func seen(s string, joined bool) (string, []int) {
	var out []byte
	var at []int
	for i, r := range s {
		mark := r == '\u2060' && i > 0 && (s[i-1] == '.' || s[i-1] == '@')
		if joined && unicode.Is(unicode.Cf, r) && !mark {
			continue
		}
		for j := range utf8.RuneLen(r) {
			out, at = append(out, s[i+j]), append(at, i+j)
		}
	}
	return string(out), at
}

// FuzzAutolink: no address the simple search sees is passed over, and none is left by Defuse.
func FuzzAutolink(f *testing.F) {
	addSamples(f)
	for _, piece := range []string{"a.bc/)", "a.bc/x\u200b", "@ab", "a://b", "1.1.1.1.", "a://", "<code>a.bc</code>a.bc", "....", "a.bc,", "a.bc/\u2014", "a://b.c/\u007f", "a.bc/@ab", "<code>a://b)", "a://tg://", "tg://a)", "1\u200b1.2.3.4", "1\u200b", "@\u200ba.bc", "a.bc?@", "a.bc?@,", "a.bc?x@1,1.2.3.4 ", "a.bc?@&"} {
		f.Add(strings.Repeat(piece, MaxSource/len(piece)))
	}
	f.Add(strings.Repeat("a<code>://</code>", 100))
	f.Fuzz(func(t *testing.T, src string) {
		for _, mode := range []Mode{Plain, HTML} {
			text, err := Parse(mode, src)
			if err != nil {
				continue
			}
			start := time.Now()
			_, _ = Links(text), Defuse(text, never)
			if took := time.Since(start); took > time.Second {
				t.Fatalf("%d bytes took %v", len(src), took)
			}
			findsAll(t, text)
			defusesRight(t, text)
			findsAll(t, Defuse(text, never)) // which has no links but those with a scheme
		}
	})
}

// TestLinksOfScreens: the screens of the bot are read, and lead only where the panel or the
// admin sends a subscriber (testdata/addons-v3/bot-golden, world.json there has the addresses).
// @guest and @anna are the names of subscriptions and accounts: what Defuse is for.
func TestLinksOfScreens(t *testing.T) {
	paths, err := filepath.Glob("../../testdata/addons-v3/bot-golden/*/*.json")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no screens: %v", err)
	}
	texts := 0
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var screens struct {
			Steps []struct {
				Calls []struct {
					Text    string `json:"text"`
					Caption string `json:"caption"`
				} `json:"calls"`
			} `json:"steps"`
		}
		if err := json.Unmarshal(raw, &screens); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for _, step := range screens.Steps {
			for _, call := range step.Calls {
				for _, src := range []string{call.Text, call.Caption} {
					texts++
					screenLinks(t, path, src)
				}
			}
		}
	}
	if texts < 100 {
		t.Errorf("only %d texts: have the snapshots another form?", texts)
	}
}

var screenAddress = regexp.MustCompile(`^(https://example\.com(/|/rules|/\?a=1&b=2)?|https://t\.me/(mikan_news|mikan_support|\+invite)|https://vpn\.example\.com:21355/sub/.*|@(mikan_news|guest|anna))$`)

func screenLinks(t *testing.T, path, src string) {
	t.Helper()
	text, err := Parse(HTML, src)
	if err != nil {
		t.Errorf("%s: %q: %v", path, src, err)
		return
	}
	for _, l := range Links(text) {
		if !screenAddress.MatchString(l.URL) {
			t.Errorf("%s: %q leads to %+v", path, src, l)
		}
	}
}

// TestRecordedLinks: what Telegram itself made a link of is in one of ours, the whole of it, an
// address where ours has its host and a name in one of its own.
func TestRecordedLinks(t *testing.T) {
	raw, err := os.ReadFile("testdata/telegram/recorded/answers.json")
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("Telegram's answers are not recorded yet, record/main.go tells how")
	}
	if err != nil {
		t.Fatal(err)
	}
	var all []recorded
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		if missed := passedOver(t, r.Answer.Text, r.Answer.Entities); missed != "" {
			t.Errorf("%q in %q: Telegram makes a link of %q", r.Text, r.Mode, missed)
		}
	}
}

// passedOver is an address Telegram found in its text and Links did not, "" for none.
func passedOver(t *testing.T, plain string, entities []Entity) string {
	t.Helper()
	text, err := FromEntities(plain, entities)
	if err != nil {
		t.Fatalf("%q: %v", plain, err)
	}
	links := addresses(text)
	at := byteOffsets(plain)
	for _, e := range entities {
		start, end := at[e.Offset], at[e.end()]
		name := true
		switch {
		case e.Type == "url":
			name = false
		case e.Type == "email", e.Type == "mention":
		case (e.Type == "hashtag" || e.Type == "cashtag") && strings.Contains(plain[start:end], "@"):
			start += strings.IndexByte(plain[start:end], '@')
		default:
			continue
		}
		if !slices.ContainsFunc(links, func(l Link) bool {
			return end <= l.End && (name && l.holdsName(start, end) || !name && l.beforePath(start))
		}) {
			return plain[start:end]
		}
	}
	return ""
}

func TestPassedOver(t *testing.T) {
	for _, c := range []struct {
		plain  string
		entity Entity
		want   string
	}{
		{"см. a.example", Entity{Type: "url", Offset: 4, Length: 9}, ""},
		{"см. x y", Entity{Type: "url", Offset: 4, Length: 3}, "x y"},
		{"#x@\u2060ab", Entity{Type: "hashtag", Offset: 0, Length: 6}, "@\u2060ab"},
		{"https://a.example/x y", Entity{Type: "url", Offset: 0, Length: 21}, "https://a.example/x y"}, // longer than ours
		{"/a.example/@evil_bot", Entity{Type: "mention", Offset: 11, Length: 9}, ""},
		{"1.https://a.example/@evil_bot", Entity{Type: "mention", Offset: 20, Length: 9}, ""},
		{"1.https://a.example/x?b://c", Entity{Type: "url", Offset: 22, Length: 5}, "b://c"}, // in the path of another
		{"/a.example/@x", Entity{Type: "mention", Offset: 11, Length: 2}, "@x"},              // in an address only
		{"https://u@a.example", Entity{Type: "email", Offset: 8, Length: 11}, ""},
	} {
		if got := passedOver(t, c.plain, []Entity{c.entity}); got != c.want {
			t.Errorf("%q: %q, want %q", c.plain, got, c.want)
		}
	}
}
