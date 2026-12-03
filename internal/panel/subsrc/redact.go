package subsrc

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What a problem report is cleaned of before it is kept (app_report.go). The admin reads it and
// it stays for weeks, in the backups too, while the logs of a VPN app hold keys: the
// subscription's own and those of whatever else the app connects to. Not logbuf.Redact: that
// one is for the panel's own log read by someone who is not the admin, and it cuts whole share
// links and any long random word. A report is read to see what failed, so the addresses, ports
// and transports stay and only the keys go.

// redactMark takes the place of what is cut out.
const redactMark = "•••"

// redactMinSecret is the shortest secret replaced as it is: a shorter one (an imported
// subscription's password) would be found inside ordinary words and blank the logs.
const redactMinSecret = 8

// redactTokenLen is the length of a subscription's token (Handler.ServeHTTP): a link's last
// segment of as many letters and digits is taken for one.
const redactTokenLen = 24

// redactKeys are the names whose values are secrets, in any case; a name may have words of its
// own before it (access_token, X-Hwid).
const redactKeys = `(?:pre[-_]?shared[-_]?key|private[-_]?key|obfs[-_]?password|short[-_]?id|authorization|password|passwd|secret|token|uuid|hwid|auth|pass|psk)`

var (
	// A private key in PEM, to its end or, cut short, to the end of the text.
	redactPEM    = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)
	redactBearer = regexp.MustCompile(`(?i)\b(bearer)[ \t]+[A-Za-z0-9._~+/=-]{6,}`)
	// name: value, name=value, "name": "value", and \"name\":\"value\" of JSON inside a quoted
	// value of a log line; the quotes stay. An HTTP scheme goes with its credentials.
	redactPair = regexp.MustCompile(`(?i)(\b(?:[a-z0-9]+[-_.])*` + redactKeys + `\\?["']?[ \t]*[:=][ \t]*)` +
		`(?:(")(?:[^"\\\n]|\\.)+"|(\\")(?:[^"\\\n]|\\[^"\n])+\\"|(')[^'\n]+'|(?:(?:basic|bearer|digest)[ \t]+)?[^\s"'\\,;&{}\[\]()<>]+)`)
	// The credentials of a link: scheme://user:password@, and the uuid@ or password@ of a share
	// link.
	redactUserinfo = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)[^\s/?#@"'<>]+@`)
	// An http(s) link, without the punctuation of the sentence it ends.
	redactLink = regexp.MustCompile(`(?i)\bhttps?://[^\s"'<>]*[^\s"'<>.,;:!?)\]}]`)
	redactUUID = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
)

// redactStems are what each name of redactKeys holds, in lower case.
var redactStems = []string{"pass", "uuid", "secret", "token", "psk", "key", "short", "auth", "hwid"}

// redact cleans s for a problem report: what is not text goes first (redactControl), then each
// of secrets as it is, then whatever has the look of a key: a private key, a bearer token, the
// value of a secret's name, a link's credentials and a subscription's token in a link, a UUID.
func redact(s string, secrets []string) string {
	s = redactPEM.ReplaceAllLiteralString(redactSecrets(redactControl(s), secrets), redactMark)
	var b strings.Builder
	b.Grow(len(s))
	for line := range strings.Lines(s) {
		b.WriteString(redactLine(line))
	}
	return b.String()
}

// redactLine applies to a line the patterns that stand within one, each only when the line has
// what it needs: run over the whole logs of a report at its bound they took a fifth of a second,
// while most lines of a log hold none of them.
func redactLine(line string) string {
	lower := strings.ToLower(line)
	if strings.Contains(lower, "bearer") {
		line = redactBearer.ReplaceAllString(line, "${1} "+redactMark)
	}
	if strings.ContainsAny(line, ":=") && slices.ContainsFunc(redactStems, func(stem string) bool { return strings.Contains(lower, stem) }) {
		line = redactPair.ReplaceAllString(line, "${1}${2}${3}${4}"+redactMark+"${2}${3}${4}")
	}
	if strings.Contains(line, "://") {
		line = redactUserinfo.ReplaceAllString(line, "${1}"+redactMark+"@")
		line = redactLink.ReplaceAllStringFunc(line, redactLinkToken)
	}
	// A UUID's four dashes stand five apart.
	for i := 0; i+15 < len(line); i++ {
		if line[i] == '-' && line[i+5] == '-' && line[i+10] == '-' && line[i+15] == '-' {
			return redactUUID.ReplaceAllLiteralString(line, redactMark)
		}
	}
	return line
}

// redactControl leaves text alone: invalid UTF-8 becomes U+FFFD, and the control characters go
// but the line breaks and tabs (PostgreSQL would not even store a NUL).
func redactControl(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, strings.ToValidUTF8(s, string(utf8.RuneError)))
}

// redactSecrets replaces each of secrets in s, the longest first, so that a secret that holds
// another goes whole. The ones shorter than redactMinSecret are left.
func redactSecrets(s string, secrets []string) string {
	long := slices.DeleteFunc(slices.Clone(secrets), func(v string) bool { return len(v) < redactMinSecret })
	if len(long) == 0 {
		return s
	}
	slices.SortFunc(long, func(a, b string) int { return cmp.Or(cmp.Compare(len(b), len(a)), strings.Compare(a, b)) })
	long = slices.Compact(long)
	pairs := make([]string, 0, 2*len(long))
	for _, v := range long {
		pairs = append(pairs, v, redactMark)
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

// redactLinkToken cuts a subscription's token out of an http(s) link: the last segment of its
// path, when it is redactTokenLen letters and digits.
func redactLinkToken(link string) string {
	from := strings.Index(link, "://") + len("://")
	end := len(link)
	if i := strings.IndexAny(link[from:], "?#"); i >= 0 {
		end = from + i
	}
	slash := strings.LastIndexByte(link[from:end], '/')
	if slash < 0 {
		return link
	}
	segment := link[from+slash+1 : end]
	other := func(r rune) bool { return !('0' <= r && r <= '9' || 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z') }
	if len(segment) != redactTokenLen || strings.ContainsFunc(segment, other) {
		return link
	}
	return link[:end-len(segment)] + redactMark + link[end:]
}

// reportTail is what of the logs a report keeps: all of them up to maxReportLogs bytes; past it
// their end, from the start of a line, since the last lines tell what failed. cut says they
// were longer. A last line longer than the whole bound is kept from a character's start.
func reportTail(logs string) (tail string, cut bool) {
	if len(logs) <= maxReportLogs {
		return logs, false
	}
	start := len(logs) - maxReportLogs
	if logs[start-1] != '\n' {
		if i := strings.IndexByte(logs[start:], '\n'); i >= 0 && start+i+1 < len(logs) {
			start += i + 1
		}
		for start < len(logs) && !utf8.RuneStart(logs[start]) {
			start++
		}
	}
	return logs[start:], true
}
