package netfetch

import (
	"regexp"
	"strings"
)

const headerAccept = "Accept"

// The grammar of an Accept (RFC 9110, 12.5.1).
const (
	//nolint:gosec // G101 takes the RFC's name for a word of a header, token, for a credential.
	httpToken  = "[!#$%&'*+.^_`|~0-9A-Za-z-]+"
	httpQuoted = `"(?:[^"\\]|\\.)*"`
	mediaParam = httpToken + `\s*=\s*(?:` + httpToken + `|` + httpQuoted + `)`
)

var (
	acceptParts = regexp.MustCompile(`(?:` + httpQuoted + `|[^,"]|")+?(?:,|$)`)
	mediaRange  = regexp.MustCompile(`^\s*(` + httpToken + `/` + httpToken + `)((?:\s*;\s*(?:` + mediaParam + `)?)*)\s*$`)
	mediaParams = regexp.MustCompile(mediaParam)
)

// withoutCharset is an Accept that asks for no charset, a header the contract drops when it stands
// alone: in a charset of the addon's choice a secret would come back unseen. It is written anew of
// the media ranges that read as such, as a host may read a charset into what does not; "" for none.
func withoutCharset(accept string) string {
	var ranges []string
	for _, part := range acceptParts.FindAllString(accept, -1) {
		found := mediaRange.FindStringSubmatch(strings.TrimSuffix(part, ","))
		if found == nil {
			continue
		}
		media := found[1]
		for _, param := range mediaParams.FindAllString(found[2], -1) {
			if !strings.Contains(strings.ToLower(param), "charset") { // in a quoted value too
				media += ";" + param
			}
		}
		ranges = append(ranges, media)
	}
	return strings.Join(ranges, ", ")
}
