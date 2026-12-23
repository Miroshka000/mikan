package credscan

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/support"
)

// shapePatterns are the shapes as regular expressions, which say the same and take tens of times
// longer over a string made for them.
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
	for _, sh := range shapes {
		for _, n := range []int{29, 30, 39, 40, 41, 42, 43, 44} {
			body := strings.Repeat("a", n)
			for _, around := range [][2]string{{"", ""}, {"x", ""}, {"_", "_"}, {"-", "-"}, {"я", "я"}, {"\xff", "\xff"}, {sh.marker, sh.marker}, {"12345", " "},
				{"1234", ""}, {"x12345", ""}, {" 123456789012", "."}, {"1234567890123", ""}} {
				f.Add(around[0] + sh.marker + body + around[1])
			}
		}
	}
	f.Fuzz(func(t *testing.T, str string) {
		for i, sh := range shapes {
			if got, want := sh.in(str), shapePatterns[i].MatchString(str); got != want {
				t.Errorf("%s at %q in %q: %v, its pattern %v", sh.kind, sh.marker, str, got, want)
			}
		}
	})
}
