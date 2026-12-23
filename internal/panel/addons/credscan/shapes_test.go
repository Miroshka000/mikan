package credscan

import (
	"iter"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/support"
)

// shapePatterns are the shapes as regular expressions, a bot's token behind them: they say the same
// and take tens of times longer over a string made for them.
var shapePatterns = func() []*regexp.Regexp {
	token := func(prefix, class string, n int) *regexp.Regexp {
		return regexp.MustCompile(`(?:^|[^0-9A-Za-z])` + regexp.QuoteMeta(prefix) + `[` + class + `]{` + strconv.Itoa(n) + `}(?:[^` + class + `]|$)`)
	}
	const base62, base64url = "0-9A-Za-z", "0-9A-Za-z_-"
	return []*regexp.Regexp{
		token(apiKeyPrefix, base62, apiKeyLen),
		token(support.TokenPrefix, base62, support.TokenLen),
		token(webhookSecretPrefix, base62, webhookSecretLen),
		token(v3auth.BootstrapPrefix, base64url, v3auth.TokenChars),
		token(v3auth.AccessPrefix, base64url, v3auth.TokenChars),
		token(holderMarker, base64url, v3auth.TokenChars),
		regexp.MustCompile(`(?:^|[^0-9A-Za-z_-])[0-9]{5,12}:[0-9A-Za-z_-]{30,40}(?:[^0-9A-Za-z_-]|$)`),
	}
}()

// Each shape is found exactly where its pattern matches: at the ends of a string and next to its
// own marker, letters of another alphabet and bytes that are no letters.
func FuzzShapesAreTheirPatterns(f *testing.F) {
	for _, marker := range append(prefixes(), ":") {
		for _, n := range []int{29, 30, 39, 40, 41, 42, 43, 44} {
			body := strings.Repeat("a", n)
			for _, around := range [][2]string{{"", ""}, {"x", ""}, {"_", "_"}, {"-", "-"}, {"я", "я"}, {"\xff", "\xff"}, {marker, marker}, {"12345", " "},
				{"1234", ""}, {"x12345", ""}, {" 123456789012", "."}, {"1234567890123", ""}} {
				f.Add(around[0] + marker + body + around[1])
			}
		}
	}
	f.Fuzz(func(t *testing.T, str string) {
		found := make([]iter.Seq[span], 0, len(shapes)+1)
		for _, sh := range shapes {
			found = append(found, sh.in(str, false))
		}
		for i, spans := range append(found, botTokens(str, false)) {
			got := false
			for range spans {
				got = true
			}
			if want := shapePatterns[i].MatchString(str); got != want {
				t.Errorf("shape %d in %q: %v, its pattern %v", i, str, got, want)
			}
		}
	})
}

func prefixes() []string {
	var all []string
	for _, sh := range shapes {
		all = append(all, sh.prefix)
	}
	return all
}
