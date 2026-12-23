package egress

import (
	"encoding/base64"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// credentials are the words of a header a server reads apart from each other, as in Bearer <key>,
// Token token="<key>" and session=<key>.
type credentials struct {
	rest       string   // what follows the scheme, "" without one
	values     []string // what the parameters are set to, and the words behind the scheme that are in none
	named      bool     // there are parameters
	user, pass string   // of Basic
	basic      bool
}

var (
	// authScheme is the first word of a header with more behind it.
	authScheme = regexp.MustCompile(`^([A-Za-z0-9_-]+)[ \t]+(.+)$`)
	// parameter is a name with a value, and not the padding of base64.
	parameter = regexp.MustCompile(`[^\s;,="']+=["']?([^\s;,="'][^\s;,"']*)`)
)

func readCredentials(header string) credentials {
	header = strings.TrimSpace(header)
	var c credentials
	text := header
	if m := authScheme.FindStringSubmatch(header); m != nil {
		c.rest, text = m[2], m[2]
		if strings.EqualFold(m[1], "Basic") {
			c.user, c.pass, c.basic = basicPair(c.rest)
		}
	}
	for _, m := range parameter.FindAllStringSubmatch(text, -1) {
		c.values, c.named = append(c.values, m[1]), true
	}
	words := strings.FieldsFunc(parameter.ReplaceAllString(text, " "), func(r rune) bool { return strings.ContainsRune(" \t;,\"'", r) })
	c.values = append(c.values, words...)
	return c
}

// basicPair reads what follows Basic.
func basicPair(text string) (user, pass string, ok bool) {
	text = strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimRight(text, "="))
	pair, err := base64.RawStdEncoding.DecodeString(text)
	if err != nil {
		return "", "", false
	}
	return strings.Cut(string(pair), ":")
}

// HeaderWeak says whether a secret header, with what its format adds, has a key too easy to guess
// behind its scheme or in its parameters: the server takes the key out, and so would an addon that
// knows the rest.
func HeaderWeak(header string) bool {
	switch c := readCredentials(header); {
	case c.basic && c.pass != "":
		return SecretWeak(c.pass)
	case c.basic:
		return SecretWeak(c.user) // some have the key for the user
	case c.named:
		return !slices.ContainsFunc(c.values, func(v string) bool { return !SecretWeak(v) })
	default:
		return c.rest != "" && SecretWeak(c.rest)
	}
}

// HeaderParts are the parts of a secret header a server may give back on their own, to cut out of an
// answer beside the whole: what follows the scheme, the values of the parameters, what stands around
// a colon in them, the user and the password of Basic. One shorter than RedactPartMin or too easy to
// guess is left out: cut out, it would show itself by the gap.
func HeaderParts(header string) []string {
	c := readCredentials(header)
	parts := []string{c.user, c.pass}
	if !c.named {
		parts = append(parts, c.rest)
	}
	for _, v := range c.values {
		parts = append(parts, v)
		parts = append(parts, strings.FieldsFunc(v, func(r rune) bool { return r == ':' || r == '=' })...)
	}
	var out []string
	for _, p := range parts {
		p = strings.TrimRight(strings.TrimSpace(p), "=")
		if utf8.RuneCountInString(p) >= RedactPartMin && !SecretWeak(p) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}
