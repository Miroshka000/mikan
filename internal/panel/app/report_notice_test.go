package app

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// The notice of a problem report says whose and from which app, the first line of the words and
// where to read the rest, in the bot's language; never more of the words.
func TestReportNoticeText(t *testing.T) {
	text := "VPN is down since morning\nthe second line stays out"
	if got, want := reportNoticeText("en", "Ivan", "mikan/1.5.0", text),
		"🆘 <b>Problem report</b>\nIvan · mikan/1.5.0\nVPN is down since morning\nRead it: Clients, Ivan, Problem reports."; got != want {
		t.Errorf("en:\n%s\nwant\n%s", got, want)
	}
	if got, want := reportNoticeText("ru", "Ivan", "kabosu/0.3.0", "Не подключается"),
		"🆘 <b>Сообщение о проблеме</b>\nIvan · kabosu/0.3.0\nНе подключается\nПрочитать: Клиенты, Ivan, Сообщения о проблемах."; got != want {
		t.Errorf("ru:\n%s\nwant\n%s", got, want)
	}
	// Any other language is Russian, as the bot's.
	if got := reportNoticeText("", "Ivan", "mikan/1.5.0", "x"); !strings.HasPrefix(got, "🆘 <b>Сообщение о проблеме</b>") {
		t.Errorf("no language: %s", got)
	}
}

// What the subscriber and the admin wrote is no markup of the message.
func TestReportNoticeTextEscapes(t *testing.T) {
	got := reportNoticeText("en", "<b>Ivan</b> & co", "mikan/1.5.0", `<a href="x">click</a> & see`)
	for _, want := range []string{"&lt;b&gt;Ivan&lt;/b&gt; &amp; co · mikan/1.5.0", "&lt;a href=&#34;x&#34;&gt;click&lt;/a&gt; &amp; see", "Clients, &lt;b&gt;Ivan&lt;/b&gt; &amp; co,"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is not in\n%s", want, got)
		}
	}
	if strings.Count(got, "<b>") != 1 || strings.Contains(got, "<a") {
		t.Errorf("markup came through:\n%s", got)
	}
}

// A long first line is cut to reportExcerpt letters, marked; empty words leave the line out.
func TestReportNoticeTextExcerpt(t *testing.T) {
	got := reportNoticeText("en", "Ivan", "mikan/1.5.0", strings.Repeat("я", reportExcerpt+50)+"\nmore")
	lines := strings.Split(got, "\n")
	if len(lines) != 4 || lines[2] != strings.Repeat("я", reportExcerpt)+"…" || utf8.RuneCountInString(lines[2]) != reportExcerpt+1 {
		t.Errorf("a long first line:\n%s", got)
	}
	if got := reportNoticeText("en", "Ivan", "mikan/1.5.0", strings.Repeat("я", reportExcerpt)); !strings.Contains(got, "\n"+strings.Repeat("я", reportExcerpt)+"\n") {
		t.Errorf("a line of the bound itself is cut:\n%s", got)
	}
	if got, want := reportNoticeText("en", "Ivan", "mikan/1.5.0", ""), "🆘 <b>Problem report</b>\nIvan · mikan/1.5.0\nRead it: Clients, Ivan, Problem reports."; got != want {
		t.Errorf("no words:\n%s\nwant\n%s", got, want)
	}
}
