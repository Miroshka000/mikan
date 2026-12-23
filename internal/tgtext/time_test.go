package tgtext

import (
	"strings"
	"testing"
	"time"
)

// costly are the sources a reader could go over more than once: many of one construct, begun
// and not ended, or one in another. n is about how many bytes to make.
var costly = map[Mode]map[string]func(n int) string{
	HTML: {
		"tags apart":       func(n int) string { return strings.Repeat("<b>a</b> ", n/9) },
		"tags in tags":     func(n int) string { return strings.Repeat("<b>", n/6) + "a" + strings.Repeat("</>", n/6) },
		"styles in styles": func(n int) string { return strings.Repeat("<b>a<i>a<u>a", n/24) + strings.Repeat("</></></>", n/24) },
		"links in links": func(n int) string {
			return strings.Repeat("<a>", n/8) + strings.Repeat("a", n/4) + strings.Repeat("</>", n/8)
		},
		"links and text":         func(n int) string { return strings.Repeat("<a>a", n/7) + strings.Repeat("</>", n/7) },
		"code in a style":        func(n int) string { return "<b>" + strings.Repeat("<code>a</>a", n/11) + "</b>" },
		"references unfinished":  func(n int) string { return strings.Repeat("&#", n/2) },
		"a long reference":       func(n int) string { return "&#" + strings.Repeat("1", n) },
		"a long name":            func(n int) string { return "&" + strings.Repeat("a", n) },
		"attributes":             func(n int) string { return "<b " + strings.Repeat("a ", n/2) + ">a</b>" },
		"a long attribute":       func(n int) string { return `<a href="` + strings.Repeat("&#1", n/3) + `">a</a>` },
		"to be cleaned":          func(n int) string { return "<b>" + strings.Repeat("a\r", n/2) + "</b>" },
		"entities to be cleaned": func(n int) string { return strings.Repeat("<b>a\r</b>", n/9) },
	},
	MarkdownV2: {
		"marks": func(n int) string { return strings.Repeat("*a*_b_", n/6) },
		"links": func(n int) string { return strings.Repeat("[a](b.c)", n/8) },
		"links in links": func(n int) string {
			return strings.Repeat("[", n/3) + strings.Repeat("a", n/3) + strings.Repeat("]", n/3)
		},
		"links and text":  func(n int) string { return strings.Repeat("[a", n/3) + strings.Repeat("]", n/3) },
		"quotations":      func(n int) string { return strings.Repeat(">a\n**", n/5) },
		"a long quote":    func(n int) string { return strings.Repeat(">a\n", n/3) },
		"fences":          func(n int) string { return strings.Repeat("```a```", n/7) },
		"a long language": func(n int) string { return "```" + strings.Repeat("a", n) },
	},
	Markdown: {
		"marks":        func(n int) string { return strings.Repeat("*a*_b_", n/6) },
		"links":        func(n int) string { return strings.Repeat("[a](b.c)", n/8) },
		"fences":       func(n int) string { return strings.Repeat("```a```", n/7) },
		"a long link":  func(n int) string { return "[a](" + strings.Repeat("[", n) },
		"empty blocks": func(n int) string { return strings.Repeat("``````", n/6) },
	},
}

// A text eight times as long takes about eight times the time, whatever is in it: reading that
// goes over the text again for every tag would take sixty-four. A busy machine can only make
// a measurement longer, so the best of many counts, and one good pair is enough.
func TestTimeGrowsWithTheText(t *testing.T) {
	const times, runs, rounds = 8, 4, 40
	const size = MaxSource - 64
	for mode, sources := range costly {
		for name, source := range sources {
			short, long := source(size/times), source(size)
			if len(long) > MaxSource || len(long) < size/2 {
				t.Fatalf("%s, %s: %d bytes", mode, name, len(long))
			}
			bestShort, bestLong := time.Hour, time.Hour
			for round := 0; ; round++ {
				bestShort = min(bestShort, timeOf(mode, short, runs*times))
				bestLong = min(bestLong, timeOf(mode, long, runs))
				if bestLong < 4*max(bestShort, time.Millisecond) {
					break
				}
				if round == rounds {
					t.Errorf("%s, %s: %v for %d texts of %d bytes, %v for %d of %d", mode, name, bestShort, runs*times, len(short), bestLong, runs, len(long))
					break
				}
			}
		}
	}
}

func timeOf(mode Mode, src string, runs int) time.Duration {
	start := time.Now()
	for range runs {
		_, _ = Parse(mode, src)
	}
	return time.Since(start)
}
